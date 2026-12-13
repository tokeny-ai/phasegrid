package httpserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/auth"
	"github.com/tokeny-ai/phasegrid/internal/service/collab"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
)

type notifyHTTPTestStack struct {
	srv      *Server
	ts       *httptest.Server
	bundle   *db.DBBundle
	bus      *events.Bus
	authSvc  *auth.Service
	prjSvc   project.Service
	adminTok string
	memTok   string
	otherTok string
	tenantID string
	wsID     string
	prjID    string
	adminID  string
	memberID string
	cleanup  func()
}

func newNotifyHTTPTestStack(t *testing.T) *notifyHTTPTestStack {
	t.Helper()
	ctx := context.Background()
	tmpDir := t.TempDir()

	bundle, err := db.Open(ctx, db.Config{
		Driver:      "sqlite",
		FilePath:    filepath.Join(tmpDir, "http_notify.db"),
		AutoMigrate: true,
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = bundle.Close() })

	bus := events.NewBus()
	idGen := id.NewGenerator()
	govSvc := governance.NewService(governance.ServiceConfig{
		DB:   bundle,
		Mode: "local",
	})
	secret := []byte("0123456789abcdef0123456789abcdef_notify_http_test")
	authSvc, err := auth.NewService(auth.Config{
		DB:              bundle,
		IDGen:           idGen,
		Quota:           govSvc.Quota,
		Audit:           govSvc.Audit,
		Mode:            "local",
		Demo:            false,
		AutoLoginUnsafe: false,
		JWTSecret:       secret,
		PublicBaseURL:   "https://phasegrid.test",
	})
	if err != nil {
		t.Fatalf("init auth: %v", err)
	}
	govSvc.SetConfirmVerifier(authSvc)
	authSvc.SetPlanInvalidator(govSvc.Quota.InvalidateTenantPlan)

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

	srv := New(Deps{
		Auth:          authSvc,
		Project:       prjSvc,
		Collab:        collabCoord,
		Governance:    govSvc,
		DB:            bundle,
		Events:        bus,
		MasterKey:     secret,
		PublicBaseURL: "https://phasegrid.test",
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	// Register Tenant A admin, invite a member, and register Tenant B outsider.
	adminSess, err := authSvc.Register(ctx, "notify-admin@acme.test", "StrongPass123!", "陈默", "研发空间", "127.0.0.1", "req_1")
	if err != nil {
		t.Fatalf("register admin: %v", err)
	}
	_, _ = prjSvc.EnsureTenantCalendars(ctx, adminSess.TenantID)
	wsID := adminSess.DefaultWorkspace.ID

	// Create a project via HTTP so project exists.
	pCode, prjEnv := notifyDoJSON(t, http.MethodPost, ts.URL+"/api/v1/workspaces/"+wsID+"/projects", adminSess.AccessToken, map[string]any{
		"code":            "NTF-1",
		"name":            "通知集成测试项目",
		"anchorStartDate": "2026-06-01",
		"anchorStartHalf": "AM",
	})
	if pCode != http.StatusCreated {
		t.Fatalf("create project failed: %d %v", pCode, prjEnv)
	}
	prjData := prjEnv["data"].(map[string]any)["project"].(map[string]any)
	prjID := prjData["id"].(string)

	// Invite member and log them in.
	_, invEnv := notifyDoJSON(t, http.MethodPost, ts.URL+"/api/v1/workspaces/"+wsID+"/members/invite", adminSess.AccessToken, map[string]any{
		"email":       "notify-member@acme.test",
		"displayName": "苏婉",
		"role":        "member",
	})
	invData := invEnv["data"].(map[string]any)
	memberID := invData["id"].(string)
	tempPass := invData["temporaryPassword"].(string)

	memSess, err := authSvc.Login(ctx, "notify-member@acme.test", tempPass)
	if err != nil {
		t.Fatalf("login member: %v", err)
	}

	otherSess, err := authSvc.Register(ctx, "outsider@other.test", "StrongPass123!", "外部用户", "外部空间", "127.0.0.1", "req_2")
	if err != nil {
		t.Fatalf("register outsider: %v", err)
	}

	return &notifyHTTPTestStack{
		srv:      srv,
		ts:       ts,
		bundle:   bundle,
		bus:      bus,
		authSvc:  authSvc,
		prjSvc:   prjSvc,
		adminTok: adminSess.AccessToken,
		memTok:   memSess.AccessToken,
		otherTok: otherSess.AccessToken,
		tenantID: adminSess.TenantID,
		wsID:     wsID,
		prjID:    prjID,
		adminID:  adminSess.User.ID,
		memberID: memberID,
		cleanup: func() {
			ts.Close()
		},
	}
}

func notifyDoJSON(t *testing.T, method, url, bearer string, body any) (int, map[string]any) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatalf("new req: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept-Encoding", "identity")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("http %s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	rawResp, _ := io.ReadAll(resp.Body)
	var parsed map[string]any
	_ = json.Unmarshal(rawResp, &parsed)
	return resp.StatusCode, parsed
}

func TestNotifyNotificationsRESTAndSSEStream(t *testing.T) {
	st := newNotifyHTTPTestStack(t)
	defer st.cleanup()

	// 1. Open SSE stream for member BEFORE creating task & comment.
	sseCtx, sseCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, st.ts.URL+"/api/v1/notifications/stream", nil)
	sseReq.Header.Set("Authorization", "Bearer "+st.memTok)
	sseReq.Header.Set("Accept-Encoding", "identity")
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("connect SSE: %v", err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK || !strings.Contains(sseResp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("unexpected SSE response: status=%d ct=%q", sseResp.StatusCode, sseResp.Header.Get("Content-Type"))
	}

	sseFrames := make(chan string, 16)
	go func() {
		scanner := bufio.NewScanner(sseResp.Body)
		var buf strings.Builder
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				if buf.Len() > 0 {
					sseFrames <- buf.String()
					buf.Reset()
				}
				continue
			}
			buf.WriteString(line)
			buf.WriteByte('\n')
		}
	}()

	// Expect initial connected handshake frame immediately.
	select {
	case frame := <-sseFrames:
		if !strings.Contains(frame, "event: connected") {
			t.Fatalf("expected connected SSE frame, got %q", frame)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SSE connected handshake")
	}

	// 2. Admin creates a task assigned to member AND comments @mentioning member via real core REST endpoints!
	code, taskEnv := notifyDoJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+st.prjID+"/tasks", st.adminTok, map[string]any{
		"title":            "核心排期联调",
		"durationHalfDays": 4,
		"assigneeId":       st.memberID,
	})
	if code != http.StatusCreated {
		t.Fatalf("create task failed: %d %v", code, taskEnv)
	}
	taskID := taskEnv["data"].(map[string]any)["createdId"].(string)

	// Expect live SSE notification frame for task assignment!
	select {
	case frame := <-sseFrames:
		if !strings.Contains(frame, "event: notification") || !strings.Contains(frame, "核心排期联调") {
			t.Fatalf("unexpected SSE notification frame: %q", frame)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for live SSE notification frame")
	}

	// Admin posts comment with @[苏婉](user:<memberID>) mention!
	code, _ = notifyDoJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+st.prjID+"/tasks/"+taskID+"/comments", st.adminTok, map[string]any{
		"text": "请 @[苏婉](user:" + st.memberID + ") 今天下班前确认接口文档",
	})
	if code != http.StatusCreated {
		t.Fatalf("create comment failed: %d", code)
	}
	_ = st.bus.Drain(context.Background())

	// 3. Verify GET /api/v1/notifications tabs + mark single read + mark all read.
	code, listEnv := notifyDoJSON(t, http.MethodGet, st.ts.URL+"/api/v1/notifications?tab=all&limit=50", st.memTok, nil)
	if code != http.StatusOK {
		t.Fatalf("list notifications failed: %d", code)
	}
	listData := listEnv["data"].(map[string]any)
	notifs := listData["notifications"].([]any)
	if len(notifs) != 2 || int(listData["unreadCount"].(float64)) != 2 {
		t.Fatalf("expected 2 unread notifications (assign+mention), got %v", listData)
	}

	code, mentionEnv := notifyDoJSON(t, http.MethodGet, st.ts.URL+"/api/v1/notifications?tab=mention", st.memTok, nil)
	if code != http.StatusOK || len(mentionEnv["data"].(map[string]any)["notifications"].([]any)) != 1 {
		t.Fatalf("expected 1 mention notification, got %d %v", code, mentionEnv)
	}

	firstID := notifs[0].(map[string]any)["id"].(string)
	code, readEnv := notifyDoJSON(t, http.MethodPost, st.ts.URL+"/api/v1/notifications/"+firstID+"/read", st.memTok, nil)
	if code != http.StatusOK || int(readEnv["data"].(map[string]any)["unreadCount"].(float64)) != 1 {
		t.Fatalf("mark single read failed: %d %v", code, readEnv)
	}

	code, readAllEnv := notifyDoJSON(t, http.MethodPost, st.ts.URL+"/api/v1/notifications/read-all", st.memTok, nil)
	if code != http.StatusOK || int(readAllEnv["data"].(map[string]any)["unreadCount"].(float64)) != 0 {
		t.Fatalf("mark all read failed: %d %v", code, readAllEnv)
	}

	// 4. Verify GET/PUT /api/v1/notification-prefs (smtpEnabled == false when PHG_SMTP_HOST unset).
	code, prefEnv := notifyDoJSON(t, http.MethodGet, st.ts.URL+"/api/v1/notification-prefs", st.memTok, nil)
	if code != http.StatusOK {
		t.Fatalf("get prefs failed: %d", code)
	}
	prefData := prefEnv["data"].(map[string]any)
	if prefData["smtpEnabled"].(bool) {
		t.Fatal("expected smtpEnabled=false when PHG_SMTP_HOST is unset")
	}

	code, putEnv := notifyDoJSON(t, http.MethodPut, st.ts.URL+"/api/v1/notification-prefs", st.memTok, map[string]any{
		"dndStartMin": 1320,
		"dndEndMin":   480,
		"rules": []map[string]any{
			{"eventType": "task.assigned", "inApp": true, "email": false},
			{"eventType": "sprint.started", "inApp": false, "email": false},
		},
	})
	if code != http.StatusOK {
		t.Fatalf("put prefs failed: %d %v", code, putEnv)
	}
	putData := putEnv["data"].(map[string]any)
	if int(putData["dndStartMin"].(float64)) != 1320 || int(putData["dndEndMin"].(float64)) != 480 {
		t.Fatalf("DND not persisted: %v", putData)
	}

	// 5. P1-3: API key cannot access notifications, stream, or notification prefs (403).
	memRC := reqctx.RequestContext{
		RequestID:     "req_create_key",
		TenantID:      st.tenantID,
		ActorID:       st.memberID,
		PrincipalType: reqctx.PrincipalUserJWT,
	}
	createdKey, err := st.authSvc.CreateAPIKey(context.Background(), memRC, st.wsID, "ScopedKey",
		[]string{"project:read", "task:write"}, []string{st.prjID}, 7)
	if err != nil {
		t.Fatalf("create api key failed: %v", err)
	}
	rawKey := createdKey.RawKey
	for _, ep := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/notifications/stream"},
		{http.MethodGet, "/api/v1/notifications"},
		{http.MethodPost, "/api/v1/notifications/" + firstID + "/read"},
		{http.MethodPost, "/api/v1/notifications/read-all"},
		{http.MethodGet, "/api/v1/notification-prefs"},
		{http.MethodPut, "/api/v1/notification-prefs"},
	} {
		var body any
		if ep.method == http.MethodPut {
			body = map[string]any{"dndStartMin": -1, "dndEndMin": -1}
		}
		kCode, _ := notifyDoJSON(t, ep.method, st.ts.URL+ep.path, rawKey, body)
		if kCode != http.StatusForbidden {
			t.Fatalf("expected 403 for API key on %s %s, got %d", ep.method, ep.path, kCode)
		}
	}
}

func TestNotifyIntegrationsRBACQuotaCatalogSSRFAndJobs(t *testing.T) {
	st := newNotifyHTTPTestStack(t)
	defer st.cleanup()

	// 1. Event catalog endpoint.
	code, catEnv := notifyDoJSON(t, http.MethodGet, st.ts.URL+"/api/v1/events/catalog", st.memTok, nil)
	if code != http.StatusOK {
		t.Fatalf("events catalog failed: %d", code)
	}
	evItems := catEnv["data"].(map[string]any)["events"].([]any)
	if len(evItems) < 20 {
		t.Fatalf("expected full event catalog, got %d items", len(evItems))
	}

	// 2. Non-admin member cannot create integrations (403); outsider tenant cannot read (403).
	code, _ = notifyDoJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+st.wsID+"/integrations", st.memTok, map[string]any{
		"kind":      "webhook",
		"name":      "未授权",
		"targetUrl": "https://hooks.example.com/a",
		"events":    []string{"*"},
	})
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 for member create integration, got %d", code)
	}
	code, _ = notifyDoJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+st.wsID+"/integrations", st.otherTok, nil)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-tenant list integrations, got %d", code)
	}

	// 3. Admin creates integration, rejects http://, and verifies safenet SSRF blocks https://127.0.0.1!
	code, _ = notifyDoJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+st.wsID+"/integrations", st.adminTok, map[string]any{
		"kind":      "webhook",
		"name":      "非HTTPS",
		"targetUrl": "http://hooks.example.com/insecure",
		"events":    []string{"*"},
	})
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for non-HTTPS url, got %d", code)
	}

	code, createEnv := notifyDoJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+st.wsID+"/integrations", st.adminTok, map[string]any{
		"projectId": st.prjID,
		"kind":      "webhook",
		"name":      "内网探针测试",
		"targetUrl": "https://127.0.0.1:443/ssrf-target",
		"secret":    "my_secret_token",
		"events":    []string{"task.created", "task.status_changed"},
	})
	if code != http.StatusCreated {
		t.Fatalf("create integration failed: %d %v", code, createEnv)
	}
	integ := createEnv["data"].(map[string]any)["integration"].(map[string]any)
	integID := integ["id"].(string)
	if !integ["hasSecret"].(bool) {
		t.Fatal("expected hasSecret=true")
	}

	// Plain member without project:write cannot list integrations (403); admin can (with masked targetUrl).
	code, _ = notifyDoJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+st.wsID+"/integrations?projectId="+st.prjID, st.memTok, nil)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 for plain member list project integrations, got %d", code)
	}
	code, listEnv := notifyDoJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+st.wsID+"/integrations?projectId="+st.prjID, st.adminTok, nil)
	if code != http.StatusOK || len(listEnv["data"].(map[string]any)["integrations"].([]any)) != 1 {
		t.Fatalf("admin list integrations failed: %d %v", code, listEnv)
	}

	// Test ping against 127.0.0.1 MUST be blocked by safenet SSRF guard!
	code, testEnv := notifyDoJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+st.wsID+"/integrations/"+integID+"/test", st.adminTok, nil)
	if code != http.StatusOK {
		t.Fatalf("test integration endpoint failed: %d %v", code, testEnv)
	}
	dlv := testEnv["data"].(map[string]any)["delivery"].(map[string]any)
	if dlv["status"].(string) != "failed" || !strings.Contains(dlv["lastError"].(string), "safenet") {
		t.Fatalf("expected safenet SSRF block on 127.0.0.1, got %v", dlv)
	}

	// Plain member cannot read delivery logs (403); admin can.
	code, _ = notifyDoJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+st.wsID+"/integrations/"+integID+"/deliveries", st.memTok, nil)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 for plain member list deliveries, got %d", code)
	}
	code, dlvsEnv := notifyDoJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+st.wsID+"/integrations/"+integID+"/deliveries", st.adminTok, nil)
	if code != http.StatusOK || len(dlvsEnv["data"].(map[string]any)["deliveries"].([]any)) != 1 {
		t.Fatalf("admin list deliveries failed: %d %v", code, dlvsEnv)
	}

	// Patch & Delete integration.
	code, patchEnv := notifyDoJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/workspaces/"+st.wsID+"/integrations/"+integID, st.adminTok, map[string]any{
		"name":    "已更新名称",
		"enabled": false,
	})
	if code != http.StatusOK || patchEnv["data"].(map[string]any)["integration"].(map[string]any)["name"].(string) != "已更新名称" {
		t.Fatalf("patch integration failed: %d %v", code, patchEnv)
	}

	code, _ = notifyDoJSON(t, http.MethodDelete, st.ts.URL+"/api/v1/workspaces/"+st.wsID+"/integrations/"+integID, st.adminTok, nil)
	if code != http.StatusOK {
		t.Fatalf("delete integration failed: %d", code)
	}

	// 4. Verify background jobs "notify.reminder_scan" & "notify.webhook_retry" are registered and run cleanly.
	jobRegistryMu.Lock()
	var foundReminder, foundRetry bool
	var jobsCopy []BackgroundJob
	for _, j := range jobRegistry {
		if j.Name == "notify.reminder_scan" {
			foundReminder = true
			jobsCopy = append(jobsCopy, j)
		}
		if j.Name == "notify.webhook_retry" {
			foundRetry = true
			jobsCopy = append(jobsCopy, j)
		}
	}
	jobRegistryMu.Unlock()
	if !foundReminder || !foundRetry {
		t.Fatalf("expected both background jobs registered: reminder=%v retry=%v", foundReminder, foundRetry)
	}
	for _, j := range jobsCopy {
		if !st.srv.runJobOnce(context.Background(), j, "test-holder") {
			t.Fatalf("background job %s did not acquire lease and run", j.Name)
		}
	}
}
