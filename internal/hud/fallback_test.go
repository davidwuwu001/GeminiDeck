package hud

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/david0077/agentmesh/internal/agent"
	"github.com/david0077/agentmesh/internal/config"
	"github.com/david0077/agentmesh/internal/oauth"
)

func TestHUDFallbackConfigGetAndUpdate(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.json")
	cfg := config.DefaultConfig()
	cfg.StateDir = tmp
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}
	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}

	authSrv, secret, err := oauth.NewServer(loaded.PublicOrigin, loaded.StateDir, false)
	if err != nil {
		t.Fatalf("oauth server: %v", err)
	}
	mgr := agent.NewManager(loaded)
	defer mgr.Close()

	h := NewHandler(authSrv, mgr, false)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)

	// Login locally to obtain HUD session cookie.
	loginReq := httptest.NewRequest(http.MethodPost, "/hud/login", bytes.NewBufferString("passphrase="+secret.AdminPassphrase))
	loginReq.Host = loaded.ListenAddr
	loginReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	loginReq.RemoteAddr = "127.0.0.1:54321"
	loginRec := httptest.NewRecorder()
	mux.ServeHTTP(loginRec, loginReq)
	cookies := loginRec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("expected session cookie, got status %d", loginRec.Code)
	}

	// GET /hud/api/fallback
	getReq := httptest.NewRequest(http.MethodGet, "/hud/api/fallback", nil)
	getReq.Host = loaded.ListenAddr
	getReq.RemoteAddr = "127.0.0.1:54321"
	getReq.AddCookie(cookies[0])
	getRec := httptest.NewRecorder()
	mux.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET fallback status=%d body=%s", getRec.Code, getRec.Body.String())
	}

	// POST /hud/api/fallback
	body := `{"agents":[{"id":"codex","default_model":"gpt-6.3-astra","fallback_models":["gpt-5.3-codex"],"fallback_agent":"claude"}]}`
	postReq := httptest.NewRequest(http.MethodPost, "/hud/api/fallback", bytes.NewBufferString(body))
	postReq.Host = loaded.ListenAddr
	postReq.Header.Set("Content-Type", "application/json")
	postReq.RemoteAddr = "127.0.0.1:54321"
	postReq.AddCookie(cookies[0])
	postRec := httptest.NewRecorder()
	mux.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusOK {
		t.Fatalf("POST fallback status=%d body=%s", postRec.Code, postRec.Body.String())
	}

	var resp struct {
		Agents []agent.AgentFallbackConfig `json:"agents"`
	}
	if err := json.Unmarshal(postRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Agents) < 1 || resp.Agents[0].FallbackAgent != "claude" || len(resp.Agents[0].FallbackModels) != 1 {
		t.Fatalf("unexpected updated agents: %+v", resp.Agents)
	}

	// Verify proxied request is rejected as desktop-only.
	proxyReq := httptest.NewRequest(http.MethodGet, "/hud/api/fallback", nil)
	proxyReq.Host = loaded.ListenAddr
	proxyReq.RemoteAddr = "127.0.0.1:54321"
	proxyReq.Header.Set("X-Forwarded-For", "1.2.3.4")
	proxyReq.AddCookie(cookies[0])
	proxyRec := httptest.NewRecorder()
	mux.ServeHTTP(proxyRec, proxyReq)
	if proxyRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for proxied request, got %d", proxyRec.Code)
	}
}
