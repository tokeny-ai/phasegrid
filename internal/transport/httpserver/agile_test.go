package httpserver_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/service/auth"
	"github.com/tokeny-ai/phasegrid/internal/service/collab"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
	"github.com/tokeny-ai/phasegrid/internal/transport/httpserver"
)

type agileHTTPStack struct {
	srv      *httpserver.Server
	ts       *httptest.Server
	bus      *events.Bus
	dbBundle *db.DBBundle
	cleanup  func()
}

func newAgileHTTPStack(t *testing.T) *agileHTTPStack {
	t.Helper()
	tmpDir := t.TempDir()
	ctx := context.Background()

	bundle, err := db.Open(ctx, db.Config{
		Driver:      "sqlite",
		FilePath:    filepath.Join(tmpDir, "agile_http.db"),
		AutoMigrate: true,
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	idGen := id.NewGenerator()
	bus := events.NewBus()
	govSvc := governance.NewService(governance.ServiceConfig{
		DB:                 bundle,
		Mode:               "local",
		Version:            "v1.2.0-test",
		BackupDir:          filepath.Join(tmpDir, "backups"),
		MaxRetainedBackups: 3,
	})
	secret := []byte("0123456789abcdef0123456789abcdef_phasegrid_agile_http_secret")
	authSvc, err := auth.NewService(auth.Config{
		DB:              bundle,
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
	prjSvc := project.NewService(project.ServiceDeps{
		DB:              bundle,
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

	srv := httpserver.New(httpserver.Deps{
		Auth:       authSvc,
		Project:    prjSvc,
		Collab:     collabCoord,
		Governance: govSvc,
		DB:         bundle,
		Events:     bus,
	})
	ts := httptest.NewServer(srv.Handler())
	return &agileHTTPStack{
		srv:      srv,
		ts:       ts,
		bus:      bus,
		dbBundle: bundle,
		cleanup: func() {
			ts.Close()
			_ = bundle.Close()
		},
	}
}

func TestAgileEndToEndHTTPWorkflowAndRBAC(t *testing.T) {
	st := newAgileHTTPStack(t)
	defer st.cleanup()

	var mu sync.Mutex
	var captured []events.Event
	unsub := st.bus.Subscribe(func(_ context.Context, ev events.Event) {
		mu.Lock()
		captured = append(captured, ev)
		mu.Unlock()
	})
	defer unsub()

	// 1. Discover default workspace & seeded demo project.
	code, meEnv, rawMe, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/auth/me", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /auth/me failed: %d %s", code, string(rawMe))
	}
	meData := meEnv["data"].(map[string]any)
	wsID := meData["workspaces"].([]any)[0].(map[string]any)["id"].(string)

	code, prjEnv, rawPrj, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/projects", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /projects failed: %d %s", code, string(rawPrj))
	}
	projects := prjEnv["data"].(map[string]any)["projects"].([]any)
	if len(projects) == 0 {
		t.Fatalf("expected seeded demo project")
	}
	projectID := projects[0].(map[string]any)["id"].(string)

	// 2. Invite a viewer to verify RBAC enforcement (can read, forbidden from mutating sprints).
	code, invEnv, rawInv, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/members/invite", "", map[string]any{
		"email":       "agile-viewer@example.com",
		"displayName": "只读成员",
		"role":        "viewer",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("invite viewer failed: %d %s", code, string(rawInv))
	}
	viewerPwd := invEnv["data"].(map[string]any)["temporaryPassword"].(string)
	code, loginEnv, rawLogin, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/login", "", map[string]any{
		"email":    "agile-viewer@example.com",
		"password": viewerPwd,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("viewer login failed: %d %s", code, string(rawLogin))
	}
	viewerToken := loginEnv["data"].(map[string]any)["accessToken"].(string)

	// Viewer cannot create sprint (403).
	code, _, _, _ = doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+projectID+"/sprints", viewerToken, map[string]any{
		"name":      "Unauthorized Sprint",
		"startDate": "2026-06-01",
		"endDate":   "2026-06-14",
	}, nil)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 for viewer creating sprint, got %d", code)
	}

	// 3. Create two leaf tasks via core task API (one requirement, one bug) so we have deterministic tasks.
	code, t1Env, rawT1, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+projectID+"/tasks", "", map[string]any{
		"title":    "敏捷看板筛选功能",
		"itemType": "requirement",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create task1 failed: %d %s", code, string(rawT1))
	}
	task1ID := t1Env["data"].(map[string]any)["createdId"].(string)

	code, t2Env, rawT2, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+projectID+"/tasks", "", map[string]any{
		"title":    "导出弹窗闪烁缺陷",
		"itemType": "bug",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create task2 bug failed: %d %s", code, string(rawT2))
	}
	task2ID := t2Env["data"].(map[string]any)["createdId"].(string)

	// 4. Create Sprint 1 & Sprint 2, update Sprint 1, verify list & viewer read access.
	today := time.Now().UTC().Add(8 * time.Hour)
	startStr := today.Format("2006-01-02")
	endStr := today.AddDate(0, 0, 7).Format("2006-01-02")
	nextStart := today.AddDate(0, 0, 8).Format("2006-01-02")
	nextEnd := today.AddDate(0, 0, 14).Format("2006-01-02")

	code, sp1Env, rawSp1, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+projectID+"/sprints", "", map[string]any{
		"name":           "Sprint 1",
		"goal":           "交付敏捷模块",
		"startDate":      startStr,
		"endDate":        endStr,
		"capacityPoints": 20,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("POST /sprints failed: %d %s", code, string(rawSp1))
	}
	sp1ID := sp1Env["data"].(map[string]any)["sprint"].(map[string]any)["id"].(string)

	code, sp2Env, rawSp2, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+projectID+"/sprints", "", map[string]any{
		"name":           "Sprint 2",
		"goal":           "遗留缺陷清理",
		"startDate":      nextStart,
		"endDate":        nextEnd,
		"capacityPoints": 15,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("POST /sprints sp2 failed: %d %s", code, string(rawSp2))
	}
	sp2ID := sp2Env["data"].(map[string]any)["sprint"].(map[string]any)["id"].(string)

	code, _, rawPatchSp, _ := doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+projectID+"/sprints/"+sp1ID, "", map[string]any{
		"capacityPoints": 24,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("PATCH /sprints/{id} failed: %d %s", code, string(rawPatchSp))
	}

	// Viewer CAN read sprints & board.
	code, listEnv, rawList, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+projectID+"/sprints", viewerToken, nil, nil)
	if code != http.StatusOK || len(listEnv["data"].(map[string]any)["sprints"].([]any)) != 2 {
		t.Fatalf("viewer GET /sprints failed: %d %s", code, string(rawList))
	}

	// 5. Add task1 to Sprint 1 via PUT /items/{taskId}, and assign task2 bug + bug fields via PUT /tasks/{taskId}/agile-meta.
	code, itemEnv, rawItem, _ := doJSON(t, http.MethodPut, st.ts.URL+"/api/v1/projects/"+projectID+"/sprints/"+sp1ID+"/items/"+task1ID, "", map[string]any{
		"storyPoints": 8,
	}, nil)
	if code != http.StatusOK || int(itemEnv["data"].(map[string]any)["item"].(map[string]any)["storyPoints"].(float64)) != 8 {
		t.Fatalf("PUT /items/{taskId} failed: %d %s", code, string(rawItem))
	}

	code, metaEnv, rawMeta, _ := doJSON(t, http.MethodPut, st.ts.URL+"/api/v1/projects/"+projectID+"/tasks/"+task2ID+"/agile-meta", "", map[string]any{
		"sprintId":        sp1ID,
		"storyPoints":     5,
		"bugSeverity":     "critical",
		"bugFoundVersion": "v1.2.0",
		"bugReproSteps":   "点击导出按钮即可复现",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("PUT /tasks/{taskId}/agile-meta failed: %d %s", code, string(rawMeta))
	}
	metaData := metaEnv["data"].(map[string]any)
	if metaData["sprintId"] != sp1ID || metaData["bugSeverity"] != "critical" {
		t.Fatalf("unexpected agile-meta response: %+v", metaData)
	}

	// Viewer can GET agile-meta, forbidden from PUT agile-meta.
	code, _, _, _ = doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+projectID+"/tasks/"+task2ID+"/agile-meta", viewerToken, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("viewer GET agile-meta expected 200, got %d", code)
	}
	code, _, _, _ = doJSON(t, http.MethodPut, st.ts.URL+"/api/v1/projects/"+projectID+"/tasks/"+task2ID+"/agile-meta", viewerToken, map[string]any{
		"storyPoints": 3,
	}, nil)
	if code != http.StatusForbidden {
		t.Fatalf("viewer PUT agile-meta expected 403, got %d", code)
	}

	// 6. Start Sprint 1; starting Sprint 2 concurrently must return 409.
	code, _, rawStart, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+projectID+"/sprints/"+sp1ID+"/start", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("POST /start sp1 failed: %d %s", code, string(rawStart))
	}
	code, _, _, _ = doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+projectID+"/sprints/"+sp2ID+"/start", "", nil, nil)
	if code != http.StatusConflict {
		t.Fatalf("expected 409 starting second active sprint, got %d", code)
	}

	// 7. Complete task1 via core PATCH /tasks/{taskId} -> verify board & burndown reflect live progress!
	code, _, rawDone, _ := doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+projectID+"/tasks/"+task1ID, "", map[string]any{
		"status": "done",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("PATCH task1 -> done failed: %d %s", code, string(rawDone))
	}

	code, boardEnv, rawBoard, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+projectID+"/sprints/board?sprintId="+sp1ID, "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /sprints/board failed: %d %s", code, string(rawBoard))
	}
	boardData := boardEnv["data"].(map[string]any)
	if boardData["activeSprintId"] != sp1ID || len(boardData["selectedItems"].([]any)) != 2 {
		t.Fatalf("unexpected board data: %+v", boardData)
	}

	code, bdEnv, rawBd, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+projectID+"/sprints/"+sp1ID+"/burndown", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /burndown failed: %d %s", code, string(rawBd))
	}
	bdData := bdEnv["data"].(map[string]any)
	if int(bdData["initialPoints"].(float64)) != 13 || int(bdData["currentPoints"].(float64)) != 5 {
		t.Fatalf("expected burndown initial=13 current=5, got %+v", bdData)
	}

	// Verify background job StartBackground runs agile.sprint_snapshot and updates phg_sprint_snapshots.
	bgCtx, bgCancel := context.WithCancel(context.Background())
	st.srv.StartBackground(bgCtx)
	time.Sleep(120 * time.Millisecond)
	bgCancel()

	var snapRem int
	if err := st.dbBundle.QueryRowContext(context.Background(),
		`SELECT remaining_points FROM phg_sprint_snapshots WHERE sprint_id = ? AND snapshot_date = ?`,
		sp1ID, startStr).Scan(&snapRem); err != nil {
		t.Fatalf("expected snapshot row written by start/background job: %v", err)
	}
	if snapRem != 5 {
		t.Fatalf("expected background job snapshot remaining_points=5, got %d", snapRem)
	}

	// 8. Close Sprint 1 rolling unfinished task2 into Sprint 2 -> verify velocity & events!
	code, closeEnv, rawClose, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+projectID+"/sprints/"+sp1ID+"/close", "", map[string]any{
		"unfinishedAction": "next_sprint",
		"nextSprintId":     sp2ID,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("POST /close failed: %d %s", code, string(rawClose))
	}
	closeData := closeEnv["data"].(map[string]any)
	if int(closeData["movedCount"].(float64)) != 1 {
		t.Fatalf("expected movedCount=1, got %+v", closeData)
	}

	// Remove task2 from Sprint 2, then delete planning Sprint 2.
	code, _, rawDelItem, _ := doJSON(t, http.MethodDelete, st.ts.URL+"/api/v1/projects/"+projectID+"/sprints/"+sp2ID+"/items/"+task2ID, "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("DELETE /items/{taskId} failed: %d %s", code, string(rawDelItem))
	}
	code, _, rawDelSp, _ := doJSON(t, http.MethodDelete, st.ts.URL+"/api/v1/projects/"+projectID+"/sprints/"+sp2ID, "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("DELETE planning sprint failed: %d %s", code, string(rawDelSp))
	}

	// Velocity endpoint reflects closed Sprint 1 (committed=13, completed=8, avg=8.0).
	code, velEnv, rawVel, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+projectID+"/sprints/velocity", viewerToken, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /velocity failed: %d %s", code, string(rawVel))
	}
	velData := velEnv["data"].(map[string]any)
	if int(velData["closedSprintCount"].(float64)) != 1 || velData["averagePoints"].(float64) != 8.0 {
		t.Fatalf("unexpected velocity data: %+v", velData)
	}

	// Verify domain events delivered.
	_ = st.bus.Drain(context.Background())
	mu.Lock()
	var sawStart, sawClose bool
	for _, ev := range captured {
		if ev.Type == events.SprintStarted && ev.TargetID == sp1ID {
			sawStart = true
		}
		if ev.Type == events.SprintClosed && ev.TargetID == sp1ID {
			sawClose = true
		}
	}
	mu.Unlock()
	if !sawStart || !sawClose {
		t.Fatalf("expected sprint.started and sprint.closed events, got start=%v close=%v", sawStart, sawClose)
	}
}
