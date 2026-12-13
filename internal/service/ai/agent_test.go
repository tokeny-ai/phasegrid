package ai

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/auth"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
)

// ---------------------------------------------------------------------------------------------
// Scripted model: one OpenAI-compatible response per call, the last one repeating.
// ---------------------------------------------------------------------------------------------

type llmRequest struct {
	Messages []struct {
		Role    string `json:"role"`
		Content any    `json:"content"`
	} `json:"messages"`
	raw string
}

func (r llmRequest) lastToolResult() string {
	for i := len(r.Messages) - 1; i >= 0; i-- {
		if r.Messages[i].Role == "tool" {
			return fmt.Sprint(r.Messages[i].Content)
		}
	}
	return ""
}

func toolCallReply(callID, name string, args any) map[string]any {
	raw, _ := json.Marshal(args)
	return map[string]any{
		"choices": []map[string]any{{"message": map[string]any{"tool_calls": []map[string]any{{
			"id": callID, "type": "function", "function": map[string]any{"name": name, "arguments": string(raw)},
		}}}}},
		"usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 20},
	}
}

func textReply(text string) map[string]any {
	return map[string]any{
		"choices": []map[string]any{{"message": map[string]any{"content": text}}},
		"usage":   map[string]any{"prompt_tokens": 100, "completion_tokens": 20},
	}
}

type turnFunc func(req llmRequest) map[string]any

func scriptedModel(t *testing.T, turns ...turnFunc) (string, *[]llmRequest) {
	t.Helper()
	var (
		mu   sync.Mutex
		reqs []llmRequest
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&body)
		var req llmRequest
		_ = json.Unmarshal(body, &req)
		req.raw = string(body)
		mu.Lock()
		reqs = append(reqs, req)
		n := len(reqs)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(turns[min(n, len(turns))-1](req))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &reqs
}

type eventLog struct {
	mu     sync.Mutex
	names  []string
	events []map[string]any
}

func (l *eventLog) emit(name string, payload any) {
	raw, _ := json.Marshal(payload) // what the SSE client sees
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	l.mu.Lock()
	l.names = append(l.names, name)
	l.events = append(l.events, m)
	l.mu.Unlock()
}

func (l *eventLog) named(name string) []map[string]any {
	var out []map[string]any
	for i, n := range l.names {
		if n == name {
			out = append(out, l.events[i])
		}
	}
	return out
}

// ---------------------------------------------------------------------------------------------
// Real stack: SQLite, governance, auth (one registered member) and the project service.
// ---------------------------------------------------------------------------------------------

type aiStack struct {
	svc       *Service
	prj       project.Service
	db        *db.DBBundle
	rc        reqctx.RequestContext
	projectID string
}

func newAIStack(t *testing.T, modelURL string) *aiStack {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	bundle, err := db.Open(ctx, db.Config{Driver: "sqlite", FilePath: filepath.Join(dir, "ai_test.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bundle.Close() })
	if err := bundle.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	idGen := id.NewGenerator()
	gov := governance.NewService(governance.ServiceConfig{DB: bundle, Mode: "local", Version: "test", BackupDir: filepath.Join(dir, "backups"), MaxRetainedBackups: 1})
	authSvc, err := auth.NewService(auth.Config{DB: bundle, IDGen: idGen, Quota: gov.Quota, Audit: gov.Audit, Mode: "local",
		JWTSecret: []byte("0123456789abcdef0123456789abcdef_ai_agent_test"), PublicBaseURL: "http://127.0.0.1:8092"})
	if err != nil {
		t.Fatal(err)
	}
	prjSvc := project.NewService(project.ServiceDeps{DB: bundle, IDGen: idGen, QuotaGuard: gov.Quota, AuditLogger: gov.Audit, ConfirmVerifier: authSvc})
	sess, err := authSvc.Register(ctx, "pm@example.com", "StrongPass#2026", "王经理", "研发部", "127.0.0.1", "req_test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := prjSvc.EnsureTenantCalendars(ctx, sess.TenantID); err != nil {
		t.Fatal(err)
	}
	rc := reqctx.RequestContext{RequestID: "req_test", TenantID: sess.TenantID, ActorID: sess.User.ID, PrincipalType: reqctx.PrincipalUserJWT}
	prj, err := prjSvc.CreateProject(ctx, rc, project.CreateProjectCmd{WorkspaceID: sess.Workspaces[0].ID, Code: "AI-1", Name: "官网改版", AnchorStartDate: "2026-12-07", AnchorStartHalf: "AM"})
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(Config{
		DB: bundle, ProjectSvc: prjSvc, IDGen: idGen, Quota: gov.Quota, Audit: gov.Audit, MasterKey: []byte("test-master-key"),
		TokenyGatewayResolver: func(context.Context, string, string) (string, string, string, bool, error) {
			if modelURL == "" {
				return "", "", "", false, nil
			}
			return "tk_test_key", modelURL, "https://tokeny.example/recharge", true, nil
		},
	})
	return &aiStack{svc: svc, prj: prjSvc, db: bundle, rc: rc, projectID: prj.ID}
}

func (st *aiStack) aggregate(t *testing.T) *project.RoomAggregateState {
	t.Helper()
	agg, err := st.prj.LoadRoomAggregate(context.Background(), st.rc.TenantID, st.projectID)
	if err != nil {
		t.Fatal(err)
	}
	return agg
}

func taskIDByTitle(agg *project.RoomAggregateState, title string) string {
	for _, tk := range agg.Tasks {
		if tk.Title == title {
			return tk.ID
		}
	}
	return ""
}

func (st *aiStack) confirm(t *testing.T, dto *ProposalDTO) map[string]any {
	t.Helper()
	res, err := st.svc.ConfirmProposal(context.Background(), st.rc, st.projectID, dto.ProposalID, dto.ConfirmToken, dto.PayloadHash)
	if err != nil {
		t.Fatalf("ConfirmProposal: %v", err)
	}
	return res
}

// ---------------------------------------------------------------------------------------------
// Agent end to end
// ---------------------------------------------------------------------------------------------

func TestAgentPlansProposesAndConfirmApplies(t *testing.T) {
	modelURL, reqs := scriptedModel(t,
		func(llmRequest) map[string]any {
			return toolCallReply("c1", "read_skill", map[string]any{"name": "wbs-planning"})
		},
		func(llmRequest) map[string]any {
			return toolCallReply("c2", "add_tasks", map[string]any{
				"tasks": []any{map[string]any{"ref": "phase", "title": "上线准备", "children": []any{
					map[string]any{"ref": "api", "title": "接口联调", "durationHalfDays": 6, "priority": "high", "assignee": "王经理"},
					map[string]any{"ref": "qa", "title": "回归测试", "durationHalfDays": 4},
				}}},
				"dependencies": []any{map[string]any{"pred": "api", "succ": "qa", "type": "FS"}},
			})
		},
		func(req llmRequest) map[string]any {
			if !strings.Contains(req.lastToolResult(), `"finish"`) {
				panic("add_tasks must report the recalculated schedule: " + req.lastToolResult())
			}
			return toolCallReply("c3", "schedule_check", map[string]any{})
		},
		func(llmRequest) map[string]any {
			return toolCallReply("c4", "propose_changes", map[string]any{"title": "新增上线准备阶段"})
		},
		func(llmRequest) map[string]any { return textReply("已新增上线准备阶段，等待你确认。") },
	)
	st := newAIStack(t, modelURL)
	ctx := context.Background()
	run, err := st.svc.PrepareAgent(ctx, st.rc, st.projectID, AgentRequest{Prompt: "帮我加一个上线准备阶段"}, true)
	if err != nil {
		t.Fatal(err)
	}
	var log eventLog
	res, err := run.Run(ctx, log.emit)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.ProposalID == "" || !res.Changed {
		t.Fatalf("run must end with a proposal: %+v", res)
	}

	props := log.named("ai.proposal")
	if len(props) != 1 || props[0]["callId"] != "c4" {
		t.Fatalf("want one ai.proposal from call c4, got %v", props)
	}
	prop := props[0]["proposal"].(map[string]any)
	if prop["proposalId"] != res.ProposalID || prop["confirmToken"] == "" || prop["payloadHash"] == "" {
		t.Fatalf("proposal event incomplete: %v", prop)
	}
	if changes := prop["changes"].([]any); len(changes) != 4 {
		t.Fatalf("want 4 changes (3 tasks + 1 dependency), got %v", changes)
	}
	done := log.named("ai.done")
	if len(done) != 1 || done[0]["proposalId"] != res.ProposalID {
		t.Fatalf("ai.done must carry the proposal id: %v", done)
	}
	ends := log.named("ai.tool_end")
	if len(ends) != 4 || ends[1]["tool"] != "add_tasks" || ends[1]["kind"] != "edit" || ends[1]["isError"] != false {
		t.Fatalf("unexpected tool_end events: %v", ends)
	}
	// The model never sees the confirm token.
	for _, r := range *reqs {
		if strings.Contains(r.raw, prop["confirmToken"].(string)) {
			t.Fatal("confirm token leaked to the model")
		}
	}
	// Nothing is written before the human confirms.
	if id := taskIDByTitle(st.aggregate(t), "接口联调"); id != "" {
		t.Fatal("the agent wrote to the project before confirmation")
	}

	dto := &ProposalDTO{ProposalID: res.ProposalID, ConfirmToken: prop["confirmToken"].(string), PayloadHash: prop["payloadHash"].(string)}
	out := st.confirm(t, dto)
	if out["createdTaskCount"] != 3 {
		t.Fatalf("want 3 created tasks, got %v", out)
	}
	agg := st.aggregate(t)
	phase, api, qa := taskIDByTitle(agg, "上线准备"), taskIDByTitle(agg, "接口联调"), taskIDByTitle(agg, "回归测试")
	if phase == "" || api == "" || qa == "" {
		t.Fatalf("tasks missing after confirm: %+v", agg.Tasks)
	}
	for _, tk := range agg.Tasks {
		if tk.ID == api && (tk.ParentTaskID == nil || *tk.ParentTaskID != phase || tk.DurationHalfDays != 6 || tk.AssigneeID == nil || *tk.AssigneeID != st.rc.ActorID) {
			t.Fatalf("接口联调 not applied as proposed: %+v", tk)
		}
	}
	linked := false
	for _, e := range agg.Deps {
		linked = linked || (e.PredTaskID == api && e.SuccTaskID == qa)
	}
	if !linked {
		t.Fatal("dependency 接口联调 → 回归测试 missing after confirm")
	}
	if _, err := st.svc.ConfirmProposal(ctx, st.rc, st.projectID, dto.ProposalID, dto.ConfirmToken, dto.PayloadHash); err == nil {
		t.Fatal("a proposal must apply only once")
	}
}

func TestAgentProposesStagedChangesWhenModelStops(t *testing.T) {
	modelURL, _ := scriptedModel(t,
		func(llmRequest) map[string]any {
			return toolCallReply("c1", "add_tasks", map[string]any{"tasks": []any{map[string]any{"title": "补充验收", "durationHalfDays": 2}}})
		},
		func(llmRequest) map[string]any { return textReply("已补充验收任务。") },
	)
	st := newAIStack(t, modelURL)
	run, err := st.svc.PrepareAgent(context.Background(), st.rc, st.projectID, AgentRequest{Prompt: "加个验收"}, true)
	if err != nil {
		t.Fatal(err)
	}
	var log eventLog
	res, err := run.Run(context.Background(), log.emit)
	if err != nil {
		t.Fatal(err)
	}
	if res.ProposalID == "" || len(log.named("ai.proposal")) != 1 {
		t.Fatalf("staged changes must reach the user as a proposal: %+v", res)
	}
}

func TestAgentReadOnlyHasNoWriteTools(t *testing.T) {
	modelURL, reqs := scriptedModel(t, func(llmRequest) map[string]any { return textReply("项目共 0 个任务。") })
	st := newAIStack(t, modelURL)
	run, err := st.svc.PrepareAgent(context.Background(), st.rc, st.projectID, AgentRequest{Prompt: "概况"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run.Run(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if raw := (*reqs)[0].raw; strings.Contains(raw, `"propose_changes"`) || strings.Contains(raw, `"add_tasks"`) {
		t.Fatal("a read-only run must not offer write tools")
	}
}

func TestAgentInsufficientCredits(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusPaymentRequired)
		_, _ = w.Write([]byte(`{"error":{"code":"INSUFFICIENT_BALANCE","message":"points exhausted"}}`))
	}))
	defer srv.Close()
	st := newAIStack(t, srv.URL)
	run, err := st.svc.PrepareAgent(context.Background(), st.rc, st.projectID, AgentRequest{Prompt: "排期"}, true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = run.Run(context.Background(), nil)
	if !IsInsufficientCreditsError(err) {
		t.Fatalf("want insufficient credits, got %v", err)
	}
	ev := run.ErrorEvent(context.Background(), err)
	if ev["code"] != ErrCodeInsufficientCredits || ev["rechargeUrl"] != "https://tokeny.example/recharge" {
		t.Fatalf("unexpected error event %v", ev)
	}
}

func TestAgentWithoutModelIsRefusedBeforeRunning(t *testing.T) {
	st := newAIStack(t, "")
	_, err := st.svc.PrepareAgent(context.Background(), st.rc, st.projectID, AgentRequest{Prompt: "排期"}, true)
	if !errs.IsCode(err, "PHG_AI_MODEL_NOT_CONFIGURED") {
		t.Fatalf("want model-not-configured, got %v", err)
	}
}

// ---------------------------------------------------------------------------------------------
// Proposals: every op kind replays on confirm; hash binds the ops; one-shot plans stay compatible
// ---------------------------------------------------------------------------------------------

func (st *aiStack) propose(t *testing.T, ops ...ProposalOp) *ProposalDTO {
	t.Helper()
	d, err := st.svc.newDraft(context.Background(), st.rc, st.aggregate(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.applyBatch(ops); err != nil {
		t.Fatalf("applyBatch: %v", err)
	}
	dto, err := st.svc.storeProposal(context.Background(), st.rc, d, proposalMeta{EngineMode: "byok", Prompt: "test"})
	if err != nil {
		t.Fatal(err)
	}
	return dto
}

func TestConfirmReplaysEveryOpKind(t *testing.T) {
	st := newAIStack(t, "")
	st.confirm(t, st.propose(t,
		ProposalOp{Op: OpAddTask, TaskID: "new_a", Title: new("设计"), DurationHalfDays: new(4)},
		ProposalOp{Op: OpAddTask, TaskID: "new_b", Title: new("开发"), DurationHalfDays: new(10)},
		ProposalOp{Op: OpAddTask, TaskID: "new_c", Title: new("测试"), DurationHalfDays: new(6)},
		ProposalOp{Op: OpAddTask, TaskID: "new_d", Title: new("文档"), DurationHalfDays: new(2)},
		ProposalOp{Op: OpLinkDep, PredID: "new_a", SuccID: "new_b"},
		ProposalOp{Op: OpLinkDep, PredID: "new_b", SuccID: "new_c"},
	))
	agg := st.aggregate(t)
	design, dev, qa, doc := taskIDByTitle(agg, "设计"), taskIDByTitle(agg, "开发"), taskIDByTitle(agg, "测试"), taskIDByTitle(agg, "文档")
	var devQA string
	for _, e := range agg.Deps {
		if e.PredTaskID == dev && e.SuccTaskID == qa {
			devQA = e.ID
		}
	}

	// Second proposal over the saved tasks, including a dependency it creates and then edits.
	dto := st.propose(t,
		ProposalOp{Op: OpUpdateTask, TaskID: dev, Title: new("核心开发"), DurationHalfDays: new(8), Priority: "urgent"},
		ProposalOp{Op: OpSetStatus, TaskID: design, Status: project.StatusInProgress, ProgressPct: new(40)},
		ProposalOp{Op: OpAddTask, TaskID: "new_p", Title: new("交付")},
		ProposalOp{Op: OpMoveTask, TaskID: qa, ParentID: "new_p"},
		ProposalOp{Op: OpUnlinkDep, DepID: devQA},
		ProposalOp{Op: OpLinkDep, PredID: dev, SuccID: qa, DepType: "SS"},
		ProposalOp{Op: OpUpdateDep, PredID: dev, SuccID: qa, LagHalfDays: new(2)},
		ProposalOp{Op: OpDeleteTask, TaskID: doc},
	)
	if len(dto.Changes) != 8 || dto.DryRunDiff.DeletedTaskCount != 1 || dto.DryRunDiff.AddedTaskCount != 1 {
		t.Fatalf("unexpected proposal: changes=%v diff=%+v", dto.Changes, dto.DryRunDiff)
	}
	st.confirm(t, dto)

	agg = st.aggregate(t)
	byID := map[string]project.Task{}
	for _, tk := range agg.Tasks {
		byID[tk.ID] = tk
	}
	if tk := byID[dev]; tk.Title != "核心开发" || tk.DurationHalfDays != 8 || tk.Priority != project.PriorityUrgent {
		t.Errorf("update not applied: %+v", tk)
	}
	if tk := byID[design]; tk.Status != project.StatusInProgress || tk.ProgressPct != 40 {
		t.Errorf("status not applied: %+v", tk)
	}
	if _, ok := byID[doc]; ok {
		t.Error("deleted task still exists")
	}
	parent := taskIDByTitle(agg, "交付")
	if tk := byID[qa]; tk.ParentTaskID == nil || *tk.ParentTaskID != parent {
		t.Errorf("move not applied: %+v", tk)
	}
	found := false
	for _, e := range agg.Deps {
		if e.PredTaskID == dev && e.SuccTaskID == qa {
			found = true
			if e.ID == devQA || e.Type != "SS" || e.LagHalfDays != 2 {
				t.Errorf("dependency not replaced as proposed: %+v", e)
			}
		}
	}
	if !found {
		t.Error("relinked dependency missing")
	}
}

func TestDraftRejectsInvalidChanges(t *testing.T) {
	st := newAIStack(t, "")
	d, err := st.svc.newDraft(context.Background(), st.rc, st.aggregate(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.applyBatch([]ProposalOp{
		{Op: OpAddTask, TaskID: "new_a", Title: new("A")},
		{Op: OpAddTask, TaskID: "new_b", Title: new("B")},
		{Op: OpLinkDep, PredID: "new_a", SuccID: "new_b"},
	}); err != nil {
		t.Fatal(err)
	}
	cases := map[string][]ProposalOp{
		"cycle":            {{Op: OpAddTask, TaskID: "new_c", Title: new("C")}, {Op: OpLinkDep, PredID: "new_b", SuccID: "new_c"}, {Op: OpLinkDep, PredID: "new_c", SuccID: "new_a"}},
		"duplicate link":   {{Op: OpLinkDep, PredID: "new_b", SuccID: "new_a"}},
		"unknown task":     {{Op: OpUpdateTask, TaskID: "tsk_nope", Title: new("x")}},
		"bad duration":     {{Op: OpUpdateTask, TaskID: "new_a", DurationHalfDays: new(5000)}},
		"unknown assignee": {{Op: OpUpdateTask, TaskID: "new_a", AssigneeID: new("不存在的人")}},
	}
	for name, ops := range cases {
		before := len(d.ops)
		if _, err := d.applyBatch(ops); err == nil {
			t.Errorf("%s: want an error", name)
		}
		if len(d.ops) != before || len(d.tasks) != 2 {
			t.Errorf("%s: a rejected batch must leave the draft unchanged", name)
		}
	}
}

func TestPayloadHashBindsOps(t *testing.T) {
	st := newAIStack(t, "")
	a := st.propose(t, ProposalOp{Op: OpAddTask, Title: new("甲"), DurationHalfDays: new(2)})
	b := st.propose(t, ProposalOp{Op: OpAddTask, Title: new("甲"), DurationHalfDays: new(4)})
	if a.PayloadHash == b.PayloadHash {
		t.Fatal("different ops must hash differently")
	}
	if _, err := st.svc.ConfirmProposal(context.Background(), st.rc, st.projectID, a.ProposalID, a.ConfirmToken, b.PayloadHash); !errs.IsCode(err, "PHG_AI_CONFIRM_INVALID") {
		t.Fatalf("a mismatching payload hash must be refused, got %v", err)
	}
	if _, err := st.svc.ConfirmProposal(context.Background(), reqctx.RequestContext{TenantID: st.rc.TenantID, ActorID: st.rc.ActorID, PrincipalType: reqctx.PrincipalMCPAgent},
		st.projectID, a.ProposalID, a.ConfirmToken, a.PayloadHash); err == nil {
		t.Fatal("only a human session may confirm")
	}
}

func TestOneShotPlanStaysCompatible(t *testing.T) {
	st := newAIStack(t, "")
	ctx := context.Background()
	plan := `{"tasks":[{"tempId":"tmp_root","parentTempId":"","title":"SSO 接入","isSummary":true,"durationHalfDays":0,"priority":"high"},
		{"tempId":"tmp_1","parentTempId":"tmp_root","title":"网关接入","isSummary":false,"durationHalfDays":4,"priority":"high"},
		{"tempId":"tmp_2","parentTempId":"tmp_root","title":"联调验收","isSummary":false,"durationHalfDays":2,"priority":"medium"}],
		"deps":[{"predTempId":"tmp_1","succTempId":"tmp_2","depType":"FS","lagHalfDays":0}]}`
	dto, err := st.svc.ProposePlan(ctx, st.rc, PlanInput{ProjectID: st.projectID, Prompt: "SSO", RawLLMJSON: json.RawMessage(plan)})
	if err != nil {
		t.Fatal(err)
	}
	if dto.DryRunDiff.AddedTaskCount != 3 || dto.DryRunDiff.AddedDepCount != 1 || len(dto.Changes) != 4 {
		t.Fatalf("unexpected one-shot proposal: %+v", dto)
	}
	st.confirm(t, dto)
	agg := st.aggregate(t)
	root, leaf := taskIDByTitle(agg, "SSO 接入"), taskIDByTitle(agg, "网关接入")
	for _, tk := range agg.Tasks {
		if tk.ID == leaf && (tk.ParentTaskID == nil || *tk.ParentTaskID != root) {
			t.Fatalf("plan hierarchy lost: %+v", tk)
		}
	}

	// A v1 row (pending before the upgrade) still confirms.
	token := "phg_cfml2_legacy_token_for_test_0001"
	sum := sha256.Sum256([]byte(token))
	v1 := `{"tasks":[{"tempId":"tmp_1","parentTempId":"","title":"旧版提案任务","isSummary":false,"durationHalfDays":2,"priority":"low"}],"deps":[]}`
	rev := agg.Project.Rev
	now := st.svc.nowMs()
	if _, err := st.db.ExecContext(ctx, `
		INSERT INTO phg_ai_proposals (id, tenant_id, workspace_id, project_id, actor_id, key_id, source_channel, engine_mode,
			degraded_fallback, proposal_type, risk_level, status, base_project_rev, anchor_slot, prompt_digest, plan_payload_json,
			dry_run_diff_json, payload_hash, confirm_token_hash, expires_at_ms, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, ?, ?, '', 'web_copilot', 'byok', 0, 'wbs_plan_append', 'L2', 'pending', ?, ?, 'v1', ?, '{}', 'legacyhash', ?, ?, ?, ?)`,
		"prp_legacy0000000000000001", st.rc.TenantID, agg.Project.WorkspaceID, st.projectID, st.rc.ActorID, rev, agg.Project.AnchorStartSlot,
		v1, hex.EncodeToString(sum[:]), now+60_000, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.svc.ConfirmProposal(ctx, st.rc, st.projectID, "prp_legacy0000000000000001", token, "legacyhash"); err != nil {
		t.Fatalf("v1 proposal: %v", err)
	}
	if taskIDByTitle(st.aggregate(t), "旧版提案任务") == "" {
		t.Fatal("v1 proposal not applied")
	}
}

func TestAuditFixesWeeklyReportDraftNotesSprintsAndCrossDeps(t *testing.T) {
	st := newAIStack(t, "http://127.0.0.1:1")
	ctx := context.Background()
	agg := st.aggregate(t)
	wsID := agg.Project.WorkspaceID
	now := st.svc.nowMs()

	// Create a task with confidential internalNote.
	tDelta, err := st.prj.CreateTask(ctx, st.rc, project.CreateTaskCmd{
		ProjectID: st.projectID, Title: "核心机密任务", InternalNote: "SECRET_COST_MARGIN_42%",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	taskID := tDelta.CreatedID

	// Add a workspace member and demote them to project commenter (and later viewer).
	memID := id.MustNew(id.PrefixUser)
	if _, err := st.db.ExecContext(ctx, `
		INSERT INTO phg_users (id, tenant_id, email, display_name, status, created_at_ms, updated_at_ms)
		VALUES (?, ?, 'commenter@example.com', '评论员', 'active', ?, ?)`,
		memID, st.rc.TenantID, now, now); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	if _, err := st.db.ExecContext(ctx, `
		INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, 'member', ?, ?)`, wsID, memID, st.rc.TenantID, now, now); err != nil {
		t.Fatalf("insert ws member: %v", err)
	}
	if _, err := st.db.ExecContext(ctx, `
		INSERT INTO phg_project_members (tenant_id, project_id, user_id, role, created_by, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, 'commenter', ?, ?, ?)`, st.rc.TenantID, st.projectID, memID, st.rc.ActorID, now, now); err != nil {
		t.Fatalf("insert project member commenter: %v", err)
	}
	memRC := reqctx.RequestContext{
		RequestID: "req_mem", TenantID: st.rc.TenantID, ActorID: memID,
		BoundWorkspace: wsID, WorkspaceRole: "member", PrincipalType: reqctx.PrincipalUserJWT,
	}

	// 1. GenerateWeeklyReport must sanitize internalNote for project commenter (even with audience="internal")
	// and project viewer, while owner still receives internalNote.
	ownerRep, err := st.svc.GenerateWeeklyReport(ctx, st.rc, st.projectID, "internal", "")
	if err != nil {
		t.Fatalf("owner weekly report: %v", err)
	}
	if !strings.Contains(ownerRep["markdown"].(string), "SECRET_COST_MARGIN_42%") {
		t.Fatalf("expected owner internal report to include internalNote, got: %s", ownerRep["markdown"])
	}

	cmtRep, err := st.svc.GenerateWeeklyReport(ctx, memRC, st.projectID, "internal", "")
	if err != nil {
		t.Fatalf("commenter weekly report: %v", err)
	}
	if strings.Contains(cmtRep["markdown"].(string), "SECRET_COST_MARGIN_42%") || cmtRep["sanitized"] != true {
		t.Fatalf("SECURITY VIOLATION: commenter extracted internalNote via GenerateWeeklyReport: %v", cmtRep)
	}

	if _, err := st.db.ExecContext(ctx, `UPDATE phg_project_members SET role = 'viewer' WHERE tenant_id = ? AND project_id = ? AND user_id = ?`,
		st.rc.TenantID, st.projectID, memID); err != nil {
		t.Fatalf("update role to viewer: %v", err)
	}
	viewRep, err := st.svc.GenerateWeeklyReport(ctx, memRC, st.projectID, "internal", "")
	if err != nil {
		t.Fatalf("viewer weekly report: %v", err)
	}
	if strings.Contains(viewRep["markdown"].(string), "SECRET_COST_MARGIN_42%") || viewRep["sanitized"] != true {
		t.Fatalf("SECURITY VIOLATION: project-overridden viewer extracted internalNote: %v", viewRep)
	}

	// 2. PrepareAgent with canWrite=false strips InternalNote from draftTask so get_task & run_script cannot read it.
	roRun, err := st.svc.PrepareAgent(ctx, memRC, st.projectID, AgentRequest{Prompt: "读取任务详情"}, false)
	if err != nil {
		t.Fatalf("PrepareAgent read-only: %v", err)
	}
	gotTaskRes, err := roRun.opGetTask(ctx, "c1", json.RawMessage(`{"taskIds":["`+taskID+`"]}`))
	if err != nil {
		t.Fatalf("opGetTask: %v", err)
	}
	rawTaskBytes, _ := json.Marshal(gotTaskRes)
	if strings.Contains(string(rawTaskBytes), "SECRET_COST_MARGIN_42%") {
		t.Fatalf("SECURITY VIOLATION: read-only agent get_task leaked internalNote: %s", rawTaskBytes)
	}
	scriptRes, err := runAgentScript(ctx, `return pg.task({taskIds:["`+taskID+`"]});`, nil, roRun.scriptHost("c2", roRun.ops()), scriptRunOptions{})
	if err != nil {
		t.Fatalf("runAgentScript: %v", err)
	}
	rawScriptBytes, _ := json.Marshal(scriptRes)
	if strings.Contains(string(rawScriptBytes), "SECRET_COST_MARGIN_42%") {
		t.Fatalf("SECURITY VIOLATION: read-only agent run_script leaked internalNote: %s", rawScriptBytes)
	}

	// 3. opListSprints closes rows before per-sprint aggregate queries (test with 2 sprints).
	for i, spID := range []string{"spr_test_01", "spr_test_02"} {
		if _, err := st.db.ExecContext(ctx, `
			INSERT INTO phg_sprints (id, tenant_id, workspace_id, project_id, name, goal, start_date, end_date, status, capacity_points, created_by, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, ?, ?, 'goal', '2026-12-07', '2026-12-18', 'active', 20, ?, ?, ?)`,
			spID, st.rc.TenantID, wsID, st.projectID, fmt.Sprintf("Sprint %d", i+1), st.rc.ActorID, now, now); err != nil {
			t.Fatalf("insert sprint: %v", err)
		}
		if _, err := st.db.ExecContext(ctx, `
			INSERT INTO phg_sprint_items (tenant_id, project_id, sprint_id, task_id, story_points, added_at_ms, removed_at_ms)
			VALUES (?, ?, ?, ?, 5, ?, 0)`,
			st.rc.TenantID, st.projectID, spID, taskID, now); err != nil {
			t.Fatalf("insert sprint item: %v", err)
		}
	}
	spRes, err := roRun.opListSprints(ctx, "c3", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("opListSprints: %v", err)
	}
	if spMap := spRes.(map[string]any); spMap["total"].(int) != 2 {
		t.Fatalf("expected 2 sprints from opListSprints, got %v", spMap)
	}

	// 4. opListCrossDependencies filters out private remote projects inaccessible to non-admin non-member
	// and filters out projects not in rc.AllowedProjects.
	privPrj, err := st.prj.CreateProject(ctx, st.rc, project.CreateProjectCmd{
		WorkspaceID: wsID, Code: "PRIV-1", Name: "绝密隐藏项目", AnchorStartDate: "2026-12-07",
	})
	if err != nil {
		t.Fatalf("create private project: %v", err)
	}
	if _, err := st.db.ExecContext(ctx, `UPDATE phg_projects SET visibility = 'private' WHERE id = ?`, privPrj.ID); err != nil {
		t.Fatalf("set private: %v", err)
	}
	privTask, err := st.prj.CreateTask(ctx, st.rc, project.CreateTaskCmd{
		ProjectID: privPrj.ID, Title: "绝密任务",
	})
	if err != nil {
		t.Fatalf("create private task: %v", err)
	}
	if _, err := st.db.ExecContext(ctx, `
		INSERT INTO phg_cross_dependencies (id, tenant_id, workspace_id, pred_project_id, pred_target_type, pred_target_id, succ_project_id, succ_task_id, dep_type, lag_half_days, created_by, created_at_ms, updated_at_ms)
		VALUES ('xdp_priv_01', ?, ?, ?, 'task', ?, ?, ?, 'FS', 0, ?, ?, ?)`,
		st.rc.TenantID, wsID, privPrj.ID, privTask.CreatedID, st.projectID, taskID, st.rc.ActorID, now, now); err != nil {
		t.Fatalf("insert cross dep: %v", err)
	}

	// Non-admin non-member must NOT see the private remote project cross-dependency!
	memCross, err := roRun.opListCrossDependencies(ctx, "c4", nil)
	if err != nil {
		t.Fatalf("opListCrossDependencies member: %v", err)
	}
	if memCross.(map[string]any)["upstreamCount"].(int) != 0 {
		t.Fatalf("SECURITY VIOLATION: private remote project leaked in opListCrossDependencies: %v", memCross)
	}

	// Owner sees the private remote project cross-dependency...
	ownerRun, err := st.svc.PrepareAgent(ctx, st.rc, st.projectID, AgentRequest{Prompt: "跨项目依赖"}, true)
	if err != nil {
		t.Fatalf("PrepareAgent owner: %v", err)
	}
	ownerCross, err := ownerRun.opListCrossDependencies(ctx, "c5", nil)
	if err != nil {
		t.Fatalf("opListCrossDependencies owner: %v", err)
	}
	if ownerCross.(map[string]any)["upstreamCount"].(int) != 1 {
		t.Fatalf("expected owner to see 1 upstream cross-dep, got %v", ownerCross)
	}

	// ...unless restricted by AllowedProjects whitelist!
	ownerRun.rc.PrincipalType = reqctx.PrincipalAPIKey
	ownerRun.rc.BoundWorkspace = wsID
	ownerRun.rc.AllowedProjects = []string{st.projectID}
	restrictedCross, err := ownerRun.opListCrossDependencies(ctx, "c6", nil)
	if err != nil {
		t.Fatalf("opListCrossDependencies restricted key: %v", err)
	}
	if restrictedCross.(map[string]any)["upstreamCount"].(int) != 0 {
		t.Fatalf("SECURITY VIOLATION: API key AllowedProjects bypassed in opListCrossDependencies: %v", restrictedCross)
	}
}
