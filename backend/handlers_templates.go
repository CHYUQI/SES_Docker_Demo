package main

import (
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

func (s *Server) listTemplates(c *gin.Context) {
	items, err := s.store.ListTemplates(c.Request.Context())
	if err != nil {
		log.Printf("list templates failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}
	resp := make([]TemplateResponse, 0, len(items))
	for _, t := range items {
		resp = append(resp, t.ToResponse())
	}
	c.JSON(http.StatusOK, gin.H{"items": resp})
}

type createTemplateRequest struct {
	Name    string `json:"name"`
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

func (s *Server) createTemplate(c *gin.Context) {
	var req createTemplateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid json body"})
		return
	}

	name := strings.TrimSpace(req.Name)
	subject := strings.TrimSpace(req.Subject)
	body := req.Body
	if name == "" || len([]rune(name)) > 100 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid template name"})
		return
	}
	if subject == "" || len([]rune(subject)) > 500 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid template subject"})
		return
	}
	if strings.TrimSpace(body) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "template body is required"})
		return
	}

	created, err := s.store.CreateTemplate(c.Request.Context(), name, subject, body)
	if err != nil {
		if IsUniqueViolation(err) {
			c.JSON(http.StatusConflict, gin.H{"error": "resource already exists"})
			return
		}
		log.Printf("create template failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}
	c.JSON(http.StatusCreated, created.ToResponse())
}

func (s *Server) deleteTemplate(c *gin.Context) {
	id, err := ParsePositiveID(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid template id"})
		return
	}
	if err := s.store.DeleteTemplate(c.Request.Context(), id); err != nil {
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
			return
		}
		log.Printf("delete template failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}
