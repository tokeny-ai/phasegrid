package collab

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/taskcollab"
)

type collabHarness struct {
	ctx       context.Context
	bundle    *db.DBBundle
	bus       *events.Bus
	svc       project.Service
	coord     *Coordinator
	ts        *httptest.Server
	tnt       string
	ws        string
	actorA    string
	actorB    string
	rcA       reqctx.RequestContext
	rcB       reqctx.RequestContext
	projectID string
}

func newCollabHarness(t *testing.T, withBus bool) *collabHarness {
	t.Helper()
	ctx := context.Background()
	bundle, err := db.Open(ctx, db.Config{
		Driver:      "sqlite",
		FilePath:    filepath.Join(t.TempDir(), "collab_undo.db"),
		AutoMigrate: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bundle.Close() })

	tnt := id.MustNew(id.PrefixTenant)
	actorA := id.MustNew(id.PrefixUser)
	actorB := id.MustNew(id.PrefixUser)
	ws := id.MustNew(id.PrefixWorkspace)
	now := time.Now().UnixMilli()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO phg_tenants (id, tenant_id, slug, name, plan_tier, status, created_at_ms, updated_at_ms) VALUES (?, ?, 'cu-t', 'T', 'ce', 'active', ?, ?)`, []any{tnt, tnt, now, now}},
		{`INSERT INTO phg_users (id, tenant_id, email, display_name, created_at_ms, updated_at_ms) VALUES (?, ?, 'a@acme.cn', '成员A', ?, ?)`, []any{actorA, tnt, now, now}},
		{`INSERT INTO phg_users (id, tenant_id, email, display_name, created_at_ms, updated_at_ms) VALUES (?, ?, 'b@acme.cn', '成员B', ?, ?)`, []any{actorB, tnt, now, now}},
		{`INSERT INTO phg_workspaces (id, tenant_id, slug, name, is_default, created_by, created_at_ms, updated_at_ms) VALUES (?, ?, 'default', 'W', 1, ?, ?, ?)`, []any{ws, tnt, actorA, now, now}},
		{`INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, created_at_ms, updated_at_ms) VALUES (?, ?, ?, 'owner', ?, ?)`, []any{ws, actorA, tnt, now, now}},
		{`INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, created_at_ms, updated_at_ms) VALUES (?, ?, ?, 'member', ?, ?)`, []any{ws, actorB, tnt, now, now}},
	} {
		if _, err := bundle.ExecContext(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}

	var bus *events.Bus
	if withBus {
		bus = events.NewBus()
	}
	svc := project.NewService(project.ServiceDeps{DB: bundle, Events: bus})
	rcA := reqctx.RequestContext{TenantID: tnt, ActorID: actorA, PrincipalType: reqctx.PrincipalUserJWT}
	rcB := reqctx.RequestContext{TenantID: tnt, ActorID: actorB, PrincipalType: reqctx.PrincipalUserJWT}

	prj, err := svc.CreateProject(ctx, rcA, project.CreateProjectCmd{
		WorkspaceID:      ws,
		Code:             "CU-1",
		Name:             "协同撤销项目",
		AnchorStartDate:  "2026-03-02",
		AnchorStartHalf:  "AM",
		StartImmediately: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	coord := NewCoordinator(svc, nil, nil)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		actor := q.Get("actor")
		if actor == "" {
			actor = actorA
		}
		role := q.Get("role")
		if role == "" {
			role = "editor"
		}
		rc := reqctx.RequestContext{TenantID: tnt, ActorID: actor, PrincipalType: reqctx.PrincipalUserJWT}
		coord.ServeWS(w, r, rc, ws, role, "测试成员", 0, prj.ID)
	}))
	t.Cleanup(ts.Close)

	return &collabHarness{
		ctx:       ctx,
		bundle:    bundle,
		bus:       bus,
		svc:       svc,
		coord:     coord,
		ts:        ts,
		tnt:       tnt,
		ws:        ws,
		actorA:    actorA,
		actorB:    actorB,
		rcA:       rcA,
		rcB:       rcB,
		projectID: prj.ID,
	}
}

func (h *collabHarness) dial(t *testing.T, actor, role string) (*websocket.Conn, map[string]any) {
	t.Helper()
	dialCtx, cancel := context.WithTimeout(h.ctx, 5*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(h.ts.URL, "http") + "?actor=" + actor + "&role=" + role
	conn, _, err := websocket.Dial(dialCtx, url, &websocket.DialOptions{
		Subprotocols: []string{"phg.collab.v1"},
	})
	if err != nil {
		t.Fatalf("dial ws (%s/%s): %v", actor, role, err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	_, raw, err := conn.Read(dialCtx)
	if err != nil {
		t.Fatalf("read welcome: %v", err)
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

func sendWSCmd(t *testing.T, conn *websocket.Conn, cmd map[string]any) {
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

func readWSFrame(t *testing.T, conn *websocket.Conn) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, raw, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("ws read: %v", err)
	}
	var frame map[string]any
	if err := json.Unmarshal(raw, &frame); err != nil {
		t.Fatalf("unmarshal ws frame %q: %v", string(raw), err)
	}
	return frame
}

func readUntilFrameType(t *testing.T, conn *websocket.Conn, wantTypes ...string) map[string]any {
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
	t.Fatalf("timed out waiting for frame types %v", wantTypes)
	return nil
}

func TestStatusTransitionUndoRedoWithAutoFillActualDates(t *testing.T) {
	h := newCollabHarness(t, true)

	// Wire the exact same taskcollab listener as httpserver/taskcollab.go to verify ZERO rev+1 self-sabotage!
	tcSvc, err := taskcollab.NewService(taskcollab.Config{
		DB:      h.bundle,
		Events:  h.bus,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	var autofillBumps atomic.Int64
	h.bus.Subscribe(func(ctx context.Context, ev events.Event) {
		if ev.Type != events.TaskStatusChanged {
			return
		}
		newRev, changed, err := tcSvc.AutoFillActualDatesOnStatusChange(ctx, ev)
		if err == nil && changed {
			autofillBumps.Add(1)
			h.coord.BroadcastExternalMutationWithScope(ev.TenantID, ev.ProjectID, "task.actual_dates.autofill", newRev, []string{ev.TargetID}, false)
		}
	})

	cr, err := h.svc.CreateTask(h.ctx, h.rcA, project.CreateTaskCmd{ProjectID: h.projectID, Title: "状态撤回任务"})
	if err != nil {
		t.Fatal(err)
	}
	tid := cr.CreatedID

	conn, _ := h.dial(t, h.actorA, "editor")

	// 1. todo -> in_progress (progressPct omitted — must NOT default to 0, must auto-set 5 and actualStartSlot!)
	sendWSCmd(t, conn, map[string]any{
		"reqId":  "s1",
		"op":     "task.status_change",
		"taskId": tid,
		"status": project.StatusInProgress,
	})
	f1 := readUntilFrameType(t, conn, "room.delta", "nack")
	if f1["t"] != "room.delta" {
		t.Fatalf("expected room.delta on todo->in_progress, got %+v", f1)
	}
	drainCtx, drainCancel := context.WithTimeout(h.ctx, 3*time.Second)
	_ = h.bus.Drain(drainCtx)
	drainCancel()
	if autofillBumps.Load() != 0 {
		t.Fatalf("expected 0 async autofill rev bumps, got %d", autofillBumps.Load())
	}
	got, err := h.svc.GetTask(h.ctx, h.rcA, h.projectID, tid)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != project.StatusInProgress || got.ProgressPct != 5 || got.ActualStartSlot == nil || got.ActualEndSlot != nil {
		t.Fatalf("expected in_progress pct=5 start!=nil end==nil, got %+v", got)
	}

	// 2. Ctrl+Z (collab.undo): ZERO PHG_CLB_UNDO_SUPERSEDED, restores todo + pct=0 + actualStartSlot=nil!
	sendWSCmd(t, conn, map[string]any{"reqId": "u1", "op": "collab.undo"})
	fu1 := readUntilFrameType(t, conn, "room.delta", "nack")
	if fu1["t"] != "room.delta" {
		t.Fatalf("expected clean undo delta (no PHG_CLB_UNDO_SUPERSEDED), got %+v", fu1)
	}
	got, _ = h.svc.GetTask(h.ctx, h.rcA, h.projectID, tid)
	if got.Status != project.StatusTodo || got.ProgressPct != 0 || got.ActualStartSlot != nil || got.ActualEndSlot != nil {
		t.Fatalf("expected clean rollback to todo/0/nil/nil, got %+v", got)
	}

	// 3. Ctrl+Y (collab.redo): restores in_progress + pct=5 + actualStartSlot!=nil.
	sendWSCmd(t, conn, map[string]any{"reqId": "r1", "op": "collab.redo"})
	fr1 := readUntilFrameType(t, conn, "room.delta", "nack")
	if fr1["t"] != "room.delta" {
		t.Fatalf("expected redo delta, got %+v", fr1)
	}
	got, _ = h.svc.GetTask(h.ctx, h.rcA, h.projectID, tid)
	if got.Status != project.StatusInProgress || got.ProgressPct != 5 || got.ActualStartSlot == nil {
		t.Fatalf("expected redo to restore in_progress/5/start!=nil, got %+v", got)
	}
	origStart := *got.ActualStartSlot

	// 4. in_progress -> in_review (pct=80) -> done -> Ctrl+Z!
	sendWSCmd(t, conn, map[string]any{"reqId": "s2", "op": "task.status_change", "taskId": tid, "status": project.StatusInReview, "progressPct": 80})
	if f := readUntilFrameType(t, conn, "room.delta", "nack"); f["t"] != "room.delta" {
		t.Fatalf("in_review failed: %+v", f)
	}
	sendWSCmd(t, conn, map[string]any{"reqId": "s3", "op": "task.status_change", "taskId": tid, "status": project.StatusDone})
	if f := readUntilFrameType(t, conn, "room.delta", "nack"); f["t"] != "room.delta" {
		t.Fatalf("done failed: %+v", f)
	}
	drainCtx2, drainCancel2 := context.WithTimeout(h.ctx, 3*time.Second)
	_ = h.bus.Drain(drainCtx2)
	drainCancel2()
	if autofillBumps.Load() != 0 {
		t.Fatalf("expected 0 async autofill rev bumps after done, got %d", autofillBumps.Load())
	}
	got, _ = h.svc.GetTask(h.ctx, h.rcA, h.projectID, tid)
	if got.Status != project.StatusDone || got.ProgressPct != 100 || got.ActualEndSlot == nil {
		t.Fatalf("expected done/100/end!=nil, got %+v", got)
	}

	// Undo in_review -> done must restore in_review/80, keep actualStartSlot, and clear actualEndSlot!
	sendWSCmd(t, conn, map[string]any{"reqId": "u2", "op": "collab.undo"})
	if f := readUntilFrameType(t, conn, "room.delta", "nack"); f["t"] != "room.delta" {
		t.Fatalf("undo done failed: %+v", f)
	}
	got, _ = h.svc.GetTask(h.ctx, h.rcA, h.projectID, tid)
	if got.Status != project.StatusInReview || got.ProgressPct != 80 || got.ActualStartSlot == nil || *got.ActualStartSlot != origStart || got.ActualEndSlot != nil {
		t.Fatalf("expected in_review/80/start=%d/end=nil, got %+v", origStart, got)
	}

	// 5. blocked (with reason) -> cancelled -> Ctrl+Z restores blocked + blockedReason!
	sendWSCmd(t, conn, map[string]any{
		"reqId":         "s4",
		"op":            "task.status_change",
		"taskId":        tid,
		"status":        project.StatusBlocked,
		"blockedReason": "等待客户确认原型",
	})
	if f := readUntilFrameType(t, conn, "room.delta", "nack"); f["t"] != "room.delta" {
		t.Fatalf("blocked failed: %+v", f)
	}
	sendWSCmd(t, conn, map[string]any{
		"reqId":  "s5",
		"op":     "task.status_change",
		"taskId": tid,
		"status": project.StatusCancelled,
	})
	if f := readUntilFrameType(t, conn, "room.delta", "nack"); f["t"] != "room.delta" {
		t.Fatalf("blocked->cancelled failed: %+v", f)
	}
	got, _ = h.svc.GetTask(h.ctx, h.rcA, h.projectID, tid)
	if got.Status != project.StatusCancelled || got.BlockedReason != "" {
		t.Fatalf("expected cancelled with empty blockedReason, got %+v", got)
	}

	sendWSCmd(t, conn, map[string]any{"reqId": "u3", "op": "collab.undo"})
	if f := readUntilFrameType(t, conn, "room.delta", "room.resync_required", "nack"); f["t"] == "nack" {
		t.Fatalf("undo blocked->cancelled failed: %+v", f)
	}
	got, _ = h.svc.GetTask(h.ctx, h.rcA, h.projectID, tid)
	if got.Status != project.StatusBlocked || got.BlockedReason != "等待客户确认原型" {
		t.Fatalf("expected restored blocked + reason, got status=%s reason=%q", got.Status, got.BlockedReason)
	}
}

func TestPerEntityCausalUndoAndWBSConfigNoInvalidateAndPoisonPop(t *testing.T) {
	h := newCollabHarness(t, false)
	tA, _ := h.svc.CreateTask(h.ctx, h.rcA, project.CreateTaskCmd{ProjectID: h.projectID, Title: "任务A", DurationHalfDays: new(4)})
	tB, _ := h.svc.CreateTask(h.ctx, h.rcA, project.CreateTaskCmd{ProjectID: h.projectID, Title: "任务B", DurationHalfDays: new(4)})
	tC, _ := h.svc.CreateTask(h.ctx, h.rcA, project.CreateTaskCmd{ProjectID: h.projectID, Title: "任务C", DurationHalfDays: new(4)})

	connA, _ := h.dial(t, h.actorA, "editor")
	connB, _ := h.dial(t, h.actorB, "editor")
	// Drain peer_joined frame on connA if emitted.
	origC, _ := h.svc.GetTask(h.ctx, h.rcA, h.projectID, tC.CreatedID)
	origA, _ := h.svc.GetTask(h.ctx, h.rcA, h.projectID, tA.CreatedID)

	// Actor A edits tC (step 1), then tA (step 2).
	sendWSCmd(t, connA, map[string]any{"reqId": "a1", "op": "task.reschedule", "taskId": tC.CreatedID, "constraintStartSlot": origC.ConstraintStartSlot + 4})
	d1 := readUntilFrameType(t, connA, "room.delta", "nack")
	if d1["t"] != "room.delta" {
		t.Fatalf("a1 failed: %+v", d1)
	}
	_ = readUntilFrameType(t, connB, "room.delta")

	sendWSCmd(t, connA, map[string]any{"reqId": "a2", "op": "task.reschedule", "taskId": tA.CreatedID, "constraintStartSlot": origA.ConstraintStartSlot + 4})
	d2 := readUntilFrameType(t, connA, "room.delta", "nack")
	if d2["t"] != "room.delta" {
		t.Fatalf("a2 failed: %+v", d2)
	}
	_ = readUntilFrameType(t, connB, "room.delta")

	curRev := int64(d2["newRev"].(float64))

	// 1. wbs.table_config.updated MUST NOT invalidate Actor A's undo stack!
	h.coord.BroadcastExternalMutation(h.tnt, h.projectID, "wbs.table_config.updated", curRev+1)
	resyncCfg := readUntilFrameType(t, connA, "room.resync_required")
	if int(resyncCfg["undoDepth"].(float64)) != 2 {
		t.Fatalf("expected undoDepth=2 preserved on wbs.table_config.updated, got %+v", resyncCfg)
	}
	_ = readUntilFrameType(t, connB, "room.resync_required")

	// 2. Scoped mutation on unrelated task tB MUST NOT invalidate tA or tC!
	h.coord.BroadcastExternalMutationWithScope(h.tnt, h.projectID, "task.custom_fields.updated", curRev+2, []string{tB.CreatedID}, false)
	_ = readUntilFrameType(t, connA, "room.resync_required")
	_ = readUntilFrameType(t, connB, "room.resync_required")

	// 3. Teammate B mutates tA -> ONLY tA's step on Actor A's stack is superseded!
	sendWSCmd(t, connB, map[string]any{"reqId": "b1", "op": "task.reschedule", "taskId": tA.CreatedID, "constraintStartSlot": origA.ConstraintStartSlot + 8})
	if f := readUntilFrameType(t, connB, "room.delta", "nack"); f["t"] != "room.delta" {
		t.Fatalf("b1 failed: %+v", f)
	}
	_ = readUntilFrameType(t, connA, "room.delta")

	// Actor A hits Ctrl+Z: tA step is superseded, returns NACK with accurate undoDepth=1 (step popped!).
	sendWSCmd(t, connA, map[string]any{"reqId": "ua1", "op": "collab.undo"})
	nack := readUntilFrameType(t, connA, "nack", "room.delta")
	errObj, _ := nack["error"].(map[string]any)
	if nack["t"] != "nack" || errObj["code"] != "PHG_CLB_UNDO_SUPERSEDED" {
		t.Fatalf("expected PHG_CLB_UNDO_SUPERSEDED on tA, got %+v", nack)
	}
	details, _ := errObj["details"].(map[string]any)
	if int(details["undoDepth"].(float64)) != 1 || int(details["redoDepth"].(float64)) != 0 {
		t.Fatalf("expected nack details undoDepth=1 redoDepth=0 after pop, got %+v", nack)
	}

	// Actor A hits Ctrl+Z again: tC step was NOT touched by wbs.table_config, tB, or teammate's tA edit -> SUCCEEDS!
	sendWSCmd(t, connA, map[string]any{"reqId": "ua2", "op": "collab.undo"})
	uC := readUntilFrameType(t, connA, "room.delta", "nack")
	if uC["t"] != "room.delta" {
		t.Fatalf("expected tC undo to succeed after popping superseded tA step, got %+v", uC)
	}
	_ = readUntilFrameType(t, connB, "room.delta")
	gotC, _ := h.svc.GetTask(h.ctx, h.rcA, h.projectID, tC.CreatedID)
	if gotC.ConstraintStartSlot != origC.ConstraintStartSlot {
		t.Fatalf("expected tC constraint restored to %d, got %d", origC.ConstraintStartSlot, gotC.ConstraintStartSlot)
	}

	// 4. Undo stack poisoning fix (404): Actor A edits tC then tB; tB is deleted directly;
	// first undo fails with 404 AND pops dead step; second undo succeeds on tC!
	sendWSCmd(t, connA, map[string]any{"reqId": "p1", "op": "task.reschedule", "taskId": tC.CreatedID, "constraintStartSlot": origC.ConstraintStartSlot + 6})
	_ = readUntilFrameType(t, connA, "room.delta")
	_ = readUntilFrameType(t, connB, "room.delta")

	sendWSCmd(t, connA, map[string]any{"reqId": "p2", "op": "task.reschedule", "taskId": tB.CreatedID, "constraintStartSlot": 10})
	_ = readUntilFrameType(t, connA, "room.delta")
	_ = readUntilFrameType(t, connB, "room.delta")

	if _, err := h.svc.DeleteTasks(h.ctx, h.rcB, project.DeleteTasksCmd{ProjectID: h.projectID, TaskIDs: []string{tB.CreatedID}}); err != nil {
		t.Fatal(err)
	}

	sendWSCmd(t, connA, map[string]any{"reqId": "up1", "op": "collab.undo"})
	nack404 := readUntilFrameType(t, connA, "nack", "room.delta")
	if nack404["t"] != "nack" {
		t.Fatalf("expected 404 nack for deleted task tB, got %+v", nack404)
	}
	err404, _ := nack404["error"].(map[string]any)
	det404, _ := err404["details"].(map[string]any)
	if int(det404["undoDepth"].(float64)) != 1 {
		t.Fatalf("expected dead 404 step popped leaving undoDepth=1, got %+v", nack404)
	}

	sendWSCmd(t, connA, map[string]any{"reqId": "up2", "op": "collab.undo"})
	if f := readUntilFrameType(t, connA, "room.delta", "nack"); f["t"] != "room.delta" {
		t.Fatalf("expected stack unwedged and tC undo succeeded, got %+v", f)
	}
	_ = readUntilFrameType(t, connB, "room.delta")

	// 5. Global break reason ("baseline.rollback") DOES supersede prior steps!
	sendWSCmd(t, connA, map[string]any{"reqId": "g1", "op": "task.reschedule", "taskId": tC.CreatedID, "constraintStartSlot": origC.ConstraintStartSlot + 2})
	dg := readUntilFrameType(t, connA, "room.delta")
	_ = readUntilFrameType(t, connB, "room.delta")
	h.coord.BroadcastExternalMutation(h.tnt, h.projectID, "baseline.rollback", int64(dg["newRev"].(float64))+5)
	_ = readUntilFrameType(t, connA, "room.resync_required")
	_ = readUntilFrameType(t, connB, "room.resync_required")

	sendWSCmd(t, connA, map[string]any{"reqId": "ug1", "op": "collab.undo"})
	ng := readUntilFrameType(t, connA, "nack", "room.delta")
	errG, _ := ng["error"].(map[string]any)
	if ng["t"] != "nack" || errG["code"] != "PHG_CLB_UNDO_SUPERSEDED" {
		t.Fatalf("expected baseline.rollback to globally supersede undo, got %+v", ng)
	}
	detG, _ := errG["details"].(map[string]any)
	if int(detG["undoDepth"].(float64)) != 0 {
		t.Fatalf("expected undoDepth=0 after global break pop, got %+v", ng)
	}
}

func TestMoveDependencyExternalUpdateAndCompoundUndoRedo(t *testing.T) {
	h := newCollabHarness(t, false)
	p1, _ := h.svc.CreateTask(h.ctx, h.rcA, project.CreateTaskCmd{ProjectID: h.projectID, Title: "阶段一"})
	t1, _ := h.svc.CreateTask(h.ctx, h.rcA, project.CreateTaskCmd{ProjectID: h.projectID, Title: "任务1", DurationHalfDays: new(4)})
	t2, _ := h.svc.CreateTask(h.ctx, h.rcA, project.CreateTaskCmd{ProjectID: h.projectID, Title: "任务2", DurationHalfDays: new(4)})

	conn, _ := h.dial(t, h.actorA, "editor")

	// 1. WBS task.move (reparent t2 under p1) -> undo -> redo.
	sendWSCmd(t, conn, map[string]any{
		"reqId":          "m1",
		"op":             "task.move",
		"mode":           "wbs",
		"taskId":         t2.CreatedID,
		"targetParentId": p1.CreatedID,
	})
	if f := readUntilFrameType(t, conn, "room.delta", "nack"); f["t"] != "room.delta" {
		t.Fatalf("wbs move failed: %+v", f)
	}
	got, _ := h.svc.GetTask(h.ctx, h.rcA, h.projectID, t2.CreatedID)
	if got.ParentTaskID == nil || *got.ParentTaskID != p1.CreatedID {
		t.Fatalf("expected t2 reparented under p1, got %+v", got.ParentTaskID)
	}
	sendWSCmd(t, conn, map[string]any{"reqId": "mu1", "op": "collab.undo"})
	if f := readUntilFrameType(t, conn, "room.delta", "nack"); f["t"] != "room.delta" {
		t.Fatalf("wbs move undo failed: %+v", f)
	}
	got, _ = h.svc.GetTask(h.ctx, h.rcA, h.projectID, t2.CreatedID)
	if got.ParentTaskID != nil {
		t.Fatalf("expected t2 moved back to root on undo, got %v", *got.ParentTaskID)
	}
	sendWSCmd(t, conn, map[string]any{"reqId": "mr1", "op": "collab.redo"})
	if f := readUntilFrameType(t, conn, "room.delta", "nack"); f["t"] != "room.delta" {
		t.Fatalf("wbs move redo failed: %+v", f)
	}
	got, _ = h.svc.GetTask(h.ctx, h.rcA, h.projectID, t2.CreatedID)
	if got.ParentTaskID == nil || *got.ParentTaskID != p1.CreatedID {
		t.Fatalf("expected t2 back under p1 on redo, got %v", got.ParentTaskID)
	}

	// 2. Kanban task.move (todo -> in_progress) -> undo -> redo.
	sendWSCmd(t, conn, map[string]any{
		"reqId":        "km1",
		"op":           "task.move",
		"mode":         "kanban",
		"taskId":       t1.CreatedID,
		"targetStatus": project.StatusInProgress,
	})
	if f := readUntilFrameType(t, conn, "room.delta", "nack"); f["t"] != "room.delta" {
		t.Fatalf("kanban move failed: %+v", f)
	}
	got1, _ := h.svc.GetTask(h.ctx, h.rcA, h.projectID, t1.CreatedID)
	if got1.Status != project.StatusInProgress || got1.ActualStartSlot == nil {
		t.Fatalf("expected kanban move to set in_progress & actualStartSlot, got %+v", got1)
	}
	sendWSCmd(t, conn, map[string]any{"reqId": "kmu1", "op": "collab.undo"})
	if f := readUntilFrameType(t, conn, "room.delta", "nack"); f["t"] != "room.delta" {
		t.Fatalf("kanban move undo failed: %+v", f)
	}
	got1, _ = h.svc.GetTask(h.ctx, h.rcA, h.projectID, t1.CreatedID)
	if got1.Status != project.StatusTodo || got1.ActualStartSlot != nil {
		t.Fatalf("expected kanban undo to restore todo & clear actualStartSlot, got %+v", got1)
	}

	// 3. dependency.link -> undo -> redo -> dependency.unlink -> undo -> redo.
	sendWSCmd(t, conn, map[string]any{
		"reqId":       "dl1",
		"op":          "dependency.link",
		"predTaskId":  t1.CreatedID,
		"succTaskId":  t2.CreatedID,
		"depType":     "FS",
		"lagHalfDays": 2,
	})
	fdl := readUntilFrameType(t, conn, "room.delta", "nack")
	if fdl["t"] != "room.delta" {
		t.Fatalf("dep link failed: %+v", fdl)
	}
	agg, _ := h.svc.LoadRoomAggregate(h.ctx, h.tnt, h.projectID)
	if len(agg.Deps) != 1 || agg.Deps[0].LagHalfDays != 2 {
		t.Fatalf("expected 1 dep with lag 2, got %+v", agg.Deps)
	}

	sendWSCmd(t, conn, map[string]any{"reqId": "dlu1", "op": "collab.undo"})
	if f := readUntilFrameType(t, conn, "room.delta", "nack"); f["t"] != "room.delta" {
		t.Fatalf("dep link undo failed: %+v", f)
	}
	agg, _ = h.svc.LoadRoomAggregate(h.ctx, h.tnt, h.projectID)
	if len(agg.Deps) != 0 {
		t.Fatalf("expected 0 deps after undo, got %+v", agg.Deps)
	}

	sendWSCmd(t, conn, map[string]any{"reqId": "dlr1", "op": "collab.redo"})
	if f := readUntilFrameType(t, conn, "room.delta", "nack"); f["t"] != "room.delta" {
		t.Fatalf("dep link redo failed: %+v", f)
	}
	agg, _ = h.svc.LoadRoomAggregate(h.ctx, h.tnt, h.projectID)
	if len(agg.Deps) != 1 || agg.Deps[0].LagHalfDays != 2 {
		t.Fatalf("expected dep restored on redo, got %+v", agg.Deps)
	}
	depID := agg.Deps[0].ID

	// dependency.unlink -> undo -> redo.
	sendWSCmd(t, conn, map[string]any{"reqId": "du1", "op": "dependency.unlink", "depId": depID})
	if f := readUntilFrameType(t, conn, "room.delta", "nack"); f["t"] != "room.delta" {
		t.Fatalf("dep unlink failed: %+v", f)
	}
	sendWSCmd(t, conn, map[string]any{"reqId": "duu1", "op": "collab.undo"})
	if f := readUntilFrameType(t, conn, "room.delta", "nack"); f["t"] != "room.delta" {
		t.Fatalf("dep unlink undo failed: %+v", f)
	}
	agg, _ = h.svc.LoadRoomAggregate(h.ctx, h.tnt, h.projectID)
	if len(agg.Deps) != 1 || agg.Deps[0].Type != cpm.DepFS || agg.Deps[0].LagHalfDays != 2 {
		t.Fatalf("expected dep re-linked on unlink undo, got %+v", agg.Deps)
	}
	sendWSCmd(t, conn, map[string]any{"reqId": "dur1", "op": "collab.redo"})
	if f := readUntilFrameType(t, conn, "room.delta", "nack"); f["t"] != "room.delta" {
		t.Fatalf("dep unlink redo failed: %+v", f)
	}
	agg, _ = h.svc.LoadRoomAggregate(h.ctx, h.tnt, h.projectID)
	if len(agg.Deps) != 0 {
		t.Fatalf("expected 0 deps after unlink redo, got %+v", agg.Deps)
	}

	// 4. External REST task.update recorded via RecordExternalUndo -> undo -> redo!
	beforeT1, _ := h.svc.GetTask(h.ctx, h.rcA, h.projectID, t1.CreatedID)
	updDelta, err := h.svc.UpdateTask(h.ctx, h.rcA, project.UpdateTaskCmd{
		ProjectID:        h.projectID,
		TaskID:           t1.CreatedID,
		Title:            new("REST 改名后的任务1"),
		DurationHalfDays: new(10),
	})
	if err != nil {
		t.Fatal(err)
	}
	prevTitle := beforeT1.Title
	prevDur := beforeT1.DurationHalfDays
	h.coord.RecordExternalUndo(h.tnt, h.projectID, h.actorA, ExternalUndoStep{
		Kind:         "task.update",
		TaskID:       t1.CreatedID,
		EntityIDs:    []string{t1.CreatedID},
		AppliedAtRev: updDelta.NewRev,
		CauseOp:      "task.update",
		UpdatePatch: &TaskUpdateUndoPatch{
			Title:            &prevTitle,
			DurationHalfDays: &prevDur,
		},
	})
	resyncExt := readUntilFrameType(t, conn, "room.resync_required")
	if int(resyncExt["undoDepth"].(float64)) < 1 {
		t.Fatalf("expected room.resync_required with updated undoDepth, got %+v", resyncExt)
	}
	sendWSCmd(t, conn, map[string]any{"reqId": "eu1", "op": "collab.undo"})
	if f := readUntilFrameType(t, conn, "room.resync_required", "room.delta", "nack"); f["t"] == "nack" {
		t.Fatalf("external task.update undo failed: %+v", f)
	}
	got1, _ = h.svc.GetTask(h.ctx, h.rcA, h.projectID, t1.CreatedID)
	if got1.Title != "任务1" || got1.DurationHalfDays != 4 {
		t.Fatalf("expected REST edit reverted to 任务1/4, got %q/%d", got1.Title, got1.DurationHalfDays)
	}
	sendWSCmd(t, conn, map[string]any{"reqId": "er1", "op": "collab.redo"})
	if f := readUntilFrameType(t, conn, "room.resync_required", "room.delta", "nack"); f["t"] == "nack" {
		t.Fatalf("external task.update redo failed: %+v", f)
	}
	got1, _ = h.svc.GetTask(h.ctx, h.rcA, h.projectID, t1.CreatedID)
	if got1.Title != "REST 改名后的任务1" || got1.DurationHalfDays != 10 {
		t.Fatalf("expected REST edit re-applied to REST 改名后的任务1/10, got %q/%d", got1.Title, got1.DurationHalfDays)
	}

	// 5. Compound undo step (create new task + link dep + update t1) -> undo atomically reverts all -> redo restores all!
	newT, err := h.svc.CreateTask(h.ctx, h.rcA, project.CreateTaskCmd{ProjectID: h.projectID, Title: "AI 新建任务", DurationHalfDays: new(6)})
	if err != nil {
		t.Fatal(err)
	}
	newDep, err := h.svc.LinkDependency(h.ctx, h.rcA, project.LinkDependencyCmd{
		ProjectID:  h.projectID,
		PredTaskID: t1.CreatedID,
		SuccTaskID: newT.CreatedID,
		DepType:    cpm.DepFS,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.coord.RecordExternalUndo(h.tnt, h.projectID, h.actorA, ExternalUndoStep{
		Kind:         "compound",
		EntityIDs:    []string{t1.CreatedID, newT.CreatedID},
		AppliedAtRev: newDep.NewRev,
		CauseOp:      "ai.proposal_confirm",
		SubSteps: []ExternalUndoStep{
			{Kind: "task.delete", TaskID: newT.CreatedID, EntityIDs: []string{newT.CreatedID}},
			{Kind: "dep_unlink", DepID: newDep.CreatedID, PredTaskID: t1.CreatedID, SuccTaskID: newT.CreatedID, DepType: cpm.DepFS, EntityIDs: []string{t1.CreatedID, newT.CreatedID}},
		},
	})
	_ = readUntilFrameType(t, conn, "room.resync_required")

	sendWSCmd(t, conn, map[string]any{"reqId": "cu1", "op": "collab.undo"})
	if f := readUntilFrameType(t, conn, "room.resync_required", "room.delta", "nack"); f["t"] == "nack" {
		t.Fatalf("compound undo failed: %+v", f)
	}
	agg, _ = h.svc.LoadRoomAggregate(h.ctx, h.tnt, h.projectID)
	for _, tk := range agg.Tasks {
		if tk.Title == "AI 新建任务" {
			t.Fatalf("expected AI 新建任务 deleted by compound undo")
		}
	}
	if len(agg.Deps) != 0 {
		t.Fatalf("expected compound undo to unlink dep, got %+v", agg.Deps)
	}

	sendWSCmd(t, conn, map[string]any{"reqId": "cr1", "op": "collab.redo"})
	if f := readUntilFrameType(t, conn, "room.resync_required", "room.delta", "nack"); f["t"] == "nack" {
		t.Fatalf("compound redo failed: %+v", f)
	}
	agg, _ = h.svc.LoadRoomAggregate(h.ctx, h.tnt, h.projectID)
	foundAI := false
	for _, tk := range agg.Tasks {
		if tk.Title == "AI 新建任务" {
			foundAI = true
		}
	}
	if !foundAI || len(agg.Deps) != 1 {
		t.Fatalf("expected compound redo to recreate task & dep, foundAI=%v deps=%d", foundAI, len(agg.Deps))
	}
}

func TestUpdateProjectWritableLiveUnlockAndLock(t *testing.T) {
	h := newCollabHarness(t, false)
	t1, err := h.svc.CreateTask(h.ctx, h.rcA, project.CreateTaskCmd{ProjectID: h.projectID, Title: "权限同步任务"})
	if err != nil {
		t.Fatal(err)
	}

	// Mark project completed before WS clients connect.
	if _, err := h.svc.TransitionProjectStatus(h.ctx, h.rcA, project.TransitionProjectCmd{ProjectID: h.projectID, TargetStatus: project.ProjectCompleted, ForceCompleteUnfinished: true}); err != nil {
		t.Fatal(err)
	}

	editorConn, editorWelcome := h.dial(t, h.actorA, "editor")
	viewerConn, viewerWelcome := h.dial(t, h.actorB, "viewer")
	if editorWelcome["canWrite"] != false || viewerWelcome["canWrite"] != false {
		t.Fatalf("expected both peers read-only while project is completed: editor=%+v viewer=%+v", editorWelcome, viewerWelcome)
	}

	// Editor cannot write while completed.
	sendWSCmd(t, editorConn, map[string]any{"reqId": "ro1", "op": "task.status_change", "taskId": t1.CreatedID, "status": project.StatusInProgress})
	roNack := readUntilFrameType(t, editorConn, "nack", "room.delta")
	if roNack["t"] != "nack" {
		t.Fatalf("expected read-only nack while project completed, got %+v", roNack)
	}

	// Reopen project: completed -> active + UpdateProjectWritable(true, "active")!
	if _, err := h.svc.TransitionProjectStatus(h.ctx, h.rcA, project.TransitionProjectCmd{ProjectID: h.projectID, TargetStatus: project.ProjectActive}); err != nil {
		t.Fatal(err)
	}
	h.coord.UpdateProjectWritable(h.tnt, h.projectID, true, project.ProjectActive)

	edPerm := readUntilFrameType(t, editorConn, "session.perm_updated")
	if edPerm["canWrite"] != true || edPerm["projectWritable"] != true || edPerm["projectStatus"] != project.ProjectActive || edPerm["projectId"] != h.projectID {
		t.Fatalf("expected editor unlocked live via session.perm_updated, got %+v", edPerm)
	}
	vwPerm := readUntilFrameType(t, viewerConn, "session.perm_updated")
	if vwPerm["canWrite"] != false || vwPerm["projectWritable"] != true || vwPerm["projectStatus"] != project.ProjectActive {
		t.Fatalf("expected viewer to STAY read-only even when project becomes writable, got %+v", vwPerm)
	}

	// Without reconnecting, editor can immediately mutate over the existing WS!
	sendWSCmd(t, editorConn, map[string]any{"reqId": "w1", "op": "task.status_change", "taskId": t1.CreatedID, "status": project.StatusInProgress})
	wDelta := readUntilFrameType(t, editorConn, "room.delta", "nack")
	if wDelta["t"] != "room.delta" {
		t.Fatalf("expected editor write to succeed immediately after live unlock, got %+v", wDelta)
	}
	_ = readUntilFrameType(t, viewerConn, "room.delta")

	// Live lock again: active -> archived + UpdateProjectWritable(false, "archived").
	if _, err := h.svc.TransitionProjectStatus(h.ctx, h.rcA, project.TransitionProjectCmd{ProjectID: h.projectID, TargetStatus: project.ProjectArchived}); err != nil {
		t.Fatal(err)
	}
	h.coord.UpdateProjectWritable(h.tnt, h.projectID, false, project.ProjectArchived)

	edLock := readUntilFrameType(t, editorConn, "session.perm_updated")
	if edLock["canWrite"] != false || edLock["projectWritable"] != false || edLock["projectStatus"] != project.ProjectArchived {
		t.Fatalf("expected editor live-locked on archive, got %+v", edLock)
	}
	sendWSCmd(t, editorConn, map[string]any{"reqId": "ro2", "op": "task.status_change", "taskId": t1.CreatedID, "status": project.StatusDone})
	roNack2 := readUntilFrameType(t, editorConn, "nack", "room.delta")
	if roNack2["t"] != "nack" {
		t.Fatalf("expected editor blocked immediately after live lock, got %+v", roNack2)
	}
}
