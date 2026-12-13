package governance

import (
	"context"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// CollectEcoOpsSummary 汇总序格 PhaseGrid 运行时与多租户排期业务规模摘要
func (s *Service) CollectEcoOpsSummary(ctx context.Context, appID string) map[string]any {
	if strings.TrimSpace(appID) == "" {
		appID = "phasegrid"
	}
	dbDriver := "sqlite"
	dbHealthy := false
	dbLatMs := 0

	var totalTenants, totalUsers, totalWorkspaces, totalProjects, totalTasks, totalMilestones, totalBaselines, auditCount int64
	if s.db != nil {
		dbDriver = s.db.Driver()
		start := time.Now()
		pCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := s.db.ReadPool().PingContext(pCtx)
		cancel()
		dbLatMs = int(time.Since(start).Milliseconds())
		dbHealthy = err == nil

		if dbHealthy {
			rp := s.db.ReadPool()
			_ = rp.QueryRowContext(ctx, `SELECT COUNT(*) FROM phg_tenants`).Scan(&totalTenants)
			_ = rp.QueryRowContext(ctx, `SELECT COUNT(*) FROM phg_users WHERE status = 'active'`).Scan(&totalUsers)
			_ = rp.QueryRowContext(ctx, `SELECT COUNT(*) FROM phg_workspaces`).Scan(&totalWorkspaces)
			_ = rp.QueryRowContext(ctx, `SELECT COUNT(*) FROM phg_projects`).Scan(&totalProjects)
			_ = rp.QueryRowContext(ctx, `SELECT COUNT(*) FROM phg_tasks`).Scan(&totalTasks)
			_ = rp.QueryRowContext(ctx, `SELECT COUNT(*) FROM phg_milestones`).Scan(&totalMilestones)
			_ = rp.QueryRowContext(ctx, `SELECT COUNT(*) FROM phg_baselines`).Scan(&totalBaselines)
			_ = rp.QueryRowContext(ctx, `SELECT COUNT(*) FROM phg_audit_logs`).Scan(&auditCount)
		}
	}

	var storageBytes int64
	if s.db != nil && s.db.FilePath() != "" {
		if fi, err := os.Stat(s.db.FilePath()); err == nil {
			storageBytes = fi.Size()
		}
	}

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	activeRooms := int64(0)
	if s.Metrics != nil {
		activeRooms = s.Metrics.ActiveCollabRooms.Load()
	}

	return map[string]any{
		"appId":     appID,
		"version":   strings.TrimPrefix(s.version, "v"),
		"mode":      s.mode,
		"uptimeSec": int64(time.Since(s.startedAt).Seconds()),
		"db": map[string]any{
			"driver":    dbDriver,
			"healthy":   dbHealthy,
			"latencyMs": dbLatMs,
		},
		"runtime": map[string]any{
			"goroutines":     runtime.NumGoroutine(),
			"heapAllocBytes": int64(ms.HeapAlloc),
			"sysBytes":       int64(ms.Sys),
			"numGc":          int64(ms.NumGC),
		},
		"business": map[string]any{
			"totalTenants":         totalTenants,
			"totalUsers":           totalUsers,
			"activeUsers24h":       totalUsers,
			"activeUsers7d":        totalUsers,
			"totalWorkspaces":      totalWorkspaces,
			"primaryAssetLabel":    "排期项目",
			"totalPrimaryAssets":   totalProjects,
			"secondaryAssetLabel":  "WBS任务",
			"totalSecondaryAssets": totalTasks,
			"storageBytes":         storageBytes,
			"recentActions24h":     auditCount,
			"breakdown": map[string]any{
				"milestones":        totalMilestones,
				"baselines":         totalBaselines,
				"activeCollabRooms": activeRooms,
			},
		},
	}
}

func (s *Service) LookupExternalMemberID(ctx context.Context, userID string) int64 {
	if s.db == nil || strings.TrimSpace(userID) == "" {
		return 0
	}
	var sub string
	if err := s.db.ReadPool().QueryRowContext(ctx, `SELECT external_sub FROM phg_users WHERE id = ?`, userID).Scan(&sub); err != nil {
		return 0
	}
	id, _ := strconv.ParseInt(strings.TrimSpace(sub), 10, 64)
	if id > 0 {
		return id
	}
	return 0
}
