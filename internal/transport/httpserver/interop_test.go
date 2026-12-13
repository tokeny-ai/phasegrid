package httpserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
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
	"github.com/tokeny-ai/phasegrid/internal/service/ai"
	"github.com/tokeny-ai/phasegrid/internal/service/auth"
	"github.com/tokeny-ai/phasegrid/internal/service/collab"
	"github.com/tokeny-ai/phasegrid/internal/service/export"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
	"github.com/tokeny-ai/phasegrid/internal/service/interop"
	"github.com/tokeny-ai/phasegrid/internal/service/portal"
	"github.com/tokeny-ai/phasegrid/internal/transport/httpserver"
)

type interopHTTPStack struct {
	ts       *httptest.Server
	dbBundle *db.DBBundle
	authSvc  *auth.Service
	prjSvc   project.Service
	bus      *events.Bus
	cleanup  func()
}

func newInteropHTTPStack(t *testing.T) *interopHTTPStack {
	t.Helper()
	tmpDir := t.TempDir()
	ctx := context.Background()

	dbBundle, err := db.Open(ctx, db.Config{
		Driver:   "sqlite",
		FilePath: filepath.Join(tmpDir, "interop_http.db"),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := dbBundle.Migrate(ctx); err != nil {
		t.Fatalf("migrate db: %v", err)
	}

	idGen := id.NewGenerator()
	bus := events.NewBus()
	govSvc := governance.NewService(governance.ServiceConfig{
		DB:                 dbBundle,
		Mode:               "local",
		Version:            "v1.2.0-test",
		BackupDir:          filepath.Join(tmpDir, "backups"),
		MaxRetainedBackups: 3,
	})
	secret := []byte("0123456789abcdef0123456789abcdef_interop_http_secret")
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
		Events:        bus,
	})

	srv := httpserver.New(httpserver.Deps{
		Auth:       authSvc,
		Project:    prjSvc,
		Collab:     collabCoord,
		Export:     expSvc,
		Portal:     portalSvc,
		AI:         aiSvc,
		Governance: govSvc,
		DB:         dbBundle,
		Events:     bus,
	})
	ts := httptest.NewServer(srv.Handler())

	return &interopHTTPStack{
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

func doMultipartUpload(
	t *testing.T,
	url, bearer, filename string,
	fileBytes []byte,
	fields map[string]string,
	extraHeaders map[string]string,
) (int, map[string]any, []byte) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := fw.Write(fileBytes); err != nil {
		t.Fatalf("write form file: %v", err)
	}
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatalf("write field %s: %v", k, err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}

	req, err := http.NewRequest(http.MethodPost, url, &body)
	if err != nil {
		t.Fatalf("new multipart req: %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Accept-Encoding", "identity")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do multipart: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var parsed map[string]any
	_ = json.Unmarshal(raw, &parsed)
	return resp.StatusCode, parsed, raw
}

func doRawGet(t *testing.T, url, bearer string) (int, []byte, http.Header) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatalf("new get: %v", err)
	}
	req.Header.Set("Accept-Encoding", "identity")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do get: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw, resp.Header
}

func seedHTTPInteropProject(t *testing.T, st *interopHTTPStack, jwt, wsID, code string) string {
	t.Helper()
	status, res, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/projects", jwt, map[string]any{
		"code":            code,
		"name":            "HTTP互通项目 " + code,
		"anchorStartDate": "2026-03-02",
	}, nil)
	if status != http.StatusCreated {
		t.Fatalf("create project failed: %d %v", status, res)
	}
	pid := res["data"].(map[string]any)["project"].(map[string]any)["id"].(string)

	// Create 4 tasks (1 summary + 3 leaves) + 2 dependencies so import crosses L2 (> 3 mutations) threshold.
	createTask := func(body map[string]any) string {
		c, r, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+pid+"/tasks", jwt, body, nil)
		if c != http.StatusCreated {
			t.Fatalf("create task failed: %d %v", c, r)
		}
		return r["data"].(map[string]any)["createdId"].(string)
	}

	parentID := createTask(map[string]any{"title": "研发阶段", "priority": "high"})
	t1 := createTask(map[string]any{"title": "接口设计", "parentTaskId": parentID, "durationHalfDays": 4, "itemType": "requirement"})
	t2 := createTask(map[string]any{"title": "服务实现", "parentTaskId": parentID, "durationHalfDays": 6, "itemType": "task"})
	t3 := createTask(map[string]any{"title": "集成验收", "parentTaskId": parentID, "durationHalfDays": 2, "itemType": "bug"})

	for _, dep := range []map[string]any{
		{"predTaskId": t1, "succTaskId": t2, "depType": string(cpm.DepFS), "lagHalfDays": 2},
		{"predTaskId": t2, "succTaskId": t3, "depType": string(cpm.DepSS), "lagHalfDays": 0},
	} {
		c, r, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+pid+"/dependencies", jwt, dep, nil)
		if c != http.StatusCreated {
			t.Fatalf("link dep failed: %d %v", c, r)
		}
	}
	return pid
}

func TestInteropXLSXExportInspectDryRunCommitAndTenantIsolation(t *testing.T) {
	st := newInteropHTTPStack(t)
	defer st.cleanup()

	// Register Tenant A & Tenant B
	_, regA, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/register", "", map[string]any{
		"email": "alice_interop@test.local", "password": "Password123!", "displayName": "Alice", "workspaceName": "WS-A",
	}, nil)
	jwtA := regA["data"].(map[string]any)["accessToken"].(string)
	wsA := regA["data"].(map[string]any)["workspaces"].([]any)[0].(map[string]any)["id"].(string)

	_, regB, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/register", "", map[string]any{
		"email": "bob_interop@test.local", "password": "Password123!", "displayName": "Bob", "workspaceName": "WS-B",
	}, nil)
	jwtB := regB["data"].(map[string]any)["accessToken"].(string)

	srcPid := seedHTTPInteropProject(t, st, jwtA, wsA, "INTX-SRC")

	// Create empty destination project in Tenant A
	cDst, resDst, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsA+"/projects", jwtA, map[string]any{
		"code": "INTX-DST", "name": "Excel 目标项目", "anchorStartDate": "2026-03-02",
	}, nil)
	if cDst != http.StatusCreated {
		t.Fatalf("create dst project: %d %v", cDst, resDst)
	}
	dstPid := resDst["data"].(map[string]any)["project"].(map[string]any)["id"].(string)

	// 1. Tenant isolation check: Tenant B cannot export Tenant A's project!
	codeB, _, _ := doRawGet(t, st.ts.URL+"/api/v1/projects/"+srcPid+"/export/xlsx", jwtB)
	if codeB != http.StatusNotFound && codeB != http.StatusForbidden {
		t.Fatalf("expected 404/403 for cross-tenant xlsx export, got %d", codeB)
	}

	// 2. Export XLSX from Tenant A
	codeExp, xlsxBytes, hdr := doRawGet(t, st.ts.URL+"/api/v1/projects/"+srcPid+"/export/xlsx", jwtA)
	if codeExp != http.StatusOK {
		t.Fatalf("export xlsx failed: %d", codeExp)
	}
	if !strings.Contains(hdr.Get("Content-Type"), "spreadsheetml.sheet") {
		t.Fatalf("unexpected xlsx Content-Type: %q", hdr.Get("Content-Type"))
	}
	if !strings.Contains(hdr.Get("Content-Disposition"), ".xlsx") {
		t.Fatalf("unexpected xlsx Content-Disposition: %q", hdr.Get("Content-Disposition"))
	}

	// 3. Inspect XLSX
	codeInsp, inspRes, rawInsp := doMultipartUpload(t, st.ts.URL+"/api/v1/projects/"+dstPid+"/import/xlsx/inspect", jwtA, "plan.xlsx", xlsxBytes, nil, nil)
	if codeInsp != http.StatusOK {
		t.Fatalf("inspect xlsx failed: %d %s", codeInsp, string(rawInsp))
	}
	inspData := inspRes["data"].(map[string]any)
	if inspData["selectedSheet"].(string) != "任务计划" {
		t.Fatalf("expected selectedSheet 任务计划, got %v", inspData["selectedSheet"])
	}
	suggestedMap := inspData["suggestedMapping"].(map[string]any)
	mappingJSON, _ := json.Marshal(suggestedMap)

	// 4. Dry-run import XLSX
	codeDry, dryRes, rawDry := doMultipartUpload(t, st.ts.URL+"/api/v1/projects/"+dstPid+"/import/xlsx?dryRun=true", jwtA, "plan.xlsx", xlsxBytes, map[string]string{
		"sheetName": "任务计划",
		"mapping":   string(mappingJSON),
	}, nil)
	if codeDry != http.StatusOK {
		t.Fatalf("dryRun xlsx failed: %d %s", codeDry, string(rawDry))
	}
	dryData := dryRes["data"].(map[string]any)
	if int(dryData["addedCount"].(float64)) != 4 || int(dryData["depCount"].(float64)) != 2 || int(dryData["conflictCount"].(float64)) != 0 {
		t.Fatalf("unexpected dryRun data: %v", dryData)
	}
	paramsHash := dryData["paramsHash"].(string)
	if paramsHash == "" {
		t.Fatalf("expected non-empty paramsHash in dryRun response")
	}

	// 5. Commit without L2 confirm token (> 3 tasks) -> 428!
	code428, _, _ := doMultipartUpload(t, st.ts.URL+"/api/v1/projects/"+dstPid+"/import/xlsx?dryRun=false", jwtA, "plan.xlsx", xlsxBytes, map[string]string{
		"sheetName": "任务计划",
		"mapping":   string(mappingJSON),
	}, nil)
	if code428 != http.StatusPreconditionRequired {
		t.Fatalf("expected 428 without confirm token, got %d", code428)
	}

	// 6. Subscribe to ProjectImported event, mint L2 confirm token, commit!
	var mu sync.Mutex
	var gotFmt string
	unsub := st.bus.Subscribe(func(_ context.Context, ev events.Event) {
		if ev.Type == events.ProjectImported && ev.ProjectID == dstPid {
			if p, ok := ev.Payload.(events.ImportPayload); ok {
				mu.Lock()
				gotFmt = p.Format
				mu.Unlock()
			}
		}
	})
	defer unsub()

	codeMint, mintRes, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/confirm-token", jwtA, map[string]any{
		"action":     "project.import_xlsx",
		"targetId":   dstPid,
		"paramsHash": paramsHash,
	}, nil)
	if codeMint != http.StatusOK {
		t.Fatalf("mint confirm token failed: %d %v", codeMint, mintRes)
	}
	confirmTok := mintRes["data"].(map[string]any)["confirmToken"].(string)

	codeCommit, commitRes, rawCommit := doMultipartUpload(t, st.ts.URL+"/api/v1/projects/"+dstPid+"/import/xlsx?dryRun=false", jwtA, "plan.xlsx", xlsxBytes, map[string]string{
		"sheetName": "任务计划",
		"mapping":   string(mappingJSON),
	}, map[string]string{
		"X-PhaseGrid-Confirm-Token": confirmTok,
	})
	if codeCommit != http.StatusOK {
		t.Fatalf("commit xlsx failed: %d %s", codeCommit, string(rawCommit))
	}
	if int64(commitRes["data"].(map[string]any)["newRev"].(float64)) <= 0 {
		t.Fatalf("expected positive newRev after xlsx commit: %v", commitRes)
	}

	_ = st.bus.Drain(context.Background())
	mu.Lock()
	fmtSeen := gotFmt
	mu.Unlock()
	if fmtSeen != "xlsx" {
		t.Fatalf("expected ProjectImported event with format=xlsx, got %q", fmtSeen)
	}
}

func TestInteropMSPDIExportImportAndMPPGuidance(t *testing.T) {
	st := newInteropHTTPStack(t)
	defer st.cleanup()

	_, regA, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/register", "", map[string]any{
		"email": "msp_owner@test.local", "password": "Password123!", "displayName": "MSP Owner", "workspaceName": "WS-MSP",
	}, nil)
	jwtA := regA["data"].(map[string]any)["accessToken"].(string)
	wsA := regA["data"].(map[string]any)["workspaces"].([]any)[0].(map[string]any)["id"].(string)

	srcPid := seedHTTPInteropProject(t, st, jwtA, wsA, "MSP-HTTP")
	_, resDst, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsA+"/projects", jwtA, map[string]any{
		"code": "MSP-DST", "name": "MSPDI 目标项目", "anchorStartDate": "2026-03-02",
	}, nil)
	dstPid := resDst["data"].(map[string]any)["project"].(map[string]any)["id"].(string)

	// 1. Export MSPDI XML
	codeExp, xmlBytes, hdr := doRawGet(t, st.ts.URL+"/api/v1/projects/"+srcPid+"/export/mspdi", jwtA)
	if codeExp != http.StatusOK {
		t.Fatalf("export mspdi failed: %d", codeExp)
	}
	if !strings.Contains(hdr.Get("Content-Type"), "application/xml") || !strings.Contains(hdr.Get("Content-Disposition"), "_mspdi.xml") {
		t.Fatalf("unexpected mspdi headers: ct=%q cd=%q", hdr.Get("Content-Type"), hdr.Get("Content-Disposition"))
	}
	if !strings.Contains(string(xmlBytes), "http://schemas.microsoft.com/project") {
		t.Fatalf("exported MSPDI XML missing standard schema namespace")
	}

	// 2. Dry-run MSPDI import
	codeDry, dryRes, rawDry := doMultipartUpload(t, st.ts.URL+"/api/v1/projects/"+dstPid+"/import/mspdi?dryRun=true", jwtA, "plan.xml", xmlBytes, nil, nil)
	if codeDry != http.StatusOK {
		t.Fatalf("mspdi dryRun failed: %d %s", codeDry, string(rawDry))
	}
	dryData := dryRes["data"].(map[string]any)
	if int(dryData["addedCount"].(float64)) != 4 || int(dryData["depCount"].(float64)) != 2 {
		t.Fatalf("unexpected mspdi dryRun: %v", dryData)
	}
	paramsHash := dryData["paramsHash"].(string)

	// 3. Commit without token -> 428, then with minted confirm token -> 200!
	code428, _, _ := doMultipartUpload(t, st.ts.URL+"/api/v1/projects/"+dstPid+"/import/mspdi?dryRun=false", jwtA, "plan.xml", xmlBytes, nil, nil)
	if code428 != http.StatusPreconditionRequired {
		t.Fatalf("expected 428 for mspdi commit without token, got %d", code428)
	}

	_, mintRes, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/confirm-token", jwtA, map[string]any{
		"action":     "project.import_mspdi",
		"targetId":   dstPid,
		"paramsHash": paramsHash,
	}, nil)
	tok := mintRes["data"].(map[string]any)["confirmToken"].(string)

	codeCommit, _, rawCommit := doMultipartUpload(t, st.ts.URL+"/api/v1/projects/"+dstPid+"/import/mspdi?dryRun=false", jwtA, "plan.xml", xmlBytes, nil, map[string]string{
		"X-PhaseGrid-Confirm-Token": tok,
	})
	if codeCommit != http.StatusOK {
		t.Fatalf("mspdi commit failed: %d %s", codeCommit, string(rawCommit))
	}

	// 4. Upload .mpp filename -> 422 with exact Chinese save-as-XML guidance!
	codeMPP, mppRes, _ := doMultipartUpload(t, st.ts.URL+"/api/v1/projects/"+dstPid+"/import/mspdi?dryRun=true", jwtA, "schedule.mpp", []byte("fake mpp"), nil, nil)
	if codeMPP != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for .mpp upload, got %d (%v)", codeMPP, mppRes)
	}
	errObj := mppRes["error"].(map[string]any)
	if errObj["code"].(string) != interop.CodeMPPUnsupported || !strings.Contains(errObj["message"].(string), "另存为") {
		t.Fatalf("unexpected .mpp error payload: %v", errObj)
	}
}
