package collab

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// Room commands (and their undo) go through the project service, so every authoritative room write
// must surface as a committed domain event.
func TestRoomCommandsAndUndoPublishDomainEvents(t *testing.T) {
	ctx := context.Background()
	bundle, err := db.Open(ctx, db.Config{Driver: "sqlite", FilePath: filepath.Join(t.TempDir(), "room.db"), AutoMigrate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = bundle.Close() }()

	tnt, usr, ws := id.MustNew(id.PrefixTenant), id.MustNew(id.PrefixUser), id.MustNew(id.PrefixWorkspace)
	now := time.Now().UnixMilli()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO phg_tenants (id, tenant_id, slug, name, plan_tier, status, created_at_ms, updated_at_ms) VALUES (?, ?, 'room-t', 'T', 'ce', 'active', ?, ?)`, []any{tnt, tnt, now, now}},
		{`INSERT INTO phg_users (id, tenant_id, email, display_name, created_at_ms, updated_at_ms) VALUES (?, ?, 'r@acme.cn', '房间成员', ?, ?)`, []any{usr, tnt, now, now}},
		{`INSERT INTO phg_workspaces (id, tenant_id, slug, name, is_default, created_by, created_at_ms, updated_at_ms) VALUES (?, ?, 'default', 'W', 1, ?, ?, ?)`, []any{ws, tnt, usr, now, now}},
		{`INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, created_at_ms, updated_at_ms) VALUES (?, ?, ?, 'owner', ?, ?)`, []any{ws, usr, tnt, now, now}},
	} {
		if _, err := bundle.ExecContext(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}

	bus := events.NewBus()
	var mu sync.Mutex
	var seen []events.Event
	bus.Subscribe(func(_ context.Context, ev events.Event) {
		mu.Lock()
		seen = append(seen, ev)
		mu.Unlock()
	})
	take := func() []events.Event {
		dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := bus.Drain(dctx); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		out := seen
		seen = nil
		return out
	}

	svc := project.NewService(project.ServiceDeps{DB: bundle, Events: bus})
	rc := reqctx.RequestContext{TenantID: tnt, ActorID: usr, PrincipalType: reqctx.PrincipalUserJWT}
	prj, err := svc.CreateProject(ctx, rc, project.CreateProjectCmd{WorkspaceID: ws, Code: "ROOM-1", Name: "房间项目", AnchorStartDate: "2026-03-02", AnchorStartHalf: "AM", StartImmediately: true})
	if err != nil {
		t.Fatal(err)
	}
	d, err := svc.CreateTask(ctx, rc, project.CreateTaskCmd{ProjectID: prj.ID, Title: "房间任务"})
	if err != nil {
		t.Fatal(err)
	}
	take()

	coord := NewCoordinator(svc, nil, nil)
	room, err := coord.getOrCreateRoom(ctx, tnt, ws, prj.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer room.stop()
	sender := &clientConn{rc: rc, sendTextCh: make(chan []byte, 16), closed: make(chan struct{})}

	room.handleAuthoritativeCmd(sender, map[string]any{"reqId": "r1", "op": "task.status_change", "taskId": d.CreatedID, "status": project.StatusInProgress, "progressPct": float64(30)})
	evs := take()
	if len(evs) != 1 || evs[0].Type != events.TaskStatusChanged || evs[0].TargetID != d.CreatedID || evs[0].ActorID != usr {
		t.Fatalf("expected one task.status_changed from the room path, got %+v", evs)
	}
	if ch := evs[0].Changes[events.TaskFieldStatus]; ch.Before != project.StatusTodo || ch.After != project.StatusInProgress {
		t.Fatalf("unexpected status change %+v", evs[0].Changes)
	}

	room.handleAuthoritativeCmd(sender, map[string]any{"reqId": "r2", "op": "collab.undo"})
	evs = take()
	if len(evs) != 1 || evs[0].Type != events.TaskStatusChanged || evs[0].Changes[events.TaskFieldStatus].After != project.StatusTodo {
		t.Fatalf("expected undo to publish the reverting status change, got %+v", evs)
	}
}

func TestRoomWelcomeAndPermUpdatedCarryMyRole(t *testing.T) {
	ctx := context.Background()
	bundle, err := db.Open(ctx, db.Config{Driver: "sqlite", FilePath: filepath.Join(t.TempDir(), "perm.db"), AutoMigrate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = bundle.Close() }()

	tnt, usr, ws := id.MustNew(id.PrefixTenant), id.MustNew(id.PrefixUser), id.MustNew(id.PrefixWorkspace)
	now := time.Now().UnixMilli()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO phg_tenants (id, tenant_id, slug, name, plan_tier, status, created_at_ms, updated_at_ms) VALUES (?, ?, 'perm-t', 'T', 'ce', 'active', ?, ?)`, []any{tnt, tnt, now, now}},
		{`INSERT INTO phg_users (id, tenant_id, email, display_name, created_at_ms, updated_at_ms) VALUES (?, ?, 'p@acme.cn', '权限成员', ?, ?)`, []any{usr, tnt, now, now}},
		{`INSERT INTO phg_workspaces (id, tenant_id, slug, name, is_default, created_by, created_at_ms, updated_at_ms) VALUES (?, ?, 'default', 'W', 1, ?, ?, ?)`, []any{ws, tnt, usr, now, now}},
		{`INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, created_at_ms, updated_at_ms) VALUES (?, ?, ?, 'owner', ?, ?)`, []any{ws, usr, tnt, now, now}},
	} {
		if _, err := bundle.ExecContext(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}

	svc := project.NewService(project.ServiceDeps{DB: bundle})
	rc := reqctx.RequestContext{TenantID: tnt, ActorID: usr, PrincipalType: reqctx.PrincipalUserJWT}
	prj, err := svc.CreateProject(ctx, rc, project.CreateProjectCmd{
		WorkspaceID:      ws,
		Code:             "PERM-1",
		Name:             "权限项目",
		AnchorStartDate:  "2026-03-02",
		AnchorStartHalf:  "AM",
		StartImmediately: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	prjB, err := svc.CreateProject(ctx, rc, project.CreateProjectCmd{
		WorkspaceID:      ws,
		Code:             "PERM-2",
		Name:             "权限项目二",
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
		coord.ServeWS(w, r, rc, ws, q.Get("role"), "权限成员", 0, q.Get("project"))
	}))
	defer ts.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "?role=commenter&project=" + prj.ID
	dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
		Subprotocols: []string{"phg.collab.v1"},
	})
	if err != nil {
		t.Fatalf("ws dial failed: %v", err)
	}
	defer func() { _ = conn.CloseNow() }()

	_, rawWelcome, err := conn.Read(dialCtx)
	if err != nil {
		t.Fatalf("read welcome: %v", err)
	}
	var welcome map[string]any
	if err := json.Unmarshal(rawWelcome, &welcome); err != nil {
		t.Fatalf("unmarshal welcome: %v", err)
	}
	if welcome["t"] != "room.welcome" || welcome["myRole"] != "commenter" || welcome["canWrite"] != false {
		t.Fatalf("expected commenter room.welcome with canWrite=false, got %+v", welcome)
	}

	// Promote commenter -> manager live
	if err := coord.UpdateUserProjectPermission(ctx, tnt, prj.ID, usr, "manager"); err != nil {
		t.Fatalf("UpdateUserProjectPermission(manager): %v", err)
	}
	_, rawPerm1, err := conn.Read(dialCtx)
	if err != nil {
		t.Fatalf("read perm_updated manager: %v", err)
	}
	var perm1 map[string]any
	_ = json.Unmarshal(rawPerm1, &perm1)
	if perm1["t"] != "session.perm_updated" || perm1["myRole"] != "manager" || perm1["canWrite"] != true {
		t.Fatalf("expected manager session.perm_updated canWrite=true, got %+v", perm1)
	}

	// Demote manager -> commenter live
	if err := coord.UpdateUserProjectPermission(ctx, tnt, prj.ID, usr, "commenter"); err != nil {
		t.Fatalf("UpdateUserProjectPermission(commenter): %v", err)
	}
	_, rawPerm2, err := conn.Read(dialCtx)
	if err != nil {
		t.Fatalf("read perm_updated commenter: %v", err)
	}
	var perm2 map[string]any
	_ = json.Unmarshal(rawPerm2, &perm2)
	if perm2["t"] != "session.perm_updated" || perm2["myRole"] != "commenter" || perm2["canWrite"] != false {
		t.Fatalf("expected commenter session.perm_updated canWrite=false, got %+v", perm2)
	}

	// Project-scoped changes on A must not reach the same user's session in project B.
	connB, _, err := websocket.Dial(dialCtx, "ws"+strings.TrimPrefix(ts.URL, "http")+"?role=editor&project="+prjB.ID, &websocket.DialOptions{
		Subprotocols: []string{"phg.collab.v1"},
	})
	if err != nil {
		t.Fatalf("ws dial B failed: %v", err)
	}
	defer func() { _ = connB.CloseNow() }()
	if _, _, err := connB.Read(dialCtx); err != nil {
		t.Fatalf("read welcome B: %v", err)
	}

	if err := coord.UpdateUserProjectPermission(ctx, tnt, prj.ID, usr, "viewer"); err != nil {
		t.Fatalf("UpdateUserProjectPermission(viewer): %v", err)
	}
	_, rawPerm3, err := conn.Read(dialCtx)
	if err != nil {
		t.Fatalf("read perm_updated viewer: %v", err)
	}
	var perm3 map[string]any
	_ = json.Unmarshal(rawPerm3, &perm3)
	if perm3["t"] != "session.perm_updated" || perm3["myRole"] != "viewer" || perm3["canWrite"] != false {
		t.Fatalf("expected viewer session.perm_updated canWrite=false, got %+v", perm3)
	}

	if err := coord.RevokeActorInProject(ctx, tnt, prj.ID, usr, "PROJECT_MEMBER_REMOVED"); err != nil {
		t.Fatalf("RevokeActorInProject: %v", err)
	}
	if _, _, err := conn.Read(dialCtx); websocket.CloseStatus(err) != websocket.StatusCode(4403) {
		t.Fatalf("expected project A session closed with 4403, got %v", err)
	}

	// B is still open and its first frame is B's own update: nothing from A's changes leaked into it.
	if err := coord.UpdateUserProjectPermission(ctx, tnt, prjB.ID, usr, "manager"); err != nil {
		t.Fatalf("UpdateUserProjectPermission(B manager): %v", err)
	}
	_, rawB, err := connB.Read(dialCtx)
	if err != nil {
		t.Fatalf("project B session must survive project A revocation: %v", err)
	}
	var permB map[string]any
	_ = json.Unmarshal(rawB, &permB)
	if permB["t"] != "session.perm_updated" || permB["myRole"] != "manager" || permB["canWrite"] != true {
		t.Fatalf("expected B's first frame to be its own manager update, got %+v", permB)
	}
}

// A server-initiated close waits for the peer's close reply; a revoked client that stopped reading must not
// stall the room loop, so other sessions in the same room keep receiving frames immediately.
func TestRevokingNonReadingClientDoesNotStallRoom(t *testing.T) {
	ctx := context.Background()
	bundle, err := db.Open(ctx, db.Config{Driver: "sqlite", FilePath: filepath.Join(t.TempDir(), "stall.db"), AutoMigrate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = bundle.Close() }()

	tnt, usr, ws := id.MustNew(id.PrefixTenant), id.MustNew(id.PrefixUser), id.MustNew(id.PrefixWorkspace)
	now := time.Now().UnixMilli()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO phg_tenants (id, tenant_id, slug, name, plan_tier, status, created_at_ms, updated_at_ms) VALUES (?, ?, 'stall-t', 'T', 'ce', 'active', ?, ?)`, []any{tnt, tnt, now, now}},
		{`INSERT INTO phg_users (id, tenant_id, email, display_name, created_at_ms, updated_at_ms) VALUES (?, ?, 's@acme.cn', '房主', ?, ?)`, []any{usr, tnt, now, now}},
		{`INSERT INTO phg_workspaces (id, tenant_id, slug, name, is_default, created_by, created_at_ms, updated_at_ms) VALUES (?, ?, 'default', 'W', 1, ?, ?, ?)`, []any{ws, tnt, usr, now, now}},
		{`INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, created_at_ms, updated_at_ms) VALUES (?, ?, ?, 'owner', ?, ?)`, []any{ws, usr, tnt, now, now}},
	} {
		if _, err := bundle.ExecContext(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	svc := project.NewService(project.ServiceDeps{DB: bundle})
	prj, err := svc.CreateProject(ctx, reqctx.RequestContext{TenantID: tnt, ActorID: usr, PrincipalType: reqctx.PrincipalUserJWT}, project.CreateProjectCmd{
		WorkspaceID:      ws,
		Code:             "STALL-1",
		Name:             "卡顿项目",
		AnchorStartDate:  "2026-03-02",
		AnchorStartHalf:  "AM",
		StartImmediately: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	coord := NewCoordinator(svc, nil, nil)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rc := reqctx.RequestContext{TenantID: tnt, ActorID: r.URL.Query().Get("actor"), PrincipalType: reqctx.PrincipalUserJWT}
		coord.ServeWS(w, r, rc, ws, "viewer", "成员", 0, prj.ID)
	}))
	defer ts.Close()

	dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	dial := func(actor string) *websocket.Conn {
		conn, _, err := websocket.Dial(dialCtx, "ws"+strings.TrimPrefix(ts.URL, "http")+"?actor="+actor, &websocket.DialOptions{
			Subprotocols: []string{"phg.collab.v1"},
		})
		if err != nil {
			t.Fatalf("dial %s: %v", actor, err)
		}
		t.Cleanup(func() { _ = conn.CloseNow() })
		if _, _, err := conn.Read(dialCtx); err != nil {
			t.Fatalf("read welcome %s: %v", actor, err)
		}
		return conn
	}
	stuck := dial("usr_stuck")
	healthy := dial("usr_healthy")

	// The stuck client does not read, so it never answers the close handshake.
	if err := coord.RevokeActorInProject(ctx, tnt, prj.ID, "usr_stuck", "PROJECT_MEMBER_REMOVED"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	coord.BroadcastExternalMutation(tnt, prj.ID, "test.op", 7)
	readCtx, readCancel := context.WithTimeout(ctx, time.Second)
	defer readCancel()
	_, raw, err := healthy.Read(readCtx)
	if err != nil {
		t.Fatalf("healthy session stalled behind the revoked non-reading client: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("healthy session delayed %v by the revoked client's close handshake", elapsed)
	}
	var frame map[string]any
	_ = json.Unmarshal(raw, &frame)
	if frame["t"] != "room.resync_required" {
		t.Fatalf("expected room.resync_required, got %+v", frame)
	}

	// The revoked client still gets the close (and nothing else) once it reads.
	if _, _, err := stuck.Read(dialCtx); websocket.CloseStatus(err) != websocket.StatusCode(4403) {
		t.Fatalf("expected revoked session closed with 4403, got %v", err)
	}
}
