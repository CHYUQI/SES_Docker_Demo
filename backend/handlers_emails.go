package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

func (s *Server) resolveSender(ctx context.Context, senderID *int64) (SenderAccount, int, string) {
	if senderID != nil {
		if *senderID <= 0 {
			return SenderAccount{}, http.StatusBadRequest, "invalid sender_id"
		}
		sender, err := s.store.GetSenderByID(ctx, *senderID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return SenderAccount{}, http.StatusNotFound, "not found"
			}
			log.Printf("get sender by id failed: %v", err)
			return SenderAccount{}, http.StatusInternalServerError, "internal server error"
		}
		return sender, 0, ""
	}
	sender, err := s.store.GetDefaultSender(ctx)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return SenderAccount{}, http.StatusBadRequest, "no default sender configured"
		}
		log.Printf("get default sender failed: %v", err)
		return SenderAccount{}, http.StatusInternalServerError, "internal server error"
	}
	return sender, 0, ""
}

func (s *Server) resolveContent(ctx context.Context, templateID *int64, subject, body string, vars map[string]any) (string, string, int, string) {
	finalSubject := subject
	finalBody := body
	if templateID != nil {
		if *templateID <= 0 {
			return "", "", http.StatusBadRequest, "invalid template_id"
		}
		tpl, err := s.store.GetTemplateByID(ctx, *templateID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return "", "", http.StatusNotFound, "not found"
			}
			log.Printf("get template failed: %v", err)
			return "", "", http.StatusInternalServerError, "internal server error"
		}
		if strings.TrimSpace(finalSubject) == "" {
			finalSubject = tpl.Subject
		}
		if strings.TrimSpace(finalBody) == "" {
			finalBody = tpl.Body
		}
	}

	finalSubject = strings.TrimSpace(RenderTemplate(finalSubject, vars))
	finalBody = RenderTemplate(finalBody, vars)

	if finalSubject == "" || strings.TrimSpace(finalBody) == "" {
		return "", "", http.StatusBadRequest, "subject and body are required"
	}
	if len([]rune(finalSubject)) > 500 {
		return "", "", http.StatusBadRequest, "subject too long"
	}
	return finalSubject, finalBody, 0, ""
}

type sendRequest struct {
	SenderID   *int64         `json:"sender_id"`
	To         string         `json:"to"`
	Subject    string         `json:"subject"`
	Body       string         `json:"body"`
	TemplateID *int64         `json:"template_id"`
	Vars       map[string]any `json:"vars"`
}

func (s *Server) sendEmail(c *gin.Context) {
	var req sendRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid json body"})
		return
	}

	toAddr, err := NormalizeEmail(req.To)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid email address"})
		return
	}

	sender, status, msg := s.resolveSender(c.Request.Context(), req.SenderID)
	if status != 0 {
		c.JSON(status, gin.H{"error": msg})
		return
	}

	subject, body, status, msg := s.resolveContent(c.Request.Context(), req.TemplateID, req.Subject, req.Body, req.Vars)
	if status != 0 {
		c.JSON(status, gin.H{"error": msg})
		return
	}

	emailID, err := s.store.CreateEmail(c.Request.Context(), sender.Email, toAddr, subject, body)
	if err != nil {
		log.Printf("create email failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}

	job := EmailJob{
		EmailID:  emailID,
		SenderID: sender.ID,
		From:     sender.Email,
		To:       toAddr,
		Subject:  subject,
		Body:     body,
	}
	msgID := fmt.Sprintf("email-%d", emailID)
	if err := s.queue.PublishEmail(c.Request.Context(), job, msgID); err != nil {
		log.Printf("publish email_id=%d failed: %v", emailID, err)
		_ = s.store.MarkEmailFailed(c.Request.Context(), emailID, "enqueue failed", s.hostname)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}

	c.JSON(http.StatusAccepted, gin.H{
		"id":           emailID,
		"status":       "queued",
		"handler_host": s.hostname,
	})
}

type broadcastRequest struct {
	SenderID   *int64         `json:"sender_id"`
	Topic      string         `json:"topic"`
	Subject    string         `json:"subject"`
	Body       string         `json:"body"`
	TemplateID *int64         `json:"template_id"`
	Vars       map[string]any `json:"vars"`
}

func (s *Server) broadcastEmail(c *gin.Context) {
	var req broadcastRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid json body"})
		return
	}

	topic, err := NormalizeTopic(req.Topic, false)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid topic"})
		return
	}

	sender, status, msg := s.resolveSender(c.Request.Context(), req.SenderID)
	if status != 0 {
		c.JSON(status, gin.H{"error": msg})
		return
	}

	subject, body, status, msg := s.resolveContent(c.Request.Context(), req.TemplateID, req.Subject, req.Body, req.Vars)
	if status != 0 {
		c.JSON(status, gin.H{"error": msg})
		return
	}

	recipients, err := s.store.ListActiveRecipientEmails(c.Request.Context(), topic)
	if err != nil {
		log.Printf("list recipients failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}

	if len(recipients) == 0 {
		c.JSON(http.StatusOK, gin.H{
			"enqueued":     0,
			"topic":        topic,
			"handler_host": s.hostname,
		})
		return
	}

	ids, err := s.store.CreateEmailsBatch(c.Request.Context(), sender.Email, recipients, subject, body)
	if err != nil {
		log.Printf("create broadcast emails failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}

	for i, emailID := range ids {
		job := EmailJob{
			EmailID:  emailID,
			SenderID: sender.ID,
			From:     sender.Email,
			To:       recipients[i],
			Subject:  subject,
			Body:     body,
		}
		msgID := fmt.Sprintf("email-%d", emailID)
		if err := s.queue.PublishEmail(c.Request.Context(), job, msgID); err != nil {
			log.Printf("broadcast publish email_id=%d failed: %v", emailID, err)
			for _, remID := range ids[i:] {
				_ = s.store.MarkEmailFailed(c.Request.Context(), remID, "enqueue failed", s.hostname)
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
			return
		}
	}

	c.JSON(http.StatusAccepted, gin.H{
		"enqueued":     len(ids),
		"topic":        topic,
		"handler_host": s.hostname,
	})
}

func (s *Server) listEmails(c *gin.Context) {
	statusFilter := strings.TrimSpace(c.Query("status"))
	if statusFilter != "" && statusFilter != "queued" && statusFilter != "sent" && statusFilter != "failed" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid status"})
		return
	}

	page := 1
	if rawPage := strings.TrimSpace(c.Query("page")); rawPage != "" {
		v, err := strconv.Atoi(rawPage)
		if err != nil || v < 1 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid page"})
			return
		}
		page = v
	}

	pageSize := 20
	if rawSize := strings.TrimSpace(c.Query("page_size")); rawSize != "" {
		v, err := strconv.Atoi(rawSize)
		if err != nil || v < 1 || v > 100 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid page_size"})
			return
		}
		pageSize = v
	}

	items, total, err := s.store.ListEmails(c.Request.Context(), statusFilter, page, pageSize)
	if err != nil {
		log.Printf("list emails failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}

	resp := make([]EmailResponse, 0, len(items))
	for _, r := range items {
		resp = append(resp, r.ToResponse())
	}
	c.JSON(http.StatusOK, gin.H{
		"items":     resp,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

func (s *Server) retryEmail(c *gin.Context) {
	id, err := ParsePositiveID(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid email id"})
		return
	}

	email, err := s.store.GetEmailByID(c.Request.Context(), id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
			return
		}
		log.Printf("get email for retry failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}
	if email.Status != "failed" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "only failed emails can be retried"})
		return
	}

	sender, err := s.store.GetSenderByEmail(c.Request.Context(), email.FromAddr)
	if errors.Is(err, ErrNotFound) {
		sender, err = s.store.GetDefaultSender(c.Request.Context())
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "no available sender account"})
			return
		}
	}
	if err != nil {
		log.Printf("resolve retry sender failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}

	updated, err := s.store.ResetEmailForRetry(c.Request.Context(), id)
	if err != nil {
		log.Printf("reset email for retry failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}
	if !updated {
		c.JSON(http.StatusBadRequest, gin.H{"error": "only failed emails can be retried"})
		return
	}

	job := EmailJob{
		EmailID:  email.ID,
		SenderID: sender.ID,
		From:     sender.Email,
		To:       email.ToAddr,
		Subject:  email.Subject,
		Body:     email.Body,
	}
	msgID := fmt.Sprintf("email-%d-retry-%d", email.ID, time.Now().UnixMilli())
	if err := s.queue.PublishEmail(c.Request.Context(), job, msgID); err != nil {
		log.Printf("retry publish email_id=%d failed: %v", email.ID, err)
		_ = s.store.MarkEmailFailed(c.Request.Context(), email.ID, "retry enqueue failed", s.hostname)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"id":     email.ID,
		"status": "queued",
	})
}
