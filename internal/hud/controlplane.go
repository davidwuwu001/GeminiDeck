package hud

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/david0077/agentmesh/internal/config"
	"github.com/david0077/agentmesh/internal/oauth"
	"github.com/david0077/agentmesh/internal/shell"
)

func (h *Handler) requireLocalDesktop(w http.ResponseWriter, r *http.Request) bool {
	if !oauth.DirectLocal(r) {
		http.Error(w, "desktop local only", http.StatusForbidden)
		return false
	}
	if _, ok := h.auth.ValidateHUD(r); !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}

type envToolStatus struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Found bool   `json:"found"`
	Path  string `json:"path,omitempty"`
}

func resolveBinary(cmd string, pathEnv string) (string, bool) {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return "", false
	}
	if strings.HasPrefix(cmd, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			cmd = filepath.Join(home, cmd[2:])
		}
	}
	if strings.Contains(cmd, "/") {
		if info, err := os.Stat(cmd); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return cmd, true
		}
		return "", false
	}
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, cmd)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return candidate, true
		}
	}
	if p, err := exec.LookPath(cmd); err == nil {
		return p, true
	}
	return "", false
}

// handleEnvProbe 检测本机 Agent CLI / ACP / Tunnel / 验收工具的可用状态。
func (h *Handler) handleEnvProbe(w http.ResponseWriter, r *http.Request) {
	if !h.requireLocalDesktop(w, r) {
		return
	}
	snap := h.mgr.ConfigSnapshot()
	pathEnv := snap.PathEnv
	if cur := os.Getenv("PATH"); cur != "" {
		pathEnv = pathEnv + string(os.PathListSeparator) + cur
	}

	codexCLI := "codex"
	claudeCLI := "claude"
	for _, a := range snap.Agents {
		switch strings.ToLower(a.ID) {
		case "codex":
			if a.CLICommand != "" {
				codexCLI = a.CLICommand
			}
		case "claude":
			if a.CLICommand != "" {
				claudeCLI = a.CLICommand
			}
		}
	}

	checks := []struct {
		id   string
		name string
		cmd  string
	}{
		{"codex", "Codex CLI", codexCLI},
		{"claude", "Claude Code CLI", claudeCLI},
		{"codex-acp", "Codex ACP Bridge", "codex-acp"},
		{"claude-agent-acp", "Claude ACP Bridge", "claude-agent-acp"},
		{"node", "Node.js Runtime", "node"},
		{"cloudflared", "Cloudflare Tunnel (cloudflared)", "cloudflared"},
		{"git", "Git", "git"},
		{"browser-harness", "Browser Harness", snap.BrowserHarness},
	}

	tools := make([]envToolStatus, 0, len(checks))
	for _, c := range checks {
		resolved, ok := resolveBinary(c.cmd, pathEnv)
		tools = append(tools, envToolStatus{
			ID:    c.id,
			Name:  c.name,
			Found: ok,
			Path:  resolved,
		})
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"tools": tools,
		"pool":  h.mgr.PoolStatus(),
	})
}

func (h *Handler) handleProjectsGet(w http.ResponseWriter, r *http.Request) {
	if !h.requireLocalDesktop(w, r) {
		return
	}
	defProj, projects, roots := h.mgr.ListProjects()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"default_project": defProj,
		"projects":        projects,
		"allowed_roots":   roots,
	})
}

func (h *Handler) handleProjectsUpsert(w http.ResponseWriter, r *http.Request) {
	if !h.requireLocalDesktop(w, r) {
		return
	}
	var req struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		Path       string `json:"path"`
		SetDefault bool   `json:"set_default"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	defProj, projects, roots, err := h.mgr.UpsertProject(config.Project{
		ID:   req.ID,
		Name: req.Name,
		Path: req.Path,
	}, req.SetDefault)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"default_project": defProj,
		"projects":        projects,
		"allowed_roots":   roots,
	})
}

func (h *Handler) handleProjectsDelete(w http.ResponseWriter, r *http.Request) {
	if !h.requireLocalDesktop(w, r) {
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		var req struct {
			ID string `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		id = strings.TrimSpace(req.ID)
	}
	defProj, projects, roots, err := h.mgr.DeleteProject(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"default_project": defProj,
		"projects":        projects,
		"allowed_roots":   roots,
	})
}

func (h *Handler) handleAgentsGet(w http.ResponseWriter, r *http.Request) {
	if !h.requireLocalDesktop(w, r) {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"agents": h.mgr.GetAgentConfigs(),
		"pool":   h.mgr.PoolStatus(),
	})
}

func (h *Handler) handleAgentsUpdate(w http.ResponseWriter, r *http.Request) {
	if !h.requireLocalDesktop(w, r) {
		return
	}
	var req struct {
		Agents []config.AgentProvider `json:"agents"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	updated, err := h.mgr.UpdateAgentConfigs(req.Agents)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"agents": updated,
		"pool":   h.mgr.PoolStatus(),
	})
}

func (h *Handler) handleAgentTest(w http.ResponseWriter, r *http.Request) {
	if !h.requireLocalDesktop(w, r) {
		return
	}
	var req struct {
		Agent string `json:"agent"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	snap := h.mgr.ConfigSnapshot()
	prov, err := snap.FindAgent(req.Agent)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	pathEnv := snap.PathEnv
	if cur := os.Getenv("PATH"); cur != "" {
		pathEnv = pathEnv + string(os.PathListSeparator) + cur
	}
	cliPath, cliOK := resolveBinary(prov.CLICommand, pathEnv)
	acpPath, acpOK := resolveBinary(prov.ACPCommand, pathEnv)
	if acpOK && len(prov.ACPArgs) > 0 {
		if _, argOK := resolveBinary(prov.ACPArgs[0], pathEnv); !argOK {
			acpOK = false
		}
	}
	pool := h.mgr.PoolStatus()
	acpOnline := pool[strings.ToLower(prov.ID)]
	ok := cliOK || acpOK
	msg := "可执行文件就绪"
	if !cliOK && !acpOK {
		msg = "未找到 CLI 与 ACP 可执行文件，请检查安装路径"
	} else if !acpOK {
		msg = "CLI 可用，但未检测到 ACP Bridge（将回退 CLI 模式）"
	} else if !cliOK {
		msg = "ACP 可用，但未检测到原生 CLI（兜底能力受限）"
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":         ok,
		"agent":      prov.ID,
		"cli_found":  cliOK,
		"cli_path":   cliPath,
		"acp_found":  acpOK,
		"acp_path":   acpPath,
		"acp_online": acpOnline,
		"message":    msg,
	})
}

func (h *Handler) handleConnectionGet(w http.ResponseWriter, r *http.Request) {
	if !h.requireLocalDesktop(w, r) {
		return
	}
	snap := h.mgr.ConfigSnapshot()
	info := h.auth.ConnectionInfo()
	info["listen_addr"] = snap.ListenAddr
	binPath := filepath.Join(snap.StateDir, "bin", "agentmesh")
	if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
		binPath = exe
	}
	info["local_stdio_command"] = binPath + " stdio"
	info["ssh_hosts"] = nonNilStrings(snap.SSHHosts)
	info["skills_roots"] = nonNilStrings(snap.SkillsRoots)
	info["browser_harness_bin"] = snap.BrowserHarness
	info["codex_cu_bin"] = snap.CodexCuBin
	plugins := snap.Plugins
	if plugins == nil {
		plugins = []config.PluginConfig{}
	}
	info["plugins"] = plugins

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(info)
}

func (h *Handler) handleConnectionOriginUpdate(w http.ResponseWriter, r *http.Request) {
	if !h.requireLocalDesktop(w, r) {
		return
	}
	var req struct {
		PublicOrigin string `json:"public_origin"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	clean, err := h.mgr.UpdatePublicOrigin(req.PublicOrigin)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := h.auth.SetPublicOrigin(clean); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.handleConnectionGet(w, r)
}

func (h *Handler) handleOAuthRedirectAdd(w http.ResponseWriter, r *http.Request) {
	if !h.requireLocalDesktop(w, r) {
		return
	}
	var req struct {
		ClientID string `json:"client_id"`
		URI      string `json:"uri"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if err := h.auth.AddRedirectURI(req.ClientID, req.URI); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.handleConnectionGet(w, r)
}

func (h *Handler) handleOAuthRedirectDelete(w http.ResponseWriter, r *http.Request) {
	if !h.requireLocalDesktop(w, r) {
		return
	}
	uri := strings.TrimSpace(r.URL.Query().Get("uri"))
	clientID := strings.TrimSpace(r.URL.Query().Get("client_id"))
	if uri == "" {
		var req struct {
			ClientID string `json:"client_id"`
			URI      string `json:"uri"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		uri = strings.TrimSpace(req.URI)
		clientID = strings.TrimSpace(req.ClientID)
	}
	if err := h.auth.RemoveRedirectURI(clientID, uri); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.handleConnectionGet(w, r)
}

func (h *Handler) handleConnectionToolsUpdate(w http.ResponseWriter, r *http.Request) {
	if !h.requireLocalDesktop(w, r) {
		return
	}
	var req struct {
		SSHHosts       []string              `json:"ssh_hosts"`
		SkillsRoots    []string              `json:"skills_roots"`
		BrowserHarness string                `json:"browser_harness_bin"`
		CodexCuBin     string                `json:"codex_cu_bin"`
		Plugins        []config.PluginConfig `json:"plugins"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if err := h.mgr.UpdateToolSettings(req.SSHHosts, req.SkillsRoots, req.BrowserHarness, req.CodexCuBin, req.Plugins); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.handleConnectionGet(w, r)
}

func (h *Handler) handlePolicyGet(w http.ResponseWriter, r *http.Request) {
	if !h.requireLocalDesktop(w, r) {
		return
	}
	if h.sh == nil {
		http.Error(w, "shell runner unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"policy":           h.sh.PolicySnapshot(),
		"presets_catalog":  shell.PresetsCatalog(),
		"redlines_catalog": shell.RedlinesCatalog(),
		"audit_logs":       h.sh.AuditLogs(50),
	})
}

func (h *Handler) handlePolicyUpdate(w http.ResponseWriter, r *http.Request) {
	if !h.requireLocalDesktop(w, r) {
		return
	}
	if h.sh == nil {
		http.Error(w, "shell runner unavailable", http.StatusServiceUnavailable)
		return
	}
	var req config.HostPolicyConfig
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if _, err := h.sh.UpdatePolicy(req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.handlePolicyGet(w, r)
}

func (h *Handler) handlePolicyTest(w http.ResponseWriter, r *http.Request) {
	if !h.requireLocalDesktop(w, r) {
		return
	}
	if h.sh == nil {
		http.Error(w, "shell runner unavailable", http.StatusServiceUnavailable)
		return
	}
	var req struct {
		Command string `json:"command"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	decision, rule := h.sh.EvaluatePolicy(req.Command)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"command":  req.Command,
		"decision": decision,
		"rule":     rule,
	})
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}
