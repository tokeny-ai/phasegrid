package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"modernc.org/sqlite"
	sqlite3lib "modernc.org/sqlite/lib"
)

var (
	// ErrNoRows aliases sql.ErrNoRows for repository callers.
	ErrNoRows = sql.ErrNoRows
	// ErrUniqueConflict is returned when a UNIQUE or PRIMARY KEY constraint fails.
	ErrUniqueConflict = errors.New("db: unique constraint violation")
	// ErrForeignKeyConflict is returned when a FOREIGN KEY constraint fails.
	ErrForeignKeyConflict = errors.New("db: foreign key constraint violation")
)

var registerSQLiteHookOnce sync.Once

// EnsureSQLiteDriverHooks registers the "C" UTF-8 byte-order collation on every SQLite connection
// so `COLLATE "C"` behaves identically across SQLite 3 and PostgreSQL 15+ ('0'-'9' < 'A'-'Z' < 'a'-'z').
func EnsureSQLiteDriverHooks() {
	registerSQLiteHookOnce.Do(func() {
		sqlite.MustRegisterCollationUtf8("C", strings.Compare)
	})
}

// BuildSQLiteWriteDSN builds the single-writer WAL DSN with _txlock=immediate per D01 §4.1.
func BuildSQLiteWriteDSN(dbFilePath string) string {
	slashPath := filepath.ToSlash(dbFilePath)
	return fmt.Sprintf(
		"file:%s?_txlock=immediate&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-8000)",
		slashPath,
	)
}

// BuildSQLiteReadDSN builds the concurrent read-only WAL DSN with query_only=1 per D01 §4.1.
func BuildSQLiteReadDSN(dbFilePath string) string {
	slashPath := filepath.ToSlash(dbFilePath)
	return fmt.Sprintf(
		"file:%s?_pragma=journal_mode(WAL)&_pragma=query_only(1)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-8000)",
		slashPath,
	)
}

// Tx abstracts a SQL transaction or connection query executor.
type Tx interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type txCtxKey struct{}

// ContextWithTx binds an active transaction handle into ctx so nested repository/guard/audit calls
// reuse the exact same transaction without deadlocking SQLite MaxOpenConns=1.
func ContextWithTx(ctx context.Context, tx Tx) context.Context {
	return context.WithValue(ctx, txCtxKey{}, tx)
}

// TxFromContext extracts an active transaction handle from ctx if present.
func TxFromContext(ctx context.Context) (Tx, bool) {
	if ctx == nil {
		return nil, false
	}
	tx, ok := ctx.Value(txCtxKey{}).(Tx)
	return tx, ok && tx != nil
}

type afterCommitCtxKey struct{}

// afterCommitQueue collects callbacks registered while the outermost WithTx transaction is open.
// A mutex is required because services may fan work out to goroutines that share txCtx.
type afterCommitQueue struct {
	mu  sync.Mutex
	fns []func()
}

// AfterCommit schedules fn to run once the outermost DBBundle.WithTx transaction carried by ctx commits.
// Callbacks are dropped when that transaction rolls back. Without an active WithTx transaction (plain
// context or a manual ContextWithTx binding, whose commit DBBundle cannot observe) fn runs immediately.
// Nested WithTx calls reuse the outer transaction, so their callbacks wait for the outermost commit.
func AfterCommit(ctx context.Context, fn func()) {
	if fn == nil {
		return
	}
	if ctx != nil {
		if q, ok := ctx.Value(afterCommitCtxKey{}).(*afterCommitQueue); ok {
			q.mu.Lock()
			q.fns = append(q.fns, fn)
			q.mu.Unlock()
			return
		}
	}
	fn()
}

// Config configures DBBundle initialization.
type Config struct {
	Driver      string // "sqlite" (default), "mysql", or "postgres"
	FilePath    string // SQLite database file path (or ":memory:" for auto temp-dir WAL instance)
	WriteDSN    string // Explicit write DSN (required for mysql)
	ReadDSN     string // Optional explicit read DSN
	AutoMigrate bool   // Automatically run every registered migration step (core + module files) on startup
}

// DBBundle manages isolated WritePool and ReadPool handles with dialect adaptation.
type DBBundle struct {
	driver        string
	filePath      string
	tempCleanupDir string
	writePool     *sql.DB
	readPool      *sql.DB
	sqliteBusyCnt atomic.Uint64
}

// Open initializes the dual-pool DBBundle and optionally applies topological migrations.
func Open(ctx context.Context, cfg Config) (*DBBundle, error) {
	driver := strings.ToLower(strings.TrimSpace(cfg.Driver))
	if driver == "" {
		driver = "sqlite"
	}
	if driver == "mysql" {
		return openMySQL(ctx, cfg)
	}
	if driver != "sqlite" {
		return nil, fmt.Errorf("db: unsupported driver %q", driver)
	}

	EnsureSQLiteDriverHooks()

	filePath := strings.TrimSpace(cfg.FilePath)
	var cleanupDir string
	if filePath == "" || filePath == ":memory:" {
		tmpDir, err := os.MkdirTemp("", "phasegrid-sqlite-*")
		if err != nil {
			return nil, fmt.Errorf("db: create temp dir: %w", err)
		}
		cleanupDir = tmpDir
		filePath = filepath.Join(tmpDir, "phasegrid.db")
	} else {
		if err := os.MkdirAll(filepath.Dir(filePath), 0o750); err != nil {
			return nil, fmt.Errorf("db: create parent dir: %w", err)
		}
	}

	writeDSN := cfg.WriteDSN
	if writeDSN == "" {
		writeDSN = BuildSQLiteWriteDSN(filePath)
	}
	readDSN := cfg.ReadDSN
	if readDSN == "" {
		readDSN = BuildSQLiteReadDSN(filePath)
	}

	writePool, err := sql.Open("sqlite", writeDSN)
	if err != nil {
		if cleanupDir != "" {
			_ = os.RemoveAll(cleanupDir)
		}
		return nil, fmt.Errorf("db: open write pool: %w", err)
	}
	// Strict single-writer pool per R6 & D01 §4.1.
	writePool.SetMaxOpenConns(1)
	writePool.SetMaxIdleConns(1)
	writePool.SetConnMaxLifetime(0)

	// Touch WritePool first so the database file and WAL header exist before query_only ReadPool connects.
	if err := writePool.PingContext(ctx); err != nil {
		_ = writePool.Close()
		if cleanupDir != "" {
			_ = os.RemoveAll(cleanupDir)
		}
		return nil, fmt.Errorf("db: ping write pool: %w", err)
	}

	readPool, err := sql.Open("sqlite", readDSN)
	if err != nil {
		_ = writePool.Close()
		if cleanupDir != "" {
			_ = os.RemoveAll(cleanupDir)
		}
		return nil, fmt.Errorf("db: open read pool: %w", err)
	}
	// Concurrent 4-reader pool per R6 & D01 §4.1.
	readPool.SetMaxOpenConns(4)
	readPool.SetMaxIdleConns(4)
	readPool.SetConnMaxLifetime(0)

	if err := readPool.PingContext(ctx); err != nil {
		_ = readPool.Close()
		_ = writePool.Close()
		if cleanupDir != "" {
			_ = os.RemoveAll(cleanupDir)
		}
		return nil, fmt.Errorf("db: ping read pool: %w", err)
	}

	bundle := &DBBundle{
		driver:         driver,
		filePath:       filePath,
		tempCleanupDir: cleanupDir,
		writePool:      writePool,
		readPool:       readPool,
	}

	if cfg.AutoMigrate {
		if err := bundle.Migrate(ctx); err != nil {
			_ = bundle.Close()
			return nil, err
		}
	}
	return bundle, nil
}

// Driver returns "sqlite" or "postgres".
func (b *DBBundle) Driver() string { return b.driver }

// FilePath returns the underlying SQLite file path.
func (b *DBBundle) FilePath() string { return b.filePath }

// WritePool returns the underlying write *sql.DB (MaxOpenConns=1 on SQLite).
func (b *DBBundle) WritePool() *sql.DB { return b.writePool }

// ReadPool returns the underlying read-only *sql.DB (MaxOpenConns=4, query_only=1 on SQLite).
func (b *DBBundle) ReadPool() *sql.DB { return b.readPool }

// SQLiteBusyCount returns the total observed SQLITE_BUSY errors (target == 0 per R6).
func (b *DBBundle) SQLiteBusyCount() uint64 {
	return b.sqliteBusyCnt.Load()
}

// Close closes both ReadPool and WritePool and cleans up any ephemeral test directory.
func (b *DBBundle) Close() error {
	var firstErr error
	if b.readPool != nil && b.readPool != b.writePool {
		if err := b.readPool.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if b.writePool != nil {
		if err := b.writePool.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if b.tempCleanupDir != "" {
		_ = os.RemoveAll(b.tempCleanupDir)
	}
	return firstErr
}

// WithTx executes fn inside a write transaction. If ctx already carries an active Tx via ContextWithTx,
// WithTx reuses that transaction in-place without acquiring a second connection from WritePool.
func (b *DBBundle) WithTx(ctx context.Context, fn func(txCtx context.Context, tx Tx) error) (err error) {
	if activeTx, ok := TxFromContext(ctx); ok {
		return fn(ctx, activeTx)
	}

	rawTx, beginErr := b.writePool.BeginTx(ctx, nil)
	if beginErr != nil {
		return b.normalizeErr(beginErr)
	}
	wrapped := &dialectTx{raw: rawTx, bundle: b}
	queue := &afterCommitQueue{}
	txCtx := context.WithValue(ContextWithTx(ctx, wrapped), afterCommitCtxKey{}, queue)

	defer func() {
		if p := recover(); p != nil {
			_ = rawTx.Rollback()
			panic(p)
		}
		if err != nil {
			_ = rawTx.Rollback()
		}
	}()

	if err = fn(txCtx, wrapped); err != nil {
		return err
	}
	if commitErr := rawTx.Commit(); commitErr != nil {
		err = b.normalizeErr(commitErr)
		return err
	}
	queue.mu.Lock()
	pending := queue.fns
	queue.fns = nil
	queue.mu.Unlock()
	for _, cb := range pending {
		cb()
	}
	return nil
}

// ExecContext executes a write statement on the active transaction in ctx, or on WritePool otherwise.
func (b *DBBundle) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if activeTx, ok := TxFromContext(ctx); ok {
		return activeTx.ExecContext(ctx, query, args...)
	}
	res, err := b.writePool.ExecContext(ctx, b.rebind(query), args...)
	return res, b.normalizeErr(err)
}

// QueryContext executes a read query on the active transaction in ctx (read-your-own-writes), or on ReadPool otherwise.
func (b *DBBundle) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if activeTx, ok := TxFromContext(ctx); ok {
		return activeTx.QueryContext(ctx, query, args...)
	}
	rows, err := b.readPool.QueryContext(ctx, b.rebind(query), args...)
	return rows, b.normalizeErr(err)
}

// QueryRowContext executes a single-row read query on the active transaction in ctx, or on ReadPool otherwise.
func (b *DBBundle) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if activeTx, ok := TxFromContext(ctx); ok {
		return activeTx.QueryRowContext(ctx, query, args...)
	}
	return b.readPool.QueryRowContext(ctx, b.rebind(query), args...)
}

type dialectTx struct {
	raw    *sql.Tx
	bundle *DBBundle
}

func (d *dialectTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	res, err := d.raw.ExecContext(ctx, d.bundle.rebind(query), args...)
	return res, d.bundle.normalizeErr(err)
}

func (d *dialectTx) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	rows, err := d.raw.QueryContext(ctx, d.bundle.rebind(query), args...)
	return rows, d.bundle.normalizeErr(err)
}

func (d *dialectTx) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return d.raw.QueryRowContext(ctx, d.bundle.rebind(query), args...)
}

func (b *DBBundle) rebind(query string) string {
	switch b.driver {
	case "postgres":
		return RebindPostgres(query)
	case "mysql":
		return RebindMySQL(query)
	default:
		return query
	}
}

// RebindPostgres deterministically rewrites '?' positional placeholders to '$1, $2, ...' while skipping single-quoted literals.
func RebindPostgres(query string) string {
	if !strings.ContainsRune(query, '?') {
		return query
	}
	var sb strings.Builder
	sb.Grow(len(query) + 16)
	inQuote := false
	paramIdx := 1
	for i := 0; i < len(query); i++ {
		ch := query[i]
		if ch == '\'' {
			sb.WriteByte(ch)
			if inQuote && i+1 < len(query) && query[i+1] == '\'' {
				sb.WriteByte('\'')
				i++
				continue
			}
			inQuote = !inQuote
			continue
		}
		if ch == '?' && !inQuote {
			sb.WriteByte('$')
			sb.WriteString(strconv.Itoa(paramIdx))
			paramIdx++
			continue
		}
		sb.WriteByte(ch)
	}
	return sb.String()
}

func (b *DBBundle) normalizeErr(err error) error {
	if err == nil {
		return nil
	}
	if myErr, handled := normalizeMySQLErr(err); handled {
		return myErr
	}
	var sqErr *sqlite.Error
	if errors.As(err, &sqErr) {
		code := sqErr.Code()
		baseCode := code & 0xFF
		if baseCode == sqlite3lib.SQLITE_BUSY || baseCode == sqlite3lib.SQLITE_LOCKED {
			b.sqliteBusyCnt.Add(1)
		}
		switch code {
		case sqlite3lib.SQLITE_CONSTRAINT_UNIQUE, sqlite3lib.SQLITE_CONSTRAINT_PRIMARYKEY:
			return fmt.Errorf("%w: %v", ErrUniqueConflict, err)
		case sqlite3lib.SQLITE_CONSTRAINT_FOREIGNKEY:
			return fmt.Errorf("%w: %v", ErrForeignKeyConflict, err)
		}
	}
	msg := err.Error()
	if strings.Contains(msg, "UNIQUE constraint failed") || strings.Contains(msg, "SQLSTATE 23505") {
		return fmt.Errorf("%w: %v", ErrUniqueConflict, err)
	}
	if strings.Contains(msg, "FOREIGN KEY constraint failed") || strings.Contains(msg, "SQLSTATE 23503") {
		return fmt.Errorf("%w: %v", ErrForeignKeyConflict, err)
	}
	return err
}

// IsUniqueConflict reports whether err represents a unique/primary-key conflict.
func IsUniqueConflict(err error) bool {
	return errors.Is(err, ErrUniqueConflict)
}

// IsForeignKeyConflict reports whether err represents a foreign-key constraint failure.
func IsForeignKeyConflict(err error) bool {
	return errors.Is(err, ErrForeignKeyConflict)
}
