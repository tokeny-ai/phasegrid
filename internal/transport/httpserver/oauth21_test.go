package httpserver_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func TestPhaseGridOAuth21AndMCPFullFlow(t *testing.T) {
	st := newTestStack(t, true)
	defer st.cleanup()
	noRedir := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	// 1. Register a local user and get session cookie
	code, _, rawReg, cookies := doJSONWithCookies(t, http.MethodPost, st.ts.URL+"/api/v1/auth/register", "", map[string]any{
		"email":       "oauth-phg@example.com",
		"password":    "StrongPass#2026",
		"displayName": "序格测试员",
	})
	if code != 201 && code != 200 {
		t.Fatalf("register failed: %d %s", code, rawReg)
	}
	// Login to receive HttpOnly session cookie
	lCode, _, rawLogin, loginCookies := doJSONWithCookies(t, http.MethodPost, st.ts.URL+"/api/v1/auth/login", "", map[string]any{
		"email":    "oauth-phg@example.com",
		"password": "StrongPass#2026",
	})
	if lCode != 200 {
		t.Fatalf("login failed: %d %s", lCode, rawLogin)
	}
	if len(loginCookies) == 0 {
		loginCookies = cookies
	}

	// 2. Discovery RFC 9728 + RFC 8414
	for _, p := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp", "/.well-known/oauth-authorization-server", "/.well-known/openid-configuration"} {
		resp, err := http.Get(st.ts.URL + p)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("GET %s failed: %v %v", p, resp, err)
		}
		resp.Body.Close()
	}

	// 3. Unauth /mcp returns 401 + WWW-Authenticate
	req401, _ := http.NewRequest("POST", st.ts.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	resp401, _ := noRedir.Do(req401)
	resp401.Body.Close()
	if resp401.StatusCode != 401 || !strings.Contains(resp401.Header.Get("WWW-Authenticate"), "oauth-protected-resource") {
		t.Fatalf("expected 401 + WWW-Authenticate, got %d %q", resp401.StatusCode, resp401.Header.Get("WWW-Authenticate"))
	}

	// 4. DCR
	regResp, err := http.Post(st.ts.URL+"/oauth/register", "application/json", strings.NewReader(`{
		"client_name": "Tokeny Desktop",
		"redirect_uris": ["http://127.0.0.1:49401/callback"]
	}`))
	if err != nil || regResp.StatusCode != 201 {
		t.Fatalf("DCR failed: %v %v", regResp, err)
	}
	var dcr struct {
		ClientID string `json:"client_id"`
	}
	_ = json.NewDecoder(regResp.Body).Decode(&dcr)
	regResp.Body.Close()

	// 5. Authorize GET + POST using logged-in session cookie
	verifier := "phasegrid_pkce_verifier_0123456789_ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {dcr.ClientID},
		"redirect_uri":          {"http://127.0.0.1:49401/callback"},
		"scope":                 {"mcp:invoke project:read task:read"},
		"state":                 {"phg_st_1"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	getReq, _ := http.NewRequest("GET", st.ts.URL+"/oauth/authorize?"+q.Encode(), nil)
	for _, c := range loginCookies {
		getReq.AddCookie(c)
	}
	getAuth, err := noRedir.Do(getReq)
	if err != nil || getAuth.StatusCode != 200 {
		t.Fatalf("GET authorize expected 200, got %v %v", getAuth, err)
	}
	hb, _ := io.ReadAll(getAuth.Body)
	getAuth.Body.Close()
	csrf := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`).FindStringSubmatch(string(hb))[1]
	wsID := regexp.MustCompile(`<option value="([^"]+)"`).FindStringSubmatch(string(hb))[1]

	form := url.Values{
		"csrf_token":            {csrf},
		"client_id":             {dcr.ClientID},
		"redirect_uri":          {"http://127.0.0.1:49401/callback"},
		"state":                 {"phg_st_1"},
		"scope":                 {"mcp:invoke project:read task:read"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"workspace_id":          {wsID},
		"decision":              {"approve"},
	}
	postReq, _ := http.NewRequest("POST", st.ts.URL+"/oauth/authorize", strings.NewReader(form.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range loginCookies {
		postReq.AddCookie(c)
	}
	for _, c := range getAuth.Cookies() {
		postReq.AddCookie(c)
	}
	appResp, _ := noRedir.Do(postReq)
	appResp.Body.Close()
	if appResp.StatusCode != 302 {
		t.Fatalf("POST authorize expected 302, got %d", appResp.StatusCode)
	}
	loc, _ := url.Parse(appResp.Header.Get("Location"))
	authCode := loc.Query().Get("code")

	// 6. Exchange code for tokens
	tokResp, _ := http.PostForm(st.ts.URL+"/oauth/token", url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {dcr.ClientID},
		"redirect_uri":  {"http://127.0.0.1:49401/callback"},
		"code":          {authCode},
		"code_verifier": {verifier},
	})
	if tokResp.StatusCode != 200 {
		t.Fatalf("token exchange expected 200, got %d", tokResp.StatusCode)
	}
	var tok struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	_ = json.NewDecoder(tokResp.Body).Decode(&tok)
	tokResp.Body.Close()

	// 7. Call /mcp with OAuth access token
	callMCP := func(payload string) (int, string) {
		req, _ := http.NewRequest("POST", st.ts.URL+"/mcp", bytes.NewBufferString(payload))
		req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
		req.Header.Set("Content-Type", "application/json")
		r, err := noRedir.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		return r.StatusCode, string(b)
	}
	if sc, body := callMCP(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`); sc != 200 || !strings.Contains(body, "protocolVersion") {
		t.Fatalf("mcp init failed: %d %s", sc, body)
	}
	if sc, body := callMCP(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"phasegrid_list_projects","arguments":{}}}`); sc != 200 || !strings.Contains(body, "projects") {
		t.Fatalf("mcp phasegrid_list_projects failed: %d %s", sc, body)
	}

	// 8. Refresh rotation + revoke
	rotResp, _ := http.PostForm(st.ts.URL+"/oauth/token", url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {dcr.ClientID},
		"refresh_token": {tok.RefreshToken},
	})
	if rotResp.StatusCode != 200 {
		t.Fatalf("refresh expected 200, got %d", rotResp.StatusCode)
	}
	var tok2 struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.NewDecoder(rotResp.Body).Decode(&tok2)
	rotResp.Body.Close()

	revResp, _ := http.PostForm(st.ts.URL+"/oauth/revoke", url.Values{
		"client_id": {dcr.ClientID},
		"token":     {tok2.AccessToken},
	})
	revResp.Body.Close()
	reqAfter, _ := http.NewRequest("POST", st.ts.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":9,"method":"ping"}`))
	reqAfter.Header.Set("Authorization", "Bearer "+tok2.AccessToken)
	rAfter, _ := noRedir.Do(reqAfter)
	rAfter.Body.Close()
	if rAfter.StatusCode != 401 {
		t.Fatalf("revoked token expected 401, got %d", rAfter.StatusCode)
	}
}

func doJSONWithCookies(t *testing.T, method, targetURL, bearer string, body any) (int, map[string]any, string, []*http.Cookie) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, targetURL, rd)
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var parsed map[string]any
	_ = json.Unmarshal(raw, &parsed)
	return resp.StatusCode, parsed, string(raw), resp.Cookies()
}
