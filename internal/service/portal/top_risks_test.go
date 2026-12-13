package portal_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/auth"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
	"github.com/tokeny-ai/phasegrid/internal/service/portal"
)

type portalStack struct {
	db      *db.DBBundle
	auth    *auth.Service
	prj     project.Service
	portal  *portal.Service
	ownerRC reqctx.RequestContext
	wsID    string
}

func newPortalStack(t *testing.T) *portalStack {
	t.Helper()
	ctx := context.Background()
	tmpDir := t.TempDir()
	bundle, err := db.Open(ctx, db.Config{
		Driver:      "sqlite",
		FilePath:    filepath.Join(tmpDir, "portal_test.db"),
		AutoMigrate: true,
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = bundle.Close() })

	idGen := id.NewGenerator()
	gov := governance.NewService(governance.ServiceConfig{
		DB:        bundle,
		Mode:      "local",
		Version:   "test",
		BackupDir: filepath.Join(tmpDir, "backups"),
	})
	authSvc, err := auth.NewService(auth.Config{
		DB:        bundle,
		IDGen:     idGen,
		Quota:     gov.Quota,
		Audit:     gov.Audit,
		Mode:      "local",
		JWTSecret: []byte("0123456789abcdef0123456789abcdef_portal_mgr_test"),
	})
	if err != nil {
		t.Fatalf("new auth: %v", err)
	}
	prjSvc := project.NewService(project.ServiceDeps{
		DB:              bundle,
		IDGen:           idGen,
		QuotaGuard:      gov.Quota,
		AuditLogger:     gov.Audit,
		ConfirmVerifier: authSvc,
	})
	ptlSvc := portal.NewService(portal.Config{
		DB:              bundle,
		ProjectSvc:      prjSvc,
		IDGen:           idGen,
		Audit:           gov.Audit,
		ConfirmVerifier: authSvc,
		Mode:            "local",
	})

	sess, err := authSvc.Register(ctx, "owner@portal.test", "StrongPass123!", "所有者", "门户空间", "127.0.0.1", "req_1")
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	wsID := sess.DefaultWorkspace.ID
	return &portalStack{
		db:     bundle,
		auth:   authSvc,
		prj:    prjSvc,
		portal: ptlSvc,
		ownerRC: reqctx.RequestContext{
			RequestID: "req_owner", TenantID: sess.TenantID, ActorID: sess.User.ID,
			BoundWorkspace: wsID, WorkspaceRole: "owner", PrincipalType: reqctx.PrincipalUserJWT,
		},
		wsID: wsID,
	}
}

func TestPortalTopRisksOnlyWhenLinkOptsIn(t *testing.T) {
	ctx := context.Background()
	st := newPortalStack(t)
	prj, err := st.prj.CreateProject(ctx, st.ownerRC, project.CreateProjectCmd{
		WorkspaceID: st.wsID, Code: "PTL-RISK", Name: "门户风险项目", AnchorStartDate: "2026-06-01", StartImmediately: true,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	now := time.Now().UnixMilli()
	seq := 0
	insert := func(itemType, title, level, status string, prob, impact int) {
		seq++
		t.Helper()
		if _, err := st.db.ExecContext(ctx, `
			INSERT INTO phg_raid_items (id, tenant_id, workspace_id, project_id, item_type, title, description,
				probability, impact, level, owner_id, mitigation, status, created_by, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, ?, ?, ?, 'INTERNAL_DESC', ?, ?, ?, ?, 'INTERNAL_MITIGATION', ?, ?, ?, ?)`,
			fmt.Sprintf("rad_portaltest%02d", seq), st.ownerRC.TenantID, st.wsID, prj.ID, itemType, title,
			prob, impact, level, st.ownerRC.ActorID, status, st.ownerRC.ActorID, now, now); err != nil {
			t.Fatalf("insert raid %q: %v", title, err)
		}
	}
	insert("risk", "低风险", "low", "identified", 1, 2)
	insert("risk", "中风险A", "medium", "identified", 2, 3)
	insert("risk", "中风险B高分", "medium", "mitigating", 3, 3)
	insert("issue", "严重问题", "critical", "identified", 5, 5)
	insert("risk", "高风险 负责人 "+st.ownerRC.ActorID, "high", "mitigating", 4, 4)
	insert("risk", "已关闭风险", "critical", "closed", 5, 5)
	insert("risk", "已升级风险", "critical", "escalated_to_issue", 5, 5)
	insert("assumption", "假设条目", "critical", "identified", 5, 5)
	insert("risk", "最低风险", "low", "identified", 1, 1)

	future := now + 7*24*3600*1000
	plain, err := st.portal.CreateShareLink(ctx, st.ownerRC, portal.CreateShareLinkInput{
		ProjectID: prj.ID, Label: "默认门户", ExpiresAtMs: future,
	})
	if err != nil {
		t.Fatalf("create plain link: %v", err)
	}
	if plain.ShowTopRisks {
		t.Fatal("share link must not show top risks by default")
	}
	snap, err := st.portal.GetPublicSnapshot(ctx, plain.ShareToken, "")
	if err != nil {
		t.Fatalf("plain snapshot: %v", err)
	}
	raw, _ := json.Marshal(snap)
	if snap.TopRisks != nil || strings.Contains(string(raw), "topRisks") || strings.Contains(string(raw), "严重问题") {
		t.Fatalf("portal without opt-in must not expose RAID items: %s", raw)
	}

	riskLink, err := st.portal.CreateShareLink(ctx, st.ownerRC, portal.CreateShareLinkInput{
		ProjectID: prj.ID, Label: "风险门户", ExpiresAtMs: future, ShowTopRisks: true,
	})
	if err != nil {
		t.Fatalf("create risk link: %v", err)
	}
	links, err := st.portal.ListShareLinks(ctx, st.ownerRC, prj.ID)
	if err != nil {
		t.Fatalf("list links: %v", err)
	}
	flags := map[string]bool{}
	for _, l := range links {
		flags[l.ID] = l.ShowTopRisks
	}
	if flags[plain.ID] || !flags[riskLink.ID] {
		t.Fatalf("ListShareLinks must persist showTopRisks per link, got %v", flags)
	}

	snap, err = st.portal.GetPublicSnapshot(ctx, riskLink.ShareToken, "")
	if err != nil {
		t.Fatalf("risk snapshot: %v", err)
	}
	got := make([]string, 0, len(snap.TopRisks))
	for _, r := range snap.TopRisks {
		got = append(got, fmt.Sprintf("%s/%s/%d", r.Title, r.Level, r.Score))
	}
	want := []string{"严重问题/critical/25", "高风险 负责人 团队成员/high/16", "中风险B高分/medium/9", "中风险A/medium/6", "低风险/low/2"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("top risks order/filter mismatch:\n got  %v\n want %v", got, want)
	}
	raw, _ = json.Marshal(snap)
	for _, leak := range []string{st.ownerRC.ActorID, "INTERNAL_DESC", "INTERNAL_MITIGATION", "已关闭风险", "已升级风险", "假设条目"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("portal top risks leaked %q: %s", leak, raw)
		}
	}
}
