package main

import (
	"context"
	"crypto/rand"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/service/ai"
	"github.com/tokeny-ai/phasegrid/internal/service/approval"
	"github.com/tokeny-ai/phasegrid/internal/service/auth"
	"github.com/tokeny-ai/phasegrid/internal/service/collab"
	"github.com/tokeny-ai/phasegrid/internal/service/export"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
	"github.com/tokeny-ai/phasegrid/internal/service/portal"
	"github.com/tokeny-ai/phasegrid/internal/transport/httpserver"
)

//go:embed all:webui
var embeddedWebUI embed.FS

func main() {
	addr := flag.String("addr", envString("PHG_ADDR", "127.0.0.1:8092"), "HTTP listen address")
	dataDir := flag.String("data-dir", envString("PHG_DATA_DIR", "./data"), "SQLite WAL & local backup storage directory")
	dbDriver := flag.String("db-driver", envString("PHG_DB_DRIVER", "sqlite"), "Database storage engine: sqlite | mysql")
	dbDSN := flag.String("db-dsn", envString("PHG_DB_DSN", ""), "Database write DSN (required when --db-driver=mysql)")
	dbReadDSN := flag.String("db-read-dsn", envString("PHG_DB_READ_DSN", ""), "Optional database read-replica DSN (for --db-driver=mysql)")
	mode := flag.String("mode", envString("PHG_MODE", "local"), "Runtime mode: local | saas")
	demo := flag.Bool("demo", envBool("PHG_DEMO", true), "Seed flagship Chinese industry demo projects on empty local DB")
	autoLoginUnsafe := flag.Bool("auto-login-unsafe", true, "Allow strict 127.0.0.1/::1 loopback zero-login dev/demo session (forbidden in --mode=saas)")
	publicURL := flag.String("public-url", envString("PHG_PUBLIC_URL", ""), "External public base URL (defaults to http://<addr>)")
	flag.Parse()

	ssoCfg, err := auth.LoadSSOConfigFromEnv()
	if err != nil {
		log.Fatalf("phasegrid: invalid Tokeny SSO configuration: %v", err)
	}

	runMode := strings.ToLower(strings.TrimSpace(*mode))
	if ssoCfg.Enabled || ssoCfg.SaasMode {
		runMode = "saas"
	}
	autoLogin := *autoLoginUnsafe
	if runMode == "saas" {
		autoLogin = false
	}

	driver := strings.ToLower(strings.TrimSpace(*dbDriver))
	if driver == "" {
		driver = "sqlite"
	}
	if driver != "sqlite" && driver != "mysql" {
		log.Fatalf("phasegrid: unsupported --db-driver %q (expected sqlite or mysql)", driver)
	}

	ctx := context.Background()
	var dbBundle *db.DBBundle
	storageDesc := ""

	if driver == "mysql" {
		rawDSN := strings.TrimSpace(*dbDSN)
		if rawDSN == "" {
			log.Fatalf("phasegrid: --db-dsn (or PHG_DB_DSN) is mandatory when --db-driver=mysql")
		}
		if runMode == "local" {
			_ = os.MkdirAll(*dataDir, 0o750)
		}
		dbBundle, err = db.Open(ctx, db.Config{
			Driver:      "mysql",
			WriteDSN:    rawDSN,
			ReadDSN:     strings.TrimSpace(*dbReadDSN),
			AutoMigrate: true,
		})
		if err != nil {
			log.Fatalf("phasegrid: open & migrate mysql failed: %v", err)
		}
		storageDesc = "MySQL 8.0 InnoDB (utf8mb4)"
	} else {
		if err := os.MkdirAll(*dataDir, 0o750); err != nil {
			log.Fatalf("phasegrid: create data dir failed: %v", err)
		}
		sqlitePath := filepath.Join(*dataDir, "phasegrid.db")
		dbBundle, err = db.Open(ctx, db.Config{
			Driver:      "sqlite",
			FilePath:    sqlitePath,
			AutoMigrate: true,
		})
		if err != nil {
			log.Fatalf("phasegrid: open & migrate sqlite failed: %v", err)
		}
		storageDesc = "SQLite 3 WAL (" + sqlitePath + ")"
	}
	defer dbBundle.Close()

	pubBase := strings.TrimSpace(*publicURL)
	if pubBase == "" {
		hostPort := *addr
		if strings.HasPrefix(hostPort, ":") {
			hostPort = "127.0.0.1" + hostPort
		} else if strings.HasPrefix(hostPort, "0.0.0.0:") {
			hostPort = "127.0.0.1:" + strings.TrimPrefix(hostPort, "0.0.0.0:")
		}
		pubBase = "http://" + hostPort
	}

	jwtSecret := loadOrInitMasterSecret(*dataDir, runMode)
	idGen := id.NewGenerator()
	// Domain event bus (D09 §2.1): core services publish after commit, feature modules subscribe.
	eventBus := events.NewBus()

	govSvc := governance.NewService(governance.ServiceConfig{
		DB:                 dbBundle,
		Mode:               runMode,
		Version:            "v1.1.0",
		BackupDir:          filepath.Join(*dataDir, "backups"),
		MaxRetainedBackups: 10,
	})

	authSvc, err := auth.NewService(auth.Config{
		DB:              dbBundle,
		IDGen:           idGen,
		Quota:           govSvc.Quota,
		Audit:           govSvc.Audit,
		Mode:            runMode,
		Demo:            *demo,
		AutoLoginUnsafe: autoLogin,
		JWTSecret:       jwtSecret,
		PublicBaseURL:   pubBase,
		SSO:             ssoCfg,
	})
	if err != nil {
		log.Fatalf("phasegrid: init auth service failed: %v", err)
	}
	authSvc.SetPlanInvalidator(govSvc.Quota.InvalidateTenantPlan)
	authSvc.SetEventsBus(eventBus)
	govSvc.SetConfirmVerifier(authSvc)

	prjSvc := project.NewService(project.ServiceDeps{
		DB:              dbBundle,
		IDGen:           idGen,
		QuotaGuard:      govSvc.Quota,
		AuditLogger:     govSvc.Audit,
		ConfirmVerifier: authSvc,
		Events:          eventBus,
	})

	collabCoord := collab.NewCoordinator(prjSvc, &govSvc.Metrics.ActiveCollabRooms, nil)
	collabCoord.SetMode(runMode)
	authSvc.SetCollabRevoker(collabCoord)

	if _, err := authSvc.BootstrapLocalEnvironment(ctx, prjSvc); err != nil {
		log.Fatalf("phasegrid: bootstrap local environment failed: %v", err)
	}
	if runMode == "local" && *demo {
		seedDemoD09Data(ctx, dbBundle, idGen)
	}
	debug.FreeOSMemory()

	pdfExporter := export.NewExporter(dbBundle, prjSvc, false)
	portalSvc := portal.NewService(portal.Config{
		DB:              dbBundle,
		ProjectSvc:      prjSvc,
		IDGen:           idGen,
		Audit:           govSvc.Audit,
		ConfirmVerifier: authSvc,
		Branding: portal.DefaultBrandingProvider{
			Mode: runMode,
			ModeResolver: func(ctx context.Context, tenantID string) string {
				m, _ := govSvc.Quota.ResolvePortalBrandingMode(ctx, tenantID)
				return m
			},
		},
		Mode:       runMode,
		HMACSecret: jwtSecret,
	})
	aiSvc := ai.NewService(ai.Config{
		DB:                  dbBundle,
		ProjectSvc:          prjSvc,
		IDGen:               idGen,
		Quota:               govSvc.Quota,
		Audit:               govSvc.Audit,
		RoomNotifier:        collabCoord,
		Events:              eventBus,
		PublicBaseURL:       pubBase,
		MasterKey:           jwtSecret,
		ManagedAIOnly:       ssoCfg.ManagedAIOnly,
		DefaultManagedModel: ssoCfg.DefaultAIModel,
		DefaultRechargeURL:  ssoCfg.RechargeURL,
		TokenyGatewayResolver: func(ctx context.Context, tenantID, userID string) (string, string, string, bool, error) {
			creds, err := authSvc.GetUserTokenyGateway(ctx, tenantID, userID)
			if err != nil || creds == nil || creds.APIKey == "" {
				return "", "", ssoCfg.RechargeURL, false, err
			}
			return creds.APIKey, creds.GatewayBaseURL, creds.RechargeURL, true, nil
		},
	})
	// Workspace approval policies gate governed project and AI actions (D09 §4.10). The approval service
	// depends on both services, so it is attached to them after they exist.
	approvalGate := approval.NewService(approval.Config{
		DB:           dbBundle,
		ProjectSvc:   prjSvc,
		Auth:         authSvc,
		AISvc:        aiSvc,
		RoomNotifier: collabCoord,
		Events:       eventBus,
		Audit:        govSvc.Audit,
	})
	prjSvc.SetApprovalGate(approvalGate)
	aiSvc.SetApprovalGate(approvalGate)

	webSub, err := fs.Sub(embeddedWebUI, "webui")
	if err != nil {
		log.Fatalf("phasegrid: mount embedded webui failed: %v", err)
	}

	srv := httpserver.New(httpserver.Deps{
		Auth:       authSvc,
		Project:    prjSvc,
		Collab:     collabCoord,
		Export:     pdfExporter,
		Portal:     portalSvc,
		AI:         aiSvc,
		Governance: govSvc,
		WebFS:         webSub,
		DB:            dbBundle,
		Events:        eventBus,
		DataDir:       *dataDir,
		MasterKey:     jwtSecret,
		PublicBaseURL: pubBase,
	})
	bgCtx, stopBackground := context.WithCancel(ctx)
	defer stopBackground()
	srv.StartBackground(bgCtx)

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatalf("phasegrid: listen %s failed: %v", *addr, err)
	}

	httpSrv := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       90 * time.Second,
	}

	go func() {
		fmt.Printf("序格 PhaseGrid v1.1.0 ready on %s (mode=%s, storage=%s, sso=%v, demo=%v)\n", pubBase, runMode, storageDesc, ssoCfg.Enabled, *demo)
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("phasegrid: serve error: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh

	govSvc.MarkShuttingDown()
	shutCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutCtx)
	stopBackground()
	// Let subscribers finish events of already-committed requests before the DB closes.
	_ = eventBus.Drain(shutCtx)
}

func loadOrInitMasterSecret(dataDir, runMode string) []byte {
	for _, envName := range []string{"PHG_JWT_SECRET", "PHG_MASTER_KEY"} {
		envKey := strings.TrimSpace(os.Getenv(envName))
		if len(envKey) >= 32 {
			return []byte(envKey)
		}
	}
	if runMode == "saas" {
		log.Fatalf("phasegrid: PHG_JWT_SECRET or PHG_MASTER_KEY (>= 32 chars) is mandatory in --mode=saas")
	}
	keyPath := filepath.Join(dataDir, ".secret.key")
	if raw, err := os.ReadFile(keyPath); err == nil && len(raw) >= 32 {
		return raw
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		log.Fatalf("phasegrid: crypto/rand failed: %v", err)
	}
	if err := os.WriteFile(keyPath, buf, 0o600); err != nil {
		log.Fatalf("phasegrid: persist master secret failed: %v", err)
	}
	return buf
}

func envString(name, fallback string) string {
	if val := strings.TrimSpace(os.Getenv(name)); val != "" {
		return val
	}
	return fallback
}

func envBool(name string, fallback bool) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}
