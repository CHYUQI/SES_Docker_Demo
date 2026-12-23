package main

import (
	"log"
	"net/http"

	"github.com/gin-gonic/gin"
)

func (s *Server) getStats(c *gin.Context) {
	stats, err := s.store.GetStats(c.Request.Context(), s.hostname)
	if err != nil {
		log.Printf("get stats failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}
	c.JSON(http.StatusOK, stats)
}

func (s *Server) healthz(c *gin.Context) {
	dbStatus := "ok"
	if err := s.store.Ping(c.Request.Context()); err != nil {
		dbStatus = "error"
	}

	mqStatus := "ok"
	if !s.queue.IsHealthy() {
		mqStatus = "error"
	}

	if dbStatus == "ok" && mqStatus == "ok" {
		c.JSON(http.StatusOK, HealthResponse{
			Status:   "ok",
			DB:       dbStatus,
			MQ:       mqStatus,
			Hostname: s.hostname,
		})
		return
	}

	c.JSON(http.StatusServiceUnavailable, HealthResponse{
		Status:   "degraded",
		DB:       dbStatus,
		MQ:       mqStatus,
		Hostname: s.hostname,
	})
}
