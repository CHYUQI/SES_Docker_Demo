package main

import (
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

type Server struct {
	store    *Store
	queue    *Queue
	mailer   Mailer
	hostname string
	apiKey   string
}

func (s *Server) listSenders(c *gin.Context) {
	items, err := s.store.ListSenders(c.Request.Context())
	if err != nil {
		log.Printf("list senders failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}
	resp := make([]SenderResponse, 0, len(items))
	for _, a := range items {
		resp = append(resp, a.ToResponse())
	}
	c.JSON(http.StatusOK, gin.H{"items": resp})
}

type createSenderRequest struct {
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
	Mode        string `json:"mode"`
	SMTPHost    string `json:"smtp_host"`
	SMTPPort    *int   `json:"smtp_port"`
	SMTPUser    string `json:"smtp_user"`
	SMTPPass    string `json:"smtp_pass"`
	IsDefault   bool   `json:"is_default"`
}

func (s *Server) createSender(c *gin.Context) {
	var req createSenderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid json body"})
		return
	}

	email, err := NormalizeEmail(req.Email)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid email address"})
		return
	}

	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = "mock"
	}
	if mode != "mock" && mode != "smtp" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid mode"})
		return
	}

	displayName := strings.TrimSpace(req.DisplayName)
	if len([]rune(displayName)) > 100 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "display_name too long"})
		return
	}

	in := SenderAccount{
		Email:       email,
		DisplayName: displayName,
		Mode:        mode,
		SMTPPort:    587,
		IsDefault:   req.IsDefault,
	}

	if mode == "smtp" {
		host := strings.TrimSpace(req.SMTPHost)
		if host == "" || len(host) > 255 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "smtp_host is required for smtp mode"})
			return
		}
		port := 587
		if req.SMTPPort != nil {
			port = *req.SMTPPort
		}
		if port < 1 || port > 65535 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid smtp_port"})
			return
		}
		user := strings.TrimSpace(req.SMTPUser)
		if len(user) > 255 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "smtp_user too long"})
			return
		}
		in.SMTPHost = host
		in.SMTPPort = port
		in.SMTPUser = user
		in.SMTPPass = req.SMTPPass
	}

	created, err := s.store.CreateSender(c.Request.Context(), in)
	if err != nil {
		if IsUniqueViolation(err) {
			c.JSON(http.StatusConflict, gin.H{"error": "resource already exists"})
			return
		}
		log.Printf("create sender failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}
	c.JSON(http.StatusCreated, created.ToResponse())
}

func (s *Server) setDefaultSender(c *gin.Context) {
	id, err := ParsePositiveID(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid sender id"})
		return
	}
	if err := s.store.SetDefaultSender(c.Request.Context(), id); err != nil {
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
			return
		}
		log.Printf("set default sender failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": id, "is_default": true})
}

func (s *Server) deleteSender(c *gin.Context) {
	id, err := ParsePositiveID(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid sender id"})
		return
	}
	if err := s.store.DeleteSender(c.Request.Context(), id); err != nil {
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
			return
		}
		log.Printf("delete sender failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}
