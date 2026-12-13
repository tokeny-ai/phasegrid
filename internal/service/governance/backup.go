package governance

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
)

var (
	safeLabelRegex     = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,32}$`)
	generatedFileRegex = regexp.MustCompile(`^phasegrid-backup-[0-9]{8}T[0-9]{6}Z-[0-9a-f]{8}(-[a-zA-Z0-9_-]{1,32})?\.sqlite3$`)
	sqliteMagicHeader  = []byte("SQLite format 3\x00")
)

// BackupConfig configures the SQLite online hot backup manager (D08 §6.4).
type BackupConfig struct {
	Mode               string // "local" | "saas"
	DBDriver           string // "sqlite" | "postgres"
	SQLiteFilePath     string
	BackupDir          string
	MaxRetainedBackups int
}

// BackupMeta represents metadata of a generated backup snapshot (zero host path disclosure per D08 §5.3.4).
type BackupMeta struct {
	FileName      string `json:"fileName"`
	SizeBytes     int64  `json:"sizeBytes"`
	SHA256        string `json:"sha256,omitempty"`
	DurationMs    int64  `json:"durationMs,omitempty"`
	CreatedAtMs   int64  `json:"createdAtMs"`
	RetainedCount int    `json:"retainedCount,omitempty"`
}

// BackupManager coordinates non-blocking SQLite VACUUM INTO hot backups.
type BackupManager struct {
	cfg      BackupConfig
	backupMu sync.Mutex
}

// NewBackupManager creates a BackupManager.
func NewBackupManager(cfg BackupConfig) *BackupManager {
	if cfg.MaxRetainedBackups <= 0 {
		cfg.MaxRetainedBackups = 7
	}
	return &BackupManager{cfg: cfg}
}

func buildBackupSourceDSN(dbFilePath string) string {
	slashPath := filepath.ToSlash(dbFilePath)
	// Critical D08 §6.4 rule: NEVER pass query_only(1) here, otherwise VACUUM INTO fails with SQLITE_READONLY!
	return fmt.Sprintf(
		"file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_pragma=temp_store(MEMORY)",
		slashPath,
	)
}

// NormalizeBackupLabel trims and validates label, returning its canonical SHA-256 hex for L3 paramsHash verification.
func NormalizeBackupLabel(raw string) (clean string, paramsHashHex string, err error) {
	clean = strings.TrimSpace(raw)
	if clean != "" && !safeLabelRegex.MatchString(clean) {
		return "", "", errs.New("PHG_GOV_BACKUP_INVALID_LABEL", http.StatusBadRequest, "BACKUP_LABEL_REGEX_VIOLATION", "备份标签仅允许 1..32 位字母、数字、连字符与下划线")
	}
	sum := sha256.Sum256([]byte(clean))
	return clean, hex.EncodeToString(sum[:]), nil
}

// CreateHotBackup executes an online consistent SQLite VACUUM INTO snapshot over a short-lived independent connection.
func (m *BackupManager) CreateHotBackup(ctx context.Context, label string) (*BackupMeta, error) {
	if m.cfg.Mode != "local" {
		return nil, errs.New("PHG_GOV_BACKUP_FORBIDDEN_IN_SAAS", http.StatusForbidden, "HOT_BACKUP_DISABLED_IN_MULTI_TENANT_SAAS", "多租户公有云模式下禁止执行实例级数据库热备份")
	}
	if m.cfg.DBDriver != "sqlite" {
		return nil, errs.New("PHG_GOV_BACKUP_UNSUPPORTED_DRIVER", http.StatusBadRequest, "SQLITE_DRIVER_REQUIRED", "在线 VACUUM INTO 热备份仅适用于 SQLite 引擎")
	}

	cleanLabel, _, err := NormalizeBackupLabel(label)
	if err != nil {
		return nil, err
	}

	if !m.backupMu.TryLock() {
		return nil, errs.NewRetryable("PHG_GOV_BACKUP_IN_PROGRESS", http.StatusConflict, "CONCURRENT_BACKUP_ALREADY_RUNNING", "已有正在执行的在线热备份作业，请稍后重试")
	}
	defer m.backupMu.Unlock()

	if err := os.MkdirAll(m.cfg.BackupDir, 0o700); err != nil {
		return nil, errs.NewRetryable("PHG_GOV_BACKUP_FAILED", http.StatusInternalServerError, "BACKUP_DIR_INIT_FAILED", "无法初始化受控备份目录").WithCause(err)
	}
	realBackupDir, err := filepath.EvalSymlinks(m.cfg.BackupDir)
	if err != nil {
		return nil, errs.New("PHG_GOV_BACKUP_PATH_TRAVERSAL", http.StatusBadRequest, "BACKUP_DIR_SYMLINK_ERROR", "受控备份目录符号链接解析失败")
	}
	absBackupDir, err := filepath.Abs(realBackupDir)
	if err != nil {
		return nil, errs.New("PHG_GOV_BACKUP_PATH_TRAVERSAL", http.StatusBadRequest, "BACKUP_DIR_ABS_ERROR", "受控备份目录规范化失败")
	}

	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	shortRand := hex.EncodeToString(rnd[:])
	ts := time.Now().UTC().Format("20060102T150405Z")
	suffix := ""
	if cleanLabel != "" {
		suffix = "-" + cleanLabel
	}
	fileName := fmt.Sprintf("phasegrid-backup-%s-%s%s.sqlite3", ts, shortRand, suffix)
	if !generatedFileRegex.MatchString(fileName) {
		return nil, errs.New("PHG_GOV_BACKUP_INVALID_LABEL", http.StatusBadRequest, "GENERATED_FILENAME_INVALID", "生成的备份文件名未通过白名单校验")
	}

	targetPath := filepath.Join(absBackupDir, fileName)
	cleanTarget, err := filepath.Abs(filepath.Clean(targetPath))
	if err != nil || !strings.HasPrefix(cleanTarget, absBackupDir+string(os.PathSeparator)) {
		return nil, errs.New("PHG_GOV_BACKUP_PATH_TRAVERSAL", http.StatusBadRequest, "TARGET_ESCAPES_BACKUP_ROOT", "检测到非法的备份路径越界请求")
	}
	if _, statErr := os.Lstat(cleanTarget); !os.IsNotExist(statErr) {
		return nil, errs.New("PHG_GOV_BACKUP_CONFLICT", http.StatusConflict, "TARGET_FILE_ALREADY_EXISTS", "同名备份文件已存在")
	}

	db.EnsureSQLiteDriverHooks()
	vacCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	vacDB, err := sql.Open("sqlite", buildBackupSourceDSN(m.cfg.SQLiteFilePath))
	if err != nil {
		return nil, errs.NewRetryable("PHG_GOV_BACKUP_FAILED", http.StatusInternalServerError, "VACUUM_CONN_OPEN_FAILED", "开启独立热备份连接失败").WithCause(err)
	}
	vacDB.SetMaxOpenConns(1)
	vacDB.SetMaxIdleConns(0)
	defer func() { _ = vacDB.Close() }()

	escapedPath := strings.ReplaceAll(filepath.ToSlash(cleanTarget), "'", "''")
	startMs := time.Now().UTC().UnixMilli()
	if _, err := vacDB.ExecContext(vacCtx, fmt.Sprintf("VACUUM INTO '%s'", escapedPath)); err != nil {
		_ = os.Remove(cleanTarget)
		return nil, errs.NewRetryable("PHG_GOV_BACKUP_FAILED", http.StatusInternalServerError, "VACUUM_INTO_EXEC_FAILED", "执行 SQLite VACUUM INTO 在线快照失败").WithCause(err)
	}

	_ = os.Chmod(cleanTarget, 0o600)
	sizeBytes, shaHex, err := verifySQLiteHeaderAndHash(cleanTarget)
	if err != nil {
		_ = os.Remove(cleanTarget)
		return nil, errs.NewRetryable("PHG_GOV_BACKUP_FAILED", http.StatusInternalServerError, "BACKUP_HEADER_INVALID", "热备份产物完整性校验失败").WithCause(err)
	}

	retained := m.pruneOldBackups(absBackupDir, m.cfg.MaxRetainedBackups)
	return &BackupMeta{
		FileName:      fileName,
		SizeBytes:     sizeBytes,
		SHA256:        shaHex,
		DurationMs:    max(0, time.Now().UTC().UnixMilli()-startMs),
		CreatedAtMs:   startMs,
		RetainedCount: retained,
	}, nil
}

// ListBackups lists existing backup snapshots inside BackupDir without exposing host absolute paths.
func (m *BackupManager) ListBackups() ([]BackupMeta, error) {
	if m.cfg.Mode != "local" {
		return nil, errs.New("PHG_GOV_BACKUP_FORBIDDEN_IN_SAAS", http.StatusForbidden, "HOT_BACKUP_DISABLED_IN_MULTI_TENANT_SAAS", "多租户公有云模式下禁止列出实例备份")
	}
	entries, err := os.ReadDir(m.cfg.BackupDir)
	if os.IsNotExist(err) {
		return []BackupMeta{}, nil
	}
	if err != nil {
		return nil, err
	}
	var out []BackupMeta
	for _, ent := range entries {
		if ent.IsDir() || !generatedFileRegex.MatchString(ent.Name()) {
			continue
		}
		info, iErr := ent.Info()
		if iErr != nil {
			continue
		}
		out = append(out, BackupMeta{
			FileName:    ent.Name(),
			SizeBytes:   info.Size(),
			CreatedAtMs: info.ModTime().UTC().UnixMilli(),
		})
	}
	slices.SortFunc(out, func(a, b BackupMeta) int {
		if a.CreatedAtMs != b.CreatedAtMs {
			if a.CreatedAtMs > b.CreatedAtMs {
				return -1
			}
			return 1
		}
		return strings.Compare(b.FileName, a.FileName)
	})
	return out, nil
}

func verifySQLiteHeaderAndHash(path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = f.Close() }()

	var hdr [16]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return 0, "", err
	}
	if string(hdr[:]) != string(sqliteMagicHeader) {
		return 0, "", fmt.Errorf("invalid sqlite magic header")
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, "", err
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

func (m *BackupManager) pruneOldBackups(absDir string, keep int) int {
	entries, err := os.ReadDir(absDir)
	if err != nil {
		return 0
	}
	type item struct {
		name  string
		modMs int64
	}
	var list []item
	for _, ent := range entries {
		if ent.IsDir() || !generatedFileRegex.MatchString(ent.Name()) {
			continue
		}
		info, iErr := ent.Info()
		if iErr != nil {
			continue
		}
		list = append(list, item{name: ent.Name(), modMs: info.ModTime().UTC().UnixMilli()})
	}
	slices.SortFunc(list, func(a, b item) int {
		if a.modMs != b.modMs {
			if a.modMs > b.modMs {
				return -1
			}
			return 1
		}
		return strings.Compare(b.name, a.name)
	})
	if keep > 0 && len(list) > keep {
		for _, old := range list[keep:] {
			_ = os.Remove(filepath.Join(absDir, old.name))
		}
		return keep
	}
	return len(list)
}
