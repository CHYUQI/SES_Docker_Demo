package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"strconv"
	"strings"
)

var (
	topicPattern       = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)
	domainLabelPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	templateVarPattern = regexp.MustCompile(`\{\{([^{}]+)\}\}`)
)

// NormalizeEmail trims, lowercases, and strictly validates an email address.
func NormalizeEmail(raw string) (string, error) {
	if strings.ContainsAny(raw, "\r\n") {
		return "", errors.New("invalid email address")
	}
	email := strings.ToLower(strings.TrimSpace(raw))
	if email == "" || len(email) > 255 {
		return "", errors.New("invalid email address")
	}
	if strings.ContainsAny(email, "\r\n\t ") {
		return "", errors.New("invalid email address")
	}
	if strings.Count(email, "@") != 1 {
		return "", errors.New("invalid email address")
	}
	parts := strings.SplitN(email, "@", 2)
	local, domain := parts[0], parts[1]
	if local == "" || len(local) > 64 || domain == "" || len(domain) > 253 {
		return "", errors.New("invalid email address")
	}
	if strings.HasPrefix(local, ".") || strings.HasSuffix(local, ".") || strings.Contains(local, "..") {
		return "", errors.New("invalid email address")
	}
	if !strings.Contains(domain, ".") || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") || strings.Contains(domain, "..") {
		return "", errors.New("invalid email address")
	}
	labels := strings.Split(domain, ".")
	for _, label := range labels {
		if !domainLabelPattern.MatchString(label) {
			return "", errors.New("invalid email address")
		}
	}
	tld := labels[len(labels)-1]
	if len(tld) < 2 {
		return "", errors.New("invalid email address")
	}
	parsed, err := mail.ParseAddress(email)
	if err != nil || parsed.Address != email {
		return "", errors.New("invalid email address")
	}
	return email, nil
}

// NormalizeTopic trims, lowercases, optionally defaults empty to "default", and validates ^[a-z0-9_-]{1,64}$.
func NormalizeTopic(raw string, defaultIfEmpty bool) (string, error) {
	topic := strings.ToLower(strings.TrimSpace(raw))
	if topic == "" {
		if defaultIfEmpty {
			return "default", nil
		}
		return "", errors.New("invalid topic")
	}
	if !topicPattern.MatchString(topic) {
		return "", errors.New("invalid topic")
	}
	return topic, nil
}

// ParsePositiveID parses a base-10 positive int64 identifier from a URL path segment.
func ParsePositiveID(raw string) (int64, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("invalid id")
	}
	return id, nil
}

// GenerateToken generates 16 cryptographically random bytes encoded as 32 lowercase hex characters.
func GenerateToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// RenderTemplate performs single-pass literal {{key}} replacement without double substitution.
// Unmatched placeholders are left verbatim.
func RenderTemplate(input string, vars map[string]any) string {
	if len(vars) == 0 || !strings.Contains(input, "{{") {
		return input
	}
	return templateVarPattern.ReplaceAllStringFunc(input, func(match string) string {
		key := match[2 : len(match)-2]
		val, ok := vars[key]
		if !ok {
			return match
		}
		if val == nil {
			return ""
		}
		if s, isStr := val.(string); isStr {
			return s
		}
		return fmt.Sprint(val)
	})
}

// SanitizeHeader removes CR and LF characters to prevent SMTP header injection.
func SanitizeHeader(s string) string {
	r := strings.NewReplacer("\r", "", "\n", "")
	return r.Replace(s)
}
