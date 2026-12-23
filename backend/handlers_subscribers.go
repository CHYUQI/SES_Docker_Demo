package main

import (
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

type subscribeRequest struct {
	Email string `json:"email"`
	Topic string `json:"topic"`
}

func (s *Server) publicSubscribe(c *gin.Context) {
	var req subscribeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid json body"})
		return
	}

	email, err := NormalizeEmail(req.Email)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid email address"})
		return
	}

	topic, err := NormalizeTopic(req.Topic, true)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid topic"})
		return
	}

	out, err := s.store.Subscribe(c.Request.Context(), email, topic)
	if err != nil {
		log.Printf("subscribe failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}
	c.JSON(http.StatusOK, out)
}

type unsubscribeRequest struct {
	Token string `json:"token"`
	Email string `json:"email"`
	Topic string `json:"topic"`
}

func (s *Server) publicUnsubscribe(c *gin.Context) {
	var req unsubscribeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid json body"})
		return
	}

	token := strings.TrimSpace(req.Token)
	if token != "" {
		err := s.store.UnsubscribeByToken(c.Request.Context(), token)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
				return
			}
			log.Printf("unsubscribe by token failed: %v", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"active": false})
		return
	}

	if strings.TrimSpace(req.Email) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "token or email is required"})
		return
	}
	email, err := NormalizeEmail(req.Email)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid email address"})
		return
	}
	topic, err := NormalizeTopic(req.Topic, true)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid topic"})
		return
	}

	err = s.store.UnsubscribeByEmailTopic(c.Request.Context(), email, topic)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
			return
		}
		log.Printf("unsubscribe by email/topic failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"active": false})
}

func (s *Server) listSubscribers(c *gin.Context) {
	topicFilter := ""
	if rawTopic := strings.TrimSpace(c.Query("topic")); rawTopic != "" {
		t, err := NormalizeTopic(rawTopic, false)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid topic"})
			return
		}
		topicFilter = t
	}

	var activeFilter *bool
	if rawActive, exists := c.GetQuery("active"); exists && rawActive != "" {
		switch rawActive {
		case "true":
			v := true
			activeFilter = &v
		case "false":
			v := false
			activeFilter = &v
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid active parameter"})
			return
		}
	}

	items, topics, err := s.store.ListSubscribers(c.Request.Context(), topicFilter, activeFilter)
	if err != nil {
		log.Printf("list subscribers failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}

	resp := make([]SubscriberResponse, 0, len(items))
	for _, sub := range items {
		resp = append(resp, sub.ToResponse())
	}
	if topics == nil {
		topics = make([]string, 0)
	}
	c.JSON(http.StatusOK, gin.H{
		"items":  resp,
		"total":  len(resp),
		"topics": topics,
	})
}

func (s *Server) deleteSubscriber(c *gin.Context) {
	id, err := ParsePositiveID(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid subscriber id"})
		return
	}
	if err := s.store.DeleteSubscriber(c.Request.Context(), id); err != nil {
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
			return
		}
		log.Printf("delete subscriber failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}
