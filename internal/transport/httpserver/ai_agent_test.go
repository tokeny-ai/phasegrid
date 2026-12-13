package httpserver_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tokeny-ai/phasegrid/internal/service/ai"
	"github.com/tokeny-ai/phasegrid/internal/transport/httpserver"
)

type sseEvent struct {
	name string
	data map[string]any
}

// TestAIAgentStreamsContractEvents drives POST /ai/agent against a scripted OpenAI-compatible model
// and checks the SSE contract, then applies the proposal through the confirm endpoint.
func TestAIAgentStreamsContractEvents(t *testing.T) {
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var reply map[string]any
		switch calls.Add(1) {
		case 1:
			args, _ := json.Marshal(map[string]any{"tasks": []any{map[string]any{"title": "验收评审", "durationHalfDays": 2}}})
			reply = map[string]any{"choices": []any{map[string]any{"message": map[string]any{
				"reasoning_content": "先加任务",
				"tool_calls": []any{map[string]any{"id": "call_1", "type": "function", "function": map[string]any{"name": "add_tasks", "arguments": string(args)}}},
			}}}}
		case 2:
			reply = map[string]any{"choices": []any{map[string]any{"message": map[string]any{
				"tool_calls": []any{map[string]any{"id": "call_2", "type": "function", "function": map[string]any{"name": "propose_changes", "arguments": `{"title":"新增验收评审"}`}}},
			}}}}
		default:
			reply = map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "已提交，等待你确认。"}}}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(reply)
	}))
	defer model.Close()

	st := newTestStack(t, false)
	defer st.cleanup()
	aiSvc := ai.NewService(ai.Config{
		DB: st.dbBundle, ProjectSvc: st.prjSvc, Quota: st.govSvc.Quota, Audit: st.govSvc.Audit, MasterKey: []byte("agent-test"),
		TokenyGatewayResolver: func(context.Context, string, string) (string, string, string, bool, error) {
			return "tk_test", model.URL, "", true, nil
		},
	})
	ts := httptest.NewServer(httpserver.New(httpserver.Deps{Auth: st.authSvc, Project: st.prjSvc, AI: aiSvc, Governance: st.govSvc}).Handler())
	defer ts.Close()

	code, reg, _, _ := doJSON(t, http.MethodPost, ts.URL+"/api/v1/auth/register", "", map[string]any{
		"email": "agent@example.com", "password": "StrongPass#2026", "displayName": "PM", "workspaceName": "WS",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("register: %d %v", code, reg)
	}
	jwt := reg["data"].(map[string]any)["accessToken"].(string)
	ws := reg["data"].(map[string]any)["workspaces"].([]any)[0].(map[string]any)["id"].(string)
	code, prj, _, _ := doJSON(t, http.MethodPost, ts.URL+"/api/v1/workspaces/"+ws+"/projects", jwt, map[string]any{
		"code": "AG-1", "name": "Agent 项目", "anchorStartDate": "2026-12-07", "anchorStartHalf": "AM",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create project: %d %v", code, prj)
	}
	pid := prj["data"].(map[string]any)["project"].(map[string]any)["id"].(string)

	// Request errors are plain JSON, before any event.
	code, bad, _, _ := doJSON(t, http.MethodPost, ts.URL+"/api/v1/projects/"+pid+"/ai/agent", jwt, map[string]any{"prompt": "  "}, nil)
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("empty prompt: want 422, got %d %v", code, bad)
	}

	body, _ := json.Marshal(map[string]any{"prompt": "加一个验收评审", "history": []any{map[string]any{"role": "user", "content": "你好"}}})
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/projects/"+pid+"/ai/agent", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); resp.StatusCode != http.StatusOK || !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("want an event stream, got %d %s", resp.StatusCode, ct)
	}
	var events []sseEvent
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 4<<20)
	var name string
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			var data map[string]any
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &data); err != nil {
				t.Fatalf("event %s: %v", name, err)
			}
			events = append(events, sseEvent{name, data})
		}
	}
	allowed := map[string]bool{"ai.reasoning": true, "ai.delta": true, "ai.tool_delta": true, "ai.tool_start": true, "ai.tool_end": true,
		"ai.step": true, "ai.retry": true, "ai.done": true, "ai.error": true, "ai.proposal": true}
	seen := map[string]int{}
	var proposal, done map[string]any
	for _, ev := range events {
		if !allowed[ev.name] {
			t.Errorf("event %q is not part of the contract", ev.name)
		}
		seen[ev.name]++
		switch ev.name {
		case "ai.proposal":
			if ev.data["callId"] != "call_2" {
				t.Errorf("ai.proposal callId = %v", ev.data["callId"])
			}
			proposal = ev.data["proposal"].(map[string]any)
		case "ai.done":
			done = ev.data
		case "ai.tool_end":
			if ev.data["toolCallId"] == "" || ev.data["title"] == "" || ev.data["kind"] == "" {
				t.Errorf("ai.tool_end incomplete: %v", ev.data)
			}
		}
	}
	for _, want := range []string{"ai.reasoning", "ai.delta", "ai.tool_start", "ai.tool_end", "ai.step", "ai.proposal", "ai.done"} {
		if seen[want] == 0 {
			t.Errorf("no %s event (got %v)", want, seen)
		}
	}
	if seen["ai.error"] > 0 || proposal == nil || done == nil {
		t.Fatalf("run did not finish with a proposal: %v", seen)
	}
	if done["proposalId"] != proposal["proposalId"] || len(proposal["changes"].([]any)) != 1 {
		t.Fatalf("done/proposal mismatch: done=%v proposal=%v", done, proposal)
	}

	pp := "/api/v1/projects/" + pid + "/ai/proposals/" + proposal["proposalId"].(string)
	code, conf, _, _ := doJSON(t, http.MethodPost, ts.URL+pp+"/confirm", jwt, map[string]any{"expectedPayloadHash": proposal["payloadHash"]},
		map[string]string{"X-PhaseGrid-Confirm-Token": proposal["confirmToken"].(string)})
	if code != http.StatusOK {
		t.Fatalf("confirm: %d %v", code, conf)
	}
	_, _, raw, _ := doJSON(t, http.MethodGet, ts.URL+"/api/v1/projects/"+pid+"/snapshot", jwt, nil, nil)
	if !strings.Contains(string(raw), "验收评审") {
		t.Fatal("confirmed task missing from the snapshot")
	}
}
