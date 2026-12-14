package httpserver

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/oauth21"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

func (s *Server) initOAuth21() *oauth21.Server {
	return oauth21.NewServer(oauth21.Config{
		Prefix:      "phg",
		AppName:     "序格 PhaseGrid",
		AccentColor: "#10b981",
		SupportedScopes: []oauth21.ScopeInfo{
			{Name: "mcp:invoke", Description: "通过 MCP 协议调用序格排期与 WBS 工具"},
			{Name: "project:read", Description: "读取工作空间中的排期项目、WBS 与甘特图"},
			{Name: "project:write", Description: "创建与更新项目结构、排期提案"},
			{Name: "task:read", Description: "读取任务清单、里程碑与关键路径"},
			{Name: "task:write", Description: "更新任务进度与工时记录"},
			{Name: "export:read", Description: "生成周报与导出排期报表"},
		},
		DefaultScopes: []string{"mcp:invoke", "project:read", "project:write", "task:read", "task:write", "export:read"},
		DB: oauth21.DBAdapter{
			Read: func(ctx context.Context) oauth21.Executor {
				return s.deps.DB.ReadPool()
			},
			Write: func(ctx context.Context) oauth21.Executor {
				return s.deps.DB.WritePool()
			},
			Tx: func(ctx context.Context, fn func(ctx context.Context, exec oauth21.Executor) error) error {
				return s.deps.DB.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
					return fn(txCtx, tx)
				})
			},
		},
		OriginFunc: func(r *http.Request) string {
			if orig := strings.TrimRight(strings.TrimSpace(s.deps.PublicBaseURL), "/"); orig != "" {
				if !strings.HasPrefix(orig, "http://127.0.0.1:") || r == nil || r.Host == "" {
					return orig
				}
			}
			
			return ""
		},
		UseHostCookies: func(r *http.Request) bool {
			return r != nil && (r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https"))
		},
		SSOEnabled: func() bool {
			return false
		},
				LocalLoginPath: "/workspace",
		ResolveUser: func(r *http.Request) (*oauth21.UserSession, error) {
			rc, err := s.deps.Auth.AuthenticateHTTP(r, false)
			if err != nil || rc.PrincipalType != reqctx.PrincipalUserJWT {
				return nil, errors.New("unauthenticated")
			}
			me, err := s.deps.Auth.GetMe(r.Context(), rc)
			if err != nil || me == nil {
				return nil, err
			}
			wsList, err := s.deps.Auth.ListWorkspaces(r.Context(), rc)
			if err != nil {
				return nil, err
			}
			opts := make([]oauth21.WorkspaceOption, 0, len(wsList))
			for _, ws := range wsList {
				kind := "team"
				if ws.IsPersonal || ws.IsDefault {
					kind = "personal"
				}
				role := ws.MyRole
				if role == "" {
					role = ws.Role
				}
				opts = append(opts, oauth21.WorkspaceOption{
					ID:   ws.ID,
					Name: ws.Name,
					Kind: kind,
					Role: role,
				})
			}
			return &oauth21.UserSession{
				TenantID:    rc.TenantID,
				UserID:      rc.ActorID,
				DisplayName: me.User.DisplayName,
				Email:       me.User.Email,
				Workspaces:  opts,
			}, nil
		},
		VerifyWorkspace: func(ctx context.Context, user *oauth21.UserSession, workspaceID string) (bool, error) {
			var role string
			err := s.deps.DB.QueryRowContext(ctx,
				`SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
				user.TenantID, workspaceID, user.UserID,
			).Scan(&role)
			return err == nil && role != "", nil
		},
	})
}

func (s *Server) registerOAuth21Routes() {
	s.mux.HandleFunc("/.well-known/oauth-protected-resource", s.oauth.HandleProtectedResourceMetadata)
	s.mux.HandleFunc("/.well-known/oauth-protected-resource/mcp", s.oauth.HandleProtectedResourceMetadata)
	s.mux.HandleFunc("/.well-known/oauth-authorization-server", s.oauth.HandleAuthorizationServerMetadata)
	s.mux.HandleFunc("/.well-known/openid-configuration", s.oauth.HandleAuthorizationServerMetadata)
	s.mux.HandleFunc("/oauth/register", s.oauth.HandleRegister)
	s.mux.HandleFunc("/oauth/authorize", s.oauth.HandleAuthorize)
	s.mux.HandleFunc("/oauth/token", s.oauth.HandleToken)
	s.mux.HandleFunc("/oauth/revoke", s.oauth.HandleRevoke)
}

func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	oauth21.SetMCPCORSHeaders(w, r)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.URL.Query().Get("api_key") != "" || r.URL.Query().Get("token") != "" || r.URL.Query().Get("key") != "" {
		if s.oauth != nil {
			s.oauth.WriteMCPChallengeHeader(w, r)
		}
		errs.WriteError(w, r, errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "QUERY_TOKEN_FORBIDDEN", "禁止在 URL 参数中传递凭证"))
		return
	}
	rc, err := s.deps.Auth.AuthenticateHTTP(r, true)
	if err != nil {
		if s.oauth != nil {
			s.oauth.WriteMCPChallengeHeader(w, r)
		}
		errs.WriteError(w, r, err)
		return
	}
	if r.Method == http.MethodGet {
		w.Header().Set("Allow", "POST, DELETE, OPTIONS")
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.Method == http.MethodDelete {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.deps.AI.ServeMCPHTTP(w, r, rc)
}
