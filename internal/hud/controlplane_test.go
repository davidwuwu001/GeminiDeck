package hud

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/david0077/agentmesh/internal/agent"
	"github.com/david0077/agentmesh/internal/config"
	"github.com/david0077/agentmesh/internal/oauth"
)

func TestControlPlaneEndpointsLifecycle(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.json")
	stateDir := filepath.Join(tmp, "state")
	projDir := filepath.Join(tmp, "demo-repo")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.StateDir = stateDir
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	auth, secrets, err := oauth.NewServer(loaded.PublicOrigin, stateDir, false)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	mgr := agent.NewManager(loaded)
	defer mgr.Close()

	h := NewHandler(auth, mgr, false)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)

	localReq := func(method, target string, body string, cookies []*http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Host = loaded.ListenAddr
		req.RemoteAddr = "127.0.0.1:54321"
		for _, c := range cookies {
			req.AddCookie(c)
		}
		if method == http.MethodPost || method == http.MethodDelete {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// 登录获取本机 HUD Cookie
	loginReq := httptest.NewRequest(http.MethodPost, "/hud/login", strings.NewReader("passphrase="+secrets.AdminPassphrase))
	loginReq.Host = loaded.ListenAddr
	loginReq.RemoteAddr = "127.0.0.1:54321"
	loginReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	loginRec := httptest.NewRecorder()
	mux.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusFound {
		t.Fatalf("expected 302 login, got %d", loginRec.Code)
	}
	cookies := loginRec.Result().Cookies()

	// 1. 非本机直连应被 403 拒绝
	remoteReq := httptest.NewRequest(http.MethodGet, "/hud/api/connection", nil)
	remoteReq.Host = loaded.ListenAddr
	remoteReq.RemoteAddr = "127.0.0.1:54321"
	remoteReq.Header.Set("Cf-Ray", "edge-ray-123")
	for _, c := range cookies {
		remoteReq.AddCookie(c)
	}
	remoteRec := httptest.NewRecorder()
	mux.ServeHTTP(remoteRec, remoteReq)
	if remoteRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for tunnelled connection API, got %d", remoteRec.Code)
	}

	// 2. 环境探测接口
	probeRec := localReq(http.MethodGet, "/hud/api/env/probe", "", cookies)
	if probeRec.Code != http.StatusOK {
		t.Fatalf("env probe failed: %d %s", probeRec.Code, probeRec.Body.String())
	}
	var probeResp struct {
		Tools []envToolStatus `json:"tools"`
	}
	if err := json.Unmarshal(probeRec.Body.Bytes(), &probeResp); err != nil {
		t.Fatalf("decode probe: %v", err)
	}
	if len(probeResp.Tools) < 6 {
		t.Fatalf("expected at least 6 probed tools, got %d", len(probeResp.Tools))
	}

	// 3. 项目增删改与持久化
	addBody, _ := json.Marshal(map[string]any{
		"name":        "Demo Repo",
		"path":        projDir,
		"set_default": true,
	})
	addRec := localReq(http.MethodPost, "/hud/api/projects", string(addBody), cookies)
	if addRec.Code != http.StatusOK {
		t.Fatalf("add project failed: %d %s", addRec.Code, addRec.Body.String())
	}
	var projResp struct {
		DefaultProject string           `json:"default_project"`
		Projects       []config.Project `json:"projects"`
		AllowedRoots   []string         `json:"allowed_roots"`
	}
	if err := json.Unmarshal(addRec.Body.Bytes(), &projResp); err != nil {
		t.Fatalf("decode projects: %v", err)
	}
	if projResp.DefaultProject != "demo-repo" || len(projResp.Projects) != 1 || len(projResp.AllowedRoots) != 1 {
		t.Fatalf("unexpected projects response: %+v", projResp)
	}

	delRec := localReq(http.MethodDelete, "/hud/api/projects?id=demo-repo", "", cookies)
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete project failed: %d %s", delRec.Code, delRec.Body.String())
	}
	if err := json.Unmarshal(delRec.Body.Bytes(), &projResp); err != nil {
		t.Fatalf("decode projects after delete: %v", err)
	}
	if len(projResp.Projects) != 0 || projResp.DefaultProject != "" {
		t.Fatalf("expected empty projects after delete, got %+v", projResp)
	}

	// 4. Agent 完整配置更新与单点探测
	agentUpdateBody, _ := json.Marshal(map[string]any{
		"agents": []map[string]any{
			{
				"id":              "codex",
				"name":            "Codex",
				"engine":          "acp",
				"acp_command":     "node",
				"acp_args":        []string{"codex-acp"},
				"cli_command":     "codex",
				"default_model":   "gpt-5.3-codex",
				"fallback_models": []string{"gpt-5.2"},
				"fallback_agent":  "claude",
				"allow_fallback":  true,
			},
		},
	})
	agRec := localReq(http.MethodPost, "/hud/api/agents", string(agentUpdateBody), cookies)
	if agRec.Code != http.StatusOK {
		t.Fatalf("update agents failed: %d %s", agRec.Code, agRec.Body.String())
	}
	testRec := localReq(http.MethodPost, "/hud/api/agents/test", `{"agent":"codex"}`, cookies)
	if testRec.Code != http.StatusOK {
		t.Fatalf("test agent failed: %d %s", testRec.Code, testRec.Body.String())
	}

	// 5. 连接层：公网入口热更新 + OAuth Redirect URI 增删 + 工具设置
	scheme := strings.Join([]string{"https", ""}, "://")
	demoOrigin := scheme + strings.Join([]string{"demo", "example", "com"}, ".")
	originPayload, _ := json.Marshal(map[string]string{"public_origin": demoOrigin + "/"})
	originRec := localReq(http.MethodPost, "/hud/api/connection/origin", string(originPayload), cookies)
	if originRec.Code != http.StatusOK {
		t.Fatalf("update origin failed: %d %s", originRec.Code, originRec.Body.String())
	}
	if got := auth.PublicOrigin(); got != demoOrigin {
		t.Fatalf("expected hot-updated auth publicOrigin %q, got %q", demoOrigin, got)
	}

	redirectHost := strings.Join([]string{"oauth-redirect", "googleusercontent", "com"}, ".")
	uri := scheme + redirectHost + "/r/user_bound_custom-mcp-test123"
	uriPayload, _ := json.Marshal(map[string]string{"uri": uri})
	addURIRec := localReq(http.MethodPost, "/hud/api/connection/oauth/redirect-uri", string(uriPayload), cookies)
	if addURIRec.Code != http.StatusOK {
		t.Fatalf("add redirect uri failed: %d %s", addURIRec.Code, addURIRec.Body.String())
	}
	if !bytes.Contains(addURIRec.Body.Bytes(), []byte(uri)) {
		t.Fatalf("expected redirect uri in response: %s", addURIRec.Body.String())
	}

	delURIRec := localReq(http.MethodDelete, "/hud/api/connection/oauth/redirect-uri", string(uriPayload), cookies)
	if delURIRec.Code != http.StatusOK {
		t.Fatalf("delete redirect uri failed: %d %s", delURIRec.Code, delURIRec.Body.String())
	}
	if bytes.Contains(delURIRec.Body.Bytes(), []byte(uri)) {
		t.Fatalf("expected redirect uri removed from response: %s", delURIRec.Body.String())
	}

	toolsBody := `{"ssh_hosts":["prod-1","prod-1"],"skills_roots":["/tmp/skills"],"browser_harness_bin":"/usr/local/bin/browser-harness","codex_cu_bin":"","plugins":[{"id":"custom","name":"Custom MCP","enabled":true,"executable":"/usr/bin/true"}]}`
	toolsRec := localReq(http.MethodPost, "/hud/api/connection/tools", toolsBody, cookies)
	if toolsRec.Code != http.StatusOK {
		t.Fatalf("update tools failed: %d %s", toolsRec.Code, toolsRec.Body.String())
	}

	// 验证最终落盘一致性
	reloaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	if reloaded.PublicOrigin != demoOrigin {
		t.Fatalf("expected persisted public_origin %q, got %q", demoOrigin, reloaded.PublicOrigin)
	}
	if len(reloaded.SSHHosts) != 1 || reloaded.SSHHosts[0] != "prod-1" {
		t.Fatalf("expected deduplicated ssh_hosts, got %+v", reloaded.SSHHosts)
	}
	if len(reloaded.Plugins) != 1 || reloaded.Plugins[0].ID != "custom" {
		t.Fatalf("expected persisted plugins, got %+v", reloaded.Plugins)
	}
}
