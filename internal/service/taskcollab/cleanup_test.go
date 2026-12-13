package taskcollab_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/service/taskcollab"
)

func (env *testEnv) upload(t *testing.T, actorID, ownerType, ownerID, name string) *taskcollab.AttachmentDTO {
	t.Helper()
	att, err := env.svc.UploadAttachment(env.ctx, rcFor(env.tntA, env.wsA, actorID, "member"), taskcollab.UploadAttachmentInput{
		ProjectID: env.prjA, OwnerType: ownerType, OwnerID: ownerID, FileName: name,
		Content: bytes.NewReader([]byte("payload of " + name)),
	})
	if err != nil {
		t.Fatalf("upload %s: %v", name, err)
	}
	return att
}

func (env *testEnv) attachmentIDs(t *testing.T) []string {
	t.Helper()
	list, err := env.svc.ListAttachments(env.ctx, rcFor(env.tntA, env.wsA, env.ownerA, "owner"), env.prjA, "", "")
	if err != nil {
		t.Fatalf("list attachments: %v", err)
	}
	ids := make([]string, 0, len(list))
	for _, a := range list {
		ids = append(ids, a.ID)
	}
	slices.Sort(ids)
	return ids
}

func (env *testEnv) blobExists(t *testing.T, attID string) bool {
	t.Helper()
	found := false
	_ = env.store.List(env.ctx, func(obj taskcollab.StoredObject) error {
		if strings.HasPrefix(obj.Key, attID) {
			found = true
		}
		return nil
	})
	return found
}

func sortedIDs(ids ...string) []string {
	slices.Sort(ids)
	return ids
}

func TestDeletedCommentRemovesItsAttachments(t *testing.T) {
	testDeletedCommentRemovesItsAttachments(t, setupTestEnv(t))
}

func testDeletedCommentRemovesItsAttachments(t *testing.T, env *testEnv) {
	rcMem := rcFor(env.tntA, env.wsA, env.memA, "member")
	rcMem2 := rcFor(env.tntA, env.wsA, env.memA2, "member")

	// The comment composer uploads pasted files as task attachments, then references them.
	pasted := env.upload(t, env.memA, taskcollab.OwnerTypeTask, env.taskA, "pasted.txt")
	shared := env.upload(t, env.memA, taskcollab.OwnerTypeTask, env.taskA, "shared.txt")
	othersFile := env.upload(t, env.memA2, taskcollab.OwnerTypeTask, env.taskA, "others.txt")

	c1, err := env.svc.CreateComment(env.ctx, rcMem, taskcollab.CreateCommentInput{
		ProjectID: env.prjA, TaskID: env.taskA, Body: "见附件", AttachmentIDs: []string{pasted.ID, shared.ID, othersFile.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.CreateComment(env.ctx, rcMem2, taskcollab.CreateCommentInput{
		ProjectID: env.prjA, TaskID: env.taskA, Body: "引用同一文件", AttachmentIDs: []string{shared.ID},
	}); err != nil {
		t.Fatal(err)
	}
	owned := env.upload(t, env.memA, taskcollab.OwnerTypeComment, c1.ID, "owned.txt")

	if err := env.svc.DeleteComment(env.ctx, rcMem, env.prjA, env.taskA, c1.ID, "member"); err != nil {
		t.Fatalf("delete comment: %v", err)
	}

	// Kept: still referenced by another live comment, or uploaded by someone else.
	if got, want := env.attachmentIDs(t), sortedIDs(shared.ID, othersFile.ID); !slices.Equal(got, want) {
		t.Fatalf("attachments after comment delete = %v, want %v", got, want)
	}
	for _, id := range []string{pasted.ID, owned.ID} {
		if env.blobExists(t, id) {
			t.Fatalf("blob of %s must be deleted with the comment", id)
		}
	}
	usage, err := env.svc.GetWorkspaceStorageUsage(env.ctx, rcFor(env.tntA, env.wsA, env.ownerA, "owner"), env.wsA)
	if err != nil || usage.FileCount != 2 {
		t.Fatalf("storage usage must drop to 2 files, got %+v err=%v", usage, err)
	}
}

func TestDeletedTaskAndMilestoneRemoveAttachments(t *testing.T) {
	testDeletedTaskAndMilestoneRemoveAttachments(t, setupTestEnv(t))
}

func testDeletedTaskAndMilestoneRemoveAttachments(t *testing.T, env *testEnv) {
	rcMem := rcFor(env.tntA, env.wsA, env.memA, "member")

	mlsID := "mls_" + env.tntA
	if _, err := env.db.ExecContext(env.ctx, `
		INSERT INTO phg_milestones (id, tenant_id, project_id, name, target_slot, predicted_slot, sort_key, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, '上线', 4710, 4710, 'V', ?, ?)`, mlsID, env.tntA, env.prjA, env.nowMs, env.nowMs); err != nil {
		t.Fatal(err)
	}
	taskFile := env.upload(t, env.memA, taskcollab.OwnerTypeTask, env.taskA, "task.txt")
	mlsFile := env.upload(t, env.memA, taskcollab.OwnerTypeMilestone, mlsID, "mls.txt")
	cmt, err := env.svc.CreateComment(env.ctx, rcMem, taskcollab.CreateCommentInput{ProjectID: env.prjA, TaskID: env.taskA, Body: "评论"})
	if err != nil {
		t.Fatal(err)
	}
	cmtFile := env.upload(t, env.memA, taskcollab.OwnerTypeComment, cmt.ID, "comment.txt")

	// Milestone delete removes only the milestone's attachment.
	if _, err := env.db.ExecContext(env.ctx, `DELETE FROM phg_milestones WHERE id = ?`, mlsID); err != nil {
		t.Fatal(err)
	}
	env.svc.HandleDomainEvent(env.ctx, events.Event{Type: events.MilestoneDeleted, TenantID: env.tntA, ProjectID: env.prjA, TargetID: mlsID})
	if got, want := env.attachmentIDs(t), sortedIDs(taskFile.ID, cmtFile.ID); !slices.Equal(got, want) {
		t.Fatalf("after milestone delete = %v, want %v", got, want)
	}
	if env.blobExists(t, mlsFile.ID) {
		t.Fatal("milestone attachment blob must be deleted")
	}

	// Task delete cascades its comments; both the task's and the comments' attachments go.
	if _, err := env.db.ExecContext(env.ctx, `DELETE FROM phg_tasks WHERE id = ?`, env.taskA); err != nil {
		t.Fatal(err)
	}
	env.svc.HandleDomainEvent(env.ctx, events.Event{Type: events.TaskDeleted, TenantID: env.tntA, ProjectID: env.prjA, TargetID: env.taskA})
	if got := env.attachmentIDs(t); len(got) != 0 {
		t.Fatalf("after task delete attachments = %v, want none", got)
	}
	for _, id := range []string{taskFile.ID, cmtFile.ID} {
		if env.blobExists(t, id) {
			t.Fatalf("blob of %s must be deleted with the task", id)
		}
	}
}

func TestSweepOrphanAttachmentsRemovesOrphanRowsAndBlobs(t *testing.T) {
	testSweepOrphanAttachments(t, setupTestEnv(t))
}

func testSweepOrphanAttachments(t *testing.T, env *testEnv) {
	kept := env.upload(t, env.memA, taskcollab.OwnerTypeTask, env.taskA, "kept.png")

	// A RAID item delete publishes no event, so its attachment row is only caught by the sweep.
	raidFile := env.upload(t, env.memA, taskcollab.OwnerTypeTask, env.taskA, "raid.txt")
	if _, err := env.db.ExecContext(env.ctx, `UPDATE phg_attachments SET owner_type = 'raid', owner_id = 'raid_gone' WHERE id = ?`, raidFile.ID); err != nil {
		t.Fatal(err)
	}
	// A project delete cascades the rows away and leaves blobs with no row at all.
	if err := putBytes(env.ctx, env.store, env.tntA, "att_left_by_project_delete.bin", "application/octet-stream", []byte("x")); err != nil {
		t.Fatal(err)
	}

	// Inside the grace window unreferenced blobs survive (their upload may not have committed yet).
	env.nowMs = time.Now().UnixMilli()
	rows, blobs, err := env.svc.SweepOrphanAttachments(env.ctx)
	if err != nil || rows != 1 || blobs != 0 {
		t.Fatalf("sweep within grace: rows=%d blobs=%d err=%v", rows, blobs, err)
	}

	env.nowMs = time.Now().Add(7 * time.Hour).UnixMilli()
	rows, blobs, err = env.svc.SweepOrphanAttachments(env.ctx)
	if err != nil || rows != 0 || blobs != 1 {
		t.Fatalf("sweep after grace: rows=%d blobs=%d err=%v", rows, blobs, err)
	}
	if got := env.attachmentIDs(t); !slices.Equal(got, []string{kept.ID}) {
		t.Fatalf("attachments after sweep = %v, want only %s", got, kept.ID)
	}
	var keys []string
	_ = env.store.List(env.ctx, func(obj taskcollab.StoredObject) error {
		keys = append(keys, obj.Key)
		return nil
	})
	if len(keys) != 1 || !strings.HasPrefix(keys[0], kept.ID) {
		t.Fatalf("only the kept attachment blob may remain, got %v", keys)
	}
	rc, _, err := env.store.Get(env.ctx, env.tntA, keys[0])
	if err != nil {
		t.Fatalf("kept blob unreadable: %v", err)
	}
	_ = rc.Close()
}

// sigV4CanonicalQuery is an independent SigV4 query canonicalizer for the fake S3 server.
func sigV4CanonicalQuery(q url.Values) string {
	var parts []string
	for k, vs := range q {
		for _, v := range vs {
			enc := func(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }
			parts = append(parts, enc(k)+"="+enc(v))
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, "&")
}

func TestS3StoreListPagesWithSignedQuery(t *testing.T) {
	const (
		bucket    = "phasegrid-bucket"
		region    = "cn-hangzhou"
		accessKey = "AKIA_TEST_KEY"
		secretKey = "SECRET_TEST_VALUE_1234567890"
	)
	keys := []string{"tnt_a/att_1.bin", "tnt_a/thumbs/att_1.png", "tnt_b/att_2.bin", "not-a-tenant!/x"}
	var mu sync.Mutex
	deleted := map[string]bool{}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		amzDate := r.Header.Get("X-Amz-Date")
		payloadHash := r.Header.Get("X-Amz-Content-Sha256")
		canonHeaders := "host:" + r.Host + "\nx-amz-content-sha256:" + payloadHash + "\nx-amz-date:" + amzDate + "\n"
		canonReq := strings.Join([]string{r.Method, r.URL.EscapedPath(), sigV4CanonicalQuery(r.URL.Query()), canonHeaders,
			"host;x-amz-content-sha256;x-amz-date", payloadHash}, "\n")
		crHash := sha256.Sum256([]byte(canonReq))
		scope := amzDate[:8] + "/" + region + "/s3/aws4_request"
		sts := strings.Join([]string{"AWS4-HMAC-SHA256", amzDate, scope, hex.EncodeToString(crHash[:])}, "\n")
		mac := func(k []byte, d string) []byte {
			h := hmac.New(sha256.New, k)
			h.Write([]byte(d))
			return h.Sum(nil)
		}
		kSign := mac(mac(mac(mac([]byte("AWS4"+secretKey), amzDate[:8]), region), "s3"), "aws4_request")
		if !strings.Contains(r.Header.Get("Authorization"), "Signature="+hex.EncodeToString(mac(kSign, sts))) {
			t.Errorf("SigV4 signature mismatch for %s %s?%s", r.Method, r.URL.Path, r.URL.RawQuery)
			http.Error(w, "signature mismatch", http.StatusForbidden)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodDelete {
			deleted[strings.TrimPrefix(r.URL.Path, "/"+bucket+"/")] = true
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.URL.Path != "/"+bucket || r.URL.Query().Get("list-type") != "2" {
			http.NotFound(w, r)
			return
		}
		// One key per page, with a continuation token that needs query escaping.
		idx := 0
		if tok := r.URL.Query().Get("continuation-token"); tok != "" {
			_, _ = fmt.Sscanf(tok, "page/%d=", &idx)
		}
		next := ""
		if idx+1 < len(keys) {
			next = fmt.Sprintf("<NextContinuationToken>page/%d=</NextContinuationToken>", idx+1)
		}
		_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><ListBucketResult><Contents><Key>%s</Key><LastModified>2026-06-01T08:00:00.000Z</LastModified></Contents><IsTruncated>%t</IsTruncated>%s</ListBucketResult>`,
			keys[idx], next != "", next)
	}))
	defer ts.Close()

	store, err := taskcollab.NewS3Store(taskcollab.S3Config{
		Endpoint: ts.URL, Bucket: bucket, Region: region, AccessKey: accessKey, SecretKey: secretKey,
		HTTPClient: ts.Client(), NowFunc: func() time.Time { return time.Date(2026, 6, 15, 8, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	err = store.List(context.Background(), func(obj taskcollab.StoredObject) error {
		if !obj.ModTime.Equal(time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC)) {
			t.Errorf("unexpected mod time %v", obj.ModTime)
		}
		got = append(got, obj.TenantID+"|"+obj.Key)
		if obj.Key == "att_1.bin" {
			return store.Delete(context.Background(), obj.TenantID, obj.Key)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	want := []string{"tnt_a|att_1.bin", "tnt_a|thumbs/att_1.png", "tnt_b|att_2.bin"}
	if !slices.Equal(got, want) {
		t.Fatalf("listed %v, want %v", got, want)
	}
	if !deleted["tnt_a/att_1.bin"] {
		t.Fatal("delete from inside the List callback must reach the store")
	}
}
