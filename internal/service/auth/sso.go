package auth

import (
	"context"
	"crypto/sha256"
	"net/http"
	"strings"
)

const (
	DefaultSSOProviderName = "PhaseGrid"
	DefaultSSOProviderSlug = "local"
	DefaultSSOAIModel      = "deepseek-chat"

	SessionCookieName   = "phg_session"
	LoggedOutCookieName = "phg_logged_out"
)

// IsRequestHTTPS reports whether the browser reached us over HTTPS, directly or through a TLS-terminating proxy.
func IsRequestHTTPS(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	proto := strings.ToLower(r.Header.Get("X-Forwarded-Proto"))
	if i := strings.IndexByte(proto, ','); i >= 0 {
		proto = proto[:i]
	}
	return strings.TrimSpace(proto) == "https"
}

// HostCookieName returns __Host-<name> over HTTPS and <name> over plain HTTP loopback.
func HostCookieName(name string, secure bool) string {
	if secure {
		return "__Host-" + name
	}
	return name
}

// RequestCookie reads the request cookie matching the current transport security level.
func RequestCookie(r *http.Request, name string) string {
	c, err := r.Cookie(HostCookieName(name, IsRequestHTTPS(r)))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(c.Value)
}

// SetHostCookie writes (maxAge > 0) or expires (maxAge < 0) a first-party HttpOnly cookie.
func SetHostCookie(w http.ResponseWriter, r *http.Request, name, value string, maxAge int) {
	secure := IsRequestHTTPS(r)
	http.SetCookie(w, &http.Cookie{
		Name:     HostCookieName(name, secure),
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

var ssoAvatarPalette = []string{
	"#4F46E5",
	"#7C3AED",
	"#059669",
	"#D97706",
	"#DB2777",
	"#0891B2",
	"#6366F1",
}

// SSOConfig holds community-edition defaults (SSO & managed AI gateway disabled; BYOK enabled).
type SSOConfig struct {
	Enabled        bool
	SaasMode       bool
	ProviderName   string
	ProviderSlug   string
	AuthorizeURL   string
	ServerURL      string
	ClientID       string
	RedirectURI    string
	DefaultAIModel string
	RechargeURL    string
	ManagedAIOnly  bool
}

// TokenyGatewayCreds is an unused placeholder in community BYOK builds.
type TokenyGatewayCreds struct {
	APIKey         string
	KeyLast4       string
	GatewayBaseURL string
	RechargeURL    string
	DefaultModel   string
}

func (c *SSOConfig) Normalize() {
	if c == nil {
		return
	}
	c.Enabled = false
	c.ManagedAIOnly = false
	if strings.TrimSpace(c.ProviderName) == "" {
		c.ProviderName = DefaultSSOProviderName
	}
	if strings.TrimSpace(c.DefaultAIModel) == "" {
		c.DefaultAIModel = DefaultSSOAIModel
	}
}

func (c SSOConfig) Validate() error {
	return nil
}

// LoadSSOConfigFromEnv returns community defaults (local email/password auth + BYOK AI).
func LoadSSOConfigFromEnv() (SSOConfig, error) {
	cfg := SSOConfig{
		ProviderName:   DefaultSSOProviderName,
		ProviderSlug:   DefaultSSOProviderSlug,
		DefaultAIModel: DefaultSSOAIModel,
	}
	return cfg, nil
}

func (s *Service) SSOConfig() SSOConfig {
	return s.sso
}

func (s *Service) GetUserTokenyGateway(_ context.Context, _, _ string) (*TokenyGatewayCreds, error) {
	return nil, nil
}

func pickAvatarColor(key string) string {
	sum := sha256.Sum256([]byte(key))
	return ssoAvatarPalette[int(sum[0])%len(ssoAvatarPalette)]
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen])
}
