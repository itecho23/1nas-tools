package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestJSONBodyLimit(t *testing.T) {
	env := newTestEnv(t, nil)
	oversized := map[string]any{
		"username": "admin",
		"password": strings.Repeat("a", int(maxJSONBodyBytes)+1024),
	}
	result := env.request(t, http.MethodPost, "/api/v1/setup", oversized, nil, "")
	if result.status != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d, body = %s", result.status, result.body)
	}
	body := decodeError(t, result)
	if body.Code != CodePayloadTooLarge {
		t.Fatalf("oversized body code = %s", body.Code)
	}
	if limit, ok := body.Details["limitBytes"]; !ok || limit == nil {
		t.Fatalf("oversized body details = %+v", body.Details)
	}
}

func TestErrorEnvelopeConsistency(t *testing.T) {
	env := newTestEnv(t, nil)

	assertEnvelope := func(t *testing.T, result *httpResult, status int, code string) {
		t.Helper()
		if result.status != status {
			t.Fatalf("status = %d, want %d, body = %s", result.status, status, result.body)
		}
		if contentType := result.header.Get("Content-Type"); !strings.HasPrefix(contentType, "application/json") {
			t.Fatalf("content type = %q", contentType)
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(result.body, &raw); err != nil {
			t.Fatalf("decode envelope: %v, body = %s", err, result.body)
		}
		if _, ok := raw["error"]; !ok {
			t.Fatalf("missing error field: %s", result.body)
		}
		body := decodeError(t, result)
		if body.Code != code {
			t.Fatalf("code = %s, want %s", body.Code, code)
		}
		if body.Message == "" {
			t.Fatal("error message must not be empty")
		}
	}

	// 400: semantically invalid login payload.
	invalid := env.request(t, http.MethodPost, "/api/v1/auth/login", map[string]any{}, nil, "")
	assertEnvelope(t, invalid, http.StatusBadRequest, CodeInvalidRequest)

	// 401: protected endpoint without a session.
	unauthorized := env.request(t, http.MethodGet, "/api/v1/host", nil, nil, "")
	assertEnvelope(t, unauthorized, http.StatusUnauthorized, CodeUnauthorized)

	// 404: unknown API route.
	notFound := env.request(t, http.MethodGet, "/api/v1/does-not-exist", nil, nil, "")
	assertEnvelope(t, notFound, http.StatusNotFound, CodeNotFound)

	// 409: setup twice.
	if result := env.doSetup(t, testPassword); result.status != http.StatusCreated {
		t.Fatalf("setup = %d, body = %s", result.status, result.body)
	}
	conflict := env.doSetup(t, testPassword)
	assertEnvelope(t, conflict, http.StatusConflict, CodeAlreadyInitialized)

	// 500: recovered panic.
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/panic", nil)
	env.server.recoverer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("test panic")
	})).ServeHTTP(recorder, request)
	assertEnvelope(t, &httpResult{status: recorder.Code, header: recorder.Header(), body: recorder.Body.Bytes()}, http.StatusInternalServerError, CodeInternal)
}
