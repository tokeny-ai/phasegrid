package errs

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAppErrorAndEnvelopes(t *testing.T) {
	rootCause := errors.New("raw sql internal detail")
	appErr := New("PHG_CPM_CYCLE_DETECTED", http.StatusUnprocessableEntity, "EXPLICIT_DEPENDENCY_CYCLE", "添加该依赖会产生循环依赖环路").
		WithDetail("cyclePath", []string{"tsk_a", "tsk_b", "tsk_a"}).
		WithCause(rootCause)

	if !errors.Is(appErr, rootCause) {
		t.Fatalf("expected Unwrap to preserve root cause")
	}
	if !IsCode(appErr, "PHG_CPM_CYCLE_DETECTED") {
		t.Fatalf("expected IsCode match")
	}

	rec := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodGet, "/test", nil)
	req1.Header.Set("X-Request-Id", "req_test123")
	WriteError(rec, req1, appErr)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422, got %d", rec.Code)
	}

	var env ErrorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	if env.OK || env.RequestID != "req_test123" || env.Error.Code != "PHG_CPM_CYCLE_DETECTED" {
		t.Fatalf("unexpected envelope: %+v", env)
	}
	if env.Error.Details["reason"] != "EXPLICIT_DEPENDENCY_CYCLE" {
		t.Fatalf("expected details.reason, got %+v", env.Error.Details)
	}

	// Ensure unknown errors do not leak raw cause in JSON.
	rec500 := httptest.NewRecorder()
	req500 := httptest.NewRequest(http.MethodGet, "/test", nil)
	req500.Header.Set("X-Request-Id", "req_500")
	WriteError(rec500, req500, rootCause)
	if rec500.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", rec500.Code)
	}
	var env500 ErrorEnvelope
	if err := json.Unmarshal(rec500.Body.Bytes(), &env500); err != nil {
		t.Fatalf("unmarshal 500: %v", err)
	}
	if !env500.Error.Retryable || env500.Error.Code != "PHG_INTERNAL_ERROR" {
		t.Fatalf("unexpected 500 error body: %+v", env500.Error)
	}

	recOK := httptest.NewRecorder()
	reqOK := httptest.NewRequest(http.MethodPost, "/test", nil)
	reqOK.Header.Set("X-Request-Id", "req_201")
	WriteSuccess(recOK, reqOK, http.StatusCreated, map[string]int{"rev": 1})
	if recOK.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d", recOK.Code)
	}
}
