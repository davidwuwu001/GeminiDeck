package oauth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	AccessTokenTTL  = 24 * time.Hour
	RefreshTokenTTL = 90 * 24 * time.Hour
	AuthCodeTTL     = 5 * time.Minute
	DefaultScope    = "agentmesh:full"
)

type Client struct {
	ClientID     string   `json:"client_id"`
	ClientSecret string   `json:"client_secret,omitempty"`
	Name         string   `json:"name"`
	RedirectURIs []string `json:"redirect_uris"`
	Dynamic      bool     `json:"dynamic"`
	CreatedAt    int64    `json:"created_at"`
}

type TokenRecord struct {
	TokenHash string `json:"token_hash"`
	ClientID  string `json:"client_id"`
	Scope     string `json:"scope"`
	Resource  string `json:"resource"`
	ExpiresAt int64  `json:"expires_at"`
	CreatedAt int64  `json:"created_at"`
	Revoked   bool   `json:"revoked,omitempty"`
}

type authCodeRecord struct {
	Code                string
	ClientID            string
	RedirectURI         string
	Scope               string
	Resource            string
	CodeChallenge       string
	CodeChallengeMethod string
	ExpiresAt           int64
	Used                bool
}

type persistedState struct {
	AdminPassphraseHash string        `json:"admin_passphrase_hash"`
	Clients             []Client      `json:"clients"`
	AccessTokens        []TokenRecord `json:"access_tokens"`
	RefreshTokens       []TokenRecord `json:"refresh_tokens"`
}

type BootstrapSecrets struct {
	AdminPassphrase string `json:"admin_passphrase"`
	ClientID        string `json:"client_id"`
	ClientSecret    string `json:"client_secret"`
	LocalBearer     string `json:"local_bearer"`
	MCPURL          string `json:"mcp_url"`
	HUDURL          string `json:"hud_url"`
}

type Server struct {
	mu           sync.Mutex
	publicOrigin string
	statePath    string
	allowDCR     bool
	state        persistedState
	codes        map[string]*authCodeRecord
	localBearer  string
}

func NewServer(publicOrigin, stateDir string, allowDCR bool) (*Server, *BootstrapSecrets, error) {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, nil, err
	}
	statePath := filepath.Join(stateDir, "oauth-state.json")
	secretPath := filepath.Join(stateDir, "auth-secret.json")

	srv := &Server{
		publicOrigin: strings.TrimRight(publicOrigin, "/"),
		statePath:    statePath,
		allowDCR:     false,
		codes:        make(map[string]*authCodeRecord),
	}

	if raw, err := os.ReadFile(statePath); err == nil {
		if err := json.Unmarshal(raw, &srv.state); err != nil {
			return nil, nil, fmt.Errorf("parse oauth state: %w", err)
		}
		if rawSec, err := os.ReadFile(secretPath); err == nil {
			var sec BootstrapSecrets
			if json.Unmarshal(rawSec, &sec) == nil {
				srv.localBearer = sec.LocalBearer
				return srv, &sec, nil
			}
		}
		return srv, nil, nil
	}

	passphrase := "am_pass_" + randomHex(20)
	clientID := "am_client_" + randomHex(16)
	clientSecret := "am_secret_" + randomHex(24)
	localBearer := "am_local_" + randomHex(24)

	srv.localBearer = localBearer
	srv.state = persistedState{
		AdminPassphraseHash: hashToken(passphrase),
		Clients: []Client{
			{
				ClientID:     clientID,
				ClientSecret: clientSecret,
				Name:         "gemini-shared",
				RedirectURIs: []string{},
				Dynamic:      false,
				CreatedAt:    time.Now().Unix(),
			},
		},
		AccessTokens: []TokenRecord{
			{
				TokenHash: hashToken(localBearer),
				ClientID:  "local-admin",
				Scope:     DefaultScope,
				Resource:  srv.publicOrigin + "/mcp",
				ExpiresAt: time.Now().Add(3650 * 24 * time.Hour).Unix(),
				CreatedAt: time.Now().Unix(),
			},
		},
	}
	if err := srv.saveLocked(); err != nil {
		return nil, nil, err
	}

	secrets := &BootstrapSecrets{
		AdminPassphrase: passphrase,
		ClientID:        clientID,
		ClientSecret:    clientSecret,
		LocalBearer:     localBearer,
		MCPURL:          srv.publicOrigin + "/mcp",
		HUDURL:          srv.publicOrigin + "/hud",
	}
	if err := writeJSONAtomic(secretPath, secrets, 0o600); err != nil {
		return nil, nil, err
	}
	return srv, secrets, nil
}

var googleRedirect = regexp.MustCompile(`^https://oauth-redirect\.googleusercontent\.com/r/[A-Za-z0-9_-]+$`)
var verifierPattern = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)

func (srv *Server) PublicOrigin() string {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	return srv.publicOrigin
}

func (srv *Server) SetPublicOrigin(origin string) error {
	clean := strings.TrimRight(strings.TrimSpace(origin), "/")
	if !strings.HasPrefix(clean, "https://") && !strings.HasPrefix(clean, "http://127.0.0.1") {
		return fmt.Errorf("public_origin must use https:// or http://127.0.0.1, got %q", origin)
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	oldOrigin := srv.publicOrigin
	if clean == oldOrigin {
		return nil
	}
	srv.publicOrigin = clean
	for i := range srv.state.AccessTokens {
		if srv.state.AccessTokens[i].ClientID == "local-admin" {
			srv.state.AccessTokens[i].Resource = clean + "/mcp"
		} else if srv.state.AccessTokens[i].Resource == oldOrigin+"/hud" {
			srv.state.AccessTokens[i].Resource = clean + "/hud"
		}
	}
	if err := srv.saveLocked(); err != nil {
		srv.publicOrigin = oldOrigin
		return err
	}
	secretPath := filepath.Join(filepath.Dir(srv.statePath), "auth-secret.json")
	if rawSec, err := os.ReadFile(secretPath); err == nil {
		var sec BootstrapSecrets
		if json.Unmarshal(rawSec, &sec) == nil {
			sec.MCPURL = clean + "/mcp"
			sec.HUDURL = clean + "/hud"
			_ = writeJSONAtomic(secretPath, &sec, 0o600)
		}
	}
	return nil
}

func (srv *Server) AddRedirectURI(clientID, redirectURI string) error {
	redirectURI = strings.TrimSpace(redirectURI)
	if !googleRedirect.MatchString(redirectURI) {
		return fmt.Errorf("invalid redirect_uri %q", redirectURI)
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	for idx := range srv.state.Clients {
		client := &srv.state.Clients[idx]
		if clientID == "" && !client.Dynamic || client.ClientID == clientID {
			for _, existing := range client.RedirectURIs {
				if existing == redirectURI {
					return nil
				}
			}
			client.RedirectURIs = append(client.RedirectURIs, redirectURI)
			return srv.saveLocked()
		}
	}
	return fmt.Errorf("client %q not found", clientID)
}

func (srv *Server) RemoveRedirectURI(clientID, redirectURI string) error {
	redirectURI = strings.TrimSpace(redirectURI)
	if redirectURI == "" {
		return fmt.Errorf("redirect_uri is required")
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	for idx := range srv.state.Clients {
		client := &srv.state.Clients[idx]
		if clientID == "" && !client.Dynamic || client.ClientID == clientID {
			filtered := make([]string, 0, len(client.RedirectURIs))
			found := false
			for _, existing := range client.RedirectURIs {
				if existing == redirectURI {
					found = true
					continue
				}
				filtered = append(filtered, existing)
			}
			if !found {
				return fmt.Errorf("redirect_uri %q not found", redirectURI)
			}
			client.RedirectURIs = filtered
			return srv.saveLocked()
		}
	}
	return fmt.Errorf("client %q not found", clientID)
}

// ConnectionInfo 返回仅供本机桌面控制台使用的 OAuth 与 MCP 配对信息。
func (srv *Server) ConnectionInfo() map[string]any {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	srv.pruneExpiredLocked()
	var primary Client
	for _, c := range srv.state.Clients {
		if !c.Dynamic {
			primary = c
			break
		}
	}
	redirects := append([]string(nil), primary.RedirectURIs...)
	if redirects == nil {
		redirects = []string{}
	}
	activeRefresh := 0
	now := time.Now().Unix()
	for _, tok := range srv.state.RefreshTokens {
		if !tok.Revoked && tok.ExpiresAt > now {
			activeRefresh++
		}
	}
	return map[string]any{
		"public_origin":         srv.publicOrigin,
		"mcp_url":               srv.publicOrigin + "/mcp",
		"hud_url":               srv.publicOrigin + "/hud",
		"client_id":             primary.ClientID,
		"client_secret":         primary.ClientSecret,
		"redirect_uris":         redirects,
		"clients":               len(srv.state.Clients),
		"active_refresh_tokens": activeRefresh,
	}
}

func DirectLocal(r *http.Request) bool {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	host, _, _ := net.SplitHostPort(r.Host)
	if ip != "127.0.0.1" || host != "127.0.0.1" || r.Header.Get("Origin") != "" {
		return false
	}
	for _, key := range []string{"Cf-Ray", "Cf-Connecting-Ip", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "Forwarded"} {
		if len(r.Header.Values(key)) > 0 {
			return false
		}
	}
	return true
}

func (srv *Server) ValidateBearer(r *http.Request) (string, bool) {
	return srv.validate(r, false)
}
func (srv *Server) ValidateHUD(r *http.Request) (string, bool) { return srv.validate(r, true) }
func (srv *Server) validate(r *http.Request, hud bool) (string, bool) {
	var rawToken string
	if hud {
		if cookie, err := r.Cookie("agentmesh_hud"); err == nil {
			rawToken = cookie.Value
		}
	} else if v, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		rawToken = v
	}
	if rawToken == "" {
		return "", false
	}
	hashed := hashToken(rawToken)
	now := time.Now().Unix()

	srv.mu.Lock()
	defer srv.mu.Unlock()
	for _, rec := range srv.state.AccessTokens {
		if rec.Revoked || rec.ExpiresAt < now {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(rec.TokenHash), []byte(hashed)) == 1 {
			if rec.Scope != DefaultScope {
				return "", false
			}
			if hud {
				return rec.ClientID, rec.ClientID == hudClient(DirectLocal(r)) && rec.Resource == srv.publicOrigin+"/hud"
			}
			if rec.Resource != srv.publicOrigin+"/mcp" {
				return "", false
			}
			if rec.ClientID == "local-admin" {
				return rec.ClientID, DirectLocal(r)
			}
			c, ok := srv.findClientLocked(rec.ClientID)
			return rec.ClientID, ok && !c.Dynamic
		}
	}
	return "", false
}

func (srv *Server) ValidatePassphrase(candidate string) bool {
	hashed := hashToken(strings.TrimSpace(candidate))
	srv.mu.Lock()
	defer srv.mu.Unlock()
	return subtle.ConstantTimeCompare([]byte(srv.state.AdminPassphraseHash), []byte(hashed)) == 1
}

func hudClient(local bool) string {
	if local {
		return "hud-desktop"
	}
	return "hud-session"
}

func (srv *Server) IssueHUDCookie(w http.ResponseWriter, secure, local bool) error {
	token := "am_hud_" + randomHex(24)
	srv.mu.Lock()
	srv.pruneExpiredLocked()
	previous := srv.state.AccessTokens
	srv.state.AccessTokens = append(srv.state.AccessTokens, TokenRecord{
		TokenHash: hashToken(token),
		ClientID:  hudClient(local),
		Scope:     DefaultScope,
		Resource:  srv.publicOrigin + "/hud",
		ExpiresAt: time.Now().Add(7 * 24 * time.Hour).Unix(),
		CreatedAt: time.Now().Unix(),
	})
	if err := srv.saveLocked(); err != nil {
		srv.state.AccessTokens = previous
		srv.mu.Unlock()
		return err
	}
	srv.mu.Unlock()
	http.SetCookie(w, &http.Cookie{
		Name:     "agentmesh_hud",
		Value:    token,
		Path:     "/hud",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   7 * 24 * 3600,
	})
	return nil
}

func (srv *Server) Stats() map[string]any {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	now := time.Now().Unix()
	activeAccess := 0
	for _, rec := range srv.state.AccessTokens {
		if !rec.Revoked && rec.ExpiresAt > now {
			activeAccess++
		}
	}
	activeRefresh := 0
	for _, rec := range srv.state.RefreshTokens {
		if !rec.Revoked && rec.ExpiresAt > now {
			activeRefresh++
		}
	}
	redirectCount := 0
	for _, client := range srv.state.Clients {
		redirectCount += len(client.RedirectURIs)
	}
	return map[string]any{
		"clients":               len(srv.state.Clients),
		"redirect_uris":         redirectCount,
		"active_access_tokens":  activeAccess,
		"active_refresh_tokens": activeRefresh,
	}
}

func (srv *Server) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", srv.handleProtectedResourceMetadata)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", srv.handleProtectedResourceMetadata)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", srv.handleAuthServerMetadata)
	mux.HandleFunc("POST /oauth/register", srv.handleRegister)
	mux.HandleFunc("GET /oauth/authorize", srv.handleAuthorizeGet)
	mux.HandleFunc("POST /oauth/authorize", srv.handleAuthorizePost)
	mux.HandleFunc("POST /oauth/token", srv.handleToken)
}

func (srv *Server) WriteUnauthorized(w http.ResponseWriter) {
	origin := srv.PublicOrigin()
	w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource"`, origin))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write([]byte(`{"error":"invalid_token"}`))
}

func (srv *Server) handleProtectedResourceMetadata(w http.ResponseWriter, r *http.Request) {
	origin := srv.PublicOrigin()
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 origin + "/mcp",
		"authorization_servers":    []string{origin},
		"bearer_methods_supported": []string{"header"},
		"scopes_supported":         []string{DefaultScope},
	})
}

func (srv *Server) handleAuthServerMetadata(w http.ResponseWriter, r *http.Request) {
	origin := srv.PublicOrigin()
	meta := map[string]any{
		"issuer":                                origin,
		"authorization_endpoint":                origin + "/oauth/authorize",
		"token_endpoint":                        origin + "/oauth/token",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"token_endpoint_auth_methods_supported": []string{"client_secret_post", "client_secret_basic"},
		"code_challenge_methods_supported":      []string{"S256"},
		"scopes_supported":                      []string{DefaultScope},
	}

	writeJSON(w, http.StatusOK, meta)
}

func (srv *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 403, map[string]string{"error": "registration_disabled"})
}

var authorizePageTmpl = template.Must(template.New("auth").Parse(`<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>AgentMesh 授权</title>
<style>
body{font-family:-apple-system,BlinkMacSystemFont,sans-serif;background:#0f172a;color:#e2e8f0;display:flex;justify-content:center;align-items:center;min-height:100vh;margin:0}
.card{background:#1e293b;border:1px solid #334155;border-radius:14px;padding:28px;max-width:440px;width:92%;box-shadow:0 20px 50px rgba(0,0,0,.4)}
h1{margin:0 0 8px;font-size:20px}p{color:#94a3b8;font-size:13px;line-height:1.5;word-break:break-all}
input{width:100%;box-sizing:border-box;padding:10px 12px;border-radius:8px;border:1px solid #475569;background:#0f172a;color:#f8fafc;margin:10px 0 16px;font-size:14px}
button{width:100%;padding:10px 14px;border:0;border-radius:8px;background:#3b82f6;color:#fff;font-size:14px;font-weight:600;cursor:pointer}
button:hover{background:#2563eb}.err{color:#f87171;font-size:13px;margin-bottom:10px}
</style></head><body><div class="card">
<h1>授权 AgentMesh MCP</h1>
<p>客户端：<b>{{.ClientName}}</b><br>回调：{{.RedirectURI}}<br>权限：完整 8 原语（Subagents + 调研验收 + 终端/SSH + 浏览器/桌面）</p>
{{if .Error}}<div class="err">{{.Error}}</div>{{end}}
<form method="POST" action="/oauth/authorize">
<input type="hidden" name="client_id" value="{{.ClientID}}">
<input type="hidden" name="redirect_uri" value="{{.RedirectURI}}">
<input type="hidden" name="state" value="{{.State}}">
<input type="hidden" name="scope" value="{{.Scope}}">
<input type="hidden" name="resource" value="{{.Resource}}">
<input type="hidden" name="code_challenge" value="{{.CodeChallenge}}">
<input type="hidden" name="code_challenge_method" value="{{.CodeChallengeMethod}}">
<label for="passphrase">本机授权口令（见 ~/.local/state/agentmesh/auth-secret.json）</label>
<input id="passphrase" name="passphrase" type="password" required autofocus placeholder="am_pass_...">
<button type="submit">确认授权</button>
</form></div></body></html>`))

func (srv *Server) handleAuthorizeGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("response_type") != "code" || !srv.validGrant(q, true) {
		http.Error(w, "invalid OAuth request", 400)
		return
	}
	clientID := q.Get("client_id")
	redirectURI := q.Get("redirect_uri")
	client, err := srv.findClientAndValidateRedirect(clientID, redirectURI)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = authorizePageTmpl.Execute(w, map[string]string{
		"ClientID":            client.ClientID,
		"ClientName":          client.Name,
		"RedirectURI":         redirectURI,
		"State":               q.Get("state"),
		"Scope":               fallbackString(q.Get("scope"), DefaultScope),
		"Resource":            fallbackString(q.Get("resource"), srv.PublicOrigin()+"/mcp"),
		"CodeChallenge":       q.Get("code_challenge"),
		"CodeChallengeMethod": q.Get("code_challenge_method"),
	})
}

func (srv *Server) handleAuthorizePost(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	if !srv.validGrant(r.PostForm, true) || r.URL.RawQuery != "" {
		http.Error(w, "invalid OAuth request", 400)
		return
	}
	clientID := r.FormValue("client_id")
	redirectURI := r.FormValue("redirect_uri")
	client, err := srv.findClientAndValidateRedirect(clientID, redirectURI)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !srv.ValidatePassphrase(r.FormValue("passphrase")) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		_ = authorizePageTmpl.Execute(w, map[string]string{
			"ClientID":            client.ClientID,
			"ClientName":          client.Name,
			"RedirectURI":         redirectURI,
			"State":               r.FormValue("state"),
			"Scope":               fallbackString(r.FormValue("scope"), DefaultScope),
			"Resource":            fallbackString(r.FormValue("resource"), srv.PublicOrigin()+"/mcp"),
			"CodeChallenge":       r.FormValue("code_challenge"),
			"CodeChallengeMethod": r.FormValue("code_challenge_method"),
			"Error":               "口令不正确，请重试。",
		})
		return
	}

	code := "am_code_" + randomHex(20)
	srv.mu.Lock()
	srv.pruneExpiredLocked()
	srv.codes[code] = &authCodeRecord{
		Code:                code,
		ClientID:            client.ClientID,
		RedirectURI:         redirectURI,
		Scope:               fallbackString(r.FormValue("scope"), DefaultScope),
		Resource:            fallbackString(r.FormValue("resource"), srv.publicOrigin+"/mcp"),
		CodeChallenge:       r.FormValue("code_challenge"),
		CodeChallengeMethod: r.FormValue("code_challenge_method"),
		ExpiresAt:           time.Now().Add(AuthCodeTTL).Unix(),
	}
	srv.mu.Unlock()

	target, _ := url.Parse(redirectURI)
	params := target.Query()
	params.Set("code", code)
	if st := r.FormValue("state"); st != "" {
		params.Set("state", st)
	}
	target.RawQuery = params.Encode()
	http.Redirect(w, r, target.String(), http.StatusFound)
}

func (srv *Server) validGrant(v url.Values, challenge bool) bool {
	return srv.validGrantWithOrigin(v, challenge, srv.PublicOrigin())
}

func (srv *Server) validGrantWithOrigin(v url.Values, challenge bool, origin string) bool {
	for _, vs := range v {
		if len(vs) != 1 {
			return false
		}
	}
	if fallbackString(v.Get("scope"), DefaultScope) != DefaultScope || fallbackString(v.Get("resource"), origin+"/mcp") != origin+"/mcp" {
		return false
	}
	if !challenge {
		return true
	}
	b, err := base64.RawURLEncoding.DecodeString(v.Get("code_challenge"))
	return err == nil && len(b) == 32 && v.Get("code_challenge_method") == "S256"
}
func (srv *Server) handleToken(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	clientID := r.FormValue("client_id")
	clientSecret := r.FormValue("client_secret")
	if basicID, basicSecret, ok := r.BasicAuth(); ok {
		if clientSecret != "" || (clientID != "" && clientID != basicID) {
			writeJSON(w, 401, map[string]string{"error": "invalid_client"})
			return
		}
		if clientID == "" {
			clientID = basicID
		}
		if clientSecret == "" {
			clientSecret = basicSecret
		}
	}
	grantType := r.FormValue("grant_type")

	srv.mu.Lock()
	defer srv.mu.Unlock()
	srv.pruneExpiredLocked()

	if !srv.validGrantWithOrigin(r.PostForm, false, srv.publicOrigin) || r.URL.RawQuery != "" {
		writeJSON(w, 400, map[string]string{"error": "invalid_request"})
		return
	}
	registered, found := srv.findClientLocked(clientID)
	if !found || registered.Dynamic || clientSecret == "" || subtle.ConstantTimeCompare([]byte(registered.ClientSecret), []byte(clientSecret)) != 1 {
		writeJSON(w, 401, map[string]string{"error": "invalid_client"})
		return
	}
	switch grantType {
	case "authorization_code":
		code := r.FormValue("code")
		rec, ok := srv.codes[code]
		if !ok || rec.Used || rec.ExpiresAt < time.Now().Unix() {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		if clientID != "" && clientID != rec.ClientID {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
			return
		}
		if r.FormValue("redirect_uri") != rec.RedirectURI {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		{
			if !verifyPKCE(rec.CodeChallenge, rec.CodeChallengeMethod, r.FormValue("code_verifier")) {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
				return
			}
		}
		rec.Used = true
		delete(srv.codes, code)
		srv.issueTokenPairLocked(w, rec.ClientID, rec.Scope, rec.Resource)
	case "refresh_token":
		rawRefresh := r.FormValue("refresh_token")
		if rawRefresh == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
			return
		}
		hashed := hashToken(rawRefresh)
		now := time.Now().Unix()
		matchedIdx := -1
		for idx := range srv.state.RefreshTokens {
			rt := &srv.state.RefreshTokens[idx]
			if rt.Revoked || rt.ExpiresAt < now {
				continue
			}
			if subtle.ConstantTimeCompare([]byte(rt.TokenHash), []byte(hashed)) == 1 {
				matchedIdx = idx
				break
			}
		}
		if matchedIdx < 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		matched := srv.state.RefreshTokens[matchedIdx]
		if matched.Scope != DefaultScope || matched.Resource != srv.publicOrigin+"/mcp" || clientID != matched.ClientID {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
			return
		}
		srv.state.RefreshTokens[matchedIdx].Revoked = true
		if !srv.issueTokenPairLocked(w, matched.ClientID, matched.Scope, matched.Resource) {
			srv.state.RefreshTokens[matchedIdx].Revoked = false
		}
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type"})
	}
}

func (srv *Server) issueTokenPairLocked(w http.ResponseWriter, clientID, scope, resource string) bool {
	previous := srv.state
	now := time.Now()
	accessToken := "am_at_" + randomHex(24)
	refreshToken := "am_rt_" + randomHex(24)
	srv.state.AccessTokens = append(srv.state.AccessTokens, TokenRecord{
		TokenHash: hashToken(accessToken),
		ClientID:  clientID,
		Scope:     scope,
		Resource:  resource,
		ExpiresAt: now.Add(AccessTokenTTL).Unix(),
		CreatedAt: now.Unix(),
	})
	srv.state.RefreshTokens = append(srv.state.RefreshTokens, TokenRecord{
		TokenHash: hashToken(refreshToken),
		ClientID:  clientID,
		Scope:     scope,
		Resource:  resource,
		ExpiresAt: now.Add(RefreshTokenTTL).Unix(),
		CreatedAt: now.Unix(),
	})
	if err := srv.saveLocked(); err != nil {
		srv.state = previous
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  accessToken,
		"token_type":    "Bearer",
		"expires_in":    int(AccessTokenTTL.Seconds()),
		"refresh_token": refreshToken,
		"scope":         scope,
	})
	return true
}

func (srv *Server) findClientAndValidateRedirect(clientID, redirectURI string) (Client, error) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	client, ok := srv.findClientLocked(clientID)
	if !ok || client.Dynamic || !googleRedirect.MatchString(redirectURI) {
		return Client{}, errors.New("unknown client_id")
	}
	for _, allowed := range client.RedirectURIs {
		if allowed == redirectURI {
			return client, nil
		}
	}
	return Client{}, errors.New("redirect_uri not registered for client")
}

func (srv *Server) findClientLocked(clientID string) (Client, bool) {
	for _, client := range srv.state.Clients {
		if client.ClientID == clientID {
			return client, true
		}
	}
	return Client{}, false
}

func (srv *Server) pruneExpiredLocked() {
	now := time.Now().Unix()
	expired := func(token TokenRecord) bool { return token.Revoked || token.ExpiresAt <= now }
	srv.state.AccessTokens = slices.DeleteFunc(srv.state.AccessTokens, expired)
	srv.state.RefreshTokens = slices.DeleteFunc(srv.state.RefreshTokens, expired)
	for code, rec := range srv.codes {
		if rec.Used || rec.ExpiresAt < now {
			delete(srv.codes, code)
		}
	}
}

func (srv *Server) saveLocked() error {
	return writeJSONAtomic(srv.statePath, srv.state, 0o600)
}

func verifyPKCE(challenge, method, verifier string) bool {
	if !verifierPattern.MatchString(verifier) {
		return false
	}
	if method == "S256" {
		sum := sha256.Sum256([]byte(verifier))
		computed := base64.RawURLEncoding.EncodeToString(sum[:])
		return subtle.ConstantTimeCompare([]byte(computed), []byte(challenge)) == 1
	}
	return false
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func randomHex(byteLen int) string {
	buf := make([]byte, byteLen)
	if _, err := rand.Read(buf); err != nil {
		panic(err)
	}
	return hex.EncodeToString(buf)
}

func fallbackString(val, fallback string) string {
	if strings.TrimSpace(val) == "" {
		return fallback
	}
	return val
}

func writeJSON(w http.ResponseWriter, code int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONAtomic(path string, payload any, perm os.FileMode) error {
	encoded, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, encoded, perm); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
