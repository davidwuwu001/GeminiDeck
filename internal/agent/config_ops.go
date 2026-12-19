package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/david0077/agentmesh/internal/config"
)

// ConfigSnapshot 返回当前配置的并发安全副本。
func (mgr *Manager) ConfigSnapshot() config.Config {
	mgr.cfgMu.RLock()
	defer mgr.cfgMu.RUnlock()
	cp := *mgr.cfg
	cp.Projects = append([]config.Project(nil), mgr.cfg.Projects...)
	cp.AllowedRoots = append([]string(nil), mgr.cfg.AllowedRoots...)
	cp.SSHHosts = append([]string(nil), mgr.cfg.SSHHosts...)
	cp.SkillsRoots = append([]string(nil), mgr.cfg.SkillsRoots...)
	cp.Agents = make([]config.AgentProvider, len(mgr.cfg.Agents))
	for i, a := range mgr.cfg.Agents {
		a.ACPArgs = append([]string(nil), a.ACPArgs...)
		a.FallbackModels = append([]string(nil), a.FallbackModels...)
		cp.Agents[i] = a
	}
	cp.Plugins = make([]config.PluginConfig, len(mgr.cfg.Plugins))
	for i, p := range mgr.cfg.Plugins {
		p.Args = append([]string(nil), p.Args...)
		if p.Env != nil {
			envCopy := make(map[string]string, len(p.Env))
			for k, v := range p.Env {
				envCopy[k] = v
			}
			p.Env = envCopy
		}
		cp.Plugins[i] = p
	}
	return cp
}

// ListProjects 返回默认项目、项目列表与允许根目录的快照。
func (mgr *Manager) ListProjects() (string, []config.Project, []string) {
	mgr.cfgMu.RLock()
	defer mgr.cfgMu.RUnlock()
	projects := append([]config.Project(nil), mgr.cfg.Projects...)
	if projects == nil {
		projects = []config.Project{}
	}
	roots := append([]string(nil), mgr.cfg.AllowedRoots...)
	if roots == nil {
		roots = []string{}
	}
	return mgr.cfg.DefaultProject, projects, roots
}

// UpsertProject 添加或更新项目工作区，并自动确保其路径包含在 AllowedRoots 中。
func (mgr *Manager) UpsertProject(proj config.Project, setDefault bool) (string, []config.Project, []string, error) {
	rawPath := strings.TrimSpace(proj.Path)
	if rawPath == "" {
		return "", nil, nil, fmt.Errorf("project path is required")
	}
	if strings.HasPrefix(rawPath, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			rawPath = filepath.Join(home, rawPath[2:])
		}
	}
	absPath, err := filepath.Abs(rawPath)
	if err != nil {
		return "", nil, nil, fmt.Errorf("invalid project path: %w", err)
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return "", nil, nil, fmt.Errorf("project path does not exist: %w", err)
	}
	if !info.IsDir() {
		return "", nil, nil, fmt.Errorf("project path is not a directory: %s", absPath)
	}
	cleanPath := filepath.Clean(absPath)

	name := strings.TrimSpace(proj.Name)
	if name == "" {
		name = filepath.Base(cleanPath)
	}
	id := strings.TrimSpace(proj.ID)
	if id == "" {
		id = slugifyProjectID(name)
	}

	mgr.cfgMu.Lock()
	defer mgr.cfgMu.Unlock()

	backupProjects := append([]config.Project(nil), mgr.cfg.Projects...)
	backupRoots := append([]string(nil), mgr.cfg.AllowedRoots...)
	backupDefault := mgr.cfg.DefaultProject

	updated := false
	for i := range mgr.cfg.Projects {
		if mgr.cfg.Projects[i].ID == id || filepath.Clean(mgr.cfg.Projects[i].Path) == cleanPath {
			if proj.ID == "" {
				id = mgr.cfg.Projects[i].ID
			}
			mgr.cfg.Projects[i] = config.Project{ID: id, Name: name, Path: cleanPath}
			updated = true
			break
		}
	}
	if !updated {
		// 避免 slug 冲突
		baseID := id
		for suffix := 2; projectIDExists(mgr.cfg.Projects, id); suffix++ {
			id = fmt.Sprintf("%s-%d", baseID, suffix)
		}
		mgr.cfg.Projects = append(mgr.cfg.Projects, config.Project{ID: id, Name: name, Path: cleanPath})
	}
	if !pathCoveredByRoots(cleanPath, mgr.cfg.AllowedRoots) {
		mgr.cfg.AllowedRoots = append(mgr.cfg.AllowedRoots, cleanPath)
	}
	if setDefault || mgr.cfg.DefaultProject == "" {
		mgr.cfg.DefaultProject = id
	}

	if mgr.cfg.ConfigPath != "" {
		if err := config.Save(mgr.cfg.ConfigPath, mgr.cfg); err != nil {
			mgr.cfg.Projects = backupProjects
			mgr.cfg.AllowedRoots = backupRoots
			mgr.cfg.DefaultProject = backupDefault
			return "", nil, nil, fmt.Errorf("save config: %w", err)
		}
	}

	projects := append([]config.Project(nil), mgr.cfg.Projects...)
	roots := append([]string(nil), mgr.cfg.AllowedRoots...)
	return mgr.cfg.DefaultProject, projects, roots, nil
}

// DeleteProject 按 ID 移除已登记项目并持久化。
func (mgr *Manager) DeleteProject(id string) (string, []config.Project, []string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", nil, nil, fmt.Errorf("project id is required")
	}

	mgr.cfgMu.Lock()
	defer mgr.cfgMu.Unlock()

	backupProjects := append([]config.Project(nil), mgr.cfg.Projects...)
	backupDefault := mgr.cfg.DefaultProject

	filtered := make([]config.Project, 0, len(mgr.cfg.Projects))
	found := false
	for _, p := range mgr.cfg.Projects {
		if p.ID == id {
			found = true
			continue
		}
		filtered = append(filtered, p)
	}
	if !found {
		return "", nil, nil, fmt.Errorf("project %q not found", id)
	}
	mgr.cfg.Projects = filtered
	if mgr.cfg.DefaultProject == id {
		if len(filtered) > 0 {
			mgr.cfg.DefaultProject = filtered[0].ID
		} else {
			mgr.cfg.DefaultProject = ""
		}
	}

	if mgr.cfg.ConfigPath != "" {
		if err := config.Save(mgr.cfg.ConfigPath, mgr.cfg); err != nil {
			mgr.cfg.Projects = backupProjects
			mgr.cfg.DefaultProject = backupDefault
			return "", nil, nil, fmt.Errorf("save config: %w", err)
		}
	}

	projects := append([]config.Project(nil), mgr.cfg.Projects...)
	roots := append([]string(nil), mgr.cfg.AllowedRoots...)
	return mgr.cfg.DefaultProject, projects, roots, nil
}

// GetAgentConfigs 返回完整的 Agent 配置快照。
func (mgr *Manager) GetAgentConfigs() []config.AgentProvider {
	mgr.cfgMu.RLock()
	defer mgr.cfgMu.RUnlock()
	out := make([]config.AgentProvider, len(mgr.cfg.Agents))
	for i, a := range mgr.cfg.Agents {
		a.ACPArgs = append([]string(nil), a.ACPArgs...)
		a.FallbackModels = append([]string(nil), a.FallbackModels...)
		if a.FallbackModels == nil {
			a.FallbackModels = []string{}
		}
		if a.ACPArgs == nil {
			a.ACPArgs = []string{}
		}
		out[i] = a
	}
	return out
}

// UpdateAgentConfigs 热更新 Agent 完整配置（路径、引擎、默认模型、兜底策略、默认模式、代理等）并持久化。
func (mgr *Manager) UpdateAgentConfigs(updates []config.AgentProvider) ([]config.AgentProvider, error) {
	if len(updates) == 0 {
		return nil, fmt.Errorf("agents list is required")
	}

	mgr.cfgMu.Lock()
	defer mgr.cfgMu.Unlock()

	known := make(map[string]int, len(mgr.cfg.Agents))
	for i, a := range mgr.cfg.Agents {
		known[strings.ToLower(a.ID)] = i
	}

	backup := make([]config.AgentProvider, len(mgr.cfg.Agents))
	copy(backup, mgr.cfg.Agents)

	for _, item := range updates {
		id := strings.ToLower(strings.TrimSpace(item.ID))
		idx, ok := known[id]
		if !ok {
			mgr.cfg.Agents = backup
			return nil, fmt.Errorf("unknown agent %q", item.ID)
		}
		cur := mgr.cfg.Agents[idx]
		if name := strings.TrimSpace(item.Name); name != "" {
			cur.Name = name
		}
		if eng := strings.ToLower(strings.TrimSpace(item.Engine)); eng != "" {
			if eng != "acp" && eng != "cli" {
				mgr.cfg.Agents = backup
				return nil, fmt.Errorf("invalid engine %q for agent %q", item.Engine, id)
			}
			cur.Engine = eng
		}
		if item.ACPCommand != "" {
			cur.ACPCommand = strings.TrimSpace(item.ACPCommand)
		}
		if item.ACPArgs != nil {
			cleanArgs := make([]string, 0, len(item.ACPArgs))
			for _, arg := range item.ACPArgs {
				if arg = strings.TrimSpace(arg); arg != "" {
					cleanArgs = append(cleanArgs, arg)
				}
			}
			cur.ACPArgs = cleanArgs
		}
		if item.CLICommand != "" {
			cur.CLICommand = strings.TrimSpace(item.CLICommand)
		}
		cur.DefaultModel = strings.TrimSpace(item.DefaultModel)
		cur.DefaultMode = strings.TrimSpace(item.DefaultMode)
		cur.GitHubProxy = strings.TrimSpace(item.GitHubProxy)
		cur.AllowFallback = item.AllowFallback

		seen := map[string]bool{}
		if cur.DefaultModel != "" {
			seen[cur.DefaultModel] = true
		}
		cleanModels := make([]string, 0, len(item.FallbackModels))
		for _, m := range item.FallbackModels {
			m = strings.TrimSpace(m)
			if m == "" || seen[m] {
				continue
			}
			seen[m] = true
			cleanModels = append(cleanModels, m)
		}
		cur.FallbackModels = cleanModels

		fbAgent := strings.ToLower(strings.TrimSpace(item.FallbackAgent))
		if fbAgent == "claude-code" {
			fbAgent = "claude"
		}
		if fbAgent != "" {
			if fbAgent == id {
				mgr.cfg.Agents = backup
				return nil, fmt.Errorf("agent %q cannot fallback to itself", id)
			}
			if _, exists := known[fbAgent]; !exists {
				mgr.cfg.Agents = backup
				return nil, fmt.Errorf("unknown fallback_agent %q for agent %q", item.FallbackAgent, id)
			}
		}
		cur.FallbackAgent = fbAgent
		mgr.cfg.Agents[idx] = cur
	}

	if mgr.cfg.ConfigPath != "" {
		if err := config.Save(mgr.cfg.ConfigPath, mgr.cfg); err != nil {
			mgr.cfg.Agents = backup
			return nil, fmt.Errorf("save config: %w", err)
		}
	}

	out := make([]config.AgentProvider, len(mgr.cfg.Agents))
	for i, a := range mgr.cfg.Agents {
		a.ACPArgs = append([]string(nil), a.ACPArgs...)
		a.FallbackModels = append([]string(nil), a.FallbackModels...)
		out[i] = a
	}
	return out, nil
}

// UpdatePublicOrigin 热更新配置中的 PublicOrigin 并持久化。
func (mgr *Manager) UpdatePublicOrigin(origin string) (string, error) {
	clean := strings.TrimRight(strings.TrimSpace(origin), "/")
	if !strings.HasPrefix(clean, "https://") && !strings.HasPrefix(clean, "http://127.0.0.1") {
		return "", fmt.Errorf("public_origin must use https:// or http://127.0.0.1, got %q", origin)
	}
	mgr.cfgMu.Lock()
	defer mgr.cfgMu.Unlock()
	old := mgr.cfg.PublicOrigin
	mgr.cfg.PublicOrigin = clean
	if mgr.cfg.ConfigPath != "" {
		if err := config.Save(mgr.cfg.ConfigPath, mgr.cfg); err != nil {
			mgr.cfg.PublicOrigin = old
			return "", fmt.Errorf("save config: %w", err)
		}
	}
	return clean, nil
}

// UpdateToolSettings 热更新 SSH 白名单、Skills 目录、浏览器/桌面验收工具路径与外部 MCP 插件配置。
func (mgr *Manager) UpdateToolSettings(sshHosts, skillsRoots []string, browserHarness, codexCu string, plugins []config.PluginConfig) error {
	mgr.cfgMu.Lock()
	defer mgr.cfgMu.Unlock()

	oldSSH := mgr.cfg.SSHHosts
	oldSkills := mgr.cfg.SkillsRoots
	oldBrowser := mgr.cfg.BrowserHarness
	oldCodexCu := mgr.cfg.CodexCuBin
	oldPlugins := mgr.cfg.Plugins

	if sshHosts != nil {
		mgr.cfg.SSHHosts = cleanStringSlice(sshHosts)
	}
	if skillsRoots != nil {
		mgr.cfg.SkillsRoots = cleanStringSlice(skillsRoots)
	}
	mgr.cfg.BrowserHarness = strings.TrimSpace(browserHarness)
	mgr.cfg.CodexCuBin = strings.TrimSpace(codexCu)
	if plugins != nil {
		mgr.cfg.Plugins = plugins
	}

	if mgr.cfg.ConfigPath != "" {
		if err := config.Save(mgr.cfg.ConfigPath, mgr.cfg); err != nil {
			mgr.cfg.SSHHosts = oldSSH
			mgr.cfg.SkillsRoots = oldSkills
			mgr.cfg.BrowserHarness = oldBrowser
			mgr.cfg.CodexCuBin = oldCodexCu
			mgr.cfg.Plugins = oldPlugins
			return fmt.Errorf("save config: %w", err)
		}
	}
	return nil
}

func slugifyProjectID(name string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "project"
	}
	return out
}

func projectIDExists(projects []config.Project, id string) bool {
	for _, p := range projects {
		if p.ID == id {
			return true
		}
	}
	return false
}

func pathCoveredByRoots(path string, roots []string) bool {
	cleanPath := filepath.Clean(path)
	for _, root := range roots {
		cleanRoot := filepath.Clean(root)
		if cleanPath == cleanRoot || strings.HasPrefix(cleanPath, cleanRoot+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func cleanStringSlice(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
