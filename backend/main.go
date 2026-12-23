package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
)

func main() {
	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		port = "8080"
	}
	dbDSN := strings.TrimSpace(os.Getenv("DB_DSN"))
	natsURL := strings.TrimSpace(os.Getenv("NATS_URL"))
	apiKey := os.Getenv("API_KEY")

	hostname, err := os.Hostname()
	if err != nil || hostname == "" {
		hostname = "unknown"
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	store := NewStore()
	queue := NewQueue()
	mailer := NewMailer()

	initDependencies(ctx, store, queue, mailer, dbDSN, natsURL, hostname)
	go maintainDependencies(ctx, store, queue, mailer, dbDSN, natsURL, hostname)

	srv := &Server{
		store:    store,
		queue:    queue,
		mailer:   mailer,
		hostname: hostname,
		apiKey:   apiKey,
	}

	router := buildRouter(srv)
	httpServer := &http.Server{
		Addr:              ":" + port,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("ses-backend listening on :%s host=%s api_key_enabled=%t", port, hostname, apiKey != "")
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http server failed: %v", err)
		}
	}()

	<-ctx.Done()
	log.Printf("shutting down ses-backend host=%s", hostname)

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
	queue.Close()
	store.Close()
}

func buildRouter(s *Server) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(SafeRequestLogger(), SafeRecovery())

	// Public endpoints
	r.GET("/healthz", s.healthz)
	r.POST("/api/public/subscribe", s.publicSubscribe)
	r.POST("/api/public/unsubscribe", s.publicUnsubscribe)

	// Protected endpoints
	api := r.Group("/api")
	api.Use(APIKeyAuth(s.apiKey))
	{
		api.GET("/senders", s.listSenders)
		api.POST("/senders", s.createSender)
		api.PUT("/senders/:id/default", s.setDefaultSender)
		api.DELETE("/senders/:id", s.deleteSender)

		api.GET("/subscribers", s.listSubscribers)
		api.DELETE("/subscribers/:id", s.deleteSubscriber)

		api.GET("/templates", s.listTemplates)
		api.POST("/templates", s.createTemplate)
		api.DELETE("/templates/:id", s.deleteTemplate)

		api.POST("/send", s.sendEmail)
		api.POST("/broadcast", s.broadcastEmail)
		api.GET("/emails", s.listEmails)
		api.POST("/emails/:id/retry", s.retryEmail)
		api.GET("/stats", s.getStats)
	}

	return r
}

func initDependencies(ctx context.Context, store *Store, queue *Queue, mailer Mailer, dbDSN, natsURL, hostname string) {
	deadline := time.Now().Add(10 * time.Second)
	for {
		tryInitOnce(ctx, store, queue, mailer, dbDSN, natsURL, hostname)
		if store.IsReady() && queue.IsHealthy() {
			return
		}
		if (dbDSN == "" && natsURL == "") || time.Now().After(deadline) {
			if !store.IsReady() {
				log.Printf("db not ready at startup; continuing in degraded mode and retrying in background")
			}
			if !queue.IsHealthy() {
				log.Printf("mq not ready at startup; continuing in degraded mode and retrying in background")
			}
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(1 * time.Second):
		}
	}
}

func maintainDependencies(ctx context.Context, store *Store, queue *Queue, mailer Mailer, dbDSN, natsURL, hostname string) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			tryInitOnce(ctx, store, queue, mailer, dbDSN, natsURL, hostname)
		}
	}
}

func tryInitOnce(ctx context.Context, store *Store, queue *Queue, mailer Mailer, dbDSN, natsURL, hostname string) {
	if !store.IsReady() && dbDSN != "" {
		dbCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		if err := store.ConnectAndInit(dbCtx, dbDSN); err != nil {
			log.Printf("db init attempt failed: %v", err)
		} else {
			log.Printf("db connected and schema initialized")
		}
		cancel()
	}

	if !queue.IsConnected() && natsURL != "" {
		mqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		if err := queue.ConnectAndEnsure(mqCtx, natsURL, hostname); err != nil {
			log.Printf("nats init attempt failed: %v", err)
		} else {
			log.Printf("nats connected and stream/consumer ensured")
		}
		cancel()
	}

	if store.IsReady() && queue.IsConnected() && !queue.HasWorker() {
		if err := queue.StartWorker(ctx, store, mailer, hostname); err != nil {
			log.Printf("start nats worker failed: %v", err)
		}
	}
}
