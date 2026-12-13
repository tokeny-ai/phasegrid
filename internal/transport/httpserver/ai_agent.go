package httpserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"

	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/ai"
)

// maxAgentBodyBytes fits a prompt, the history and four 6 MiB images as base64 data URLs.
const maxAgentBodyBytes = 40 << 20

// handleAIAgent runs the project agent and streams its events (text/event-stream). Request errors
// found before the run starts are plain JSON errors; failures during the run end with ai.error.
func (s *Server) handleAIAgent(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:read"); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	// Without task:write the agent still analyses and reports but cannot propose changes.
	_, _, writeErr := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write")

	var req ai.AgentRequest
	defer r.Body.Close()
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxAgentBodyBytes)).Decode(&req); err != nil {
		errs.WriteError(w, r, errs.New("PHG_AI_INVALID_INPUT", http.StatusBadRequest, "INVALID_JSON_BODY", "请求 JSON 格式不合法或超过大小上限"))
		return
	}
	run, err := s.deps.AI.PrepareAgent(r.Context(), rc, pid, req, writeErr == nil)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	send := sseWriter(w)
	if _, err := run.Run(r.Context(), send); err != nil {
		send("ai.error", run.ErrorEvent(r.Context(), err))
	}
}

// sseWriter writes server-sent events, flushing each one.
func sseWriter(w http.ResponseWriter) func(event string, payload any) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	flusher, _ := w.(http.Flusher)
	var mu sync.Mutex // tools and the agent loop emit from different goroutines
	return func(event string, payload any) {
		b, err := json.Marshal(payload)
		if err != nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		if flusher != nil {
			flusher.Flush()
		}
	}
}
