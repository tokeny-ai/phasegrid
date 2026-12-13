package httpserver

import (
	"net/http"

	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

type authConfigResponse struct {
	SSOEnabled     bool   `json:"ssoEnabled"`
	SaasMode       bool   `json:"saasMode"`
	Mode           string `json:"mode"`
	ProviderName   string `json:"providerName"`
	ManagedAIOnly  bool   `json:"managedAiOnly"`
	DefaultAIModel string `json:"defaultAiModel"`
	RechargeURL    string `json:"rechargeUrl"`
	SSOLoginURL    string `json:"ssoLoginUrl"`
	Authenticated  bool   `json:"authenticated"`
}

type aiQuotaResponse struct {
	Managed                     bool    `json:"managed"`
	Configured                  bool    `json:"configured"`
	DefaultModel                string  `json:"defaultModel,omitempty"`
	Activated                   bool    `json:"activated"`
	PointsBalance               float64 `json:"pointsBalance"`
	SubscriptionAvailablePoints float64 `json:"subscriptionAvailablePoints"`
	TotalAvailablePoints        float64 `json:"totalAvailablePoints"`
	PointsPerCNY                float64 `json:"pointsPerCny"`
	PointsPerCredit             float64 `json:"pointsPerCredit"`
}

func (s *Server) handleAuthConfig(w http.ResponseWriter, r *http.Request) {
	cfg := s.deps.Auth.SSOConfig()
	_, authErr := s.deps.Auth.AuthenticateHTTP(r, false)
	errs.WriteSuccess(w, r, http.StatusOK, authConfigResponse{
		SSOEnabled:     false,
		SaasMode:       false,
		Mode:           s.deps.Auth.Mode(),
		ProviderName:   cfg.ProviderName,
		ManagedAIOnly:  false,
		DefaultAIModel: cfg.DefaultAIModel,
		Authenticated:  authErr == nil,
	})
}

func (s *Server) handleAIQuota(w http.ResponseWriter, r *http.Request, _ reqctx.RequestContext) {
	cfg := s.deps.Auth.SSOConfig()
	errs.WriteSuccess(w, r, http.StatusOK, aiQuotaResponse{
		Managed:        false,
		Configured:     false,
		DefaultModel:   cfg.DefaultAIModel,
		Activated:      false,
		PointsPerCredit: 100,
	})
}
