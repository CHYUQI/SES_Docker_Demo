package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound = errors.New("not found")
	ErrDBDown   = errors.New("database unavailable")
)

const (
	advisoryLockSchema = int64(7370100)
	advisoryLockSender = int64(7370101)
)

const schemaSQL = `
CREATE TABLE IF NOT EXISTS sender_accounts (
    id BIGSERIAL PRIMARY KEY,
    email VARCHAR(255) NOT NULL UNIQUE,
    display_name VARCHAR(100) NOT NULL DEFAULT '',
    mode VARCHAR(10) NOT NULL DEFAULT 'mock'
        CHECK (mode IN ('mock', 'smtp')),
    smtp_host VARCHAR(255) NOT NULL DEFAULT '',
    smtp_port INT NOT NULL DEFAULT 587
        CHECK (smtp_port BETWEEN 1 AND 65535),
    smtp_user VARCHAR(255) NOT NULL DEFAULT '',
    smtp_pass TEXT NOT NULL DEFAULT '',
    is_default BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_sender_default
    ON sender_accounts (is_default) WHERE is_default = TRUE;

CREATE TABLE IF NOT EXISTS subscribers (
    id BIGSERIAL PRIMARY KEY,
    email VARCHAR(255) NOT NULL,
    topic VARCHAR(64) NOT NULL DEFAULT 'default',
    active BOOLEAN NOT NULL DEFAULT TRUE,
    token VARCHAR(32) NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (email, topic)
);

CREATE INDEX IF NOT EXISTS idx_subscribers_topic_active
    ON subscribers (topic) WHERE active = TRUE;

CREATE TABLE IF NOT EXISTS templates (
    id BIGSERIAL PRIMARY KEY,
    name VARCHAR(100) NOT NULL UNIQUE,
    subject VARCHAR(500) NOT NULL,
    body TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS emails (
    id BIGSERIAL PRIMARY KEY,
    from_addr VARCHAR(255) NOT NULL,
    to_addr VARCHAR(255) NOT NULL,
    subject VARCHAR(500) NOT NULL,
    body TEXT NOT NULL,
    status VARCHAR(10) NOT NULL DEFAULT 'queued'
        CHECK (status IN ('queued', 'sent', 'failed')),
    last_error TEXT NOT NULL DEFAULT '',
    worker_host VARCHAR(128) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    sent_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_emails_created_at
    ON emails (created_at DESC);
`

func IsUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

type Store struct {
	mu   sync.RWMutex
	pool *pgxpool.Pool
}

func NewStore() *Store {
	return &Store{}
}

func (s *Store) getPool() (*pgxpool.Pool, error) {
	s.mu.RLock()
	p := s.pool
	s.mu.RUnlock()
	if p == nil {
		return nil, ErrDBDown
	}
	return p, nil
}

func (s *Store) IsReady() bool {
	s.mu.RLock()
	ready := s.pool != nil
	s.mu.RUnlock()
	return ready
}

// ConnectAndInit connects to PostgreSQL and runs idempotent schema initialization under an advisory lock.
func (s *Store) ConnectAndInit(ctx context.Context, dsn string) error {
	if dsn == "" {
		return errors.New("DB_DSN is empty")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return fmt.Errorf("parse DB_DSN: %w", err)
	}
	cfg.MaxConns = 16
	cfg.MinConns = 2
	cfg.MaxConnIdleTime = 5 * time.Minute

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return fmt.Errorf("create pool: %w", err)
	}

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return fmt.Errorf("ping db: %w", err)
	}

	if err := initSchema(ctx, pool); err != nil {
		pool.Close()
		return fmt.Errorf("init schema: %w", err)
	}

	s.mu.Lock()
	old := s.pool
	s.pool = pool
	s.mu.Unlock()
	if old != nil {
		old.Close()
	}
	return nil
}

func initSchema(ctx context.Context, pool *pgxpool.Pool) error {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, advisoryLockSchema); err != nil {
		return fmt.Errorf("acquire schema lock: %w", err)
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = conn.Exec(unlockCtx, `SELECT pg_advisory_unlock($1)`, advisoryLockSchema)
	}()

	if _, err := conn.Exec(ctx, schemaSQL); err != nil {
		return fmt.Errorf("exec schema ddl: %w", err)
	}
	return nil
}

func (s *Store) Ping(ctx context.Context) error {
	pool, err := s.getPool()
	if err != nil {
		return err
	}
	pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return pool.Ping(pingCtx)
}

func (s *Store) Close() {
	s.mu.Lock()
	p := s.pool
	s.pool = nil
	s.mu.Unlock()
	if p != nil {
		p.Close()
	}
}

// ---------------- Senders ----------------

func (s *Store) ListSenders(ctx context.Context) ([]SenderAccount, error) {
	pool, err := s.getPool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `
		SELECT id, email, display_name, mode, smtp_host, smtp_port, smtp_user, smtp_pass, is_default, created_at
		FROM sender_accounts
		ORDER BY id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]SenderAccount, 0)
	for rows.Next() {
		var a SenderAccount
		if err := rows.Scan(&a.ID, &a.Email, &a.DisplayName, &a.Mode, &a.SMTPHost, &a.SMTPPort, &a.SMTPUser, &a.SMTPPass, &a.IsDefault, &a.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, a)
	}
	return items, rows.Err()
}

func (s *Store) CreateSender(ctx context.Context, in SenderAccount) (SenderAccount, error) {
	pool, err := s.getPool()
	if err != nil {
		return SenderAccount{}, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return SenderAccount{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, advisoryLockSender); err != nil {
		return SenderAccount{}, err
	}

	var count int64
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM sender_accounts`).Scan(&count); err != nil {
		return SenderAccount{}, err
	}
	isDefault := in.IsDefault
	if count == 0 {
		isDefault = true
	}
	if isDefault {
		if _, err := tx.Exec(ctx, `UPDATE sender_accounts SET is_default = FALSE WHERE is_default = TRUE`); err != nil {
			return SenderAccount{}, err
		}
	}

	var out SenderAccount
	err = tx.QueryRow(ctx, `
		INSERT INTO sender_accounts (email, display_name, mode, smtp_host, smtp_port, smtp_user, smtp_pass, is_default)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id, email, display_name, mode, smtp_host, smtp_port, smtp_user, smtp_pass, is_default, created_at
	`, in.Email, in.DisplayName, in.Mode, in.SMTPHost, in.SMTPPort, in.SMTPUser, in.SMTPPass, isDefault).Scan(
		&out.ID, &out.Email, &out.DisplayName, &out.Mode, &out.SMTPHost, &out.SMTPPort, &out.SMTPUser, &out.SMTPPass, &out.IsDefault, &out.CreatedAt,
	)
	if err != nil {
		return SenderAccount{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return SenderAccount{}, err
	}
	return out, nil
}

func (s *Store) SetDefaultSender(ctx context.Context, id int64) error {
	pool, err := s.getPool()
	if err != nil {
		return err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, advisoryLockSender); err != nil {
		return err
	}

	var exists int64
	if err := tx.QueryRow(ctx, `SELECT id FROM sender_accounts WHERE id = $1`, id).Scan(&exists); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE sender_accounts SET is_default = FALSE WHERE is_default = TRUE AND id <> $1`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE sender_accounts SET is_default = TRUE WHERE id = $1`, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) DeleteSender(ctx context.Context, id int64) error {
	pool, err := s.getPool()
	if err != nil {
		return err
	}
	tag, err := pool.Exec(ctx, `DELETE FROM sender_accounts WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) GetSenderByID(ctx context.Context, id int64) (SenderAccount, error) {
	pool, err := s.getPool()
	if err != nil {
		return SenderAccount{}, err
	}
	var a SenderAccount
	err = pool.QueryRow(ctx, `
		SELECT id, email, display_name, mode, smtp_host, smtp_port, smtp_user, smtp_pass, is_default, created_at
		FROM sender_accounts
		WHERE id = $1
	`, id).Scan(&a.ID, &a.Email, &a.DisplayName, &a.Mode, &a.SMTPHost, &a.SMTPPort, &a.SMTPUser, &a.SMTPPass, &a.IsDefault, &a.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return SenderAccount{}, ErrNotFound
	}
	return a, err
}

func (s *Store) GetDefaultSender(ctx context.Context) (SenderAccount, error) {
	pool, err := s.getPool()
	if err != nil {
		return SenderAccount{}, err
	}
	var a SenderAccount
	err = pool.QueryRow(ctx, `
		SELECT id, email, display_name, mode, smtp_host, smtp_port, smtp_user, smtp_pass, is_default, created_at
		FROM sender_accounts
		WHERE is_default = TRUE
		LIMIT 1
	`).Scan(&a.ID, &a.Email, &a.DisplayName, &a.Mode, &a.SMTPHost, &a.SMTPPort, &a.SMTPUser, &a.SMTPPass, &a.IsDefault, &a.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return SenderAccount{}, ErrNotFound
	}
	return a, err
}

func (s *Store) GetSenderByEmail(ctx context.Context, email string) (SenderAccount, error) {
	pool, err := s.getPool()
	if err != nil {
		return SenderAccount{}, err
	}
	var a SenderAccount
	err = pool.QueryRow(ctx, `
		SELECT id, email, display_name, mode, smtp_host, smtp_port, smtp_user, smtp_pass, is_default, created_at
		FROM sender_accounts
		WHERE email = $1
	`, email).Scan(&a.ID, &a.Email, &a.DisplayName, &a.Mode, &a.SMTPHost, &a.SMTPPort, &a.SMTPUser, &a.SMTPPass, &a.IsDefault, &a.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return SenderAccount{}, ErrNotFound
	}
	return a, err
}

// ---------------- Subscribers ----------------

func (s *Store) Subscribe(ctx context.Context, email, topic string) (SubscribeResponse, error) {
	pool, err := s.getPool()
	if err != nil {
		return SubscribeResponse{}, err
	}
	token, err := GenerateToken()
	if err != nil {
		return SubscribeResponse{}, err
	}
	var out SubscribeResponse
	err = pool.QueryRow(ctx, `
		INSERT INTO subscribers (email, topic, active, token)
		VALUES ($1, $2, TRUE, $3)
		ON CONFLICT (email, topic)
		DO UPDATE SET active = TRUE
		RETURNING id, email, topic, active, token
	`, email, topic, token).Scan(&out.ID, &out.Email, &out.Topic, &out.Active, &out.Token)
	return out, err
}

func (s *Store) UnsubscribeByToken(ctx context.Context, token string) error {
	pool, err := s.getPool()
	if err != nil {
		return err
	}
	tag, err := pool.Exec(ctx, `UPDATE subscribers SET active = FALSE WHERE token = $1`, token)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) UnsubscribeByEmailTopic(ctx context.Context, email, topic string) error {
	pool, err := s.getPool()
	if err != nil {
		return err
	}
	tag, err := pool.Exec(ctx, `UPDATE subscribers SET active = FALSE WHERE email = $1 AND topic = $2`, email, topic)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) ListSubscribers(ctx context.Context, topicFilter string, activeFilter *bool) ([]Subscriber, []string, error) {
	pool, err := s.getPool()
	if err != nil {
		return nil, nil, err
	}

	args := make([]any, 0, 2)
	where := "WHERE 1=1"
	if topicFilter != "" {
		args = append(args, topicFilter)
		where += fmt.Sprintf(" AND topic = $%d", len(args))
	}
	if activeFilter != nil {
		args = append(args, *activeFilter)
		where += fmt.Sprintf(" AND active = $%d", len(args))
	}

	rows, err := pool.Query(ctx, fmt.Sprintf(`
		SELECT id, email, topic, active, token, created_at
		FROM subscribers
		%s
		ORDER BY id ASC
	`, where), args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	items := make([]Subscriber, 0)
	for rows.Next() {
		var sub Subscriber
		if err := rows.Scan(&sub.ID, &sub.Email, &sub.Topic, &sub.Active, &sub.Token, &sub.CreatedAt); err != nil {
			return nil, nil, err
		}
		items = append(items, sub)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	topicRows, err := pool.Query(ctx, `SELECT DISTINCT topic FROM subscribers ORDER BY topic ASC`)
	if err != nil {
		return nil, nil, err
	}
	defer topicRows.Close()

	topics := make([]string, 0)
	for topicRows.Next() {
		var t string
		if err := topicRows.Scan(&t); err != nil {
			return nil, nil, err
		}
		topics = append(topics, t)
	}
	return items, topics, topicRows.Err()
}

func (s *Store) DeleteSubscriber(ctx context.Context, id int64) error {
	pool, err := s.getPool()
	if err != nil {
		return err
	}
	tag, err := pool.Exec(ctx, `DELETE FROM subscribers WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) ListActiveRecipientEmails(ctx context.Context, topic string) ([]string, error) {
	pool, err := s.getPool()
	if err != nil {
		return nil, err
	}
	var rows pgx.Rows
	if topic == "all" {
		rows, err = pool.Query(ctx, `
			SELECT DISTINCT email
			FROM subscribers
			WHERE active = TRUE
			ORDER BY email ASC
		`)
	} else {
		rows, err = pool.Query(ctx, `
			SELECT email
			FROM subscribers
			WHERE topic = $1 AND active = TRUE
			ORDER BY email ASC
		`, topic)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	recipients := make([]string, 0)
	for rows.Next() {
		var email string
		if err := rows.Scan(&email); err != nil {
			return nil, err
		}
		recipients = append(recipients, email)
	}
	return recipients, rows.Err()
}

// ---------------- Templates ----------------

func (s *Store) ListTemplates(ctx context.Context) ([]Template, error) {
	pool, err := s.getPool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `
		SELECT id, name, subject, body, created_at
		FROM templates
		ORDER BY id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]Template, 0)
	for rows.Next() {
		var t Template
		if err := rows.Scan(&t.ID, &t.Name, &t.Subject, &t.Body, &t.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, t)
	}
	return items, rows.Err()
}

func (s *Store) CreateTemplate(ctx context.Context, name, subject, body string) (Template, error) {
	pool, err := s.getPool()
	if err != nil {
		return Template{}, err
	}
	var t Template
	err = pool.QueryRow(ctx, `
		INSERT INTO templates (name, subject, body)
		VALUES ($1, $2, $3)
		RETURNING id, name, subject, body, created_at
	`, name, subject, body).Scan(&t.ID, &t.Name, &t.Subject, &t.Body, &t.CreatedAt)
	return t, err
}

func (s *Store) GetTemplateByID(ctx context.Context, id int64) (Template, error) {
	pool, err := s.getPool()
	if err != nil {
		return Template{}, err
	}
	var t Template
	err = pool.QueryRow(ctx, `
		SELECT id, name, subject, body, created_at
		FROM templates
		WHERE id = $1
	`, id).Scan(&t.ID, &t.Name, &t.Subject, &t.Body, &t.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Template{}, ErrNotFound
	}
	return t, err
}

func (s *Store) DeleteTemplate(ctx context.Context, id int64) error {
	pool, err := s.getPool()
	if err != nil {
		return err
	}
	tag, err := pool.Exec(ctx, `DELETE FROM templates WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ---------------- Emails ----------------

func (s *Store) CreateEmail(ctx context.Context, fromAddr, toAddr, subject, body string) (int64, error) {
	pool, err := s.getPool()
	if err != nil {
		return 0, err
	}
	var id int64
	err = pool.QueryRow(ctx, `
		INSERT INTO emails (from_addr, to_addr, subject, body, status)
		VALUES ($1, $2, $3, $4, 'queued')
		RETURNING id
	`, fromAddr, toAddr, subject, body).Scan(&id)
	return id, err
}

func (s *Store) CreateEmailsBatch(ctx context.Context, fromAddr string, toAddrs []string, subject, body string) ([]int64, error) {
	pool, err := s.getPool()
	if err != nil {
		return nil, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	ids := make([]int64, 0, len(toAddrs))
	for _, to := range toAddrs {
		var id int64
		if err := tx.QueryRow(ctx, `
			INSERT INTO emails (from_addr, to_addr, subject, body, status)
			VALUES ($1, $2, $3, $4, 'queued')
			RETURNING id
		`, fromAddr, to, subject, body).Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return ids, nil
}

func (s *Store) ListEmails(ctx context.Context, status string, page, pageSize int) ([]EmailRecord, int64, error) {
	pool, err := s.getPool()
	if err != nil {
		return nil, 0, err
	}

	args := make([]any, 0, 3)
	where := ""
	if status != "" {
		args = append(args, status)
		where = fmt.Sprintf("WHERE status = $%d", len(args))
	}

	var total int64
	if err := pool.QueryRow(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM emails %s`, where), args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	offset := (page - 1) * pageSize
	args = append(args, pageSize, offset)
	rows, err := pool.Query(ctx, fmt.Sprintf(`
		SELECT id, from_addr, to_addr, subject, body, status, last_error, worker_host, created_at, sent_at
		FROM emails
		%s
		ORDER BY created_at DESC, id DESC
		LIMIT $%d OFFSET $%d
	`, where, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	items := make([]EmailRecord, 0)
	for rows.Next() {
		var r EmailRecord
		if err := rows.Scan(&r.ID, &r.FromAddr, &r.ToAddr, &r.Subject, &r.Body, &r.Status, &r.LastError, &r.WorkerHost, &r.CreatedAt, &r.SentAt); err != nil {
			return nil, 0, err
		}
		items = append(items, r)
	}
	return items, total, rows.Err()
}

func (s *Store) GetEmailByID(ctx context.Context, id int64) (EmailRecord, error) {
	pool, err := s.getPool()
	if err != nil {
		return EmailRecord{}, err
	}
	var r EmailRecord
	err = pool.QueryRow(ctx, `
		SELECT id, from_addr, to_addr, subject, body, status, last_error, worker_host, created_at, sent_at
		FROM emails
		WHERE id = $1
	`, id).Scan(&r.ID, &r.FromAddr, &r.ToAddr, &r.Subject, &r.Body, &r.Status, &r.LastError, &r.WorkerHost, &r.CreatedAt, &r.SentAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return EmailRecord{}, ErrNotFound
	}
	return r, err
}

func (s *Store) GetEmailStatus(ctx context.Context, id int64) (string, error) {
	pool, err := s.getPool()
	if err != nil {
		return "", err
	}
	var status string
	err = pool.QueryRow(ctx, `SELECT status FROM emails WHERE id = $1`, id).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return status, err
}

func (s *Store) ResetEmailForRetry(ctx context.Context, id int64) (bool, error) {
	pool, err := s.getPool()
	if err != nil {
		return false, err
	}
	tag, err := pool.Exec(ctx, `
		UPDATE emails
		SET status = 'queued', last_error = '', worker_host = ''
		WHERE id = $1 AND status = 'failed'
	`, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (s *Store) MarkEmailSent(ctx context.Context, id int64, workerHost string) error {
	pool, err := s.getPool()
	if err != nil {
		return err
	}
	_, err = pool.Exec(ctx, `
		UPDATE emails
		SET status = 'sent', last_error = '', worker_host = $1, sent_at = NOW()
		WHERE id = $2
	`, workerHost, id)
	return err
}

func (s *Store) MarkEmailQueuedError(ctx context.Context, id int64, lastError, workerHost string) error {
	pool, err := s.getPool()
	if err != nil {
		return err
	}
	_, err = pool.Exec(ctx, `
		UPDATE emails
		SET status = 'queued', last_error = $1, worker_host = $2
		WHERE id = $3
	`, lastError, workerHost, id)
	return err
}

func (s *Store) MarkEmailFailed(ctx context.Context, id int64, lastError, workerHost string) error {
	pool, err := s.getPool()
	if err != nil {
		return err
	}
	_, err = pool.Exec(ctx, `
		UPDATE emails
		SET status = 'failed', last_error = $1, worker_host = $2
		WHERE id = $3
	`, lastError, workerHost, id)
	return err
}

// ---------------- Stats ----------------

func (s *Store) GetStats(ctx context.Context, hostname string) (StatsResponse, error) {
	pool, err := s.getPool()
	if err != nil {
		return StatsResponse{}, err
	}
	out := StatsResponse{Hostname: hostname}
	err = pool.QueryRow(ctx, `
		SELECT
			(SELECT COUNT(*) FROM emails),
			(SELECT COUNT(*) FROM emails WHERE status = 'queued'),
			(SELECT COUNT(*) FROM emails WHERE status = 'sent'),
			(SELECT COUNT(*) FROM emails WHERE status = 'failed'),
			(SELECT COUNT(*) FROM sender_accounts),
			(SELECT COUNT(*) FROM subscribers WHERE active = TRUE)
	`).Scan(&out.Total, &out.Queued, &out.Sent, &out.Failed, &out.Senders, &out.ActiveSubscribers)
	return out, err
}
