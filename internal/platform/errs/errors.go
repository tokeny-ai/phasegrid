package errs

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
)

// AppError represents a structured domain/platform error aligned with PHG-DOC-03 §4.4.
type AppError struct {
	Code       string         `json:"code"`
	HTTPStatus int            `json:"-"`
	Message    string         `json:"message"`
	Reason     string         `json:"-"`
	Retryable  bool           `json:"retryable"`
	Details    map[string]any `json:"details,omitempty"`
	Cause      error          `json:"-"`
}

func (e *AppError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Reason != "" {
		return fmt.Sprintf("%s (%s): %s", e.Code, e.Reason, e.Message)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func (e *AppError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// New constructs a non-retryable AppError.
func New(code string, httpStatus int, reason, message string) *AppError {
	return &AppError{
		Code:       code,
		HTTPStatus: httpStatus,
		Message:    message,
		Reason:     reason,
		Retryable:  false,
	}
}

// NewRetryable constructs a retryable AppError.
func NewRetryable(code string, httpStatus int, reason, message string) *AppError {
	return &AppError{
		Code:       code,
		HTTPStatus: httpStatus,
		Message:    message,
		Reason:     reason,
		Retryable:  true,
	}
}

// WithDetail returns a shallow clone with an extra key-value detail attached.
func (e *AppError) WithDetail(key string, val any) *AppError {
	cp := *e
	cp.Details = make(map[string]any, len(e.Details)+1)
	maps.Copy(cp.Details, e.Details)
	cp.Details[key] = val
	return &cp
}

// WithDetails returns a shallow clone merging the provided details map.
func (e *AppError) WithDetails(extra map[string]any) *AppError {
	if len(extra) == 0 {
		return e
	}
	cp := *e
	cp.Details = make(map[string]any, len(e.Details)+len(extra))
	maps.Copy(cp.Details, e.Details)
	maps.Copy(cp.Details, extra)
	return &cp
}

// WithCause attaches an underlying error cause without exposing it in public JSON.
func (e *AppError) WithCause(cause error) *AppError {
	cp := *e
	cp.Cause = cause
	return &cp
}

// ErrorBody is the wire representation inside ErrorEnvelope.
type ErrorBody struct {
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	Retryable bool           `json:"retryable"`
	Details   map[string]any `json:"details,omitempty"`
}

// ToErrorBody builds the standard wire payload ensuring details.reason is populated when set.
func (e *AppError) ToErrorBody() ErrorBody {
	var details map[string]any
	if len(e.Details) > 0 || e.Reason != "" {
		details = make(map[string]any, len(e.Details)+1)
		maps.Copy(details, e.Details)
		if e.Reason != "" {
			if _, exists := details["reason"]; !exists {
				details["reason"] = e.Reason
			}
		}
	}
	return ErrorBody{
		Code:      e.Code,
		Message:   e.Message,
		Retryable: e.Retryable,
		Details:   details,
	}
}

// SuccessEnvelope wraps successful REST responses per PHG-DOC-03 §4.4.1.
type SuccessEnvelope struct {
	OK        bool   `json:"ok"`
	RequestID string `json:"requestId"`
	Data      any    `json:"data"`
}

// ErrorEnvelope wraps failed REST responses per PHG-DOC-03 §4.4.2.
type ErrorEnvelope struct {
	OK        bool      `json:"ok"`
	RequestID string    `json:"requestId"`
	Error     ErrorBody `json:"error"`
}

// FromError extracts an *AppError or falls back to a sanitized 500 internal error.
func FromError(err error) *AppError {
	if err == nil {
		return nil
	}
	var appErr *AppError
	if errors.As(err, &appErr) && appErr != nil {
		if appErr.HTTPStatus <= 0 {
			cp := *appErr
			cp.HTTPStatus = http.StatusInternalServerError
			return &cp
		}
		return appErr
	}
	return &AppError{
		Code:       "PHG_INTERNAL_ERROR",
		HTTPStatus: http.StatusInternalServerError,
		Message:    "服务器内部错误，请稍后重试",
		Reason:     "UNEXPECTED_INTERNAL_ERROR",
		Retryable:  true,
		Cause:      err,
	}
}

// IsCode checks whether err is an *AppError with the given code.
func IsCode(err error, code string) bool {
	var appErr *AppError
	return errors.As(err, &appErr) && appErr != nil && appErr.Code == code
}

// AsAppError is an alias for FromError returning a guaranteed non-nil *AppError when err != nil.
func AsAppError(err error) *AppError {
	return FromError(err)
}

func extractReqID(w http.ResponseWriter, r *http.Request) string {
	if w != nil {
		if id := w.Header().Get("X-Request-Id"); id != "" {
			return id
		}
	}
	if r != nil {
		if id := r.Header.Get("X-Request-Id"); id != "" {
			return id
		}
	}
	return "req_phg"
}

// WriteSuccess writes a standard JSON success envelope to w.
func WriteSuccess(w http.ResponseWriter, r *http.Request, httpStatus int, data any) {
	if httpStatus <= 0 {
		httpStatus = http.StatusOK
	}
	if data == nil {
		data = struct{}{}
	}
	requestID := extractReqID(w, r)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if requestID != "" {
		w.Header().Set("X-Request-Id", requestID)
	}
	w.WriteHeader(httpStatus)
	_ = json.NewEncoder(w).Encode(SuccessEnvelope{
		OK:        true,
		RequestID: requestID,
		Data:      data,
	})
}

// WriteError writes a standard JSON error envelope to w.
func WriteError(w http.ResponseWriter, r *http.Request, err error) {
	appErr := FromError(err)
	if appErr == nil {
		WriteSuccess(w, r, http.StatusOK, struct{}{})
		return
	}
	requestID := extractReqID(w, r)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if requestID != "" {
		w.Header().Set("X-Request-Id", requestID)
	}
	w.WriteHeader(appErr.HTTPStatus)
	_ = json.NewEncoder(w).Encode(ErrorEnvelope{
		OK:        false,
		RequestID: requestID,
		Error:     appErr.ToErrorBody(),
	})
}
