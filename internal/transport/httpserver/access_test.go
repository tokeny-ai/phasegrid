package httpserver_test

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
	"github.com/tokeny-ai/phasegrid/internal/service/ai"
	"github.com/tokeny-ai/phasegrid/internal/service/auth"
	"github.com/tokeny-ai/phasegrid/internal/service/collab"
	"github.com/tokeny-ai/phasegrid/internal/service/export"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
	"github.com/tokeny-ai/phasegrid/internal/service/portal"
	"github.com/tokeny-ai/phasegrid/internal/transport/httpserver"
)

type accessHTTPStack struct {
	ts       *httptest.Server
	dbBundle *db.DBBundle
	authSvc  *auth.Service
	prjSvc   project.Service
	bus      *events.Bus
	cleanup  func()
}

func newAccessHTTPStack(t *testing.T) *accessHTTPStack {
	t.Helper()
	tmpDir := t.TempDir()
	ctx := context.Background()

	dbBundle, err := db.Open(ctx, db.Config{
		Driver:      "sqlite",
		FilePath:    filepath.Join(tmpDir, "access_http.db"),
		AutoMigrate: true,
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}

	idGen := id.NewGenerator()
	bus := events.NewBus()
	govSvc := governance.NewService(governance.ServiceConfig{
		DB:        dbBundle,
		Mode:      "local",
		Version:   "v1.2.0-test",
		BackupDir: filepath.Join(tmpDir, "backups"),
	})
	secret := []byte("0123456789abcdef0123456789abcdef_access_http_secret")
	authSvc, err := auth.NewService(auth.Config{
		DB:              dbBundle,
		IDGen:           idGen,
		Quota:           govSvc.Quota,
		Audit:           govSvc.Audit,
		Mode:            "local",
		Demo:            false,
		AutoLoginUnsafe: false,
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
		Events:        bus,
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

	return &accessHTTPStack{
		ts:       ts,
		dbBundle: dbBundle,
		authSvc:  authSvc,
		prjSvc:   prjSvc,
		bus:      bus,
		cleanup: func() {
			ts.Close()
			_ = dbBundle.Close()
		},
	}
}

func TestAccessEndpointsLifecycleVisibilityWSRevocationAndFiltering(t *testing.T) {
	st := newAccessHTTPStack(t)
	defer st.cleanup()

	var evMu sync.Mutex
	var captured []string
	st.bus.Subscribe(func(_ context.Context, ev events.Event) {
		evMu.Lock()
		captured = append(captured, ev.Type)
		evMu.Unlock()
	})

	// 1. Register owner & invite admin, member, viewer.
	code, regEnv, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/register", "", map[string]any{
		"email":         "boss@access.test",
		"password":      "StrongPass123!",
		"displayName":   "陈总",
		"workspaceName": "权限验证空间",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("register owner failed: %d %+v", code, regEnv)
	}
	regData := regEnv["data"].(map[string]any)
	ownerToken := regData["accessToken"].(string)
	wsID := regData["defaultWorkspace"].(map[string]any)["id"].(string)

	inviteAndLogin := func(email, name, role string) (userID, token string) {
		c, invEnv, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/members/invite", ownerToken, map[string]any{
			"email":       email,
			"displayName": name,
			"role":        role,
		}, nil)
		if c != http.StatusCreated {
			t.Fatalf("invite %s failed: %d %+v", email, c, invEnv)
		}
		invData := invEnv["data"].(map[string]any)
		uid := invData["id"].(string)
		tmpPw := invData["temporaryPassword"].(string)

		c2, loginEnv, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/login", "", map[string]any{
			"email":    email,
			"password": tmpPw,
		}, nil)
		if c2 != http.StatusOK {
			t.Fatalf("login %s failed: %d %+v", email, c2, loginEnv)
		}
		tok := loginEnv["data"].(map[string]any)["accessToken"].(string)
		return uid, tok
	}

	_, adminToken := inviteAndLogin("adm@access.test", "林管", "admin")
	memberID, memberToken := inviteAndLogin("mem@access.test", "周工", "member")
	viewerID, viewerToken := inviteAndLogin("vw@access.test", "吴看", "viewer")

	// 2. Create two projects: prjA (will become private) and prjB (stays workspace-visible).
	createProject := func(codeStr, name string) string {
		c, env, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/projects", ownerToken, map[string]any{
			"code":             codeStr,
			"name":             name,
			"anchorStartDate":  "2026-04-06",
			"anchorStartHalf":  "AM",
			"startImmediately": true,
		}, nil)
		if c != http.StatusCreated {
			t.Fatalf("create project %s failed: %d %+v", codeStr, c, env)
		}
		return env["data"].(map[string]any)["project"].(map[string]any)["id"].(string)
	}
	prjA := createProject("ACC-PRIV", "私密战略项目")
	prjB := createProject("ACC-PUB", "常规公开项目")

	// Create a task assigned to member in prjA.
	code, tEnv, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjA+"/tasks", ownerToken, map[string]any{
		"title":            "私密核心任务",
		"assigneeId":       memberID,
		"durationHalfDays": 4,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create task in prjA failed: %d %+v", code, tEnv)
	}

	// 3. GET /access returns default workspace visibility, canManage=true for owner, canManage=false for member.
	code, accEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjA+"/access", ownerToken, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /access owner failed: %d %+v", code, accEnv)
	}
	accData := accEnv["data"].(map[string]any)
	if accData["visibility"] != "workspace" || accData["canManage"] != true || accData["effectiveRole"] != "owner" {
		t.Fatalf("unexpected GET /access owner payload: %+v", accData)
	}

	code, mAccEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjA+"/access", memberToken, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /access member failed: %d", code)
	}
	if mAccEnv["data"].(map[string]any)["canManage"] != false {
		t.Fatalf("member should have canManage=false")
	}

	// Member cannot mutate visibility (403).
	code, _, _, _ = doJSON(t, http.MethodPut, st.ts.URL+"/api/v1/projects/"+prjA+"/access/visibility", memberToken, map[string]any{
		"visibility": "private",
	}, nil)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 for member PUT visibility, got %d", code)
	}

	// 4. Open a live WebSocket connection as member on prjA, then switch prjA to private -> member WS is kicked!
	wsURL := "ws" + strings.TrimPrefix(st.ts.URL, "http") + "/ws/v1/projects/" + prjA
	dialCtx, dialCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dialCancel()
	wsConn, _, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
		Subprotocols: []string{"phg.collab.v1", "phg.auth." + memberToken},
	})
	if err != nil {
		t.Fatalf("member WS dial failed: %v", err)
	}
	defer func() { _ = wsConn.CloseNow() }()
	// Drain initial room.welcome frame.
	if _, _, err := wsConn.Read(dialCtx); err != nil {
		t.Fatalf("read initial welcome: %v", err)
	}

	code, visEnv, _, _ := doJSON(t, http.MethodPut, st.ts.URL+"/api/v1/projects/"+prjA+"/access/visibility", ownerToken, map[string]any{
		"visibility": "private",
	}, nil)
	if code != http.StatusOK || visEnv["data"].(map[string]any)["visibility"] != "private" {
		t.Fatalf("PUT visibility private failed: %d %+v", code, visEnv)
	}

	// Expect WS connection to close with 4403 immediately!
	readCtx, readCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer readCancel()
	_, _, readErr := wsConn.Read(readCtx)
	if readErr == nil {
		t.Fatalf("expected member WS connection to be revoked after switching project to private")
	}
	if status := websocket.CloseStatus(readErr); status != websocket.StatusCode(4403) {
		t.Fatalf("expected close code 4403, got %d (err=%v)", status, readErr)
	}

	// 5. Verify HTTP 404 for member on private prjA, HTTP 200 for workspace admin, and HTTP list/my-tasks filtering!
	code, _, _, _ = doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjA, memberToken, nil, nil)
	if code != http.StatusNotFound {
		t.Fatalf("expected 404 for member GET private project, got %d", code)
	}
	code, _, _, _ = doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjA, adminToken, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("expected 200 for workspace admin GET private project, got %d", code)
	}

	code, listEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/projects", memberToken, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("member list projects failed: %d", code)
	}
	prjs := listEnv["data"].(map[string]any)["projects"].([]any)
	if len(prjs) != 1 || prjs[0].(map[string]any)["id"] != prjB {
		t.Fatalf("member should only see prjB in HTTP project list, got %+v", prjs)
	}

	code, myTasksEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/my-tasks?scope=mine", memberToken, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("member my-tasks failed: %d", code)
	}
	if tasks := myTasksEnv["data"].(map[string]any)["tasks"].([]any); len(tasks) != 0 {
		t.Fatalf("member my-tasks must hide tasks in private prjA, got %+v", tasks)
	}

	// 6. POST /members adds viewer as project manager (201) & member as editor (201).
	code, addEnv, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjA+"/access/members", ownerToken, map[string]any{
		"userId": viewerID,
		"role":   "manager",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("POST /access/members viewer->manager failed: %d %+v", code, addEnv)
	}
	code, _, _, _ = doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjA+"/access/members", viewerToken, map[string]any{
		"userId": memberID,
		"role":   "editor",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("elevated manager should be able to add member->editor: %d", code)
	}

	// Verify email is returned for manager (canManage=true), omitted for editor (canManage=false).
	code, mgrAcc, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjA+"/access", viewerToken, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /access as manager failed: %d", code)
	}
	mgrMembers := mgrAcc["data"].(map[string]any)["members"].([]any)
	if len(mgrMembers) != 2 {
		t.Fatalf("expected 2 project members, got %d", len(mgrMembers))
	}
	if email, _ := mgrMembers[0].(map[string]any)["email"].(string); email == "" {
		t.Fatalf("expected email visible to project manager")
	}

	code, edAcc, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjA+"/access", memberToken, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /access as editor failed: %d", code)
	}
	edMembers := edAcc["data"].(map[string]any)["members"].([]any)
	if email, _ := edMembers[0].(map[string]any)["email"].(string); email != "" {
		t.Fatalf("email PII must be omitted for non-manager callers, got %q", email)
	}

	// 7. Reconnect member over WS as editor, then PATCH member -> viewer and verify session.perm_updated canWrite=false!
	wsConn2, _, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
		Subprotocols: []string{"phg.collab.v1", "phg.auth." + memberToken},
	})
	if err != nil {
		t.Fatalf("member WS dial as editor failed: %v", err)
	}
	defer func() { _ = wsConn2.CloseNow() }()
	if _, _, err := wsConn2.Read(dialCtx); err != nil {
		t.Fatalf("read welcome 2: %v", err)
	}

	code, patchEnv, _, _ := doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+prjA+"/access/members/"+memberID, viewerToken, map[string]any{
		"role": "viewer",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("PATCH member->viewer failed: %d %+v", code, patchEnv)
	}

	permCtx, permCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer permCancel()
	_, rawMsg, err := wsConn2.Read(permCtx)
	if err != nil {
		t.Fatalf("expected session.perm_updated frame on downgrade: %v", err)
	}
	var permFrame map[string]any
	_ = json.Unmarshal(rawMsg, &permFrame)
	if permFrame["t"] != "session.perm_updated" || permFrame["canWrite"] != false {
		t.Fatalf("expected session.perm_updated canWrite=false, got %+v", permFrame)
	}

	// Demoted member gets 403 on task creation!
	code, _, _, _ = doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjA+"/tasks", memberToken, map[string]any{
		"title":            "降权后越权建任务",
		"durationHalfDays": 2,
	}, nil)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 for demoted viewer POST task, got %d", code)
	}

	// 8. DELETE /members/{memberId} removes override -> 404 again on private project.
	code, delEnv, _, _ := doJSON(t, http.MethodDelete, st.ts.URL+"/api/v1/projects/"+prjA+"/access/members/"+memberID, viewerToken, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("DELETE member failed: %d %+v", code, delEnv)
	}
	code, _, _, _ = doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjA, memberToken, nil, nil)
	if code != http.StatusNotFound {
		t.Fatalf("expected 404 after removing member from private project, got %d", code)
	}

	// Verify all three domain event types fired through the bus!
	drainCtx, drainCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer drainCancel()
	if err := st.bus.Drain(drainCtx); err != nil {
		t.Fatalf("drain bus: %v", err)
	}
	evMu.Lock()
	defer evMu.Unlock()
	seen := make(map[string]bool)
	for _, tp := range captured {
		seen[tp] = true
	}
	for _, want := range []string{events.ProjectVisibilityChanged, events.ProjectMemberAdded, events.ProjectMemberRemoved} {
		if !seen[want] {
			t.Fatalf("expected event %s to be published, captured=%v", want, captured)
		}
	}
}
