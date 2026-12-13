package httpserver_test

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/service/auth"
	"github.com/tokeny-ai/phasegrid/internal/service/collab"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
	"github.com/tokeny-ai/phasegrid/internal/transport/httpserver"
)

type timesheetHTTPStack struct {
	ts       *httptest.Server
	bus      *events.Bus
	dbBundle *db.DBBundle
	cleanup  func()
}

func newTimesheetHTTPStack(t *testing.T) *timesheetHTTPStack {
	t.Helper()
	tmpDir := t.TempDir()
	ctx := context.Background()

	bundle, err := db.Open(ctx, db.Config{
		Driver:      "sqlite",
		FilePath:    filepath.Join(tmpDir, "timesheet_http.db"),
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
	secret := []byte("0123456789abcdef0123456789abcdef_phasegrid_ts_http_secret")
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
	return &timesheetHTTPStack{
		ts:       ts,
		bus:      bus,
		dbBundle: bundle,
		cleanup: func() {
			ts.Close()
			_ = bundle.Close()
		},
	}
}

func TestTimesheetEndToEndHTTPWorkflow(t *testing.T) {
	st := newTimesheetHTTPStack(t)
	defer st.cleanup()

	var mu sync.Mutex
	var captured []events.Event
	unsub := st.bus.Subscribe(func(_ context.Context, ev events.Event) {
		mu.Lock()
		captured = append(captured, ev)
		mu.Unlock()
	})
	defer unsub()

	// 1. Discover owner workspace, project, and leaf task via local loopback auto-login
	code, meEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/auth/me", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /auth/me failed: %d", code)
	}
	meData := meEnv["data"].(map[string]any)
	wsID := meData["workspaces"].([]any)[0].(map[string]any)["id"].(string)

	// 2. Invite a member into the workspace and log in as that member
	code, invEnv, rawInv, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/members/invite", "", map[string]any{
		"email":       "ts-member@example.com",
		"displayName": "工时测试成员",
		"role":        "member",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("invite member failed: %d %s", code, string(rawInv))
	}
	tempPwd := invEnv["data"].(map[string]any)["temporaryPassword"].(string)

	code, loginEnv, rawLogin, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/login", "", map[string]any{
		"email":    "ts-member@example.com",
		"password": tempPwd,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("member login failed: %d %s", code, string(rawLogin))
	}
	memberToken := loginEnv["data"].(map[string]any)["accessToken"].(string)

	// 3. A fresh member has no assigned, collaborating, or logged tasks, so the week lists none and the
	// grid's task picker searches the workspace instead.
	code, weekEnv, rawWeek, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/timesheets/week?weekStart=2026-05-04", memberToken, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /timesheets/week failed: %d %s", code, string(rawWeek))
	}
	if weekTasks := weekEnv["data"].(map[string]any)["tasks"].([]any); len(weekTasks) != 0 {
		t.Fatalf("expected no default tasks for a member without assignments, got %d", len(weekTasks))
	}
	code, searchEnv, rawSearch, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/timesheets/tasks?limit=3", memberToken, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /timesheets/tasks failed: %d %s", code, string(rawSearch))
	}
	tasks := searchEnv["data"].(map[string]any)["tasks"].([]any)
	if len(tasks) == 0 || len(tasks) > 3 {
		t.Fatalf("expected 1..3 demo tasks from task search, got %d", len(tasks))
	}
	firstTask := tasks[0].(map[string]any)
	taskID := firstTask["taskId"].(string)
	projectID := firstTask["projectId"].(string)
	code, byTitleEnv, rawByTitle, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/timesheets/tasks?q="+url.QueryEscape(firstTask["title"].(string)), memberToken, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /timesheets/tasks?q= failed: %d %s", code, string(rawByTitle))
	}
	foundByTitle := false
	for _, raw := range byTitleEnv["data"].(map[string]any)["tasks"].([]any) {
		foundByTitle = foundByTitle || raw.(map[string]any)["taskId"] == taskID
	}
	if !foundByTitle {
		t.Fatalf("task search by title %q did not return task %s", firstTask["title"], taskID)
	}
	code, _, _, _ = doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/timesheets/tasks?limit=abc", memberToken, nil, nil)
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 for a non-numeric limit, got %d", code)
	}

	// 4. Member logs project time + meeting time
	code, ent1Env, rawEnt1, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/timesheets/entries", memberToken, map[string]any{
		"projectId": projectID,
		"taskId":    taskID,
		"category":  "project",
		"workDate":  "2026-05-04",
		"minutes":   480,
		"note":      "核心模块开发",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("POST /timesheets/entries failed: %d %s", code, string(rawEnt1))
	}
	entry1ID := ent1Env["data"].(map[string]any)["entry"].(map[string]any)["id"].(string)

	code, _, rawEnt2, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/timesheets/entries", memberToken, map[string]any{
		"category": "meeting",
		"workDate": "2026-05-05",
		"minutes":  90,
		"note":     "=1+1 评审会",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("POST meeting entry failed: %d %s", code, string(rawEnt2))
	}

	// 5. Patch entry1 to 420 minutes
	code, patchEnv, rawPatch, _ := doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/workspaces/"+wsID+"/timesheets/entries/"+entry1ID, memberToken, map[string]any{
		"minutes": 420,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("PATCH entry failed: %d %s", code, string(rawPatch))
	}
	if int(patchEnv["data"].(map[string]any)["entry"].(map[string]any)["minutes"].(float64)) != 420 {
		t.Fatalf("expected updated minutes=420, got %+v", patchEnv)
	}

	// 6. Task-level timesheet endpoint returns loggedMinutes, plannedHours, overrun, entries
	code, taskTsEnv, rawTaskTs, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+projectID+"/tasks/"+taskID+"/timesheet", memberToken, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /tasks/{id}/timesheet failed: %d %s", code, string(rawTaskTs))
	}
	taskTsData := taskTsEnv["data"].(map[string]any)
	if int(taskTsData["loggedMinutes"].(float64)) != 420 {
		t.Fatalf("expected task loggedMinutes=420, got %+v", taskTsData)
	}
	if _, hasPlanned := taskTsData["plannedHours"]; !hasPlanned {
		t.Fatalf("expected plannedHours in task timesheet: %+v", taskTsData)
	}

	// 7. Member submits weekly period
	code, subEnv, rawSub, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/timesheets/periods/submit", memberToken, map[string]any{
		"weekStart": "2026-05-04",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("POST /periods/submit failed: %d %s", code, string(rawSub))
	}
	periodID := subEnv["data"].(map[string]any)["period"].(map[string]any)["id"].(string)

	// 8. Editing locked submitted entry must fail with 409
	code, _, _, _ = doJSON(t, http.MethodDelete, st.ts.URL+"/api/v1/workspaces/"+wsID+"/timesheets/entries/"+entry1ID, memberToken, nil, nil)
	if code != http.StatusConflict {
		t.Fatalf("expected 409 when deleting submitted entry, got %d", code)
	}

	// 9. Member cannot list team periods or approve
	code, _, _, _ = doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/timesheets/periods?status=submitted&scope=team", memberToken, nil, nil)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin member listing team periods, got %d", code)
	}
	code, _, _, _ = doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/timesheets/periods/"+periodID+"/review", memberToken, map[string]any{
		"decision": "approved",
	}, nil)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 for member approving period, got %d", code)
	}

	// 10. Workspace owner lists submitted team periods and approves
	code, teamEnv, rawTeam, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/timesheets/periods?status=submitted&scope=team", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("owner list team periods failed: %d %s", code, string(rawTeam))
	}
	if len(teamEnv["data"].(map[string]any)["periods"].([]any)) != 1 {
		t.Fatalf("expected 1 submitted period, got %+v", teamEnv)
	}

	code, revEnv, rawRev, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/timesheets/periods/"+periodID+"/review", "", map[string]any{
		"decision": "approved",
		"reason":   "工时核对通过",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("owner review period failed: %d %s", code, string(rawRev))
	}
	if revEnv["data"].(map[string]any)["period"].(map[string]any)["status"] != "approved" {
		t.Fatalf("expected approved status, got %+v", revEnv)
	}

	// 11. Summary endpoint
	code, sumEnv, rawSum, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/timesheets/summary?from=2026-05-01&to=2026-05-31&groupBy=project", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /timesheets/summary failed: %d %s", code, string(rawSum))
	}
	sumData := sumEnv["data"].(map[string]any)
	if int(sumData["loggedMinutes"].(float64)) != 510 {
		t.Fatalf("expected summary loggedMinutes=510, got %+v", sumData)
	}

	// 12. Export CSV & XLSX endpoints
	code, _, rawCSV, hdrCSV := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/timesheets/export?from=2026-05-01&to=2026-05-31&format=csv", "", nil, nil)
	if code != http.StatusOK || !strings.Contains(hdrCSV.Get("Content-Type"), "text/csv") {
		t.Fatalf("export csv failed: code=%d ct=%s", code, hdrCSV.Get("Content-Type"))
	}
	if !bytes.HasPrefix(rawCSV, []byte{0xEF, 0xBB, 0xBF}) || !strings.Contains(string(rawCSV), "'=1+1 评审会") {
		t.Fatalf("expected BOM and formula escaping in CSV export, got: %q", string(rawCSV))
	}

	code, _, rawXLSX, hdrXLSX := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/timesheets/export?from=2026-05-01&to=2026-05-31&format=xlsx", "", nil, nil)
	if code != http.StatusOK || !strings.Contains(hdrXLSX.Get("Content-Type"), "spreadsheetml.sheet") {
		t.Fatalf("export xlsx failed: code=%d ct=%s", code, hdrXLSX.Get("Content-Type"))
	}
	if _, err := zip.NewReader(bytes.NewReader(rawXLSX), int64(len(rawXLSX))); err != nil {
		t.Fatalf("exported xlsx is not valid zip archive: %v", err)
	}

	// Verify domain events emitted
	_ = st.bus.Drain(context.Background())
	mu.Lock()
	var sawSub, sawApp bool
	for _, ev := range captured {
		if ev.Type == events.TimesheetSubmitted {
			sawSub = true
		}
		if ev.Type == events.TimesheetApproved {
			sawApp = true
		}
	}
	mu.Unlock()
	if !sawSub || !sawApp {
		t.Fatalf("expected timesheet.submitted and timesheet.approved events, sawSub=%v sawApp=%v", sawSub, sawApp)
	}
}
