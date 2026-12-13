package httpserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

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

type taskCollabHTTPStack struct {
	ts       *httptest.Server
	dbBundle *db.DBBundle
	authSvc  *auth.Service
	prjSvc   project.Service
	bus      *events.Bus
	cleanup  func()
}

func newTaskCollabHTTPStack(t *testing.T) *taskCollabHTTPStack {
	t.Helper()
	tmpDir := t.TempDir()
	ctx := context.Background()

	dbBundle, err := db.Open(ctx, db.Config{
		Driver:      "sqlite",
		FilePath:    filepath.Join(tmpDir, "taskcollab_http.db"),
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
	secret := []byte("0123456789abcdef0123456789abcdef_taskcollab_secret")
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

	return &taskCollabHTTPStack{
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

func makeSamplePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 79, G: 70, B: 229, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func uploadMultipart(t *testing.T, url, bearer, ownerType, ownerID, fileName string, content []byte) (int, map[string]any) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("ownerType", ownerType)
	_ = mw.WriteField("ownerId", ownerID)
	part, err := mw.CreateFormFile("file", fileName)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(content)
	_ = mw.Close()

	req, err := http.NewRequest(http.MethodPost, url, &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Accept-Encoding", "identity")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("upload %s: %v", url, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var parsed map[string]any
	_ = json.Unmarshal(raw, &parsed)
	return resp.StatusCode, parsed
}

func TestTaskCollabAttachmentsSignedDownloadThumbAndStorageUsage(t *testing.T) {
	st := newTaskCollabHTTPStack(t)
	defer st.cleanup()

	// Locate workspace, project, and a leaf task from bootstrapped demo env.
	code, meEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/auth/me", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("/auth/me failed: %d", code)
	}
	meData := meEnv["data"].(map[string]any)
	wsID := meData["workspaces"].([]any)[0].(map[string]any)["id"].(string)

	code, prjEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/projects", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("list projects failed: %d", code)
	}
	prjID := prjEnv["data"].(map[string]any)["projects"].([]any)[0].(map[string]any)["id"].(string)

	// Create a clean leaf task for testing.
	code, crEnv, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks", "", map[string]any{
		"title":            "附件与评论联调任务",
		"durationHalfDays": 4,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create task failed: %d %v", code, crEnv)
	}
	taskID := crEnv["data"].(map[string]any)["createdId"].(string)

	// 1. Upload PNG image attachment.
	pngData := makeSamplePNG(t, 480, 240)
	code, upEnv := uploadMultipart(t, st.ts.URL+"/api/v1/projects/"+prjID+"/attachments", "", "task", taskID, "架构截图.png", pngData)
	if code != http.StatusCreated {
		t.Fatalf("upload png failed: %d %v", code, upEnv)
	}
	attData := upEnv["data"].(map[string]any)
	attID := attData["id"].(string)
	if attData["hasThumb"] != true || attData["mimeType"] != "image/png" {
		t.Fatalf("unexpected png metadata: %+v", attData)
	}

	// 2. Upload SVG attachment (verify forced Content-Disposition: attachment + nosniff).
	svgData := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	code, svgEnv := uploadMultipart(t, st.ts.URL+"/api/v1/projects/"+prjID+"/attachments", "", "task", taskID, "xss.svg", svgData)
	if code != http.StatusCreated {
		t.Fatalf("upload svg failed: %d %v", code, svgEnv)
	}
	svgID := svgEnv["data"].(map[string]any)["id"].(string)

	// 3. List attachments filtered by owner.
	code, listEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjID+"/attachments?ownerType=task&ownerId="+taskID, "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("list attachments failed: %d", code)
	}
	atts := listEnv["data"].(map[string]any)["attachments"].([]any)
	if len(atts) != 2 {
		t.Fatalf("expected 2 attachments, got %d", len(atts))
	}

	// 4. Signed download URL works without auth cookie/bearer and sends strict attachment headers.
	code, signEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjID+"/attachments/"+svgID+"/download", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("sign download failed: %d %v", code, signEnv)
	}
	signedURL := signEnv["data"].(map[string]any)["url"].(string)

	dlReq, _ := http.NewRequest(http.MethodGet, st.ts.URL+signedURL, nil)
	dlReq.Header.Set("Accept-Encoding", "identity")
	dlResp, err := http.DefaultClient.Do(dlReq)
	if err != nil {
		t.Fatalf("signed download request: %v", err)
	}
	dlBody, _ := io.ReadAll(dlResp.Body)
	_ = dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK || !bytes.Equal(dlBody, svgData) {
		t.Fatalf("signed download mismatch: status=%d len=%d", dlResp.StatusCode, len(dlBody))
	}
	if cd := dlResp.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") {
		t.Fatalf("SVG download must force Content-Disposition: attachment, got %q", cd)
	}
	if ct := dlResp.Header.Get("Content-Type"); ct != "application/octet-stream" {
		t.Fatalf("SVG download must force Content-Type: application/octet-stream, got %q", ct)
	}
	if dlResp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing X-Content-Type-Options: nosniff")
	}

	// 5. Direct download (?direct=1) also streams with attachment headers.
	dirReq, _ := http.NewRequest(http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjID+"/attachments/"+attID+"/download?direct=1", nil)
	dirReq.Header.Set("Accept-Encoding", "identity")
	dirResp, err := http.DefaultClient.Do(dirReq)
	if err != nil {
		t.Fatal(err)
	}
	dirBody, _ := io.ReadAll(dirResp.Body)
	_ = dirResp.Body.Close()
	if dirResp.StatusCode != http.StatusOK || !bytes.Equal(dirBody, pngData) {
		t.Fatalf("direct download mismatch: status=%d", dirResp.StatusCode)
	}

	// 6. Thumbnail endpoint returns resized PNG.
	thReq, _ := http.NewRequest(http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjID+"/attachments/"+attID+"/thumb", nil)
	thReq.Header.Set("Accept-Encoding", "identity")
	thResp, err := http.DefaultClient.Do(thReq)
	if err != nil {
		t.Fatal(err)
	}
	thBody, _ := io.ReadAll(thResp.Body)
	_ = thResp.Body.Close()
	if thResp.StatusCode != http.StatusOK || thResp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("thumb failed: status=%d ct=%q", thResp.StatusCode, thResp.Header.Get("Content-Type"))
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(thBody))
	if err != nil || cfg.Width != 320 || cfg.Height != 160 {
		t.Fatalf("expected 320x160 thumb, got %dx%d (err=%v)", cfg.Width, cfg.Height, err)
	}

	// 7. Workspace storage usage reports usedBytes & limitBytes.
	code, usageEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/storage-usage", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("storage-usage failed: %d %v", code, usageEnv)
	}
	uData := usageEnv["data"].(map[string]any)
	wantUsed := float64(len(pngData) + len(svgData))
	if uData["usedBytes"].(float64) != wantUsed {
		t.Fatalf("expected usedBytes=%v, got %v", wantUsed, uData["usedBytes"])
	}

	// 8. Delete attachment removes it and invalidates signed URL.
	code, _, _, _ = doJSON(t, http.MethodDelete, st.ts.URL+"/api/v1/projects/"+prjID+"/attachments/"+svgID, "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("delete attachment failed: %d", code)
	}
	goneResp, _ := http.Get(st.ts.URL + signedURL)
	if goneResp != nil {
		_ = goneResp.Body.Close()
		if goneResp.StatusCode != http.StatusNotFound {
			t.Fatalf("expected 404 for deleted attachment signed URL, got %d", goneResp.StatusCode)
		}
	}
}

func TestTaskCollabCollaboratorsWatchersCommentsAndAutoFill(t *testing.T) {
	st := newTaskCollabHTTPStack(t)
	defer st.cleanup()

	var evMu sync.Mutex
	var watcherEvents []events.Event
	var commentEvents []events.Event
	st.bus.Subscribe(func(_ context.Context, ev events.Event) {
		evMu.Lock()
		defer evMu.Unlock()
		switch ev.Type {
		case events.TaskWatcherAdded:
			watcherEvents = append(watcherEvents, ev)
		case events.CommentCreated:
			commentEvents = append(commentEvents, ev)
		}
	})

	// Discover workspace, members, and project.
	code, meEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/auth/me", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("/auth/me failed: %d", code)
	}
	meData := meEnv["data"].(map[string]any)
	ownerID := meData["user"].(map[string]any)["id"].(string)
	wsID := meData["workspaces"].([]any)[0].(map[string]any)["id"].(string)

	// Invite a viewer and a member into the workspace.
	code, invMemEnv, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/members/invite", "", map[string]any{
		"email":       "collab-member@example.com",
		"displayName": "陈开发",
		"role":        "member",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("invite member failed: %d %v", code, invMemEnv)
	}
	memberID := invMemEnv["data"].(map[string]any)["id"].(string)

	code, invViewEnv, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/workspaces/"+wsID+"/members/invite", "", map[string]any{
		"email":       "collab-viewer@example.com",
		"displayName": "周观察",
		"role":        "viewer",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("invite viewer failed: %d %v", code, invViewEnv)
	}
	viewerID := invViewEnv["data"].(map[string]any)["id"].(string)
	viewerTempPW := invViewEnv["data"].(map[string]any)["temporaryPassword"].(string)

	// Login as viewer to obtain a viewer JWT.
	code, loginEnv, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/auth/login", "", map[string]any{
		"email":    "collab-viewer@example.com",
		"password": viewerTempPW,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("viewer login failed: %d %v", code, loginEnv)
	}
	viewerJWT := loginEnv["data"].(map[string]any)["accessToken"].(string)

	code, prjEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/projects", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("list projects failed: %d", code)
	}
	prjID := prjEnv["data"].(map[string]any)["projects"].([]any)[0].(map[string]any)["id"].(string)

	code, crEnv, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks", "", map[string]any{
		"title":            "多人协作与讨论验证",
		"durationHalfDays": 4,
		"assigneeId":       ownerID,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create task failed: %d %v", code, crEnv)
	}
	taskID := crEnv["data"].(map[string]any)["createdId"].(string)

	// 1. Add collaborator via PUT, verify newRev and collaborators list, then remove via DELETE.
	code, setColEnv, _, _ := doJSON(t, http.MethodPut, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+taskID+"/collaborators/"+memberID, "", map[string]any{
		"allocationPct": 60,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("set collaborator failed: %d %v", code, setColEnv)
	}
	colData := setColEnv["data"].(map[string]any)
	collabs := colData["collaborators"].([]any)
	if len(collabs) != 1 || int(collabs[0].(map[string]any)["allocationPct"].(float64)) != 60 {
		t.Fatalf("unexpected collaborators: %+v", collabs)
	}
	if int64(colData["newRev"].(float64)) <= 0 {
		t.Fatalf("expected positive newRev: %+v", colData)
	}

	// Viewer cannot set collaborators -> 403!
	code, _, _, _ = doJSON(t, http.MethodPut, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+taskID+"/collaborators/"+memberID, viewerJWT, map[string]any{
		"allocationPct": 50,
	}, nil)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 for viewer setting collaborator, got %d", code)
	}

	code, rmColEnv, _, _ := doJSON(t, http.MethodDelete, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+taskID+"/collaborators/"+memberID, "", nil, nil)
	if code != http.StatusOK || len(rmColEnv["data"].(map[string]any)["collaborators"].([]any)) != 0 {
		t.Fatalf("remove collaborator failed: %d %v", code, rmColEnv)
	}

	// 2. Watchers: viewer CAN watch self (task:read), CANNOT add someone else (needs task:write -> 403).
	code, watchSelfEnv, _, _ := doJSON(t, http.MethodPut, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+taskID+"/watchers/"+viewerID, viewerJWT, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("viewer watch self failed: %d %v", code, watchSelfEnv)
	}
	code, _, _, _ = doJSON(t, http.MethodPut, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+taskID+"/watchers/"+memberID, viewerJWT, nil, nil)
	if code != http.StatusForbidden {
		t.Fatalf("viewer watching another user must be 403, got %d", code)
	}

	// GET watchers lists viewerID.
	code, listWatchEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+taskID+"/watchers", viewerJWT, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("list watchers failed: %d", code)
	}
	wIDs := listWatchEnv["data"].(map[string]any)["watcherIds"].([]any)
	if len(wIDs) != 1 || wIDs[0].(string) != viewerID {
		t.Fatalf("unexpected watchers: %+v", wIDs)
	}

	// Verify task.watcher_added event fired!
	drainCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = st.bus.Drain(drainCtx)
	evMu.Lock()
	gotWatcherEv := len(watcherEvents)
	evMu.Unlock()
	if gotWatcherEv != 1 {
		t.Fatalf("expected 1 task.watcher_added event, got %d", gotWatcherEv)
	}

	// Viewer can unwatch self.
	code, unwatchEnv, _, _ := doJSON(t, http.MethodDelete, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+taskID+"/watchers/"+viewerID, viewerJWT, nil, nil)
	if code != http.StatusOK || len(unwatchEnv["data"].(map[string]any)["watcherIds"].([]any)) != 0 {
		t.Fatalf("unwatch self failed: %d %v", code, unwatchEnv)
	}

	// 3. Rich comments v2 with @mention & attachment.
	code, cmtEnv, _, _ := doJSON(t, http.MethodPost, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+taskID+"/v2-comments", "", map[string]any{
		"body": "联调准备就绪，请 @[陈开发](user:" + memberID + ") 评审接口文档",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create v2 comment failed: %d %v", code, cmtEnv)
	}
	cmtData := cmtEnv["data"].(map[string]any)
	cmtID := cmtData["id"].(string)
	mentions := cmtData["mentions"].([]any)
	if len(mentions) != 1 || mentions[0].(map[string]any)["userId"] != memberID {
		t.Fatalf("expected 1 mention for %s, got %+v", memberID, mentions)
	}

	code, listCmtEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+taskID+"/v2-comments", viewerJWT, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("list v2 comments failed: %d", code)
	}
	if len(listCmtEnv["data"].(map[string]any)["comments"].([]any)) != 1 {
		t.Fatalf("expected 1 v2 comment")
	}

	_ = st.bus.Drain(drainCtx)
	evMu.Lock()
	gotCommentEv := len(commentEvents)
	evMu.Unlock()
	if gotCommentEv != 1 {
		t.Fatalf("expected 1 comment.created event, got %d", gotCommentEv)
	}

	// Delete comment as author.
	code, _, _, _ = doJSON(t, http.MethodDelete, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+taskID+"/v2-comments/"+cmtID, "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("delete v2 comment failed: %d", code)
	}

	// 4. Status transition to in_progress triggers actualStartSlot auto-fill via event bus.
	code, _, _, _ = doJSON(t, http.MethodPatch, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+taskID, "", map[string]any{
		"status": "in_progress",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("patch status to in_progress failed: %d", code)
	}
	_ = st.bus.Drain(drainCtx)

	code, getTaskEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/projects/"+prjID+"/tasks/"+taskID, "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("get task failed: %d", code)
	}
	tData := getTaskEnv["data"].(map[string]any)
	if _, hasActualStart := tData["actualStartSlot"]; !hasActualStart {
		t.Fatalf("expected actualStartSlot auto-filled after transitioning to in_progress, got %+v", tData)
	}

	// Verify events.AllTypes includes our 3 new event types.
	for _, want := range []string{events.AttachmentAdded, events.AttachmentDeleted, events.TaskWatcherAdded} {
		if !slices.Contains(events.AllTypes, want) {
			t.Fatalf("events.AllTypes missing %q", want)
		}
	}
}

func TestTaskCollabAttachmentUploadRateLimited(t *testing.T) {
	st := newTaskCollabHTTPStack(t)
	defer st.cleanup()

	code, meEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/auth/me", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("/auth/me failed: %d", code)
	}
	wsID := meEnv["data"].(map[string]any)["workspaces"].([]any)[0].(map[string]any)["id"].(string)
	code, prjEnv, _, _ := doJSON(t, http.MethodGet, st.ts.URL+"/api/v1/workspaces/"+wsID+"/projects", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("list projects failed: %d", code)
	}
	prjID := prjEnv["data"].(map[string]any)["projects"].([]any)[0].(map[string]any)["id"].(string)
	uploadURL := st.ts.URL + "/api/v1/projects/" + prjID + "/attachments"

	// The bucket admits a burst of 10 uploads per user; the 11th is refused before the body is read.
	for i := range 10 {
		if code, _, _, _ := doJSON(t, http.MethodPost, uploadURL, "", map[string]any{"not": "multipart"}, nil); code != http.StatusBadRequest {
			t.Fatalf("upload %d: expected 400 for non-multipart body within burst, got %d", i+1, code)
		}
	}
	code, env, _, hdr := doJSON(t, http.MethodPost, uploadURL, "", map[string]any{"not": "multipart"}, nil)
	if code != http.StatusTooManyRequests || hdr.Get("Retry-After") == "" {
		t.Fatalf("expected 429 with Retry-After after burst, got %d %v", code, env)
	}
}
