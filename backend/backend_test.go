package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"regexp"
	"strings"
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

func TestBuildRFC5322Message(t *testing.T) {
	raw1 := buildRFC5322Message(42, "SES 系统通知", "964951262@qq.com", "user@example.com", "Hello World 艺术字", "<p>hi</p>")
	raw2 := buildRFC5322Message(42, "SES 系统通知", "964951262@qq.com", "user@example.com", "Hello World 艺术字", "<p>hi</p>")

	msg1, err := mail.ReadMessage(bytes.NewReader(raw1))
	if err != nil {
		t.Fatalf("ReadMessage failed: %v", err)
	}
	msg2, err := mail.ReadMessage(bytes.NewReader(raw2))
	if err != nil {
		t.Fatalf("ReadMessage #2 failed: %v", err)
	}

	fromAddr, err := mail.ParseAddress(msg1.Header.Get("From"))
	if err != nil {
		t.Fatalf("ParseAddress(From) failed: %v (raw=%q)", err, msg1.Header.Get("From"))
	}
	if fromAddr.Name != "SES 系统通知" || fromAddr.Address != "964951262@qq.com" {
		t.Fatalf("From = (%q, %q), want (%q, %q)", fromAddr.Name, fromAddr.Address, "SES 系统通知", "964951262@qq.com")
	}
	if got := msg1.Header.Get("To"); got != "user@example.com" {
		t.Fatalf("To = %q, want user@example.com", got)
	}
	dec := new(mime.WordDecoder)
	subj, err := dec.DecodeHeader(msg1.Header.Get("Subject"))
	if err != nil || subj != "Hello World 艺术字" {
		t.Fatalf("Subject = (%q, %v), want %q", subj, err, "Hello World 艺术字")
	}
	if msg1.Header.Get("Date") == "" {
		t.Fatalf("Date header is empty")
	}

	mid1 := msg1.Header.Get("Message-ID")
	mid2 := msg2.Header.Get("Message-ID")
	midPattern := regexp.MustCompile(`^<email-42\.[0-9]+\.[0-9a-f]{16}@qq\.com>$`)
	if !midPattern.MatchString(mid1) {
		t.Fatalf("Message-ID %q did not match pattern %s", mid1, midPattern.String())
	}
	if mid1 == mid2 {
		t.Fatalf("expected distinct Message-IDs, both were %q", mid1)
	}

	checks := map[string]string{
		"Auto-Submitted":            "auto-generated",
		"X-Auto-Response-Suppress":  "All",
		"MIME-Version":              "1.0",
		"Content-Type":              `text/html; charset="UTF-8"`,
		"Content-Transfer-Encoding": "8bit",
	}
	for k, want := range checks {
		if got := msg1.Header.Get(k); got != want {
			t.Fatalf("%s = %q, want %q", k, got, want)
		}
	}

	// Ensure CR/LF in displayName or subject cannot inject extra headers.
	rawInj := buildRFC5322Message(99, "Bad\r\nBcc: evil@example.com", "964951262@qq.com", "user@example.com", "Hi\r\nX-Injected: yes", "<p>ok</p>")
	msgInj, err := mail.ReadMessage(bytes.NewReader(rawInj))
	if err != nil {
		t.Fatalf("ReadMessage(injection) failed: %v", err)
	}
	if msgInj.Header.Get("Bcc") != "" || msgInj.Header.Get("X-Injected") != "" {
		t.Fatalf("header injection detected: Bcc=%q X-Injected=%q", msgInj.Header.Get("Bcc"), msgInj.Header.Get("X-Injected"))
	}
	if strings.Contains(msgInj.Header.Get("Message-ID"), "\r") || strings.Contains(msgInj.Header.Get("Message-ID"), "\n") {
		t.Fatalf("unexpected newline in Message-ID")
	}
}
