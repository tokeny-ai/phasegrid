package httpserver_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/service/approval"
	"github.com/tokeny-ai/phasegrid/internal/service/auth"
	"github.com/tokeny-ai/phasegrid/internal/service/collab"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
	"github.com/tokeny-ai/phasegrid/internal/transport/httpserver"
)

type govHTTPStack struct {
	ts       *httptest.Server
	bus      *events.Bus
	dbBundle *db.DBBundle
	cleanup  func()
}

func newGovHTTPStack(t *testing.T) *govHTTPStack {
	t.Helper()
	tmpDir := t.TempDir()
	ctx := context.Background()

	bundle, err := db.Open(ctx, db.Config{
		Driver:      "sqlite",
		FilePath:    filepath.Join(tmpDir, "gov_http.db"),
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
	secret := []byte("0123456789abcdef0123456789abcdef_phasegrid_gov_http_secret")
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
	// Same composition as cmd/phasegrid: approval policies gate governed project actions.
	prjSvc.SetApprovalGate(approval.NewService(approval.Config{
		DB:           bundle,
		ProjectSvc:   prjSvc,
		Auth:         authSvc,
		RoomNotifier: collabCoord,
		Events:       bus,
		Audit:        govSvc.Audit,
	}))

	srv := httpserver.New(httpserver.Deps{
		Auth:       authSvc,
		Project:    prjSvc,
		Collab:     collabCoord,
		Governance: govSvc,
		DB:         bundle,
		Events:     bus,
	})
	ts := httptest.NewServer(srv.Handler())
	return &govHTTPStack{
		ts:       ts,
		bus:      bus,
		dbBundle: bundle,
		cleanup: func() {
			ts.Close()
			_ = bundle.Close()
		},
	}
}

func TestRAIDEndToEndHTTPWorkflow(t *testing.T) {
	st := newGovHTTPStack(t)
	defer st.cleanup()

	var mu sync.Mutex
	var captured []events.Event
	unsub := st.bus.Subscribe(func(_ context.Context, ev events.Event) {
		mu.Lock()
		captured = append(captured, ev)
		mu.Unlock()
	})
	defer unsub()

	// Discover workspace & demo project
	code, meEnv, rawMe, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/auth/me", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /auth/me failed: %d %s", code, string(rawMe))
	}
	wsID := meEnv["data"].(map[string]any)["workspaces"].([]any)[0].(map[string]any)["id"].(string)

	code, prjsEnv, rawPrjs, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/projects", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /projects failed: %d %s", code, string(rawPrjs))
	}
	projectID := prjsEnv["data"].(map[string]any)["projects"].([]any)[0].(map[string]any)["id"].(string)

	// Invite a viewer to check RBAC
	code, invEnv, rawInv, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/members/invite", "", map[string]any{
		"email":       "raid-viewer@example.com",
		"displayName": "只读审计员",
		"role":        "viewer",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("invite viewer failed: %d %s", code, string(rawInv))
	}
	viewerPwd := invEnv["data"].(map[string]any)["temporaryPassword"].(string)
	code, loginEnv, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/login", "", map[string]any{
		"email":    "raid-viewer@example.com",
		"password": viewerPwd,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("viewer login failed: %d", code)
	}
	viewerToken := loginEnv["data"].(map[string]any)["accessToken"].(string)

	// 1. Viewer cannot create RAID item
	code, _, _, _ = doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+projectID+"/raid", viewerToken, map[string]any{
		"itemType": "risk",
		"title":    "只读不能新建",
	}, nil)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 for viewer create, got %d", code)
	}

	// 2. Owner creates a high risk
	code, crEnv, rawCr, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+projectID+"/raid", "", map[string]any{
		"itemType":         "risk",
		"title":            "核心依赖供应商延期",
		"description":      "硬件样品可能推迟一周交付",
		"probability":      4,
		"impact":           5,
		"mitigation":       "启用备选供应商",
		"triggerCondition": "周三未发出运单号",
		"dueDate":          "2026-06-10",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("POST /raid failed: %d %s", code, string(rawCr))
	}
	riskItem := crEnv["data"].(map[string]any)["item"].(map[string]any)
	riskID := riskItem["id"].(string)
	if riskItem["level"] != "critical" {
		t.Fatalf("expected critical level, got %+v", riskItem)
	}

	// 3. Patch risk probability/impact -> recomputes to medium
	code, updEnv, rawUpd, _ := doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+projectID+"/raid/"+riskID, "", map[string]any{
		"probability": 2,
		"impact":      3,
		"status":      "mitigating",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("PATCH /raid failed: %d %s", code, string(rawUpd))
	}
	if updEnv["data"].(map[string]any)["item"].(map[string]any)["level"] != "medium" {
		t.Fatalf("expected medium level after patch, got %+v", updEnv)
	}

	// 4. GET /raid/matrix returns 25 cells + topRisks
	code, matEnv, rawMat, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+projectID+"/raid/matrix", viewerToken, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /raid/matrix failed: %d %s", code, string(rawMat))
	}
	matData := matEnv["data"].(map[string]any)
	if len(matData["cells"].([]any)) != 25 || int(matData["openCount"].(float64)) != 1 {
		t.Fatalf("unexpected matrix data: %+v", matData)
	}

	// 5. Escalate risk -> issue
	code, escEnv, rawEsc, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+projectID+"/raid/"+riskID+"/escalate", "", nil, nil)
	if code != http.StatusCreated {
		t.Fatalf("POST /escalate failed: %d %s", code, string(rawEsc))
	}
	issueID := escEnv["data"].(map[string]any)["issue"].(map[string]any)["id"].(string)

	// 6. Create mitigation task from the escalated issue
	code, tkEnv, rawTk, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+projectID+"/raid/"+issueID+"/create-task", "", map[string]any{
		"durationHalfDays": 4,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("POST /create-task failed: %d %s", code, string(rawTk))
	}
	if tkEnv["data"].(map[string]any)["taskId"].(string) == "" {
		t.Fatalf("expected non-empty taskId, got %+v", tkEnv)
	}

	// 7. Import from live system risk audit
	code, riskRepEnv, rawRiskRep, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+projectID+"/risks", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /risks failed: %d %s", code, string(rawRiskRep))
	}
	auditRisks := riskRepEnv["data"].(map[string]any)["risks"].([]any)
	if len(auditRisks) > 0 {
		firstRule := auditRisks[0].(map[string]any)["ruleCode"].(string)
		code, impEnv, rawImp, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+projectID+"/raid/from-audit", "", map[string]any{
			"ruleCode": firstRule,
		}, nil)
		if code != http.StatusCreated {
			t.Fatalf("POST /from-audit failed: %d %s", code, string(rawImp))
		}
		if impEnv["data"].(map[string]any)["item"].(map[string]any)["sourceRuleCode"] != firstRule {
			t.Fatalf("unexpected imported audit item: %+v", impEnv)
		}
	}

	// 8. Delete the issue
	code, _, rawDel, _ := doJSON(t, http.MethodDelete, st.ts.URL+"/api/v1/projects/"+projectID+"/raid/"+issueID, "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("DELETE /raid failed: %d %s", code, string(rawDel))
	}

	// Verify events emitted
	_ = st.bus.Drain(context.Background())
	mu.Lock()
	var sawCreated, sawUpdated bool
	for _, ev := range captured {
		if ev.Type == events.RAIDCreated {
			sawCreated = true
		}
		if ev.Type == events.RAIDUpdated {
			sawUpdated = true
		}
	}
	mu.Unlock()
	if !sawCreated || !sawUpdated {
		t.Fatalf("expected raid.created and raid.updated events, got created=%v updated=%v", sawCreated, sawUpdated)
	}
}

func TestApprovalEndToEndHTTPWorkflow(t *testing.T) {
	st := newGovHTTPStack(t)
	defer st.cleanup()

	var mu sync.Mutex
	var captured []events.Event
	unsub := st.bus.Subscribe(func(_ context.Context, ev events.Event) {
		mu.Lock()
		captured = append(captured, ev)
		mu.Unlock()
	})
	defer unsub()

	// Discover workspace, owner ID, project ID
	code, meEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/auth/me", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /auth/me failed: %d", code)
	}
	meData := meEnv["data"].(map[string]any)
	wsID := meData["workspaces"].([]any)[0].(map[string]any)["id"].(string)

	code, prjsEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/projects", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /projects failed: %d", code)
	}
	projectID := prjsEnv["data"].(map[string]any)["projects"].([]any)[0].(map[string]any)["id"].(string)

	// Invite requester member + approver member
	inviteAndLogin := func(email, name, role string) (string, string) {
		code, invEnv, rawInv, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/members/invite", "", map[string]any{
			"email":       email,
			"displayName": name,
			"role":        role,
		}, nil)
		if code != http.StatusCreated {
			t.Fatalf("invite %s failed: %d %s", email, code, string(rawInv))
		}
		invData := invEnv["data"].(map[string]any)
		pwd := invData["temporaryPassword"].(string)
		code, loginEnv, rawLogin, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/login", "", map[string]any{
			"email":    email,
			"password": pwd,
		}, nil)
		if code != http.StatusOK {
			t.Fatalf("login %s failed: %d %s", email, code, string(rawLogin))
		}
		loginData := loginEnv["data"].(map[string]any)
		uid := loginData["user"].(map[string]any)["id"].(string)
		return uid, loginData["accessToken"].(string)
	}

	_, memberToken := inviteAndLogin("app-req@example.com", "审批申请人", "member")
	stage1UID, stage1Token := inviteAndLogin("app-stg1@example.com", "一级审核人", "member")
	delegateUID, delegateToken := inviteAndLogin("app-del@example.com", "代理审核人", "member")

	// 1. Member cannot update policies -> 403
	code, _, _, _ = doJSON(t, http.MethodPut, st.ts.URL+"/api/v1/workspaces/"+wsID+"/approval-policies", memberToken, map[string]any{
		"action":       "baseline.reset",
		"enabled":      true,
		"approverRule": "workspace_admins",
	}, nil)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 for member PUT approval-policies, got %d", code)
	}

	// 2. Owner configures 2-step sequential policy on baseline.reset: stage1UID -> workspace_admins
	code, polEnv, rawPol, _ := doJSON(t, http.MethodPut, st.ts.URL+"/api/v1/workspaces/"+wsID+"/approval-policies", "", map[string]any{
		"action":  "baseline.reset",
		"enabled": true,
		"steps": []map[string]any{
			{"stepOrder": 1, "name": "PMO 初审", "approverRule": "specific_users", "approverUserIds": []string{stage1UID}},
			{"stepOrder": 2, "name": "管理层终审", "approverRule": "workspace_admins"},
		},
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("PUT approval-policies failed: %d %s", code, string(rawPol))
	}
	if !polEnv["data"].(map[string]any)["policy"].(map[string]any)["enabled"].(bool) {
		t.Fatalf("expected enabled policy, got %+v", polEnv)
	}

	// 3. List policies returns 6 items
	code, polsEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/approval-policies", memberToken, nil, nil)
	if code != http.StatusOK || len(polsEnv["data"].(map[string]any)["policies"].([]any)) != 6 {
		t.Fatalf("expected 6 policies, code=%d env=%+v", code, polsEnv)
	}

	// 4. Member submits baseline.reset approval request
	code, subEnv, rawSub, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/approvals", memberToken, map[string]any{
		"projectId": projectID,
		"action":    "baseline.reset",
		"title":     "重设 Q2 基线",
		"summary":   "范围调整后需重新锁基线",
		"payload":   map[string]any{"name": "Q2 审批基线", "setAsActive": true},
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("POST /approvals failed: %d %s", code, string(rawSub))
	}
	reqID := subEnv["data"].(map[string]any)["request"].(map[string]any)["id"].(string)

	// 5. Stage1 approver delegates step 1 to delegateUID
	code, delEnv, rawDel, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/approvals/"+reqID+"/delegate", stage1Token, map[string]any{
		"targetUserId": delegateUID,
		"comment":      "休假中请代审",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("POST /delegate failed: %d %s", code, string(rawDel))
	}
	if delEnv["data"].(map[string]any)["request"].(map[string]any)["canDecide"].(bool) {
		t.Fatalf("expected stage1 canDecide=false after delegate")
	}

	// 6. Delegate sees it in pending_me and approves step 1
	code, listEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/approvals?scope=pending_me", delegateToken, nil, nil)
	if code != http.StatusOK || len(listEnv["data"].(map[string]any)["requests"].([]any)) != 1 {
		t.Fatalf("expected delegate to see 1 pending_me, code=%d env=%+v", code, listEnv)
	}
	code, st1Env, rawSt1, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/approvals/"+reqID+"/decide", delegateToken, map[string]any{
		"decision": "approved",
		"comment":  "初审通过",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("step 1 decide failed: %d %s", code, string(rawSt1))
	}
	if int(st1Env["data"].(map[string]any)["request"].(map[string]any)["currentStep"].(float64)) != 2 {
		t.Fatalf("expected currentStep=2 after step 1 approve, got %+v", st1Env)
	}

	// 7. Owner approves step 2 -> final approval + baseline captured!
	code, st2Env, rawSt2, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/approvals/"+reqID+"/decide", "", map[string]any{
		"decision": "approved",
		"comment":  "终审同意",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("step 2 decide failed: %d %s", code, string(rawSt2))
	}
	finalReq := st2Env["data"].(map[string]any)["request"].(map[string]any)
	if finalReq["status"] != "approved" || !finalReq["executed"].(bool) {
		t.Fatalf("expected approved & executed=true, got %+v", finalReq)
	}

	// 8. Verify GET single request and cancel flow on a fresh request
	code, getEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/approvals/"+reqID, memberToken, nil, nil)
	if code != http.StatusOK || getEnv["data"].(map[string]any)["request"].(map[string]any)["status"] != "approved" {
		t.Fatalf("GET /approvals/{id} failed: %d %+v", code, getEnv)
	}

	// 9. With the baseline.reset policy enabled, a direct re-baseline is held back: 202 + pending request, no baseline.
	code, bslListEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+projectID+"/baselines", memberToken, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /baselines failed: %d", code)
	}
	baselinesBefore := len(bslListEnv["data"].(map[string]any)["baselines"].([]any))
	code, gatedEnv, rawGated, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+projectID+"/baselines", memberToken, map[string]any{
		"name":        "未经审批的基线",
		"setAsActive": true,
	}, nil)
	if code != http.StatusAccepted {
		t.Fatalf("expected 202 for gated re-baseline, got %d %s", code, string(rawGated))
	}
	gatedData := gatedEnv["data"].(map[string]any)
	gatedReq := gatedData["request"].(map[string]any)
	if gatedData["approvalRequired"] != true || gatedReq["action"] != "baseline.reset" || gatedReq["status"] != "pending" {
		t.Fatalf("expected pending baseline.reset request in 202 body, got %+v", gatedData)
	}
	code, bslListEnv, _, _ = doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+projectID+"/baselines", memberToken, nil, nil)
	if code != http.StatusOK || len(bslListEnv["data"].(map[string]any)["baselines"].([]any)) != baselinesBefore {
		t.Fatalf("gated re-baseline must not capture a baseline, code=%d env=%+v", code, bslListEnv)
	}
	req2ID := gatedReq["id"].(string)
	code, canEnv, rawCan, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/approvals/"+req2ID+"/cancel", memberToken, nil, nil)
	if code != http.StatusOK || canEnv["data"].(map[string]any)["request"].(map[string]any)["status"] != "cancelled" {
		t.Fatalf("POST /cancel failed: %d %s", code, string(rawCan))
	}

	// Verify events emitted
	_ = st.bus.Drain(context.Background())
	mu.Lock()
	var sawReq, sawDec bool
	for _, ev := range captured {
		if ev.Type == events.ApprovalRequested {
			sawReq = true
		}
		if ev.Type == events.ApprovalDecided {
			sawDec = true
		}
	}
	mu.Unlock()
	if !sawReq || !sawDec {
		t.Fatalf("expected approval.requested and approval.decided events, got req=%v dec=%v", sawReq, sawDec)
	}
}
