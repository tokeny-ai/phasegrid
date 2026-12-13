package taskcollab_test

import (
	"bytes"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/service/taskcollab"
)

// On MySQL concurrent uploads used to read the same storage SUM under REPEATABLE READ and all pass the
// quota check. With room for exactly one more file, exactly one of the parallel uploads may succeed.
func TestMySQLConcurrentUploadsCannotExceedStorageQuota(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("PHG_TEST_MYSQL_DSN"))
	if dsn == "" {
		t.Skip("PHG_TEST_MYSQL_DSN not set; skipping live MySQL storage quota race check")
	}
	env := setupMySQLTestEnv(t, dsn)

	const fileSize = 64 << 10
	// Free tier allows 1 GiB; leave room for one file and a half.
	filler := int64(1<<30) - fileSize*3/2
	if _, err := env.db.ExecContext(env.ctx, `
		INSERT INTO phg_attachments (id, tenant_id, workspace_id, project_id, owner_type, owner_id, storage_driver, storage_key, thumb_key, file_name, mime_type, size_bytes, sha256, uploaded_by, created_at_ms)
		VALUES (?, ?, ?, ?, 'task', ?, 'localfs', 'filler.bin', '', 'filler.bin', 'application/octet-stream', ?, '0000', ?, ?)`,
		"att_filler_"+env.tntA, env.tntA, env.wsA, env.prjA, env.taskA, filler, env.ownerA, env.nowMs); err != nil {
		t.Fatalf("seed filler: %v", err)
	}

	const uploaders = 6
	var wg sync.WaitGroup
	var mu sync.Mutex
	okCount, quotaCount := 0, 0
	var unexpected []error
	start := make(chan struct{})
	for i := range uploaders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := env.svc.UploadAttachment(env.ctx, rcFor(env.tntA, env.wsA, env.memA, "member"), taskcollab.UploadAttachmentInput{
				ProjectID: env.prjA, OwnerType: taskcollab.OwnerTypeTask, OwnerID: env.taskA, FileName: "race.bin",
				Content: bytes.NewReader(bytes.Repeat([]byte{byte('a' + i)}, fileSize)),
			})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				okCount++
			case errs.FromError(err).HTTPStatus == http.StatusPaymentRequired:
				quotaCount++
			default:
				unexpected = append(unexpected, err)
			}
		}()
	}
	close(start)
	wg.Wait()

	if len(unexpected) > 0 {
		t.Fatalf("unexpected upload errors: %v", unexpected)
	}
	var used int64
	if err := env.db.QueryRowContext(env.ctx, `SELECT COALESCE(SUM(size_bytes), 0) FROM phg_attachments WHERE tenant_id = ? AND workspace_id = ?`,
		env.tntA, env.wsA).Scan(&used); err != nil {
		t.Fatal(err)
	}
	if okCount != 1 || quotaCount != uploaders-1 || used > 1<<30 {
		t.Fatalf("expected exactly 1 upload within quota, got ok=%d quota402=%d used=%d limit=%d", okCount, quotaCount, used, int64(1<<30))
	}
}

func setupMySQLTestEnv(t *testing.T, dsn string) *testEnv {
	t.Helper()
	return setupTestEnvWith(t, t.TempDir(), db.Config{Driver: "mysql", WriteDSN: dsn, AutoMigrate: true},
		"-"+strings.ToLower(id.MustNew(id.PrefixTenant)[4:14]))
}

// The attachment cleanup SQL (NOT EXISTS owner checks, comment reference lookups) must hold on MySQL too.
func TestMySQLAttachmentCleanupOnOwnerDelete(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("PHG_TEST_MYSQL_DSN"))
	if dsn == "" {
		t.Skip("PHG_TEST_MYSQL_DSN not set; skipping live MySQL attachment cleanup check")
	}
	testDeletedCommentRemovesItsAttachments(t, setupMySQLTestEnv(t, dsn))
	testDeletedTaskAndMilestoneRemoveAttachments(t, setupMySQLTestEnv(t, dsn))
}
