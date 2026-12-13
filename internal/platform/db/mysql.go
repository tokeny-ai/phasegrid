package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	mysqlDriver "github.com/go-sql-driver/mysql"
)

// NormalizeMySQLDSN accepts either standard go-sql-driver/mysql DSN syntax
// (`user:pass@tcp(127.0.0.1:3306)/tokeny_phasegrid`) or URL syntax
// (`mysql://user:pass@127.0.0.1:3306/tokeny_phasegrid?tls=preferred`) and ensures
// safe production defaults (utf8mb4, utf8mb4_unicode_ci, parseTime, multiStatements, clientFoundRows, UTC, timeouts).
func NormalizeMySQLDSN(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("db: mysql dsn must not be empty")
	}

	var cfg *mysqlDriver.Config
	if strings.HasPrefix(strings.ToLower(s), "mysql://") {
		u, err := url.Parse(s)
		if err != nil {
			return "", fmt.Errorf("db: invalid mysql url dsn: %w", err)
		}
		dbName := strings.TrimPrefix(u.Path, "/")
		if strings.TrimSpace(dbName) == "" {
			return "", errors.New("db: mysql url dsn must specify a database name (e.g. mysql://user:pass@host:3306/tokeny_phasegrid)")
		}
		host := u.Host
		if host == "" {
			host = "127.0.0.1:3306"
		} else if _, _, err := net.SplitHostPort(host); err != nil {
			host = net.JoinHostPort(u.Hostname(), "3306")
		}
		cfg = mysqlDriver.NewConfig()
		cfg.Net = "tcp"
		cfg.Addr = host
		cfg.DBName = dbName
		if u.User != nil {
			cfg.User = u.User.Username()
			if pw, ok := u.User.Password(); ok {
				cfg.Passwd = pw
			}
		}
		if len(u.Query()) > 0 {
			params := make(map[string]string, len(u.Query()))
			for k, vals := range u.Query() {
				if len(vals) == 0 {
					continue
				}
				v := vals[len(vals)-1]
				switch strings.ToLower(k) {
				case "tls":
					cfg.TLSConfig = v
				case "collation":
					cfg.Collation = v
				case "timeout":
					if d, derr := time.ParseDuration(v); derr == nil {
						cfg.Timeout = d
					}
				case "readtimeout":
					if d, derr := time.ParseDuration(v); derr == nil {
						cfg.ReadTimeout = d
					}
				case "writetimeout":
					if d, derr := time.ParseDuration(v); derr == nil {
						cfg.WriteTimeout = d
					}
				case "parsetime", "multistatements", "clientfoundrows", "loc":
					// Enforced unconditionally below via typed mysqlDriver.Config fields.
				default:
					params[k] = v
				}
			}
			if len(params) > 0 {
				cfg.Params = params
			}
		}
	} else {
		parsed, err := mysqlDriver.ParseDSN(s)
		if err != nil {
			return "", fmt.Errorf("db: invalid mysql dsn: %w", err)
		}
		if strings.TrimSpace(parsed.DBName) == "" {
			return "", errors.New("db: mysql dsn must specify a database name (e.g. user:pass@tcp(127.0.0.1:3306)/tokeny_phasegrid)")
		}
		cfg = parsed
	}

	cfg.ParseTime = true
	cfg.MultiStatements = true
	cfg.ClientFoundRows = true
	cfg.Loc = time.UTC
	if cfg.Collation == "" {
		cfg.Collation = "utf8mb4_unicode_ci"
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 10 * time.Second
	}
	if cfg.ReadTimeout == 0 {
		cfg.ReadTimeout = 30 * time.Second
	}
	if cfg.WriteTimeout == 0 {
		cfg.WriteTimeout = 30 * time.Second
	}
	if cfg.Params == nil {
		cfg.Params = map[string]string{}
	}
	if _, ok := cfg.Params["charset"]; !ok {
		cfg.Params["charset"] = "utf8mb4"
	}
	return cfg.FormatDSN(), nil
}

func configureMySQLPool(pool *sql.DB) {
	pool.SetMaxOpenConns(25)
	pool.SetMaxIdleConns(10)
	pool.SetConnMaxLifetime(30 * time.Minute)
	pool.SetConnMaxIdleTime(5 * time.Minute)
}

func openMySQL(ctx context.Context, cfg Config) (*DBBundle, error) {
	rawWriteDSN := strings.TrimSpace(cfg.WriteDSN)
	if rawWriteDSN == "" {
		return nil, errors.New("db: WriteDSN is required when driver is \"mysql\"")
	}
	writeDSN, err := NormalizeMySQLDSN(rawWriteDSN)
	if err != nil {
		return nil, err
	}

	writePool, err := sql.Open("mysql", writeDSN)
	if err != nil {
		return nil, fmt.Errorf("db: open mysql write pool: %w", err)
	}
	configureMySQLPool(writePool)

	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := writePool.PingContext(pingCtx); err != nil {
		_ = writePool.Close()
		return nil, fmt.Errorf("db: ping mysql write pool: %w", err)
	}

	readPool := writePool
	rawReadDSN := strings.TrimSpace(cfg.ReadDSN)
	if rawReadDSN != "" && rawReadDSN != rawWriteDSN {
		normReadDSN, rErr := NormalizeMySQLDSN(rawReadDSN)
		if rErr != nil {
			_ = writePool.Close()
			return nil, rErr
		}
		if normReadDSN != writeDSN {
			rp, oErr := sql.Open("mysql", normReadDSN)
			if oErr != nil {
				_ = writePool.Close()
				return nil, fmt.Errorf("db: open mysql read pool: %w", oErr)
			}
			configureMySQLPool(rp)
			if pErr := rp.PingContext(pingCtx); pErr != nil {
				_ = rp.Close()
				_ = writePool.Close()
				return nil, fmt.Errorf("db: ping mysql read pool: %w", pErr)
			}
			readPool = rp
		}
	}

	bundle := &DBBundle{
		driver:    "mysql",
		writePool: writePool,
		readPool:  readPool,
	}

	if cfg.AutoMigrate {
		if err := bundle.Migrate(ctx); err != nil {
			_ = bundle.Close()
			return nil, err
		}
	}
	return bundle, nil
}

// RebindMySQL rewrites SQLite/Postgres `COLLATE "C"` clauses outside single-quoted string literals
// to MySQL 8.0 `COLLATE utf8mb4_bin` so Base62 lexicographical byte order ('0'<'9'<'A'<'Z'<'a'<'z')
// behaves identically across engines.
func RebindMySQL(query string) string {
	const target = `COLLATE "C"`
	const replacement = `COLLATE utf8mb4_bin`
	if !strings.Contains(query, `COLLATE`) && !strings.Contains(query, `collate`) {
		return query
	}

	var sb strings.Builder
	sb.Grow(len(query) + 16)
	inQuote := false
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
		if !inQuote && i+len(target) <= len(query) && strings.EqualFold(query[i:i+len(target)], target) {
			sb.WriteString(replacement)
			i += len(target) - 1
			continue
		}
		sb.WriteByte(ch)
	}
	return sb.String()
}

func normalizeMySQLErr(err error) (error, bool) {
	var myErr *mysqlDriver.MySQLError
	if !errors.As(err, &myErr) || myErr == nil {
		return err, false
	}
	switch myErr.Number {
	case 1062: // ER_DUP_ENTRY
		return fmt.Errorf("%w: %v", ErrUniqueConflict, err), true
	case 1451, 1452: // ER_ROW_IS_REFERENCED_2, ER_NO_REFERENCED_ROW_2
		return fmt.Errorf("%w: %v", ErrForeignKeyConflict, err), true
	default:
		return err, false
	}
}
