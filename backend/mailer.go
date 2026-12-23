package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

type Mailer interface {
	Send(ctx context.Context, sender SenderAccount, job EmailJob, workerHost string) error
}

type DefaultMailer struct{}

func NewMailer() Mailer {
	return &DefaultMailer{}
}

// plainAuth implements smtp.Auth PLAIN without rejecting non-TLS custom SMTP test ports.
type plainAuth struct {
	username string
	password string
}

func (a *plainAuth) Start(_ *smtp.ServerInfo) (string, []byte, error) {
	resp := []byte("\x00" + a.username + "\x00" + a.password)
	return "PLAIN", resp, nil
}

func (a *plainAuth) Next(_ []byte, more bool) ([]byte, error) {
	if more {
		return nil, errors.New("unexpected server challenge")
	}
	return nil, nil
}

func redactSecret(msg, secret string) string {
	if secret == "" {
		return msg
	}
	return strings.ReplaceAll(msg, secret, "***")
}

func (m *DefaultMailer) Send(ctx context.Context, sender SenderAccount, job EmailJob, workerHost string) error {
	if sender.Mode == "mock" {
		log.Printf("mock send email_id=%d from=%s to=%s worker_host=%s", job.EmailID, job.From, job.To, workerHost)
		return nil
	}
	if sender.Mode != "smtp" {
		return fmt.Errorf("unsupported sender mode: %s", sender.Mode)
	}
	if sender.SMTPHost == "" {
		return errors.New("smtp host is required")
	}

	err := m.sendSMTP(ctx, sender, job)
	if err != nil {
		return errors.New(redactSecret(err.Error(), sender.SMTPPass))
	}
	return nil
}

func (m *DefaultMailer) sendSMTP(ctx context.Context, sender SenderAccount, job EmailJob) error {
	addr := net.JoinHostPort(sender.SMTPHost, strconv.Itoa(sender.SMTPPort))
	dialer := &net.Dialer{Timeout: 10 * time.Second}

	var conn net.Conn
	var err error
	if sender.SMTPPort == 465 {
		tlsCfg := &tls.Config{ServerName: sender.SMTPHost, MinVersion: tls.VersionTLS12}
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("smtp dial %s failed: %w", addr, err)
	}

	// Ensure total SMTP exchange completes well within NATS AckWait (30s).
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))

	client, err := smtp.NewClient(conn, sender.SMTPHost)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("smtp handshake failed: %w", err)
	}
	defer func() { _ = client.Close() }()

	if sender.SMTPPort == 587 {
		tlsCfg := &tls.Config{ServerName: sender.SMTPHost, MinVersion: tls.VersionTLS12}
		if err := client.StartTLS(tlsCfg); err != nil {
			return fmt.Errorf("smtp starttls failed: %w", err)
		}
	}

	if sender.SMTPUser != "" || sender.SMTPPass != "" {
		auth := &plainAuth{username: sender.SMTPUser, password: sender.SMTPPass}
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("smtp auth failed: %w", err)
		}
	}

	fromAddr := SanitizeHeader(job.From)
	toAddr := SanitizeHeader(job.To)
	if err := client.Mail(fromAddr); err != nil {
		return fmt.Errorf("smtp mail from failed: %w", err)
	}
	if err := client.Rcpt(toAddr); err != nil {
		return fmt.Errorf("smtp rcpt to failed: %w", err)
	}

	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("smtp data failed: %w", err)
	}

	msg := buildRFC5322Message(job.EmailID, sender.DisplayName, fromAddr, toAddr, job.Subject, job.Body)
	if _, err := w.Write(msg); err != nil {
		_ = w.Close()
		return fmt.Errorf("smtp write body failed: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp finish data failed: %w", err)
	}
	_ = client.Quit()
	return nil
}

func generateMessageID(emailID int64, fromAddr string) string {
	domain := "localhost.localdomain"
	if at := strings.LastIndex(fromAddr, "@"); at >= 0 && at+1 < len(fromAddr) {
		if d := strings.TrimSpace(SanitizeHeader(fromAddr[at+1:])); d != "" {
			domain = d
		}
	}
	ts := time.Now().UTC().UnixNano()
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("<email-%d.%d@%s>", emailID, ts, domain)
	}
	return fmt.Sprintf("<email-%d.%d.%s@%s>", emailID, ts, hex.EncodeToString(b), domain)
}

func buildRFC5322Message(emailID int64, displayName, fromAddr, toAddr, subject, body string) []byte {
	fromHeader := (&mail.Address{
		Name:    SanitizeHeader(displayName),
		Address: SanitizeHeader(fromAddr),
	}).String()
	toHeader := SanitizeHeader(toAddr)
	subjectHeader := mime.QEncoding.Encode("UTF-8", SanitizeHeader(subject))

	var buf bytes.Buffer
	buf.WriteString("From: " + fromHeader + "\r\n")
	buf.WriteString("To: " + toHeader + "\r\n")
	buf.WriteString("Subject: " + subjectHeader + "\r\n")
	buf.WriteString("Date: " + time.Now().UTC().Format(time.RFC1123Z) + "\r\n")
	buf.WriteString("Message-ID: " + generateMessageID(emailID, fromAddr) + "\r\n")
	buf.WriteString("Auto-Submitted: auto-generated\r\n")
	buf.WriteString("X-Auto-Response-Suppress: All\r\n")
	buf.WriteString("MIME-Version: 1.0\r\n")
	buf.WriteString("Content-Type: text/html; charset=\"UTF-8\"\r\n")
	buf.WriteString("Content-Transfer-Encoding: 8bit\r\n")
	buf.WriteString("\r\n")
	buf.WriteString(body)
	return buf.Bytes()
}
