package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"syscall"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/reactagent"

	"github.com/tokeny-ai/phasegrid/internal/platform/safenet"
)

// Model provider glue of the agent: an OpenAI-compatible streamer (managed Tokeny gateway or BYOK)
// with retries for transient failures and the gateway's 402 mapped to INSUFFICIENT_CREDITS.

const (
	ErrCodeInsufficientCredits = "INSUFFICIENT_CREDITS"
	ErrCodeModelNotConfigured  = "phasegrid.ai.model_not_configured"
	ErrCodeInvalidRequest      = "phasegrid.ai.invalid_request"
	ErrCodeModelNoVision       = "phasegrid.ai.model_no_vision"
	ErrCodeAborted             = "phasegrid.ai.aborted"
	ErrCodeProviderError       = "phasegrid.ai.provider_error"
	ErrCodeAgentFailed         = "phasegrid.ai.agent_failed"
)

// ProviderConfig is an OpenAI-compatible model endpoint: BYOK from the request or the workspace
// settings, or the managed gateway credentials the server substituted.
type ProviderConfig struct {
	BaseURL string `json:"baseUrl"`
	APIKey  string `json:"apiKey"`
	Model   string `json:"model"`
}

func (p ProviderConfig) configured() bool {
	return strings.TrimSpace(p.BaseURL) != "" && strings.TrimSpace(p.APIKey) != ""
}

// InsufficientCreditsError is the gateway refusing a call for lack of points (HTTP 402).
type InsufficientCreditsError struct {
	Detail string
}

func (e *InsufficientCreditsError) Error() string {
	return "Tokeny 积分不足，请前往充值或领取每日免费积分"
}

func IsInsufficientCreditsError(err error) bool {
	var target *InsufficientCreditsError
	return errors.As(err, &target)
}

// UpstreamError is a non-2xx answer of the model endpoint. Message is the provider's short error
// message (never the raw body, which may echo request data).
type UpstreamError struct {
	Status  int
	Message string
}

func (e *UpstreamError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("模型服务返回 HTTP %d", e.Status)
	}
	return fmt.Sprintf("模型服务返回 HTTP %d：%s", e.Status, e.Message)
}

// parseUpstreamHTTPError maps an upstream error response; balance errors become InsufficientCreditsError.
func parseUpstreamHTTPError(statusCode int, raw []byte) error {
	var envelope struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Error   struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &envelope)
	errCode := strings.ToUpper(strings.TrimSpace(envelope.Error.Code))
	if errCode == "" {
		errCode = strings.ToUpper(strings.TrimSpace(envelope.Code))
	}
	errMsg := strings.TrimSpace(envelope.Error.Message)
	if errMsg == "" {
		errMsg = strings.TrimSpace(envelope.Message)
	}
	body := string(raw)
	upperBody := strings.ToUpper(body)
	if statusCode == http.StatusPaymentRequired ||
		errCode == "INSUFFICIENT_BALANCE" || errCode == "INSUFFICIENT_CREDITS" || errCode == "INSUFFICIENT_QUOTA" ||
		strings.Contains(upperBody, "INSUFFICIENT_BALANCE") || strings.Contains(upperBody, "INSUFFICIENT_CREDITS") ||
		strings.Contains(body, "余额不足") || strings.Contains(body, "积分不足") {
		return &InsufficientCreditsError{Detail: truncateRunes(errMsg, 120)}
	}
	return &UpstreamError{Status: statusCode, Message: truncateRunes(errMsg, 200)}
}

// isRetryableUpstreamErr reports transient provider failures worth another attempt. Credit, auth
// and request errors are deterministic and never retried.
func isRetryableUpstreamErr(err error) bool {
	if err == nil || IsInsufficientCreditsError(err) || errors.Is(err, context.Canceled) {
		return false
	}
	var ue *UpstreamError
	if errors.As(err, &ue) {
		return ue.Status == http.StatusTooManyRequests || ue.Status == http.StatusRequestTimeout || ue.Status >= 500
	}
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, reactagent.ErrStreamIdle) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

const (
	// streamRetries repeats a model call that failed before anything streamed.
	streamRetries = 2
	// modelCallMaxDuration caps one streaming call; silence is caught earlier by modelIdleTimeout.
	modelCallMaxDuration = 15 * time.Minute
	// modelIdleTimeout is how long a model may stay silent (thinking models pause before answering).
	modelIdleTimeout = 90 * time.Second
)

// streamRetryBaseDelay doubles per attempt (0.8 s, 1.6 s); a var so tests can shorten it.
var streamRetryBaseDelay = 800 * time.Millisecond

// noRedirect keeps clients that carry a tk_ or BYOK key from replaying it to a redirect target.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// newManagedStreamClient is the client for the pinned Tokeny gateway. Streaming calls have no
// overall timeout: they are bounded by the call context and the idle timeout.
func newManagedStreamClient() *http.Client {
	return &http.Client{CheckRedirect: noRedirect}
}

// newBYOKStreamClient keeps the SSRF guard of BYOK endpoints; the transport's header timeout bounds
// time to first byte, the body is bounded by the idle timeout.
func newBYOKStreamClient() *http.Client {
	c := safenet.NewSafeHTTPClient(safenet.ClientOptions{Timeout: modelIdleTimeout})
	c.Timeout = 0
	c.CheckRedirect = noRedirect
	return c
}

// retryingStreamer retries transient failures of a model call, but only while nothing has streamed
// yet: replaying a turn after deltas reached the client would duplicate text in the live UI
// (failures after the first byte are retried by the agent loop, which tells listeners first).
type retryingStreamer struct {
	inner reactagent.ModelStreamer
}

func newModelStreamer(p ProviderConfig, client *http.Client) reactagent.ModelStreamer {
	return &retryingStreamer{inner: reactagent.NewProviderStreamer(reactagent.ProviderConfig{
		Protocol:     "openai_compat",
		BaseURL:      p.BaseURL,
		APIKey:       p.APIKey,
		HTTPClient:   client,
		IdleTimeout:  modelIdleTimeout,
		MapHTTPError: parseUpstreamHTTPError,
	})}
}

func (s *retryingStreamer) StreamTurn(ctx context.Context, req reactagent.StreamRequest, onChunk func(reactagent.StreamChunk)) (*reactagent.StreamResponse, error) {
	for attempt := 0; ; attempt++ {
		streamed := false
		callCtx, cancel := context.WithTimeout(ctx, modelCallMaxDuration)
		resp, err := s.inner.StreamTurn(callCtx, req, func(ch reactagent.StreamChunk) {
			streamed = true
			if onChunk != nil {
				onChunk(ch)
			}
		})
		cancel()
		if err == nil {
			return resp, nil
		}
		if streamed || attempt >= streamRetries || ctx.Err() != nil || !isRetryableUpstreamErr(err) {
			return nil, err
		}
		timer := time.NewTimer(streamRetryBaseDelay << attempt)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// modelContextWindow is the context window used for compaction: the client's catalog value when
// sent, otherwise a conservative estimate by model family. Too high an estimate is still safe: a
// provider rejecting the request as too long triggers compaction and a retry.
func modelContextWindow(fromClient int, model string) int {
	if fromClient >= 8_000 && fromClient <= 4_000_000 {
		return fromClient
	}
	m := strings.ToLower(model)
	switch {
	case strings.Contains(m, "gemini"), strings.Contains(m, "gpt-4.1"):
		return 1_000_000
	case strings.Contains(m, "gpt-5"):
		return 400_000
	case strings.Contains(m, "claude"):
		return 200_000
	case strings.Contains(m, "gpt-4o"), strings.Contains(m, "o3"), strings.Contains(m, "o4"),
		strings.Contains(m, "deepseek"), strings.Contains(m, "qwen"), strings.Contains(m, "kimi"),
		strings.Contains(m, "moonshot"), strings.Contains(m, "glm"), strings.Contains(m, "doubao"):
		return 128_000
	}
	return 32_000
}

// ModelSupportsVision reports whether a model id is known to accept images.
func ModelSupportsVision(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return false
	}
	for _, h := range []string{
		"gpt-4o", "gpt-4.1", "gpt-4.5", "gpt-5", "o3", "o4",
		"claude-3", "claude-4", "claude-sonnet", "claude-opus", "claude-haiku-4",
		"gemini-", "qwen-vl", "qwen2-vl", "qwen2.5-vl", "qwen3-vl", "qvq",
		"glm-4v", "glm-4.5v", "doubao-vision", "doubao-1-5-vision", "doubao-seed",
		"kimi-latest", "step-1v", "internvl", "pixtral", "llava", "-vl", "vision",
	} {
		if strings.Contains(m, h) {
			return true
		}
	}
	return false
}

// modelAcceptsImages prefers the client's catalog knowledge and falls back to the model name.
func modelAcceptsImages(clientSays *bool, model string) bool {
	if clientSays != nil {
		return *clientSays
	}
	return ModelSupportsVision(model)
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
