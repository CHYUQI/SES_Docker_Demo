package main

import "time"

const RFC3339UTC = "2006-01-02T15:04:05Z"

func formatTimeUTC(t time.Time) string {
	return t.UTC().Format(RFC3339UTC)
}

func formatTimePtrUTC(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := formatTimeUTC(*t)
	return &s
}

// SenderAccount is the internal database model. SMTPPass is never serialized.
type SenderAccount struct {
	ID          int64
	Email       string
	DisplayName string
	Mode        string
	SMTPHost    string
	SMTPPort    int
	SMTPUser    string
	SMTPPass    string `json:"-"`
	IsDefault   bool
	CreatedAt   time.Time
}

type SenderResponse struct {
	ID          int64  `json:"id"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
	Mode        string `json:"mode"`
	SMTPHost    string `json:"smtp_host"`
	SMTPPort    int    `json:"smtp_port"`
	SMTPUser    string `json:"smtp_user"`
	HasPassword bool   `json:"has_password"`
	IsDefault   bool   `json:"is_default"`
	CreatedAt   string `json:"created_at"`
}

func (s SenderAccount) ToResponse() SenderResponse {
	return SenderResponse{
		ID:          s.ID,
		Email:       s.Email,
		DisplayName: s.DisplayName,
		Mode:        s.Mode,
		SMTPHost:    s.SMTPHost,
		SMTPPort:    s.SMTPPort,
		SMTPUser:    s.SMTPUser,
		HasPassword: s.SMTPPass != "",
		IsDefault:   s.IsDefault,
		CreatedAt:   formatTimeUTC(s.CreatedAt),
	}
}

type Subscriber struct {
	ID        int64
	Email     string
	Topic     string
	Active    bool
	Token     string
	CreatedAt time.Time
}

type SubscriberResponse struct {
	ID        int64  `json:"id"`
	Email     string `json:"email"`
	Topic     string `json:"topic"`
	Active    bool   `json:"active"`
	Token     string `json:"token"`
	CreatedAt string `json:"created_at"`
}

func (s Subscriber) ToResponse() SubscriberResponse {
	return SubscriberResponse{
		ID:        s.ID,
		Email:     s.Email,
		Topic:     s.Topic,
		Active:    s.Active,
		Token:     s.Token,
		CreatedAt: formatTimeUTC(s.CreatedAt),
	}
}

type SubscribeResponse struct {
	ID     int64  `json:"id"`
	Email  string `json:"email"`
	Topic  string `json:"topic"`
	Active bool   `json:"active"`
	Token  string `json:"token"`
}

type Template struct {
	ID        int64
	Name      string
	Subject   string
	Body      string
	CreatedAt time.Time
}

type TemplateResponse struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Subject   string `json:"subject"`
	Body      string `json:"body"`
	CreatedAt string `json:"created_at"`
}

func (t Template) ToResponse() TemplateResponse {
	return TemplateResponse{
		ID:        t.ID,
		Name:      t.Name,
		Subject:   t.Subject,
		Body:      t.Body,
		CreatedAt: formatTimeUTC(t.CreatedAt),
	}
}

type EmailRecord struct {
	ID         int64
	FromAddr   string
	ToAddr     string
	Subject    string
	Body       string
	Status     string
	LastError  string
	WorkerHost string
	CreatedAt  time.Time
	SentAt     *time.Time
}

type EmailResponse struct {
	ID         int64   `json:"id"`
	FromAddr   string  `json:"from_addr"`
	ToAddr     string  `json:"to_addr"`
	Subject    string  `json:"subject"`
	Body       string  `json:"body"`
	Status     string  `json:"status"`
	LastError  string  `json:"last_error"`
	WorkerHost string  `json:"worker_host"`
	CreatedAt  string  `json:"created_at"`
	SentAt     *string `json:"sent_at"`
}

func (e EmailRecord) ToResponse() EmailResponse {
	return EmailResponse{
		ID:         e.ID,
		FromAddr:   e.FromAddr,
		ToAddr:     e.ToAddr,
		Subject:    e.Subject,
		Body:       e.Body,
		Status:     e.Status,
		LastError:  e.LastError,
		WorkerHost: e.WorkerHost,
		CreatedAt:  formatTimeUTC(e.CreatedAt),
		SentAt:     formatTimePtrUTC(e.SentAt),
	}
}

type StatsResponse struct {
	Total             int64  `json:"total"`
	Queued            int64  `json:"queued"`
	Sent              int64  `json:"sent"`
	Failed            int64  `json:"failed"`
	Senders           int64  `json:"senders"`
	ActiveSubscribers int64  `json:"active_subscribers"`
	Hostname          string `json:"hostname"`
}

type HealthResponse struct {
	Status   string `json:"status"`
	DB       string `json:"db"`
	MQ       string `json:"mq"`
	Hostname string `json:"hostname"`
}

// EmailJob is the exact 6-field NATS JetStream payload locked in Spec §5.2 and mq/contract.py.
type EmailJob struct {
	EmailID  int64  `json:"email_id"`
	SenderID int64  `json:"sender_id"`
	From     string `json:"from"`
	To       string `json:"to"`
	Subject  string `json:"subject"`
	Body     string `json:"body"`
}
