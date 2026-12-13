package reqctx

import (
	"context"
	"slices"
)

// Principal types per PHG-DOC-03 §4.3.
const (
	PrincipalUserJWT      = "user_jwt"
	PrincipalAPIKey       = "api_key"
	PrincipalMCPAgent     = "mcp_agent"
	PrincipalPublicPortal = "public_portal"
	PrincipalSystem       = "system"
)

// RequestContext carries immutable authenticated actor & tenant scope across layers.
type RequestContext struct {
	RequestID       string
	TenantID        string
	ActorID         string
	BoundWorkspace  string
	WorkspaceRole   string // Optional pre-evaluated workspace role: owner | admin | member | viewer
	PrincipalType   string // user_jwt | api_key | mcp_agent | public_portal | system
	KeyID           string
	AllowedScopes   []string
	AllowedProjects []string
	ClientIP        string
}

type ctxKey struct{}

// WithContext attaches RequestContext to ctx.
func WithContext(ctx context.Context, rc RequestContext) context.Context {
	return context.WithValue(ctx, ctxKey{}, rc)
}

// FromContext extracts RequestContext from ctx if present.
func FromContext(ctx context.Context) (RequestContext, bool) {
	if ctx == nil {
		return RequestContext{}, false
	}
	rc, ok := ctx.Value(ctxKey{}).(RequestContext)
	return rc, ok
}

// IsKeyOrAgent returns true if the request is authenticated via API Key or MCP Agent.
func (rc RequestContext) IsKeyOrAgent() bool {
	return rc.PrincipalType == PrincipalAPIKey || rc.PrincipalType == PrincipalMCPAgent
}

// HasScope checks whether AllowedScopes grants scope (always true for user_jwt/system when AllowedScopes is empty).
func (rc RequestContext) HasScope(scope string) bool {
	if !rc.IsKeyOrAgent() && len(rc.AllowedScopes) == 0 {
		return true
	}
	return slices.Contains(rc.AllowedScopes, scope)
}

// IsProjectAllowed checks whether projectID is allowed by API Key project whitelist.
func (rc RequestContext) IsProjectAllowed(projectID string) bool {
	if !rc.IsKeyOrAgent() || len(rc.AllowedProjects) == 0 {
		return true
	}
	return slices.Contains(rc.AllowedProjects, projectID)
}
