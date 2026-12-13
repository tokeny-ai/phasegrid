package portfolio

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

func rejectProjectScopedKeyForPortfolio(rc reqctx.RequestContext) error {
	if rc.IsKeyOrAgent() && len(rc.AllowedProjects) > 0 {
		return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PROJECT_SCOPED_KEY_FORBIDDEN", "项目受限 API 密钥不允许修改工作空间级项目集")
	}
	return nil
}

// ListPortfolios returns all portfolios in workspaceID along with member projects and rollup stats.
func (s *Service) ListPortfolios(ctx context.Context, rc reqctx.RequestContext, workspaceID string) ([]PortfolioDTO, error) {
	if _, err := s.authorizeWorkspace(ctx, rc, workspaceID, "project:read"); err != nil {
		return nil, err
	}
	// Load tenant users BEFORE opening rows cursor to avoid nested *sql.Rows (SQL #4).
	users := s.loadTenantUsers(ctx, rc.TenantID)
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, workspace_id, name, description, owner_id, hourly_cost_rate_cents, created_by, created_at_ms, updated_at_ms
		FROM phg_portfolios
		WHERE tenant_id = ? AND workspace_id = ?
		ORDER BY created_at_ms DESC, id DESC`,
		rc.TenantID, workspaceID)
	if err != nil {
		return nil, err
	}

	var list []PortfolioDTO
	byID := make(map[string]int)
	for rows.Next() {
		var dto PortfolioDTO
		if err := rows.Scan(
			&dto.ID, &dto.WorkspaceID, &dto.Name, &dto.Description, &dto.OwnerID,
			&dto.HourlyCostRateCents, &dto.CreatedBy, &dto.CreatedAtMs, &dto.UpdatedAtMs,
		); err != nil {
			_ = rows.Close()
			return nil, err
		}
		dto.ProjectIDs = []string{}
		if u, ok := users[dto.OwnerID]; ok {
			dto.OwnerName = u.Name
		} else {
			dto.OwnerName = dto.OwnerID
		}
		byID[dto.ID] = len(list)
		list = append(list, dto)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	if len(list) == 0 {
		return []PortfolioDTO{}, nil
	}

	// Load visible projects to filter portfolio project memberships cleanly and compute avg health/progress.
	visibleProjects, err := s.loadVisibleWorkspaceProjects(ctx, rc, workspaceID, "", "")
	if err != nil {
		return nil, err
	}
	projByID := make(map[string]projectRow, len(visibleProjects))
	for _, p := range visibleProjects {
		projByID[p.ID] = p
	}

	mRows, err := s.db.QueryContext(ctx, `
		SELECT pp.portfolio_id, pp.project_id
		FROM phg_portfolio_projects pp
		JOIN phg_portfolios pf ON pf.id = pp.portfolio_id AND pf.tenant_id = pp.tenant_id
		WHERE pp.tenant_id = ? AND pf.workspace_id = ?
		ORDER BY pp.position ASC, pp.added_at_ms ASC`,
		rc.TenantID, workspaceID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = mRows.Close() }()

	healthSums := make([]int, len(list))
	progSums := make([]int, len(list))
	for mRows.Next() {
		var pfID, prjID string
		if err := mRows.Scan(&pfID, &prjID); err != nil {
			return nil, err
		}
		idx, ok := byID[pfID]
		if !ok {
			continue
		}
		prj, visible := projByID[prjID]
		if !visible {
			continue
		}
		list[idx].ProjectIDs = append(list[idx].ProjectIDs, prjID)
		list[idx].ProjectCount++
		healthSums[idx] += prj.HealthScore
		progSums[idx] += prj.ProgressPct
	}
	for i := range list {
		if list[i].ProjectCount > 0 {
			list[i].AvgHealthScore = (healthSums[i]*2 + list[i].ProjectCount) / (2 * list[i].ProjectCount)
			list[i].AvgProgressPct = (progSums[i]*2 + list[i].ProjectCount) / (2 * list[i].ProjectCount)
		} else {
			list[i].AvgHealthScore = 100
		}
	}
	return list, mRows.Err()
}

// CreatePortfolio creates a workspace portfolio with optional hourlyCostRateCents and initial projects.
func (s *Service) CreatePortfolio(ctx context.Context, rc reqctx.RequestContext, workspaceID string, cmd CreatePortfolioCmd) (*PortfolioDTO, error) {
	if err := rejectProjectScopedKeyForPortfolio(rc); err != nil {
		return nil, err
	}
	if _, err := s.authorizeWorkspace(ctx, rc, workspaceID, "task:write"); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(cmd.Name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 120 || containsControlOrBidi(name) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_PORTFOLIO_NAME", "项目集名称须为 1..120 个有效字符")
	}
	desc := strings.TrimSpace(cmd.Description)
	if utf8.RuneCountInString(desc) > 1000 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_PORTFOLIO_DESC", "项目集简介最长 1000 字符")
	}
	if cmd.HourlyCostRateCents < 0 || cmd.HourlyCostRateCents > MaxHourlyCostRateCents {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_COST_RATE", "每小时成本单价须在 0..1000000 元范围内")
	}

	pfID := newID(prefixPortfolio)
	now := s.nowMs()
	uniquePids := dedupeNonEmptyStrings(cmd.ProjectIDs)
	if err := s.authorizeWorkspaceProjects(ctx, rc, workspaceID, uniquePids); err != nil {
		return nil, err
	}

	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if err := s.validateWorkspaceProjectsInTx(txCtx, tx, rc.TenantID, workspaceID, uniquePids); err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_portfolios (
				id, tenant_id, workspace_id, name, description, owner_id,
				hourly_cost_rate_cents, created_by, created_at_ms, updated_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			pfID, rc.TenantID, workspaceID, name, desc, rc.ActorID,
			cmd.HourlyCostRateCents, rc.ActorID, now, now,
		); err != nil {
			return err
		}
		for pos, pid := range uniquePids {
			if _, err := tx.ExecContext(txCtx, `
				INSERT INTO phg_portfolio_projects (tenant_id, portfolio_id, project_id, position, added_at_ms)
				VALUES (?, ?, ?, ?, ?)`,
				rc.TenantID, pfID, pid, pos, now,
			); err != nil {
				return err
			}
		}
		_, err := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "portfolio.create",
			RiskLevel:     "L1",
			TargetType:    "portfolio",
			TargetID:      pfID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"workspaceId":         workspaceID,
				"name":                name,
				"hourlyCostRateCents": cmd.HourlyCostRateCents,
				"projectCount":        len(uniquePids),
			},
			CreatedAtMs: now,
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.GetPortfolio(ctx, rc, workspaceID, pfID)
}

// GetPortfolio fetches one portfolio with its member projects.
func (s *Service) GetPortfolio(ctx context.Context, rc reqctx.RequestContext, workspaceID, portfolioID string) (*PortfolioDTO, error) {
	list, err := s.ListPortfolios(ctx, rc, workspaceID)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == portfolioID {
			cp := list[i]
			return &cp, nil
		}
	}
	return nil, errs.New(CodeNotFound, http.StatusNotFound, "PORTFOLIO_NOT_FOUND", "项目集不存在或无权访问")
}

// UpdatePortfolio modifies portfolio name, description, owner, cost rate, or full project membership.
func (s *Service) UpdatePortfolio(ctx context.Context, rc reqctx.RequestContext, workspaceID, portfolioID string, cmd UpdatePortfolioCmd) (*PortfolioDTO, error) {
	if err := rejectProjectScopedKeyForPortfolio(rc); err != nil {
		return nil, err
	}
	wsRole, err := s.authorizeWorkspace(ctx, rc, workspaceID, "task:write")
	if err != nil {
		return nil, err
	}
	var newPids []string
	var visibleSet map[string]struct{}
	if cmd.ProjectIDs != nil {
		newPids = dedupeNonEmptyStrings(*cmd.ProjectIDs)
		if err := s.authorizeWorkspaceProjects(ctx, rc, workspaceID, newPids); err != nil {
			return nil, err
		}
		if rc.PrincipalType != reqctx.PrincipalSystem && wsRole != "owner" && wsRole != "admin" {
			visProjects, vErr := s.loadVisibleWorkspaceProjects(ctx, rc, workspaceID, "", "")
			if vErr != nil {
				return nil, vErr
			}
			visibleSet = make(map[string]struct{}, len(visProjects))
			for _, vp := range visProjects {
				visibleSet[vp.ID] = struct{}{}
			}
		}
	}
	now := s.nowMs()
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var name, desc, ownerID string
		var rate int64
		err := tx.QueryRowContext(txCtx, `
			SELECT name, description, owner_id, hourly_cost_rate_cents
			FROM phg_portfolios
			WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			rc.TenantID, workspaceID, portfolioID).Scan(&name, &desc, &ownerID, &rate)
		if errors.Is(err, db.ErrNoRows) {
			return errs.New(CodeNotFound, http.StatusNotFound, "PORTFOLIO_NOT_FOUND", "项目集不存在或无权访问")
		}
		if err != nil {
			return err
		}
		if cmd.Name != nil {
			trimmed := strings.TrimSpace(*cmd.Name)
			if n := utf8.RuneCountInString(trimmed); n < 1 || n > 120 || containsControlOrBidi(trimmed) {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_PORTFOLIO_NAME", "项目集名称须为 1..120 个有效字符")
			}
			name = trimmed
		}
		if cmd.Description != nil {
			trimmed := strings.TrimSpace(*cmd.Description)
			if utf8.RuneCountInString(trimmed) > 1000 {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_PORTFOLIO_DESC", "项目集简介最长 1000 字符")
			}
			desc = trimmed
		}
		if cmd.OwnerID != nil && strings.TrimSpace(*cmd.OwnerID) != "" {
			var cnt int
			oid := strings.TrimSpace(*cmd.OwnerID)
			if err := tx.QueryRowContext(txCtx, `SELECT COUNT(1) FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
				rc.TenantID, workspaceID, oid).Scan(&cnt); err != nil || cnt == 0 {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "OWNER_NOT_MEMBER", "项目集负责人须为当前工作空间成员")
			}
			ownerID = oid
		}
		if cmd.HourlyCostRateCents != nil {
			if *cmd.HourlyCostRateCents < 0 || *cmd.HourlyCostRateCents > MaxHourlyCostRateCents {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_COST_RATE", "每小时成本单价须在 0..1000000 元范围内")
			}
			rate = *cmd.HourlyCostRateCents
		}
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_portfolios
			SET name = ?, description = ?, owner_id = ?, hourly_cost_rate_cents = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			name, desc, ownerID, rate, now, rc.TenantID, workspaceID, portfolioID,
		); err != nil {
			return err
		}
		if cmd.ProjectIDs != nil {
			if err := s.validateWorkspaceProjectsInTx(txCtx, tx, rc.TenantID, workspaceID, newPids); err != nil {
				return err
			}
			// Preserve existing private project rows that are invisible to a non-admin caller (P2-1).
			type preservedRow struct {
				projectID string
				addedAtMs int64
			}
			var preserved []preservedRow
			if visibleSet != nil {
				eRows, eErr := tx.QueryContext(txCtx, `
					SELECT project_id, added_at_ms
					FROM phg_portfolio_projects
					WHERE tenant_id = ? AND portfolio_id = ?
					ORDER BY position ASC, added_at_ms ASC`,
					rc.TenantID, portfolioID)
				if eErr != nil {
					return eErr
				}
				newPidSet := make(map[string]struct{}, len(newPids))
				for _, pid := range newPids {
					newPidSet[pid] = struct{}{}
				}
				for eRows.Next() {
					var pr preservedRow
					if err := eRows.Scan(&pr.projectID, &pr.addedAtMs); err != nil {
						_ = eRows.Close()
						return err
					}
					if _, isVis := visibleSet[pr.projectID]; !isVis {
						if _, dup := newPidSet[pr.projectID]; !dup {
							preserved = append(preserved, pr)
						}
					}
				}
				if err := eRows.Err(); err != nil {
					_ = eRows.Close()
					return err
				}
				_ = eRows.Close()
			}
			if _, err := tx.ExecContext(txCtx, `DELETE FROM phg_portfolio_projects WHERE tenant_id = ? AND portfolio_id = ?`, rc.TenantID, portfolioID); err != nil {
				return err
			}
			pos := 0
			for _, pid := range newPids {
				if _, err := tx.ExecContext(txCtx, `
					INSERT INTO phg_portfolio_projects (tenant_id, portfolio_id, project_id, position, added_at_ms)
					VALUES (?, ?, ?, ?, ?)`,
					rc.TenantID, portfolioID, pid, pos, now,
				); err != nil {
					return err
				}
				pos++
			}
			for _, pr := range preserved {
				if _, err := tx.ExecContext(txCtx, `
					INSERT INTO phg_portfolio_projects (tenant_id, portfolio_id, project_id, position, added_at_ms)
					VALUES (?, ?, ?, ?, ?)`,
					rc.TenantID, portfolioID, pr.projectID, pos, pr.addedAtMs,
				); err != nil {
					return err
				}
				pos++
			}
		}
		_, err = s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "portfolio.update",
			RiskLevel:     "L1",
			TargetType:    "portfolio",
			TargetID:      portfolioID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"workspaceId":         workspaceID,
				"name":                name,
				"hourlyCostRateCents": rate,
			},
			CreatedAtMs: now,
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.GetPortfolio(ctx, rc, workspaceID, portfolioID)
}

// DeletePortfolio deletes a portfolio (projects themselves are preserved).
func (s *Service) DeletePortfolio(ctx context.Context, rc reqctx.RequestContext, workspaceID, portfolioID string) error {
	if err := rejectProjectScopedKeyForPortfolio(rc); err != nil {
		return err
	}
	if _, err := s.authorizeWorkspace(ctx, rc, workspaceID, "task:write"); err != nil {
		return err
	}
	now := s.nowMs()
	return s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var name string
		err := tx.QueryRowContext(txCtx, `SELECT name FROM phg_portfolios WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			rc.TenantID, workspaceID, portfolioID).Scan(&name)
		if errors.Is(err, db.ErrNoRows) {
			return errs.New(CodeNotFound, http.StatusNotFound, "PORTFOLIO_NOT_FOUND", "项目集不存在或无权访问")
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `DELETE FROM phg_portfolios WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			rc.TenantID, workspaceID, portfolioID); err != nil {
			return err
		}
		_, err = s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "portfolio.delete",
			RiskLevel:     "L2",
			TargetType:    "portfolio",
			TargetID:      portfolioID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"workspaceId": workspaceID,
				"name":        name,
			},
			CreatedAtMs: now,
		})
		return err
	})
}

// AddPortfolioProject idempotently adds projectID to portfolioID inside workspaceID.
func (s *Service) AddPortfolioProject(ctx context.Context, rc reqctx.RequestContext, workspaceID, portfolioID, projectID string) (*PortfolioDTO, error) {
	if err := rejectProjectScopedKeyForPortfolio(rc); err != nil {
		return nil, err
	}
	if _, err := s.authorizeWorkspace(ctx, rc, workspaceID, "task:write"); err != nil {
		return nil, err
	}
	if err := s.authorizeWorkspaceProjects(ctx, rc, workspaceID, []string{strings.TrimSpace(projectID)}); err != nil {
		return nil, err
	}
	now := s.nowMs()
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var cnt int
		if err := tx.QueryRowContext(txCtx, `SELECT COUNT(1) FROM phg_portfolios WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			rc.TenantID, workspaceID, portfolioID).Scan(&cnt); err != nil || cnt == 0 {
			return errs.New(CodeNotFound, http.StatusNotFound, "PORTFOLIO_NOT_FOUND", "项目集不存在或无权访问")
		}
		if err := s.validateWorkspaceProjectsInTx(txCtx, tx, rc.TenantID, workspaceID, []string{projectID}); err != nil {
			return err
		}
		var exists int
		_ = tx.QueryRowContext(txCtx, `SELECT COUNT(1) FROM phg_portfolio_projects WHERE tenant_id = ? AND portfolio_id = ? AND project_id = ?`,
			rc.TenantID, portfolioID, projectID).Scan(&exists)
		if exists == 0 {
			var nextPos int
			_ = tx.QueryRowContext(txCtx, `SELECT COALESCE(MAX(position) + 1, 0) FROM phg_portfolio_projects WHERE tenant_id = ? AND portfolio_id = ?`,
				rc.TenantID, portfolioID).Scan(&nextPos)
			if _, err := tx.ExecContext(txCtx, `
				INSERT INTO phg_portfolio_projects (tenant_id, portfolio_id, project_id, position, added_at_ms)
				VALUES (?, ?, ?, ?, ?)`,
				rc.TenantID, portfolioID, projectID, nextPos, now); err != nil {
				return err
			}
			_, _ = tx.ExecContext(txCtx, `UPDATE phg_portfolios SET updated_at_ms = ? WHERE tenant_id = ? AND id = ?`,
				now, rc.TenantID, portfolioID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.GetPortfolio(ctx, rc, workspaceID, portfolioID)
}

// RemovePortfolioProject removes projectID from portfolioID.
func (s *Service) RemovePortfolioProject(ctx context.Context, rc reqctx.RequestContext, workspaceID, portfolioID, projectID string) (*PortfolioDTO, error) {
	if err := rejectProjectScopedKeyForPortfolio(rc); err != nil {
		return nil, err
	}
	if _, err := s.authorizeWorkspace(ctx, rc, workspaceID, "task:write"); err != nil {
		return nil, err
	}
	if err := s.authorizeWorkspaceProjects(ctx, rc, workspaceID, []string{strings.TrimSpace(projectID)}); err != nil {
		return nil, err
	}
	now := s.nowMs()
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var cnt int
		if err := tx.QueryRowContext(txCtx, `SELECT COUNT(1) FROM phg_portfolios WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			rc.TenantID, workspaceID, portfolioID).Scan(&cnt); err != nil || cnt == 0 {
			return errs.New(CodeNotFound, http.StatusNotFound, "PORTFOLIO_NOT_FOUND", "项目集不存在或无权访问")
		}
		if _, err := tx.ExecContext(txCtx, `
			DELETE FROM phg_portfolio_projects
			WHERE tenant_id = ? AND portfolio_id = ? AND project_id = ?`,
			rc.TenantID, portfolioID, projectID); err != nil {
			return err
		}
		_, _ = tx.ExecContext(txCtx, `UPDATE phg_portfolios SET updated_at_ms = ? WHERE tenant_id = ? AND id = ?`,
			now, rc.TenantID, portfolioID)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.GetPortfolio(ctx, rc, workspaceID, portfolioID)
}

func (s *Service) authorizeWorkspaceProjects(ctx context.Context, rc reqctx.RequestContext, workspaceID string, projectIDs []string) error {
	for _, pid := range projectIDs {
		pWs, _, err := s.authorizeProject(ctx, rc, pid, "project:read")
		if err != nil {
			return err
		}
		if pWs != workspaceID {
			return errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_NOT_IN_WORKSPACE", "指定的项目不存在或不属于当前工作空间: "+pid)
		}
	}
	return nil
}

func (s *Service) validateWorkspaceProjectsInTx(ctx context.Context, tx db.Tx, tenantID, workspaceID string, projectIDs []string) error {
	for _, pid := range projectIDs {
		var cnt int
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(1) FROM phg_projects
			WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			tenantID, workspaceID, pid).Scan(&cnt); err != nil || cnt == 0 {
			return errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_NOT_IN_WORKSPACE", "指定的项目不存在或不属于当前工作空间: "+pid)
		}
	}
	return nil
}

func dedupeNonEmptyStrings(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}
