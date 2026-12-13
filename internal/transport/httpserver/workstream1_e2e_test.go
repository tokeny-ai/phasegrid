package httpserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/service/ai"
	"github.com/tokeny-ai/phasegrid/internal/service/auth"
	"github.com/tokeny-ai/phasegrid/internal/service/collab"
	"github.com/tokeny-ai/phasegrid/internal/service/export"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
	"github.com/tokeny-ai/phasegrid/internal/service/portal"
	"github.com/tokeny-ai/phasegrid/internal/transport/httpserver"
)

type ws1E2EStack struct {
	ts       *httptest.Server
	dbBundle *db.DBBundle
	bus      *events.Bus
	prjSvc   project.Service
	collab   *collab.Coordinator
	wsID     string
	cleanup  func()
}

func newWS1E2EStack(t *testing.T) *ws1E2EStack {
	t.Helper()
	tmpDir := t.TempDir()
	ctx := context.Background()

	dbBundle, err := db.Open(ctx, db.Config{
		Driver:   "sqlite",
		FilePath: filepath.Join(tmpDir, "ws1_e2e.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := dbBundle.Migrate(ctx); err != nil {
		t.Fatalf("migrate db: %v", err)
	}

	bus := events.NewBus()
	idGen := id.NewGenerator()
	govSvc := governance.NewService(governance.ServiceConfig{
		DB:                 dbBundle,
		Mode:               "local",
		Version:            "v1.1.0-ws1",
		BackupDir:          filepath.Join(tmpDir, "backups"),
		MaxRetainedBackups: 5,
	})
	secret := []byte("0123456789abcdef0123456789abcdef_phasegrid_ws1_secret")
	authSvc, err := auth.NewService(auth.Config{
		DB:              dbBundle,
		IDGen:           idGen,
		Quota:           govSvc.Quota,
		Audit:           govSvc.Audit,
		Mode:            "local",
		Demo:            true,
		AutoLoginUnsafe: true,
		JWTSecret:       secret,
		PublicBaseURL:   "http://127.0.0.1:8092",
	})
	if err != nil {
		t.Fatalf("init auth: %v", err)
	}
	govSvc.SetConfirmVerifier(authSvc)
	authSvc.SetPlanInvalidator(govSvc.Quota.InvalidateTenantPlan)

	prjSvc := project.NewService(project.ServiceDeps{
		DB:              dbBundle,
		IDGen:           idGen,
		QuotaGuard:      govSvc.Quota,
		AuditLogger:     govSvc.Audit,
		ConfirmVerifier: authSvc,
		Events:          bus,
	})
	collabCoord := collab.NewCoordinator(prjSvc, &govSvc.Metrics.ActiveCollabRooms, nil)
	authSvc.SetCollabRevoker(collabCoord)

	if _, err := authSvc.BootstrapLocalEnvironment(ctx, prjSvc); err != nil {
		t.Fatalf("bootstrap local env: %v", err)
	}

	expSvc := export.NewExporter(dbBundle, prjSvc, true)
	portalSvc := portal.NewService(portal.Config{
		DB:              dbBundle,
		ProjectSvc:      prjSvc,
		IDGen:           idGen,
		Audit:           govSvc.Audit,
		ConfirmVerifier: authSvc,
		Mode:            "local",
		HMACSecret:      secret,
	})
	aiSvc := ai.NewService(ai.Config{
		DB:            dbBundle,
		ProjectSvc:    prjSvc,
		IDGen:         idGen,
		Quota:         govSvc.Quota,
		Audit:         govSvc.Audit,
		RoomNotifier:  collabCoord,
		PublicBaseURL: "http://127.0.0.1:8092",
		MasterKey:     secret,
	})

	srv := httpserver.New(httpserver.Deps{
		Auth:          authSvc,
		Project:       prjSvc,
		Collab:        collabCoord,
		Export:        expSvc,
		Portal:        portalSvc,
		AI:            aiSvc,
		Governance:    govSvc,
		DB:            dbBundle,
		Events:        bus,
		DataDir:       tmpDir,
		MasterKey:     secret,
		PublicBaseURL: "http://127.0.0.1:8092",
	})
	ts := httptest.NewServer(srv.Handler())

	code, meEnv, _, _ := doJSON(t, http.MethodGet, ts.URL+"/api/v1/auth/me", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("/auth/me failed: %d", code)
	}
	wsID := meEnv["data"].(map[string]any)["workspaces"].([]any)[0].(map[string]any)["id"].(string)

	return &ws1E2EStack{
		ts:       ts,
		dbBundle: dbBundle,
		bus:      bus,
		prjSvc:   prjSvc,
		collab:   collabCoord,
		wsID:     wsID,
		cleanup: func() {
			ts.Close()
			_ = dbBundle.Close()
		},
	}
}

func (st *ws1E2EStack) createProjectAndTask(t *testing.T, code, name, taskTitle string) (string, string) {
	t.Helper()
	stCode, prjEnv, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+st.wsID+"/projects", "", map[string]any{
		"code":             code,
		"name":             name,
		"anchorStartDate":  "2026-03-02",
		"anchorStartHalf":  "AM",
		"startImmediately": true,
	}, nil)
	if stCode != http.StatusCreated {
		t.Fatalf("create project failed: %d (%v)", stCode, prjEnv)
	}
	pid := prjEnv["data"].(map[string]any)["project"].(map[string]any)["id"].(string)

	tCode, taskEnv, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+pid+"/tasks", "", map[string]any{
		"title":            taskTitle,
		"durationHalfDays": 4,
	}, nil)
	if tCode != http.StatusCreated {
		t.Fatalf("create task failed: %d (%v)", tCode, taskEnv)
	}
	tid := taskEnv["data"].(map[string]any)["createdId"].(string)
	return pid, tid
}

func (st *ws1E2EStack) dialWS(t *testing.T, projectID string) (*websocket.Conn, map[string]any) {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(st.ts.URL, "http") + "/ws/v1/projects/" + projectID
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		Subprotocols: []string{"phg.collab.v1"},
		HTTPHeader:   http.Header{"Origin": []string{st.ts.URL}},
	})
	if err != nil {
		t.Fatalf("ws dial failed: %v", err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	_, raw, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read room.welcome: %v", err)
	}
	var welcome map[string]any
	if err := json.Unmarshal(raw, &welcome); err != nil {
		t.Fatalf("unmarshal welcome: %v", err)
	}
	if welcome["t"] != "room.welcome" {
		t.Fatalf("expected room.welcome, got %+v", welcome)
	}
	return conn, welcome
}

func writeWSCmd(t *testing.T, conn *websocket.Conn, cmd map[string]any) {
	t.Helper()
	raw, err := json.Marshal(cmd)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, raw); err != nil {
		t.Fatalf("ws write %s: %v", string(raw), err)
	}
}

func waitWSFrame(t *testing.T, conn *websocket.Conn, wantTypes ...string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Until(deadline))
		_, raw, err := conn.Read(ctx)
		cancel()
		if err != nil {
			t.Fatalf("ws read waiting for %v: %v", wantTypes, err)
		}
		var frame map[string]any
		if err := json.Unmarshal(raw, &frame); err != nil {
			continue
		}
		ft, _ := frame["t"].(string)
		for _, w := range wantTypes {
			if ft == w {
				return frame
			}
		}
	}
	t.Fatalf("timed out waiting for ws frame %v", wantTypes)
	return nil
}

func drainEvents(t *testing.T, bus *events.Bus) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := bus.Drain(ctx); err != nil {
		t.Fatalf("drain events: %v", err)
	}
}

func getTaskJSON(t *testing.T, baseURL, pid, tid string) map[string]any {
	t.Helper()
	code, env, _, _ := doJSON(t, http.MethodGet, baseURL+"/api/v1/projects/"+pid+"/tasks/"+tid, "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET task failed: %d (%v)", code, env)
	}
	return env["data"].(map[string]any)
}

func getSnapshotTaskCount(t *testing.T, baseURL, pid string) int {
	t.Helper()
	code, env, _, _ := doJSON(t, http.MethodGet, baseURL+"/api/v1/projects/"+pid+"/snapshot", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET snapshot failed: %d (%v)", code, env)
	}
	tasks := env["data"].(map[string]any)["tasks"].(map[string]any)["rows"].([]any)
	return len(tasks)
}

func TestWorkstream1_LiveWSPermSyncAndProjectReopen(t *testing.T) {
	st := newWS1E2EStack(t)
	defer st.cleanup()

	pid, tid := st.createProjectAndTask(t, "WS1-PERM", "实时权限解锁项目", "验证任务")

	// Mark project completed before dialing WS.
	code, _, _, _ := doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+pid, "", map[string]any{
		"status":                  project.ProjectCompleted,
		"forceCompleteUnfinished": true,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("complete project failed: %d", code)
	}

	conn, welcome := st.dialWS(t, pid)
	if welcome["canWrite"] != false {
		t.Fatalf("expected canWrite=false on completed project, got %+v", welcome)
	}

	// Reopen completed -> active via REST PATCH: WS must receive live session.perm_updated!
	code, _, _, _ = doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+pid, "", map[string]any{
		"status": project.ProjectActive,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("reopen completed -> active failed: %d", code)
	}
	permFrame := waitWSFrame(t, conn, "session.perm_updated")
	if permFrame["canWrite"] != true || permFrame["projectWritable"] != true || permFrame["projectStatus"] != project.ProjectActive {
		t.Fatalf("expected live unlock session.perm_updated, got %+v", permFrame)
	}

	// Immediately write over the SAME WS connection without reconnecting!
	writeWSCmd(t, conn, map[string]any{
		"reqId":  "after_reopen",
		"op":     "task.status_change",
		"taskId": tid,
		"status": project.StatusInProgress,
	})
	delta := waitWSFrame(t, conn, "room.delta", "nack")
	if delta["t"] != "room.delta" {
		t.Fatalf("expected WS write to succeed immediately after reopen, got %+v", delta)
	}

	// Archive -> planning & Archive -> on_hold symmetry + live WS lock/unlock!
	code, _, _, _ = doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+pid, "", map[string]any{
		"status": project.ProjectArchived,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("archive failed: %d", code)
	}
	lockFrame := waitWSFrame(t, conn, "session.perm_updated")
	if lockFrame["canWrite"] != false || lockFrame["projectWritable"] != false || lockFrame["projectStatus"] != project.ProjectArchived {
		t.Fatalf("expected live lock on archive, got %+v", lockFrame)
	}

	code, _, _, _ = doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+pid, "", map[string]any{
		"status": project.ProjectPlanning,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("archived -> planning failed: %d", code)
	}
	unlockPlan := waitWSFrame(t, conn, "session.perm_updated")
	if unlockPlan["canWrite"] != true || unlockPlan["projectStatus"] != project.ProjectPlanning {
		t.Fatalf("expected live unlock on archived->planning, got %+v", unlockPlan)
	}

	code, _, _, _ = doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+pid, "", map[string]any{
		"status": project.ProjectArchived,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("re-archive failed: %d", code)
	}
	_ = waitWSFrame(t, conn, "session.perm_updated")

	code, _, _, _ = doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+pid, "", map[string]any{
		"status": project.ProjectOnHold,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("archived -> on_hold failed: %d", code)
	}
	unlockHold := waitWSFrame(t, conn, "session.perm_updated")
	if unlockHold["canWrite"] != true || unlockHold["projectStatus"] != project.ProjectOnHold {
		t.Fatalf("expected live unlock on archived->on_hold, got %+v", unlockHold)
	}
}

func TestWorkstream1_StatusUndoNoSelfSabotageAndWBSConfigNoInvalidate(t *testing.T) {
	st := newWS1E2EStack(t)
	defer st.cleanup()

	pid, tid := st.createProjectAndTask(t, "WS1-UNDO", "状态撤回无自毁项目", "核心任务")
	conn, _ := st.dialWS(t, pid)

	// 1. todo -> in_progress via WS (with real taskcollab event listener running on st.bus!).
	writeWSCmd(t, conn, map[string]any{
		"reqId":  "st1",
		"op":     "task.status_change",
		"taskId": tid,
		"status": project.StatusInProgress,
	})
	if f := waitWSFrame(t, conn, "room.delta", "nack"); f["t"] != "room.delta" {
		t.Fatalf("todo->in_progress failed: %+v", f)
	}
	drainEvents(t, st.bus)

	task := getTaskJSON(t, st.ts.URL, pid, tid)
	if task["status"] != project.StatusInProgress || int(task["progressPct"].(float64)) != 5 || task["actualStartSlot"] == nil || task["actualEndSlot"] != nil {
		t.Fatalf("unexpected task after todo->in_progress: %+v", task)
	}

	// 2. Updating WBS table config via REST MUST NOT invalidate task undo stack!
	code, cfgEnv, _, _ := doJSON(t, http.MethodPut, st.ts.URL+"/api/v1/projects/"+pid+"/wbs-table-config", "", map[string]any{
		"wbsTableConfig": map[string]any{
			"columnOrder": []string{"title", "status", "progress"},
		},
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("PUT wbs-table-config failed: %d (%v)", code, cfgEnv)
	}
	resyncCfg := waitWSFrame(t, conn, "room.resync_required")
	if resyncCfg["causeOp"] != "wbs.table_config.updated" || int(resyncCfg["undoDepth"].(float64)) != 1 {
		t.Fatalf("expected wbs.table_config.updated keeping undoDepth=1, got %+v", resyncCfg)
	}

	// 3. Ctrl+Z (collab.undo) MUST succeed cleanly (NO PHG_CLB_UNDO_SUPERSEDED!) and clear actualStartSlot!
	writeWSCmd(t, conn, map[string]any{"reqId": "u1", "op": "collab.undo"})
	if f := waitWSFrame(t, conn, "room.delta", "nack"); f["t"] != "room.delta" {
		t.Fatalf("expected clean undo delta after wbs config & autofill, got %+v", f)
	}
	drainEvents(t, st.bus)
	task = getTaskJSON(t, st.ts.URL, pid, tid)
	if task["status"] != project.StatusTodo || int(task["progressPct"].(float64)) != 0 || task["actualStartSlot"] != nil {
		t.Fatalf("expected todo/0/actualStartSlot=nil after undo, got %+v", task)
	}

	// 4. Redo -> in_review -> done -> Ctrl+Z cleanly clears actualEndSlot!
	writeWSCmd(t, conn, map[string]any{"reqId": "r1", "op": "collab.redo"})
	if f := waitWSFrame(t, conn, "room.delta", "nack"); f["t"] != "room.delta" {
		t.Fatalf("redo failed: %+v", f)
	}
	writeWSCmd(t, conn, map[string]any{"reqId": "st2", "op": "task.status_change", "taskId": tid, "status": project.StatusInReview, "progressPct": 85})
	if f := waitWSFrame(t, conn, "room.delta", "nack"); f["t"] != "room.delta" {
		t.Fatalf("in_review failed: %+v", f)
	}
	writeWSCmd(t, conn, map[string]any{"reqId": "st3", "op": "task.status_change", "taskId": tid, "status": project.StatusDone})
	if f := waitWSFrame(t, conn, "room.delta", "nack"); f["t"] != "room.delta" {
		t.Fatalf("done failed: %+v", f)
	}
	drainEvents(t, st.bus)
	task = getTaskJSON(t, st.ts.URL, pid, tid)
	if task["status"] != project.StatusDone || task["actualEndSlot"] == nil {
		t.Fatalf("expected done with actualEndSlot!=nil, got %+v", task)
	}

	writeWSCmd(t, conn, map[string]any{"reqId": "u2", "op": "collab.undo"})
	if f := waitWSFrame(t, conn, "room.delta", "nack"); f["t"] != "room.delta" {
		t.Fatalf("undo in_review->done failed: %+v", f)
	}
	drainEvents(t, st.bus)
	task = getTaskJSON(t, st.ts.URL, pid, tid)
	if task["status"] != project.StatusInReview || int(task["progressPct"].(float64)) != 85 || task["actualStartSlot"] == nil || task["actualEndSlot"] != nil {
		t.Fatalf("expected in_review/85/start!=nil/end=nil after undo, got %+v", task)
	}

	// 5. Lowering progressPct < 100 on a done task via REST PATCH auto-reverts to in_progress & clears actualEndSlot!
	writeWSCmd(t, conn, map[string]any{"reqId": "st4", "op": "task.status_change", "taskId": tid, "status": project.StatusDone})
	_ = waitWSFrame(t, conn, "room.delta")
	drainEvents(t, st.bus)

	code, updEnv, _, _ := doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+pid+"/tasks/"+tid, "", map[string]any{
		"progressPct": 50,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("PATCH progressPct=50 failed: %d (%v)", code, updEnv)
	}
	drainEvents(t, st.bus)
	task = getTaskJSON(t, st.ts.URL, pid, tid)
	if task["status"] != project.StatusInProgress || int(task["progressPct"].(float64)) != 50 || task["actualEndSlot"] != nil {
		t.Fatalf("expected done + progressPct=50 to revert to in_progress & clear actualEndSlot, got %+v", task)
	}
}

func TestWorkstream1_RESTUpdateAndAIProposalCompoundUndoRedo(t *testing.T) {
	st := newWS1E2EStack(t)
	defer st.cleanup()

	pid, tid := st.createProjectAndTask(t, "WS1-AI", "REST与AI整包撤回项目", "原始标题")
	conn, _ := st.dialWS(t, pid)

	// 1. REST PATCH task title & duration -> recorded on actor's undo stack -> WS Ctrl+Z reverts -> Ctrl+Y re-applies!
	code, updEnv, _, _ := doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+pid+"/tasks/"+tid, "", map[string]any{
		"title":            "WBS 内联改名",
		"durationHalfDays": 10,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("REST PATCH task failed: %d (%v)", code, updEnv)
	}
	resyncEdit := waitWSFrame(t, conn, "room.resync_required")
	if int(resyncEdit["undoDepth"].(float64)) != 1 {
		t.Fatalf("expected undoDepth=1 after REST PATCH task, got %+v", resyncEdit)
	}

	writeWSCmd(t, conn, map[string]any{"reqId": "ru1", "op": "collab.undo"})
	if f := waitWSFrame(t, conn, "room.resync_required", "room.delta", "nack"); f["t"] == "nack" {
		t.Fatalf("REST edit undo failed: %+v", f)
	}
	task := getTaskJSON(t, st.ts.URL, pid, tid)
	if task["title"] != "原始标题" || int(task["durationHalfDays"].(float64)) != 4 {
		t.Fatalf("expected REST edit undone to 原始标题/4, got %+v", task)
	}

	writeWSCmd(t, conn, map[string]any{"reqId": "rr1", "op": "collab.redo"})
	if f := waitWSFrame(t, conn, "room.resync_required", "room.delta", "nack"); f["t"] == "nack" {
		t.Fatalf("REST edit redo failed: %+v", f)
	}
	task = getTaskJSON(t, st.ts.URL, pid, tid)
	if task["title"] != "WBS 内联改名" || int(task["durationHalfDays"].(float64)) != 10 {
		t.Fatalf("expected REST edit redone to WBS 内联改名/10, got %+v", task)
	}

	// 2. AI Proposal Plan + Confirm -> WS Ctrl+Z atomically undoes the entire AI batch, Ctrl+Y restores it!
	beforeCount := getSnapshotTaskCount(t, st.ts.URL, pid)

	code, planEnv, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+pid+"/ai/plan", "", map[string]any{
		"prompt": "新增企业级 SSO 单点登录与 RBAC 权限重构阶段",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("POST ai/plan failed: %d (%v)", code, planEnv)
	}
	planData := planEnv["data"].(map[string]any)
	proposalID := planData["proposalId"].(string)
	confirmToken := planData["confirmToken"].(string)
	payloadHash := planData["payloadHash"].(string)

	code, confEnv, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+pid+"/ai/proposals/"+proposalID+"/confirm", "", map[string]any{
		"expectedPayloadHash": payloadHash,
	}, map[string]string{
		"X-PhaseGrid-Confirm-Token": confirmToken,
	})
	if code != http.StatusOK {
		t.Fatalf("POST ai/proposals/confirm failed: %d (%v)", code, confEnv)
	}
	resyncAI := waitWSFrame(t, conn, "room.resync_required")
	if int(resyncAI["undoDepth"].(float64)) < 2 {
		t.Fatalf("expected undoDepth >= 2 after AI confirm, got %+v", resyncAI)
	}

	afterConfirmCount := getSnapshotTaskCount(t, st.ts.URL, pid)
	if afterConfirmCount <= beforeCount {
		t.Fatalf("expected AI confirm to add tasks: before=%d after=%d", beforeCount, afterConfirmCount)
	}

	// Ctrl+Z undoes the ENTIRE AI proposal batch!
	writeWSCmd(t, conn, map[string]any{"reqId": "ai_undo", "op": "collab.undo"})
	if f := waitWSFrame(t, conn, "room.resync_required", "room.delta", "nack"); f["t"] == "nack" {
		t.Fatalf("AI compound undo failed: %+v", f)
	}
	afterUndoCount := getSnapshotTaskCount(t, st.ts.URL, pid)
	if afterUndoCount != beforeCount {
		t.Fatalf("expected AI compound undo to restore task count %d, got %d", beforeCount, afterUndoCount)
	}

	// Ctrl+Y re-applies the ENTIRE AI proposal batch!
	writeWSCmd(t, conn, map[string]any{"reqId": "ai_redo", "op": "collab.redo"})
	if f := waitWSFrame(t, conn, "room.resync_required", "room.delta", "nack"); f["t"] == "nack" {
		t.Fatalf("AI compound redo failed: %+v", f)
	}
	afterRedoCount := getSnapshotTaskCount(t, st.ts.URL, pid)
	if afterRedoCount != afterConfirmCount {
		t.Fatalf("expected AI compound redo to restore task count %d, got %d", afterConfirmCount, afterRedoCount)
	}
}
