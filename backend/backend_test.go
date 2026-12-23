package main

import (
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestNormalizeEmail(t *testing.T) {
	valid := map[string]string{
		"  Alice@Example.COM ": "alice@example.com",
		"user+tag@sub.dom.io":  "user+tag@sub.dom.io",
	}
	for in, want := range valid {
		got, err := NormalizeEmail(in)
		if err != nil || got != want {
			t.Fatalf("NormalizeEmail(%q) = (%q, %v), want (%q, nil)", in, got, err, want)
		}
	}

	invalid := []string{"", "not-an-email", "a@b", "a@b.c", "a@@b.com", "a b@example.com", "a@example..com", "a@-example.com", "a@example.com\r\n"}
	for _, in := range invalid {
		if got, err := NormalizeEmail(in); err == nil {
			t.Fatalf("NormalizeEmail(%q) expected error, got %q", in, got)
		}
	}
}

func TestNormalizeTopic(t *testing.T) {
	got, err := NormalizeTopic("  ", true)
	if err != nil || got != "default" {
		t.Fatalf("NormalizeTopic empty default = (%q, %v)", got, err)
	}
	if _, err := NormalizeTopic("", false); err == nil {
		t.Fatalf("NormalizeTopic empty required expected error")
	}
	got, err = NormalizeTopic("News_2026-A", false)
	if err != nil || got != "news_2026-a" {
		t.Fatalf("NormalizeTopic valid = (%q, %v)", got, err)
	}
	if _, err := NormalizeTopic("bad topic!", false); err == nil {
		t.Fatalf("NormalizeTopic invalid expected error")
	}
}

func TestRenderTemplateSinglePass(t *testing.T) {
	out := RenderTemplate("Hi {{name}}, code={{code}}, missing={{other}}", map[string]any{
		"name": "{{code}}",
		"code": 123456,
	})
	want := "Hi {{code}}, code=123456, missing={{other}}"
	if out != want {
		t.Fatalf("RenderTemplate = %q, want %q", out, want)
	}
}

func TestGenerateToken(t *testing.T) {
	tok, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken error: %v", err)
	}
	if len(tok) != 32 {
		t.Fatalf("token length = %d, want 32", len(tok))
	}
	if _, err := hex.DecodeString(tok); err != nil {
		t.Fatalf("token not valid hex: %v", err)
	}
}

func TestAPIKeyAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)

	makeEngine := func(key string) *gin.Engine {
		r := gin.New()
		r.Use(APIKeyAuth(key))
		r.GET("/ping", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })
		return r
	}

	// Empty key allows requests through.
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/ping", nil)
	makeEngine("").ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("empty key status = %d, want 200", w.Code)
	}

	// Configured key rejects missing/wrong key.
	r := makeEngine("secret-key")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ping", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("missing key status = %d, want 401", w.Code)
	}

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/ping", nil)
	req.Header.Set("X-API-Key", "secret-key")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("valid key status = %d, want 200", w.Code)
	}
}

func TestEmailJobWireContract(t *testing.T) {
	job := EmailJob{
		EmailID:  42,
		SenderID: 1,
		From:     "noreply@example.com",
		To:       "alice@example.com",
		Subject:  "Verify",
		Body:     "<p>Hi</p>",
	}
	raw, err := json.Marshal(job)
	if err != nil {
		t.Fatalf("marshal error: %v", err)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}
	expectedKeys := []string{"email_id", "sender_id", "from", "to", "subject", "body"}
	if len(obj) != len(expectedKeys) {
		t.Fatalf("key count = %d, want %d (%v)", len(obj), len(expectedKeys), obj)
	}
	for _, k := range expectedKeys {
		if _, ok := obj[k]; !ok {
			t.Fatalf("missing key %q in %s", k, string(raw))
		}
	}

	msgIDPattern := regexp.MustCompile(`^email-42(?:-retry-[0-9]+)?$`)
	for _, id := range []string{"email-42", "email-42-retry-1734663600000"} {
		if !msgIDPattern.MatchString(id) {
			t.Fatalf("msgID %q did not match contract pattern", id)
		}
	}
}
