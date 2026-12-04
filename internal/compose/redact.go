package compose

import (
	"regexp"
	"sort"
	"strings"
	"sync"
)

var (
	secretAssignmentPattern = regexp.MustCompile(`(?i)([A-Za-z0-9_.-]*(?:password|passwd|secret|token|api[_-]?key|access[_-]?key|private[_-]?key)[A-Za-z0-9_.-]*\s*[=:]\s*)("[^"]*"|'[^']*'|[^\s,;]+)`)
	urlCredentialsPattern   = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^/\s:@]+:[^/\s@]+@`)
	bearerPattern           = regexp.MustCompile(`(?i)(authorization\s*[:=]\s*(?:bearer|basic)\s+)[^\s,;]+`)
)

// Redactor removes secret values from compose output before it is logged or
// persisted. It combines pattern based masking with exact values registered by
// the deployment handler (app secrets and generated passwords).
type Redactor struct {
	mu     sync.RWMutex
	values []string
}

// NewRedactor builds a redactor seeded with known secret values.
func NewRedactor(values ...string) *Redactor {
	r := &Redactor{}
	r.Add(values...)
	return r
}

// Add registers secret values that must never appear in output.
func (r *Redactor) Add(values ...string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, value := range values {
		value = strings.TrimSpace(value)
		if len(value) < 4 {
			continue
		}
		found := false
		for _, existing := range r.values {
			if existing == value {
				found = true
				break
			}
		}
		if !found {
			r.values = append(r.values, value)
		}
	}
	// Replace longer values first so a prefix of a longer secret does not
	// leave a suffix behind.
	sort.Slice(r.values, func(i, j int) bool { return len(r.values[i]) > len(r.values[j]) })
}

// Redact returns text with secret values masked.
func (r *Redactor) Redact(text string) string {
	if text == "" {
		return text
	}
	values := []string(nil)
	if r != nil {
		r.mu.RLock()
		values = append(values, r.values...)
		r.mu.RUnlock()
	}
	masked := secretAssignmentPattern.ReplaceAllString(text, "$1***")
	masked = urlCredentialsPattern.ReplaceAllString(masked, "$1***:***@")
	masked = bearerPattern.ReplaceAllString(masked, "$1***")
	for _, value := range values {
		masked = strings.ReplaceAll(masked, value, "***")
	}
	return masked
}
