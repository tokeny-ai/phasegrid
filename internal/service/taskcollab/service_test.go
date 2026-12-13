package taskcollab_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
	"github.com/tokeny-ai/phasegrid/internal/service/taskcollab"
)

type testEnv struct {
	ctx    context.Context
	db     *db.DBBundle
	gov    *governance.Service
	bus    *events.Bus
	svc    *taskcollab.Service
	store  *taskcollab.LocalFSStore
	nowMs  int64
	dir    string

	// Tenant A
	tntA   string
	wsA    string
	prjA   string
	taskA  string
	ownerA string
	memA   string
	memA2  string

	// Tenant B (isolation checks)
	tntB  string
	wsB   string
	prjB  string
	taskB string
	userB string
}

func setupTestEnv(t *testing.T) *testEnv {
	t.Helper()
	dir := t.TempDir()
	return setupTestEnvWith(t, dir, db.Config{
		Driver:      "sqlite",
		FilePath:    filepath.Join(dir, "taskcollab.db"),
		AutoMigrate: true,
	}, "")
}

// setupTestEnvWith seeds the two test tenants into cfg's database; slugSuffix keeps tenant slugs
// unique when the database is shared across runs (MySQL).
func setupTestEnvWith(t *testing.T, dir string, cfg db.Config, slugSuffix string) *testEnv {
	t.Helper()
	ctx := context.Background()
	bundle, err := db.Open(ctx, cfg)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = bundle.Close() })

	nowMs := time.Date(2026, 6, 15, 2, 30, 0, 0, time.UTC).UnixMilli() // 10:30 CST (AM slot)
	env := &testEnv{
		ctx:   ctx,
		db:    bundle,
		bus:   events.NewBus(),
		nowMs: nowMs,
		dir:   dir,
	}
	nowFn := func() int64 { return env.nowMs }

	env.gov = governance.NewService(governance.ServiceConfig{
		DB:      bundle,
		Mode:    "local",
		NowFunc: nowFn,
	})
	store, err := taskcollab.NewLocalFSStore(filepath.Join(dir, "attachments"))
	if err != nil {
		t.Fatalf("new localfs: %v", err)
	}
	env.store = store
	svc, err := taskcollab.NewService(taskcollab.Config{
		DB:           bundle,
		Quota:        env.gov.Quota,
		Audit:        env.gov.Audit,
		Events:       env.bus,
		Store:        store,
		MasterKey:    []byte("0123456789abcdef0123456789abcdef"),
		SignedURLTTL: 10 * time.Minute,
		NowFunc:      nowFn,
	})
	if err != nil {
		t.Fatalf("new taskcollab svc: %v", err)
	}
	env.svc = svc

	seedTenant := func(slug, plan string) (tntID, wsID, prjID, taskID, ownerID, memberID, member2ID string) {
		tntID = id.MustNew(id.PrefixTenant)
		wsID = id.MustNew(id.PrefixWorkspace)
		calID := id.MustNew(id.PrefixCalendar)
		prjID = id.MustNew(id.PrefixProject)
		taskID = id.MustNew(id.PrefixTask)
		ownerID = id.MustNew(id.PrefixUser)
		memberID = id.MustNew(id.PrefixUser)
		member2ID = id.MustNew(id.PrefixUser)

		err := bundle.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
			if _, err := tx.ExecContext(txCtx,
				`INSERT INTO phg_tenants (id, tenant_id, slug, name, plan_tier, status, created_at_ms, updated_at_ms) VALUES (?, ?, ?, ?, ?, 'active', ?, ?)`,
				tntID, tntID, slug, "Org "+slug, plan, nowMs, nowMs); err != nil {
				return err
			}
			for _, u := range []struct {
				id, email, name, role string
			}{
				{ownerID, slug + "-owner@example.com", "张总", "owner"},
				{memberID, slug + "-mem1@example.com", "李明", "member"},
				{member2ID, slug + "-mem2@example.com", "王芳", "member"},
			} {
				if _, err := tx.ExecContext(txCtx,
					`INSERT INTO phg_users (id, tenant_id, email, display_name, avatar_color, status, created_at_ms, updated_at_ms) VALUES (?, ?, ?, ?, '#4F46E5', 'active', ?, ?)`,
					u.id, tntID, u.email, u.name, nowMs, nowMs); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(txCtx,
				`INSERT INTO phg_workspaces (id, tenant_id, slug, name, is_default, created_by, created_at_ms, updated_at_ms) VALUES (?, ?, 'main', 'Main WS', 1, ?, ?, ?)`,
				wsID, tntID, ownerID, nowMs, nowMs); err != nil {
				return err
			}
			for _, m := range []struct{ uid, role string }{
				{ownerID, "owner"},
				{memberID, "member"},
				{member2ID, "member"},
			} {
				if _, err := tx.ExecContext(txCtx,
					`INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, created_at_ms, updated_at_ms) VALUES (?, ?, ?, ?, ?, ?)`,
					wsID, m.uid, tntID, m.role, nowMs, nowMs); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(txCtx,
				`INSERT INTO phg_calendars (id, tenant_id, code, name, workweek_mask, created_at_ms, updated_at_ms) VALUES (?, ?, 'std', 'Standard', 62, ?, ?)`,
				calID, tntID, nowMs, nowMs); err != nil {
				return err
			}
			if _, err := tx.ExecContext(txCtx,
				`INSERT INTO phg_projects (id, tenant_id, workspace_id, calendar_id, code, name, status, anchor_start_slot, calc_start_slot, calc_end_slot, owner_id, rev, created_at_ms, updated_at_ms) VALUES (?, ?, ?, ?, 'PRJ-1', 'Demo', 'active', 4700, 4700, 4720, ?, 1, ?, ?)`,
				prjID, tntID, wsID, calID, ownerID, nowMs, nowMs); err != nil {
				return err
			}
			_, err := tx.ExecContext(txCtx,
				`INSERT INTO phg_tasks (id, tenant_id, project_id, wbs_depth, sort_key, kanban_sort_key, is_summary, title, status, priority, allocation_pct, duration_half_days, constraint_start_slot, start_slot, end_slot, ls_slot, lf_slot, created_by, created_at_ms, updated_at_ms) VALUES (?, ?, ?, 1, 'V', 'V', 0, '核心接口联调', 'todo', 'high', 100, 4, -1, 4700, 4704, 4700, 4704, ?, ?, ?)`,
				taskID, tntID, prjID, ownerID, nowMs, nowMs)
			return err
		})
		if err != nil {
			t.Fatalf("seed tenant %s: %v", slug, err)
		}
		return
	}

	env.tntA, env.wsA, env.prjA, env.taskA, env.ownerA, env.memA, env.memA2 = seedTenant("acme-a"+slugSuffix, "free")
	env.tntB, env.wsB, env.prjB, env.taskB, env.userB, _, _ = seedTenant("beta-b"+slugSuffix, "free")
	return env
}

func rcFor(tntID, wsID, actorID, role string) reqctx.RequestContext {
	return reqctx.RequestContext{
		RequestID:      "req_test",
		TenantID:       tntID,
		ActorID:        actorID,
		BoundWorkspace: wsID,
		WorkspaceRole:  role,
		PrincipalType:  reqctx.PrincipalUserJWT,
		ClientIP:       "127.0.0.1",
	}
}

func makePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x % 256), G: uint8(y % 256), B: 180, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 200, G: 80, B: 40, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeGIF(t *testing.T, w, h int) []byte {
	t.Helper()
	pal := color.Palette{color.White, color.RGBA{R: 20, G: 120, B: 220, A: 255}}
	img := image.NewPaletted(image.Rect(0, 0, w, h), pal)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetColorIndex(x, y, uint8((x+y)%2))
		}
	}
	var buf bytes.Buffer
	if err := gif.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// ============================================================================
// 1. Storage (LocalFS path-traversal + S3 pure-stdlib SigV4)
// ============================================================================

func TestLocalFSStoreRoundtripAndPathTraversalHardening(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "attachments")
	store, err := taskcollab.NewLocalFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	if err := putBytes(ctx, store, "tnt_abc123", "thumbs/att_1.png", "image/png", []byte("hello-png")); err != nil {
		t.Fatalf("put valid: %v", err)
	}
	rc, sz, err := store.Get(ctx, "tnt_abc123", "thumbs/att_1.png")
	if err != nil {
		t.Fatalf("get valid: %v", err)
	}
	raw, _ := io.ReadAll(rc)
	_ = rc.Close()
	if sz != 9 || string(raw) != "hello-png" {
		t.Fatalf("unexpected read: sz=%d body=%q", sz, string(raw))
	}

	// Verify exact disk path <DataDir>/attachments/<tenantId>/<storageKey>.
	expectedDisk := filepath.Join(dir, "tnt_abc123", "thumbs", "att_1.png")
	if _, err := os.Stat(expectedDisk); err != nil {
		t.Fatalf("expected file at %s: %v", expectedDisk, err)
	}

	badKeys := []string{
		"../secret.txt",
		"thumbs/../../secret.txt",
		"/etc/passwd",
		`a\b`,
		"foo:bar",
		"foo\x00bar",
		".",
		"..",
		"",
	}
	for _, k := range badKeys {
		if err := putBytes(ctx, store, "tnt_abc123", k, "text/plain", []byte("x")); err == nil {
			t.Fatalf("expected traversal key %q to be rejected", k)
		}
	}
	for _, badTnt := range []string{"", "..", "../tnt", "tnt/sub", `tnt\sub`} {
		if err := putBytes(ctx, store, badTnt, "ok.txt", "text/plain", []byte("x")); err == nil {
			t.Fatalf("expected unsafe tenant %q to be rejected", badTnt)
		}
	}

	if err := store.Delete(ctx, "tnt_abc123", "thumbs/att_1.png"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, _, err := store.Get(ctx, "tnt_abc123", "thumbs/att_1.png"); !os.IsNotExist(err) {
		t.Fatalf("expected ErrNotExist after delete, got %v", err)
	}
}

func TestS3StorePureStdlibSigV4PutGetDelete(t *testing.T) {
	const (
		bucket    = "phasegrid-bucket"
		region    = "cn-hangzhou"
		accessKey = "AKIA_TEST_KEY"
		secretKey = "SECRET_TEST_VALUE_1234567890"
	)

	var mu sync.Mutex
	objects := make(map[string][]byte)
	var seenMethods []string

	// Mock S3/OSS server that independently verifies AWS Signature V4 on every request.
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		amzDate := r.Header.Get("X-Amz-Date")
		payloadHash := r.Header.Get("X-Amz-Content-Sha256")
		authHdr := r.Header.Get("Authorization")

		sum := sha256.Sum256(body)
		if payloadHash != hex.EncodeToString(sum[:]) {
			t.Errorf("payload hash mismatch: got %s", payloadHash)
			http.Error(w, "bad payload hash", http.StatusForbidden)
			return
		}
		if !strings.HasPrefix(authHdr, "AWS4-HMAC-SHA256 Credential="+accessKey+"/") {
			t.Errorf("missing SigV4 authorization header: %q", authHdr)
			http.Error(w, "bad auth", http.StatusForbidden)
			return
		}

		// Independently recompute expected SigV4 signature to prove cryptographic correctness.
		dateStamp := amzDate[:8]
		signedList := "host;x-amz-content-sha256;x-amz-date"
		canonHeaders := "host:" + r.Host + "\nx-amz-content-sha256:" + payloadHash + "\nx-amz-date:" + amzDate + "\n"
		if ct := r.Header.Get("Content-Type"); ct != "" {
			signedList = "content-type;host;x-amz-content-sha256;x-amz-date"
			canonHeaders = "content-type:" + ct + "\n" + canonHeaders
		}
		canonReq := strings.Join([]string{r.Method, r.URL.EscapedPath(), "", canonHeaders, signedList, payloadHash}, "\n")
		crHash := sha256.Sum256([]byte(canonReq))
		scope := dateStamp + "/" + region + "/s3/aws4_request"
		sts := strings.Join([]string{"AWS4-HMAC-SHA256", amzDate, scope, hex.EncodeToString(crHash[:])}, "\n")
		mac := func(k []byte, d string) []byte {
			h := hmac.New(sha256.New, k)
			h.Write([]byte(d))
			return h.Sum(nil)
		}
		kSign := mac(mac(mac(mac([]byte("AWS4"+secretKey), dateStamp), region), "s3"), "aws4_request")
		wantSig := hex.EncodeToString(mac(kSign, sts))
		if !strings.Contains(authHdr, "Signature="+wantSig) {
			t.Errorf("SigV4 signature mismatch for %s %s:\ngot:  %s\nwant: %s", r.Method, r.URL.Path, authHdr, wantSig)
			http.Error(w, "signature mismatch", http.StatusForbidden)
			return
		}

		mu.Lock()
		defer mu.Unlock()
		seenMethods = append(seenMethods, r.Method)
		switch r.Method {
		case http.MethodPut:
			objects[r.URL.Path] = append([]byte(nil), body...)
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			data, ok := objects[r.URL.Path]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
		case http.MethodDelete:
			delete(objects, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer ts.Close()

	fixedNow := func() time.Time { return time.Date(2026, 6, 15, 8, 0, 0, 0, time.UTC) }
	s3Store, err := taskcollab.NewS3Store(taskcollab.S3Config{
		Endpoint:   ts.URL,
		Bucket:     bucket,
		Region:     region,
		AccessKey:  accessKey,
		SecretKey:  secretKey,
		HTTPClient: ts.Client(),
		NowFunc:    fixedNow,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	payload := []byte("phasegrid-s3-binary-payload")
	if err := putBytes(ctx, s3Store, "tnt_01", "att_01.bin", "application/octet-stream", payload); err != nil {
		t.Fatalf("s3 put: %v", err)
	}
	rc, sz, err := s3Store.Get(ctx, "tnt_01", "att_01.bin")
	if err != nil {
		t.Fatalf("s3 get: %v", err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if sz != int64(len(payload)) || !bytes.Equal(got, payload) {
		t.Fatalf("s3 roundtrip mismatch: sz=%d got=%q", sz, string(got))
	}
	if err := s3Store.Delete(ctx, "tnt_01", "att_01.bin"); err != nil {
		t.Fatalf("s3 delete: %v", err)
	}
	if _, _, err := s3Store.Get(ctx, "tnt_01", "att_01.bin"); !os.IsNotExist(err) {
		t.Fatalf("expected ErrNotExist after s3 delete, got %v", err)
	}
	if !slices.Equal(seenMethods, []string{"PUT", "GET", "DELETE", "GET"}) {
		t.Fatalf("unexpected S3 methods: %v", seenMethods)
	}
}

// ============================================================================
// 2. Thumbnails (PNG / JPEG / GIF downscale <= 320px; WebP skipped)
// ============================================================================

func TestThumbnailGeneration(t *testing.T) {
	pngRaw := makePNG(t, 800, 400)
	tb, ext, mime, ok := taskcollab.GenerateThumbnail(context.Background(), "image/png", bytes.NewReader(pngRaw))
	if !ok || ext != ".png" || mime != "image/png" {
		t.Fatalf("png thumb failed: ok=%v ext=%q mime=%q", ok, ext, mime)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(tb))
	if err != nil || cfg.Width != 320 || cfg.Height != 160 {
		t.Fatalf("expected 320x160 png thumb, got %dx%d (err=%v)", cfg.Width, cfg.Height, err)
	}

	jpgRaw := makeJPEG(t, 600, 900)
	tb, ext, mime, ok = taskcollab.GenerateThumbnail(context.Background(), "image/jpeg", bytes.NewReader(jpgRaw))
	if !ok || ext != ".jpg" || mime != "image/jpeg" {
		t.Fatalf("jpg thumb failed: ok=%v ext=%q mime=%q", ok, ext, mime)
	}
	cfg, _, err = image.DecodeConfig(bytes.NewReader(tb))
	if err != nil || cfg.Height != 320 || cfg.Width > 320 {
		t.Fatalf("expected <=320 jpg thumb, got %dx%d (err=%v)", cfg.Width, cfg.Height, err)
	}

	gifRaw := makeGIF(t, 400, 400)
	tb, ext, mime, ok = taskcollab.GenerateThumbnail(context.Background(), "image/gif", bytes.NewReader(gifRaw))
	if !ok || ext != ".png" || mime != "image/png" {
		t.Fatalf("gif thumb failed: ok=%v ext=%q mime=%q", ok, ext, mime)
	}
	cfg, _, err = image.DecodeConfig(bytes.NewReader(tb))
	if err != nil || cfg.Width != 320 || cfg.Height != 320 {
		t.Fatalf("expected 320x320 gif thumb, got %dx%d", cfg.Width, cfg.Height)
	}

	// WebP must be stored without thumbnail per D09 §4.2.
	webpStub := append([]byte("RIFF\x1a\x00\x00\x00WEBPVP8 "), make([]byte, 20)...)
	if _, _, _, ok := taskcollab.GenerateThumbnail(context.Background(), "image/webp", bytes.NewReader(webpStub)); ok {
		t.Fatal("webp must not generate thumbnail")
	}
}

// ============================================================================
// 3. Attachments Lifecycle, Quota, Security, Signed URLs & Tenant Isolation
// ============================================================================

func TestAttachmentLifecycleQuotaSignedURLsAndIsolation(t *testing.T) {
	env := setupTestEnv(t)
	rcA := rcFor(env.tntA, env.wsA, env.memA, "member")
	rcB := rcFor(env.tntB, env.wsB, env.userB, "owner")

	var evMu sync.Mutex
	var seenEvents []events.Event
	env.bus.Subscribe(func(_ context.Context, ev events.Event) {
		evMu.Lock()
		seenEvents = append(seenEvents, ev)
		evMu.Unlock()
	})

	// 1. Upload PNG -> auto thumbnail + SHA-256 + event published.
	pngBytes := makePNG(t, 640, 320)
	att, err := env.svc.UploadAttachment(env.ctx, rcA, taskcollab.UploadAttachmentInput{
		ProjectID: env.prjA,
		OwnerType: taskcollab.OwnerTypeTask,
		OwnerID:   env.taskA,
		FileName:  "../../设计稿\u202E.png",
		Content:   bytes.NewReader(pngBytes),
	})
	if err != nil {
		t.Fatalf("upload png: %v", err)
	}
	if !att.HasThumb || att.MimeType != "image/png" || att.FileName != "设计稿.png" {
		t.Fatalf("unexpected attachment dto: %+v", att)
	}
	sum := sha256.Sum256(pngBytes)
	if att.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("sha256 mismatch")
	}

	// Verify thumbnail streams cleanly.
	thumbStream, err := env.svc.OpenThumbnail(env.ctx, rcA, env.prjA, att.ID)
	if err != nil {
		t.Fatalf("open thumb: %v", err)
	}
	thumbRaw, _ := io.ReadAll(thumbStream.Reader)
	_ = thumbStream.Reader.Close()
	if len(thumbRaw) == 0 || thumbStream.MimeType != "image/png" {
		t.Fatalf("invalid thumb stream: len=%d mime=%s", len(thumbRaw), thumbStream.MimeType)
	}

	// 2. Upload SVG -> detected as image/svg+xml, no thumb, flagged dangerous inline.
	svgBytes := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	svgAtt, err := env.svc.UploadAttachment(env.ctx, rcA, taskcollab.UploadAttachmentInput{
		ProjectID: env.prjA,
		OwnerType: taskcollab.OwnerTypeTask,
		OwnerID:   env.taskA,
		FileName:  "diagram.svg",
		Content:   bytes.NewReader(svgBytes),
	})
	if err != nil {
		t.Fatalf("upload svg: %v", err)
	}
	if svgAtt.MimeType != "image/svg+xml" || svgAtt.HasThumb {
		t.Fatalf("svg must be image/svg+xml without thumb: %+v", svgAtt)
	}
	if !taskcollab.IsDangerousInlineMIME(svgAtt.MimeType, svgAtt.FileName) {
		t.Fatal("svg must be flagged dangerous inline")
	}
	if cd := taskcollab.ContentDispositionAttachment(svgAtt.FileName); !strings.HasPrefix(cd, "attachment; ") {
		t.Fatalf("expected attachment disposition, got %q", cd)
	}

	// 3. Signed download URL works, rejects tampering, rejects expiry.
	signed, err := env.svc.CreateSignedDownload(env.ctx, rcA, env.prjA, att.ID)
	if err != nil {
		t.Fatalf("create signed download: %v", err)
	}
	dlStream, err := env.svc.OpenAttachmentBySignedToken(env.ctx, signed.Token)
	if err != nil {
		t.Fatalf("open signed: %v", err)
	}
	dlBytes, _ := io.ReadAll(dlStream.Reader)
	_ = dlStream.Reader.Close()
	if !bytes.Equal(dlBytes, pngBytes) {
		t.Fatal("signed download bytes mismatch")
	}
	if _, err := env.svc.OpenAttachmentBySignedToken(env.ctx, signed.Token+"tamper"); err == nil {
		t.Fatal("expected tampered token to fail")
	}
	env.nowMs += (11 * time.Minute).Milliseconds()
	if _, err := env.svc.OpenAttachmentBySignedToken(env.ctx, signed.Token); err == nil {
		t.Fatal("expected expired signed token to fail")
	}
	env.nowMs -= (11 * time.Minute).Milliseconds()

	// 4. Tenant B cannot list, download, or delete Tenant A's attachments.
	if _, err := env.svc.ListAttachments(env.ctx, rcB, env.prjA, "", ""); err == nil {
		t.Fatal("cross-tenant list must fail")
	}
	if _, err := env.svc.OpenAttachmentDirect(env.ctx, rcB, env.prjA, att.ID); err == nil {
		t.Fatal("cross-tenant download must fail")
	}
	if err := env.svc.DeleteAttachment(env.ctx, rcB, env.prjA, att.ID); err == nil {
		t.Fatal("cross-tenant delete must fail")
	}

	// 5. Storage usage reflects uploaded bytes and free tier 1 GiB limit.
	usage, err := env.svc.GetWorkspaceStorageUsage(env.ctx, rcA, env.wsA)
	if err != nil {
		t.Fatalf("storage usage: %v", err)
	}
	wantBytes := int64(len(pngBytes) + len(svgBytes))
	if usage.UsedBytes != wantBytes || usage.LimitBytes != (1<<30) || usage.FileCount != 2 {
		t.Fatalf("unexpected usage: %+v", usage)
	}

	// 6. Quota enforcement: insert a synthetic large row leaving 100 bytes free -> 200-byte upload returns 402!
	remaining := (1 << 30) - wantBytes - 100
	if _, err := env.db.ExecContext(env.ctx, `
		INSERT INTO phg_attachments (id, tenant_id, workspace_id, project_id, owner_type, owner_id, storage_driver, storage_key, thumb_key, file_name, mime_type, size_bytes, sha256, uploaded_by, created_at_ms)
		VALUES ('att_quota_filler', ?, ?, ?, 'task', ?, 'localfs', 'filler.bin', '', 'filler.bin', 'application/octet-stream', ?, '0000', ?, ?)`,
		env.tntA, env.wsA, env.prjA, env.taskA, remaining, env.ownerA, env.nowMs,
	); err != nil {
		t.Fatalf("seed filler: %v", err)
	}
	_, qErr := env.svc.UploadAttachment(env.ctx, rcA, taskcollab.UploadAttachmentInput{
		ProjectID: env.prjA,
		OwnerType: taskcollab.OwnerTypeTask,
		OwnerID:   env.taskA,
		FileName:  "over-quota.txt",
		Content:   bytes.NewReader(bytes.Repeat([]byte("A"), 200)),
	})
	if qErr == nil || errs.FromError(qErr).HTTPStatus != http.StatusPaymentRequired {
		t.Fatalf("expected 402 quota error, got %v", qErr)
	}
	// Clean filler row before delete check.
	_, _ = env.db.ExecContext(env.ctx, `DELETE FROM phg_attachments WHERE id = 'att_quota_filler'`)

	// 7. Delete attachment -> writes audit log + publishes attachment.deleted + removes blobs.
	if err := env.svc.DeleteAttachment(env.ctx, rcA, env.prjA, att.ID); err != nil {
		t.Fatalf("delete attachment: %v", err)
	}
	if err := env.bus.Drain(env.ctx); err != nil {
		t.Fatal(err)
	}
	evMu.Lock()
	var evTypes []string
	for _, ev := range seenEvents {
		evTypes = append(evTypes, ev.Type)
	}
	evMu.Unlock()
	if !slices.Contains(evTypes, events.AttachmentAdded) || !slices.Contains(evTypes, events.AttachmentDeleted) {
		t.Fatalf("expected attachment.added and attachment.deleted events, got %v", evTypes)
	}
	rep, err := env.gov.Audit.VerifyTenantChain(env.ctx, env.tntA)
	if err != nil || !rep.Verified || rep.CheckedCount < 1 {
		t.Fatalf("audit chain verification failed: %+v err=%v", rep, err)
	}
}

// ============================================================================
// 4. Rich Comments, @mentions & Status Auto-Fill
// ============================================================================

func TestRichCommentsMentionsPermissionsAndAutoFill(t *testing.T) {
	env := setupTestEnv(t)
	rcOwner := rcFor(env.tntA, env.wsA, env.ownerA, "owner")
	rcMem1 := rcFor(env.tntA, env.wsA, env.memA, "member")
	rcMem2 := rcFor(env.tntA, env.wsA, env.memA2, "member")
	rcTenantB := rcFor(env.tntB, env.wsB, env.userB, "owner")

	var evMu sync.Mutex
	var commentEvents []events.Event
	env.bus.Subscribe(func(_ context.Context, ev events.Event) {
		if ev.Type == events.CommentCreated {
			evMu.Lock()
			commentEvents = append(commentEvents, ev)
			evMu.Unlock()
		}
	})

	// Upload an attachment to embed inside the comment.
	att, err := env.svc.UploadAttachment(env.ctx, rcMem1, taskcollab.UploadAttachmentInput{
		ProjectID: env.prjA,
		OwnerType: taskcollab.OwnerTypeTask,
		OwnerID:   env.taskA,
		FileName:  "screenshot.png",
		Content:   bytes.NewReader(makePNG(t, 120, 80)),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Mention valid member (memA2), duplicate valid member (memA2), AND cross-tenant user (userB) -> only memA2 persisted!
	body := "请 @[王芳](user:" + env.memA2 + ") 协助联调，再次提醒 @[王芳](user:" + env.memA2 + ")；忽略跨租户 @[外部人](user:" + env.userB + ")"
	created, err := env.svc.CreateComment(env.ctx, rcMem1, taskcollab.CreateCommentInput{
		ProjectID:     env.prjA,
		TaskID:        env.taskA,
		Body:          body,
		AttachmentIDs: []string{att.ID},
	})
	if err != nil {
		t.Fatalf("create comment: %v", err)
	}
	if len(created.Mentions) != 1 || created.Mentions[0].UserID != env.memA2 {
		t.Fatalf("expected exactly 1 valid tenant mention (%s), got %+v", env.memA2, created.Mentions)
	}
	if len(created.Attachments) != 1 || created.Attachments[0].ID != att.ID {
		t.Fatalf("expected hydrated comment attachment, got %+v", created.Attachments)
	}

	// Verify phg_comment_mentions row directly in DB.
	var mentionCnt int
	if err := env.db.QueryRowContext(env.ctx,
		`SELECT COUNT(1) FROM phg_comment_mentions WHERE tenant_id = ? AND comment_id = ? AND user_id = ?`,
		env.tntA, created.ID, env.memA2).Scan(&mentionCnt); err != nil || mentionCnt != 1 {
		t.Fatalf("expected 1 row in phg_comment_mentions, got %d (err=%v)", mentionCnt, err)
	}

	// Verify CommentCreated event delivered with full body.
	if err := env.bus.Drain(env.ctx); err != nil {
		t.Fatal(err)
	}
	evMu.Lock()
	if len(commentEvents) != 1 {
		t.Fatalf("expected 1 comment.created event, got %d", len(commentEvents))
	}
	cp, ok := commentEvents[0].Payload.(events.CommentPayload)
	evMu.Unlock()
	if !ok || cp.CommentID != created.ID || cp.Text != body {
		t.Fatalf("unexpected comment event payload: %+v", cp)
	}

	// List comments returns hydrated attachments and mentions.
	list, err := env.svc.ListComments(env.ctx, rcMem2, env.prjA, env.taskA)
	if err != nil || len(list) != 1 || len(list[0].Mentions) != 1 || len(list[0].Attachments) != 1 {
		t.Fatalf("unexpected comment list: %+v err=%v", list, err)
	}

	// Tenant B cannot read or delete Tenant A comments.
	if _, err := env.svc.ListComments(env.ctx, rcTenantB, env.prjA, env.taskA); err == nil {
		t.Fatal("cross-tenant list comments must fail")
	}

	// Non-author non-admin member (memA2) cannot delete memA1's comment -> 403!
	if err := env.svc.DeleteComment(env.ctx, rcMem2, env.prjA, env.taskA, created.ID, "member"); err == nil || errs.FromError(err).HTTPStatus != http.StatusForbidden {
		t.Fatalf("expected 403 for non-author non-admin delete, got %v", err)
	}

	// Owner/admin can delete memA1's comment, cleaning up mentions.
	if err := env.svc.DeleteComment(env.ctx, rcOwner, env.prjA, env.taskA, created.ID, "owner"); err != nil {
		t.Fatalf("admin delete comment failed: %v", err)
	}
	listAfter, err := env.svc.ListComments(env.ctx, rcOwner, env.prjA, env.taskA)
	if err != nil || len(listAfter) != 0 {
		t.Fatalf("expected 0 active comments after delete, got %d (err=%v)", len(listAfter), err)
	}
	if err := env.db.QueryRowContext(env.ctx, `SELECT COUNT(1) FROM phg_comment_mentions WHERE comment_id = ?`, created.ID).Scan(&mentionCnt); err != nil || mentionCnt != 0 {
		t.Fatalf("expected mentions removed on comment delete, got %d", mentionCnt)
	}

	// Status change auto-fill (D09 §4.3): in_progress fills actual_start_slot; done fills actual_end_slot; manual value kept.
	if _, err := env.db.ExecContext(env.ctx, `UPDATE phg_tasks SET status = 'in_progress' WHERE id = ?`, env.taskA); err != nil {
		t.Fatal(err)
	}
	newRev, changed, err := env.svc.AutoFillActualDatesOnStatusChange(env.ctx, events.Event{
		Type:       events.TaskStatusChanged,
		TenantID:   env.tntA,
		ProjectID:  env.prjA,
		TargetType: events.TargetTask,
		TargetID:   env.taskA,
		Changes:    map[string]events.Change{events.TaskFieldStatus: {Before: "todo", After: "in_progress"}},
	})
	if err != nil || !changed || newRev < 2 {
		t.Fatalf("expected actual_start_slot auto-fill, got rev=%d changed=%v err=%v", newRev, changed, err)
	}
	var actStart, actEnd *int
	if err := env.db.QueryRowContext(env.ctx, `SELECT actual_start_slot, actual_end_slot FROM phg_tasks WHERE id = ?`, env.taskA).Scan(&actStart, &actEnd); err != nil {
		t.Fatal(err)
	}
	if actStart == nil || actEnd != nil {
		t.Fatalf("expected actualStart set and actualEnd nil, got start=%v end=%v", actStart, actEnd)
	}
	savedStart := *actStart

	// Advance clock by 2 days and mark done -> fills actual_end_slot while preserving savedStart.
	env.nowMs += (48 * time.Hour).Milliseconds()
	if _, err := env.db.ExecContext(env.ctx, `UPDATE phg_tasks SET status = 'done' WHERE id = ?`, env.taskA); err != nil {
		t.Fatal(err)
	}
	_, changed, err = env.svc.AutoFillActualDatesOnStatusChange(env.ctx, events.Event{
		Type:       events.TaskStatusChanged,
		TenantID:   env.tntA,
		ProjectID:  env.prjA,
		TargetType: events.TargetTask,
		TargetID:   env.taskA,
		Changes:    map[string]events.Change{events.TaskFieldStatus: {Before: "in_progress", After: "done"}},
	})
	if err != nil || !changed {
		t.Fatalf("expected actual_end_slot auto-fill: changed=%v err=%v", changed, err)
	}
	if err := env.db.QueryRowContext(env.ctx, `SELECT actual_start_slot, actual_end_slot FROM phg_tasks WHERE id = ?`, env.taskA).Scan(&actStart, &actEnd); err != nil {
		t.Fatal(err)
	}
	if actStart == nil || *actStart != savedStart || actEnd == nil || *actEnd != savedStart+4 {
		t.Fatalf("expected start=%d end=%d, got start=%v end=%v", savedStart, savedStart+4, actStart, actEnd)
	}
}

func TestTaskCollabSecurityHardeningP1P2(t *testing.T) {
	env := setupTestEnv(t)

	// Create a tenant user who is NOT a member of wsA.
	outsiderID := id.MustNew(id.PrefixUser)
	if _, err := env.db.ExecContext(env.ctx,
		`INSERT INTO phg_users (id, tenant_id, email, display_name, avatar_color, status, created_at_ms, updated_at_ms) VALUES (?, ?, 'out@example.com', '外空间人', '#111111', 'active', ?, ?)`,
		outsiderID, env.tntA, env.nowMs, env.nowMs); err != nil {
		t.Fatal(err)
	}

	// Mark prjA private and add ONLY memA (NOT memA2) as project member; ownerA is workspace owner so always eligible.
	if _, err := env.db.ExecContext(env.ctx, `UPDATE phg_projects SET visibility = 'private', owner_id = ? WHERE id = ?`, env.memA, env.prjA); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.ExecContext(env.ctx, `
		INSERT INTO phg_project_members (project_id, user_id, tenant_id, role, created_by, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, 'editor', ?, ?, ?)`,
		env.prjA, env.memA, env.tntA, env.ownerA, env.nowMs, env.nowMs); err != nil {
		t.Fatal(err)
	}

	rcOwner := rcFor(env.tntA, env.wsA, env.ownerA, "owner")
	rcMem1 := rcFor(env.tntA, env.wsA, env.memA, "member")

	// P1-2: Comment mentioning ownerA (ws owner -> allowed), memA (project member -> allowed),
	// memA2 (ws member but NOT in private project -> filtered out!), outsiderID (same tenant, not in ws -> filtered out!).
	body := "通知 @[张总](user:" + env.ownerA + ") @[李明](user:" + env.memA + ") @[王芳](user:" + env.memA2 + ") @[外空间人](user:" + outsiderID + ")"
	cmt, err := env.svc.CreateComment(env.ctx, rcOwner, taskcollab.CreateCommentInput{
		ProjectID: env.prjA,
		TaskID:    env.taskA,
		Body:      body,
	})
	if err != nil {
		t.Fatalf("CreateComment on private project: %v", err)
	}
	gotIDs := make([]string, 0, len(cmt.Mentions))
	for _, m := range cmt.Mentions {
		gotIDs = append(gotIDs, m.UserID)
	}
	if len(gotIDs) != 2 || !slices.Contains(gotIDs, env.ownerA) || !slices.Contains(gotIDs, env.memA) {
		t.Fatalf("private project mentions must include only ownerA and memA (never memA2 or outsider), got %v", gotIDs)
	}

	// P2-5: memA is phg_projects.owner_id, but their effective project role is 'editor' (not owner/admin/manager).
	// They MUST NOT be able to delete ownerA's comment via owner_id bypass!
	if err := env.svc.DeleteComment(env.ctx, rcMem1, env.prjA, env.taskA, cmt.ID, "editor"); err == nil || errs.FromError(err).HTTPStatus != http.StatusForbidden {
		t.Fatalf("expected 403 for non-manager project owner_id deleting another user's comment, got %v", err)
	}
	// Also test with empty callerWorkspaceRole (DB fallback resolves 'editor' from phg_project_members).
	if err := env.svc.DeleteComment(env.ctx, rcMem1, env.prjA, env.taskA, cmt.ID, ""); err == nil || errs.FromError(err).HTTPStatus != http.StatusForbidden {
		t.Fatalf("expected 403 on empty callerRole fallback for editor project owner_id, got %v", err)
	}
	// Elevating memA to project 'manager' allows moderation delete.
	if _, err := env.db.ExecContext(env.ctx, `UPDATE phg_project_members SET role = 'manager' WHERE project_id = ? AND user_id = ?`, env.prjA, env.memA); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.DeleteComment(env.ctx, rcMem1, env.prjA, env.taskA, cmt.ID, ""); err != nil {
		t.Fatalf("effective project manager should moderate/delete comment: %v", err)
	}
}

func putBytes(ctx context.Context, store taskcollab.ObjectStore, tenantID, key, contentType string, data []byte) error {
	sum := sha256.Sum256(data)
	return store.Put(ctx, tenantID, key, contentType, bytes.NewReader(data), int64(len(data)), hex.EncodeToString(sum[:]))
}

// allocatedBytes reports the bytes allocated on the heap while fn runs.
func allocatedBytes(fn func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

func encodeGrayPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestThumbnailMemoryBounds(t *testing.T) {
	ctx := context.Background()

	// 3000x3000 = 9 MP exceeds the 8 MP thumbnail cap: rejected from the header, no pixel decode.
	huge := encodeGrayPNG(t, 3000, 3000)
	var ok bool
	alloc := allocatedBytes(func() {
		_, _, _, ok = taskcollab.GenerateThumbnail(ctx, "image/png", bytes.NewReader(huge))
	})
	if ok {
		t.Fatal("9 MP image must not get a thumbnail")
	}
	if alloc > 1<<20 {
		t.Fatalf("oversized image allocated %d bytes; it must be rejected before decoding", alloc)
	}

	// 2000x2000 gray decodes to 4 MB. Downscaling must sample that buffer directly rather than
	// converting it into a 16 MB full-size NRGBA copy.
	gray := encodeGrayPNG(t, 2000, 2000)
	var tb []byte
	alloc = allocatedBytes(func() {
		tb, _, _, ok = taskcollab.GenerateThumbnail(ctx, "image/png", bytes.NewReader(gray))
	})
	if !ok {
		t.Fatal("4 MP image should get a thumbnail")
	}
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(tb)); err != nil || cfg.Width != 320 || cfg.Height != 320 {
		t.Fatalf("expected 320x320 thumb, got %+v err=%v", cfg, err)
	}
	if alloc > 8<<20 {
		t.Fatalf("thumbnail of a 4 MB decoded image allocated %d bytes; full-size copy suspected", alloc)
	}
}

// patternFile is a seekable synthetic file whose bytes are computed from the offset, so a large
// upload needs no backing buffer in the test either.
type patternFile struct{ size, off int64 }

func (p *patternFile) Read(b []byte) (int, error) {
	if p.off >= p.size {
		return 0, io.EOF
	}
	n := int(min(int64(len(b)), p.size-p.off))
	for i := range n {
		pos := p.off + int64(i)
		b[i] = byte(pos*31 + pos>>9)
	}
	p.off += int64(n)
	return n, nil
}

func (p *patternFile) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
		p.off = offset
	case io.SeekCurrent:
		p.off += offset
	case io.SeekEnd:
		p.off = p.size + offset
	}
	return p.off, nil
}

// discardStore hashes and counts streamed bytes without keeping them.
type discardStore struct {
	mu       sync.Mutex
	written  map[string]int64
	sums     map[string]string
	declared map[string]string
}

func (d *discardStore) Driver() string { return taskcollab.StorageDriverLocalFS }

func (d *discardStore) Put(_ context.Context, _, key, _ string, body io.Reader, size int64, payloadSHA256 string) error {
	h := sha256.New()
	n, err := io.Copy(h, body)
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.written[key] = n
	d.sums[key] = hex.EncodeToString(h.Sum(nil))
	d.declared[key] = payloadSHA256
	if n != size {
		return io.ErrUnexpectedEOF
	}
	return nil
}

func (d *discardStore) Get(context.Context, string, string) (io.ReadCloser, int64, error) {
	return nil, 0, os.ErrNotExist
}

func (d *discardStore) Delete(context.Context, string, string) error { return nil }

func (d *discardStore) List(context.Context, func(taskcollab.StoredObject) error) error { return nil }

func TestUploadAttachmentStreamsLargeFiles(t *testing.T) {
	env := setupTestEnv(t)
	store := &discardStore{written: map[string]int64{}, sums: map[string]string{}, declared: map[string]string{}}
	svc, err := taskcollab.NewService(taskcollab.Config{
		DB:        env.db,
		Events:    env.bus,
		Store:     store,
		MasterKey: []byte("0123456789abcdef0123456789abcdef"),
		NowFunc:   func() int64 { return env.nowMs },
	})
	if err != nil {
		t.Fatal(err)
	}

	const size = taskcollab.MaxAttachmentSizeBytes
	wantHash := sha256.New()
	if _, err := io.Copy(wantHash, &patternFile{size: size}); err != nil {
		t.Fatal(err)
	}
	wantSum := hex.EncodeToString(wantHash.Sum(nil))

	var att *taskcollab.AttachmentDTO
	alloc := allocatedBytes(func() {
		att, err = svc.UploadAttachment(env.ctx, rcFor(env.tntA, env.wsA, env.memA, "member"), taskcollab.UploadAttachmentInput{
			ProjectID: env.prjA,
			OwnerType: taskcollab.OwnerTypeTask,
			OwnerID:   env.taskA,
			FileName:  "dump.bin",
			Content:   &patternFile{size: size},
		})
	})
	if err != nil {
		t.Fatalf("upload 50 MiB: %v", err)
	}
	if att.SizeBytes != size || att.SHA256 != wantSum {
		t.Fatalf("unexpected attachment metadata: size=%d sha=%s", att.SizeBytes, att.SHA256)
	}
	var key string
	for k := range store.written {
		key = k
	}
	if store.written[key] != size || store.sums[key] != wantSum || store.declared[key] != wantSum {
		t.Fatalf("store received %d bytes sum=%s declared=%s", store.written[key], store.sums[key], store.declared[key])
	}
	// Buffering the file would cost at least 50 MiB; streaming needs only copy buffers.
	if alloc > 8<<20 {
		t.Fatalf("uploading %d bytes allocated %d bytes; the upload must be streamed", size, alloc)
	}
}
