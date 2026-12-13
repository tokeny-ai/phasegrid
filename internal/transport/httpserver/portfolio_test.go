package httpserver_test

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/service/auth"
	"github.com/tokeny-ai/phasegrid/internal/service/collab"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
	"github.com/tokeny-ai/phasegrid/internal/transport/httpserver"
)

type portfolioHTTPStack struct {
	ts       *httptest.Server
	bus      *events.Bus
	dbBundle *db.DBBundle
	cleanup  func()
}

func newPortfolioHTTPStack(t *testing.T) *portfolioHTTPStack {
	t.Helper()
	tmpDir := t.TempDir()
	ctx := context.Background()

	bundle, err := db.Open(ctx, db.Config{
		Driver:      "sqlite",
		FilePath:    filepath.Join(tmpDir, "portfolio_http.db"),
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
	secret := []byte("0123456789abcdef0123456789abcdef_phasegrid_ptf_http_secret")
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
	return &portfolioHTTPStack{
		ts:       ts,
		bus:      bus,
		dbBundle: bundle,
		cleanup: func() {
			ts.Close()
			_ = bundle.Close()
		},
	}
}

func TestPortfolioEndToEndHTTPWorkflow(t *testing.T) {
	st := newPortfolioHTTPStack(t)
	defer st.cleanup()

	var evMu sync.Mutex
	var sawCrossDepDelayed bool
	unsub := st.bus.Subscribe(func(_ context.Context, ev events.Event) {
		if ev.Type == events.CrossDepDelayed {
			evMu.Lock()
			sawCrossDepDelayed = true
			evMu.Unlock()
		}
	})
	defer unsub()

	// 1. Discover owner workspace via local loopback auto-login.
	code, meEnv, rawMe, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/auth/me", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /auth/me failed: %d %s", code, string(rawMe))
	}
	meData := meEnv["data"].(map[string]any)
	wsID := meData["workspaces"].([]any)[0].(map[string]any)["id"].(string)

	// 2. Invite a viewer member to verify RBAC enforcement.
	code, invEnv, rawInv, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/members/invite", "", map[string]any{
		"email":       "ptf-viewer@example.com",
		"displayName": "只读高管",
		"role":        "viewer",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("invite viewer failed: %d %s", code, string(rawInv))
	}
	viewerPwd := invEnv["data"].(map[string]any)["temporaryPassword"].(string)
	code, loginEnv, rawLogin, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/login", "", map[string]any{
		"email":    "ptf-viewer@example.com",
		"password": viewerPwd,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("viewer login failed: %d %s", code, string(rawLogin))
	}
	viewerToken := loginEnv["data"].(map[string]any)["accessToken"].(string)

	// 3. Create two projects inside workspace.
	code, p1Env, rawP1, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/projects", "", map[string]any{
		"code":             "PTF-UP",
		"name":             "上游底座项目",
		"anchorStartDate":  "2026-05-11",
		"startImmediately": true,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create p1 failed: %d %s", code, string(rawP1))
	}
	p1ID := p1Env["data"].(map[string]any)["project"].(map[string]any)["id"].(string)

	code, p2Env, rawP2, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/projects", "", map[string]any{
		"code":             "PTF-DN",
		"name":             "下游应用项目",
		"anchorStartDate":  "2026-05-11",
		"startImmediately": true,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create p2 failed: %d %s", code, string(rawP2))
	}
	p2ID := p2Env["data"].(map[string]any)["project"].(map[string]any)["id"].(string)

	// Create tasks in each project.
	code, t1Env, rawT1, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+p1ID+"/tasks", "", map[string]any{
		"title":            "基础能力交付",
		"durationHalfDays": 4,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create t1 failed: %d %s", code, string(rawT1))
	}
	t1ID := t1Env["data"].(map[string]any)["createdId"].(string)

	code, t2Env, rawT2, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+p2ID+"/tasks", "", map[string]any{
		"title":            "业务集成测试",
		"durationHalfDays": 4,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create t2 failed: %d %s", code, string(rawT2))
	}
	t2ID := t2Env["data"].(map[string]any)["createdId"].(string)

	// 4. Viewer cannot create portfolio (403).
	code, _, _, _ = doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/portfolios", viewerToken, map[string]any{
		"name": "只读尝试创建",
	}, nil)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 for viewer creating portfolio, got %d", code)
	}

	// 5. Owner creates portfolio, updates it, adds & removes project.
	code, pfEnv, rawPf, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/portfolios", "", map[string]any{
		"name":                "年度战略组合",
		"description":         "跨部门协同项目集",
		"hourlyCostRateCents": 0,
		"projectIds":          []string{p1ID},
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("POST /portfolios failed: %d %s", code, string(rawPf))
	}
	pfID := pfEnv["data"].(map[string]any)["portfolio"].(map[string]any)["id"].(string)

	code, _, rawAdd, _ := doJSON(t, http.MethodPut, st.ts.URL+"/api/v1/workspaces/"+wsID+"/portfolios/"+pfID+"/projects/"+p2ID, "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("PUT portfolio project failed: %d %s", code, string(rawAdd))
	}

	code, listPfEnv, rawListPf, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/portfolios", viewerToken, nil, nil)
	if code != http.StatusOK || len(listPfEnv["data"].(map[string]any)["portfolios"].([]any)) != 1 {
		t.Fatalf("GET /portfolios failed: %d %s", code, string(rawListPf))
	}

	// 6. Overview, Gantt, Workload endpoints.
	code, ovEnv, rawOv, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/portfolio/overview?portfolioId="+pfID, viewerToken, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /portfolio/overview failed: %d %s", code, string(rawOv))
	}
	if len(ovEnv["data"].(map[string]any)["projects"].([]any)) != 2 {
		t.Fatalf("expected 2 projects in portfolio overview: %+v", ovEnv)
	}

	code, ganttEnv, rawGantt, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/portfolio/gantt?portfolioId="+pfID, viewerToken, nil, nil)
	if code != http.StatusOK || len(ganttEnv["data"].(map[string]any)["projects"].([]any)) != 2 {
		t.Fatalf("GET /portfolio/gantt failed: %d %s", code, string(rawGantt))
	}

	code, wlEnv, rawWl, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/portfolio/workload?weeks=6", viewerToken, nil, nil)
	if code != http.StatusOK || len(wlEnv["data"].(map[string]any)["weeks"].([]any)) != 6 {
		t.Fatalf("GET /portfolio/workload failed: %d %s", code, string(rawWl))
	}

	// 7. Cross-project dependency CRUD + reschedule trigger!
	code, xdEnv, rawXd, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/cross-dependencies", "", map[string]any{
		"predProjectId":  p1ID,
		"predTargetType": "task",
		"predTargetId":   t1ID,
		"succProjectId":  p2ID,
		"succTaskId":     t2ID,
		"depType":        "FS",
		"lagHalfDays":    0,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("POST /cross-dependencies failed: %d %s", code, string(rawXd))
	}
	depID := xdEnv["data"].(map[string]any)["dependency"].(map[string]any)["id"].(string)

	code, pXdEnv, rawPXd, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+p2ID+"/cross-dependencies", viewerToken, nil, nil)
	if code != http.StatusOK || len(pXdEnv["data"].(map[string]any)["dependencies"].([]any)) != 1 {
		t.Fatalf("GET /projects/{id}/cross-dependencies failed: %d %s", code, string(rawPXd))
	}

	// Reschedule upstream task -> triggers crossdep.delayed!
	lateSlot, _ := cpm.ISODateToSlot("2026-05-20", "AM")
	code, _, rawResch, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+p1ID+"/tasks/"+t1ID+"/reschedule", "", map[string]any{
		"constraintStartSlot": lateSlot,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("reschedule upstream task failed: %d %s", code, string(rawResch))
	}
	_ = st.bus.Drain(context.Background())
	evMu.Lock()
	delayed := sawCrossDepDelayed
	evMu.Unlock()
	if !delayed {
		t.Fatal("expected crossdep.delayed domain event after upstream HTTP reschedule")
	}

	// Delete cross-project dependency.
	code, _, rawDelXd, _ := doJSON(t, http.MethodDelete, st.ts.URL+"/api/v1/workspaces/"+wsID+"/cross-dependencies/"+depID, "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("DELETE /cross-dependencies failed: %d %s", code, string(rawDelXd))
	}

	// 8. Reports endpoints: project report (CPI omitted when cost rate=0) & workspace report.
	code, repEnv, rawRep, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+p1ID+"/reports", viewerToken, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /projects/{id}/reports failed: %d %s", code, string(rawRep))
	}
	evmObj := repEnv["data"].(map[string]any)["evm"].(map[string]any)
	if _, hasCPI := evmObj["cpi"]; hasCPI {
		t.Fatalf("expected cpi to be omitted when cost rate is 0, got %+v", evmObj)
	}

	code, wsRepEnv, rawWsRep, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/reports?portfolioId="+pfID, viewerToken, nil, nil)
	if code != http.StatusOK || int(wsRepEnv["data"].(map[string]any)["projectCount"].(float64)) != 2 {
		t.Fatalf("GET /workspaces/{id}/reports failed: %d %s", code, string(rawWsRep))
	}

	// 9. Export XLSX & PDF endpoints (viewer has export:read).
	code, _, rawXLSX, hdrXLSX := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+p1ID+"/reports/export?format=xlsx", viewerToken, nil, nil)
	if code != http.StatusOK || !strings.Contains(hdrXLSX.Get("Content-Type"), "spreadsheetml.sheet") {
		t.Fatalf("GET /reports/export?format=xlsx failed: code=%d ct=%s", code, hdrXLSX.Get("Content-Type"))
	}
	if _, err := zip.NewReader(bytes.NewReader(rawXLSX), int64(len(rawXLSX))); err != nil {
		t.Fatalf("exported report xlsx is not a valid zip: %v", err)
	}

	code, _, rawPDF, hdrPDF := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+p1ID+"/reports/export?format=pdf", viewerToken, nil, nil)
	if code != http.StatusOK || !strings.Contains(hdrPDF.Get("Content-Type"), "application/pdf") {
		t.Fatalf("GET /reports/export?format=pdf failed: code=%d ct=%s", code, hdrPDF.Get("Content-Type"))
	}
	if !bytes.HasPrefix(rawPDF, []byte("%PDF-1.4")) || !bytes.Contains(rawPDF, []byte("%%EOF")) {
		t.Fatalf("exported report PDF invalid header/footer")
	}

	// 10. Patch & Delete portfolio.
	code, _, rawPatch, _ := doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/workspaces/"+wsID+"/portfolios/"+pfID, "", map[string]any{
		"name":                "年度战略组合(已更新)",
		"hourlyCostRateCents": 30000,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("PATCH /portfolios failed: %d %s", code, string(rawPatch))
	}
	code, _, rawRmPrj, _ := doJSON(t, http.MethodDelete, st.ts.URL+"/api/v1/workspaces/"+wsID+"/portfolios/"+pfID+"/projects/"+p2ID, "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("DELETE portfolio project failed: %d %s", code, string(rawRmPrj))
	}
	code, _, rawDelPf, _ := doJSON(t, http.MethodDelete, st.ts.URL+"/api/v1/workspaces/"+wsID+"/portfolios/"+pfID, "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("DELETE /portfolios failed: %d %s", code, string(rawDelPf))
	}
}
