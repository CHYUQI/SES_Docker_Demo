package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

const (
	StreamName      = "EMAILS"
	SubjectSend     = "emails.send"
	DurableConsumer = "ses-workers"
	DuplicateWindow = 24 * time.Hour
	ConsumerAckWait = 30 * time.Second
	MaxDeliverCount = 3
)

var ErrMQDown = errors.New("message queue unavailable")

type Queue struct {
	mu            sync.RWMutex
	nc            *nats.Conn
	js            jetstream.JetStream
	consumer      jetstream.Consumer
	consumeCtx    jetstream.ConsumeContext
	consumerReady bool
}

func NewQueue() *Queue {
	return &Queue{}
}

func (q *Queue) IsHealthy() bool {
	q.mu.RLock()
	ok := q.nc != nil && q.nc.IsConnected() && q.consumerReady
	q.mu.RUnlock()
	return ok
}

func (q *Queue) IsConnected() bool {
	q.mu.RLock()
	ok := q.nc != nil && q.nc.IsConnected()
	q.mu.RUnlock()
	return ok
}

func (q *Queue) ConnectAndEnsure(ctx context.Context, natsURL, hostname string) error {
	if natsURL == "" {
		return errors.New("NATS_URL is empty")
	}

	opts := []nats.Option{
		nats.Name("ses-backend-" + hostname),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(2 * time.Second),
		nats.Timeout(5 * time.Second),
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) {
			if err != nil {
				log.Printf("nats disconnected: %v", err)
			}
		}),
		nats.ReconnectHandler(func(nc *nats.Conn) {
			log.Printf("nats reconnected: %s", nc.ConnectedUrl())
		}),
	}

	nc, err := nats.Connect(natsURL, opts...)
	if err != nil {
		return fmt.Errorf("connect nats: %w", err)
	}

	js, err := jetstream.New(nc)
	if err != nil {
		nc.Close()
		return fmt.Errorf("create jetstream context: %w", err)
	}

	streamCfg := jetstream.StreamConfig{
		Name:       StreamName,
		Subjects:   []string{SubjectSend},
		Storage:    jetstream.FileStorage,
		Retention:  jetstream.WorkQueuePolicy,
		Duplicates: DuplicateWindow,
	}

	stream, err := js.CreateOrUpdateStream(ctx, streamCfg)
	if err != nil {
		nc.Close()
		return fmt.Errorf("ensure stream %s: %w", StreamName, err)
	}

	consumerCfg := jetstream.ConsumerConfig{
		Durable:       DurableConsumer,
		FilterSubject: SubjectSend,
		AckPolicy:     jetstream.AckExplicitPolicy,
		AckWait:       ConsumerAckWait,
		MaxDeliver:    MaxDeliverCount,
	}

	consumer, err := stream.CreateOrUpdateConsumer(ctx, consumerCfg)
	if err != nil {
		nc.Close()
		return fmt.Errorf("ensure consumer %s: %w", DurableConsumer, err)
	}

	q.mu.Lock()
	oldNC := q.nc
	oldConsume := q.consumeCtx
	q.nc = nc
	q.js = js
	q.consumer = consumer
	q.consumeCtx = nil
	q.consumerReady = false
	q.mu.Unlock()

	if oldConsume != nil {
		oldConsume.Stop()
	}
	if oldNC != nil {
		oldNC.Close()
	}
	return nil
}

func (q *Queue) PublishEmail(ctx context.Context, job EmailJob, msgID string) error {
	q.mu.RLock()
	js := q.js
	nc := q.nc
	q.mu.RUnlock()
	if js == nil || nc == nil || !nc.IsConnected() {
		return ErrMQDown
	}

	payload, err := json.Marshal(job)
	if err != nil {
		return err
	}

	pubCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err = js.Publish(pubCtx, SubjectSend, payload, jetstream.WithMsgID(msgID))
	return err
}

func (q *Queue) StartWorker(ctx context.Context, store *Store, mailer Mailer, hostname string) error {
	q.mu.Lock()
	if q.consumeCtx != nil {
		q.mu.Unlock()
		return nil
	}
	consumer := q.consumer
	q.mu.Unlock()

	if consumer == nil {
		return ErrMQDown
	}

	consumeCtx, err := consumer.Consume(
		func(msg jetstream.Msg) {
			handleEmailMessage(ctx, msg, store, mailer, hostname)
		},
		// PullMaxMessages(1) ensures multi-replica workers share broadcasts evenly.
		jetstream.PullMaxMessages(1),
		jetstream.ConsumeErrHandler(func(_ jetstream.ConsumeContext, err error) {
			log.Printf("nats consume error: %v", err)
		}),
	)
	if err != nil {
		return fmt.Errorf("start consumer: %w", err)
	}

	q.mu.Lock()
	q.consumeCtx = consumeCtx
	q.consumerReady = true
	q.mu.Unlock()
	log.Printf("nats worker started stream=%s consumer=%s host=%s", StreamName, DurableConsumer, hostname)
	return nil
}

func (q *Queue) HasWorker() bool {
	q.mu.RLock()
	ok := q.consumeCtx != nil
	q.mu.RUnlock()
	return ok
}

func (q *Queue) Close() {
	q.mu.Lock()
	consumeCtx := q.consumeCtx
	nc := q.nc
	q.consumeCtx = nil
	q.consumerReady = false
	q.consumer = nil
	q.js = nil
	q.nc = nil
	q.mu.Unlock()

	if consumeCtx != nil {
		consumeCtx.Drain()
		consumeCtx.Stop()
	}
	if nc != nil {
		_ = nc.Drain()
		nc.Close()
	}
}

func deliveredCount(msg jetstream.Msg) uint64 {
	meta, err := msg.Metadata()
	if err != nil || meta == nil || meta.NumDelivered == 0 {
		return 1
	}
	return meta.NumDelivered
}

func truncateError(err error) string {
	s := err.Error()
	if len(s) > 1000 {
		return s[:1000]
	}
	return s
}

func handleEmailMessage(baseCtx context.Context, msg jetstream.Msg, store *Store, mailer Mailer, hostname string) {
	ctx, cancel := context.WithTimeout(baseCtx, 25*time.Second)
	defer cancel()

	// 1. Parse JSON strictly; terminate poison messages.
	var job EmailJob
	if err := json.Unmarshal(msg.Data(), &job); err != nil || job.EmailID <= 0 || job.SenderID <= 0 {
		log.Printf("terminating malformed email message: err=%v", err)
		_ = msg.Term()
		return
	}

	// 2. Check existing email status for idempotency.
	status, err := store.GetEmailStatus(ctx, job.EmailID)
	if errors.Is(err, ErrNotFound) || status == "sent" {
		_ = msg.Ack()
		return
	}
	if err != nil {
		applyRetryOrFail(ctx, msg, store, job.EmailID, hostname, err)
		return
	}

	// 3. Look up sender account; never silently fall back to mock.
	sender, err := store.GetSenderByID(ctx, job.SenderID)
	if errors.Is(err, ErrNotFound) {
		_ = store.MarkEmailFailed(ctx, job.EmailID, "sender account not found", hostname)
		_ = msg.Ack()
		return
	}
	if err != nil {
		applyRetryOrFail(ctx, msg, store, job.EmailID, hostname, err)
		return
	}

	// 4. Send email via mock or SMTP.
	if err := mailer.Send(ctx, sender, job, hostname); err != nil {
		applyRetryOrFail(ctx, msg, store, job.EmailID, hostname, err)
		return
	}

	// 5. Mark sent and acknowledge.
	if err := store.MarkEmailSent(ctx, job.EmailID, hostname); err != nil {
		log.Printf("failed to mark email_id=%d sent: %v", job.EmailID, err)
		_ = msg.NakWithDelay(5 * time.Second)
		return
	}
	_ = msg.Ack()
}

func applyRetryOrFail(ctx context.Context, msg jetstream.Msg, store *Store, emailID int64, hostname string, sendErr error) {
	delivered := deliveredCount(msg)
	errMsg := truncateError(sendErr)
	log.Printf("email delivery failed email_id=%d attempt=%d worker_host=%s err=%s", emailID, delivered, hostname, errMsg)

	switch {
	case delivered == 1:
		_ = store.MarkEmailQueuedError(ctx, emailID, errMsg, hostname)
		_ = msg.NakWithDelay(5 * time.Second)
	case delivered == 2:
		_ = store.MarkEmailQueuedError(ctx, emailID, errMsg, hostname)
		_ = msg.NakWithDelay(15 * time.Second)
	default:
		_ = store.MarkEmailFailed(ctx, emailID, errMsg, hostname)
		_ = msg.Ack()
	}
}
