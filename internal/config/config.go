package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	DefaultListenAddr     = "127.0.0.1:57100"
	DefaultPublicOrigin   = "https://agent.omji.top"
	DefaultResponseMode   = "text_only"
	DefaultSmartWaitSecs  = 35
	DefaultWaitMinSecs    = 15
	DefaultWaitSecs       = 40
	DefaultMaxConcurrency = 4
	DefaultPathEnv        = "/Users/Zhuanz/.local/bin:/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
	DefaultNoProxyEnv     = "127.0.0.1,localhost,::1"
)

type Project struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
}

type AgentProvider struct {
	GitHubProxy    string   `json:"github_proxy,omitempty"`
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Engine         string   `json:"engine"`
	ACPCommand     string   `json:"acp_command"`
	ACPArgs        []string `json:"acp_args,omitempty"`
	CLICommand     string   `json:"cli_command"`
	DefaultModel   string   `json:"default_model,omitempty"`
	FallbackModels []string `json:"fallback_models,omitempty"`
	FallbackAgent  string   `json:"fallback_agent,omitempty"`
	DefaultMode    string   `json:"default_mode,omitempty"`
	AllowFallback  bool     `json:"allow_fallback"`
}

type PluginConfig struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Enabled    bool              `json:"enabled"`
	Executable string            `json:"executable"`
	Args       []string          `json:"args,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
}

type Config struct {
	ConfigPath     string          `json:"-"`
	ListenAddr     string          `json:"listen_addr"`
	PublicOrigin   string          `json:"public_origin"`
	StateDir       string          `json:"state_dir"`
	ResponseMode   string          `json:"response_mode"`
	AllowDCR       bool            `json:"allow_dcr"`
	EnableProbe    bool            `json:"enable_probe"`
	SmartWaitSecs  int             `json:"smart_wait_secs"`
	MinWaitSecs    int             `json:"min_wait_secs"`
	MaxConcurrency int             `json:"max_concurrency"`
	PathEnv        string          `json:"path_env"`
	NoProxyEnv     string          `json:"no_proxy_env"`
	DefaultProject string          `json:"default_project"`
	Projects       []Project       `json:"projects"`
	AllowedRoots   []string        `json:"allowed_roots"`
	SSHHosts       []string        `json:"ssh_hosts"`
	SkillsRoots    []string        `json:"skills_roots"`
	BrowserHarness string          `json:"browser_harness_bin"`
	CodexCuBin     string          `json:"codex_cu_bin"`
	Agents         []AgentProvider `json:"agents"`
	Plugins        []PluginConfig  `json:"plugins,omitempty"`
}

func DefaultConfigPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "agentmesh", "config.json")
}

func DefaultStateDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "agentmesh")
}

func DefaultConfig() *Config {
	home, _ := os.UserHomeDir()
	return &Config{
		ListenAddr:     DefaultListenAddr,
		PublicOrigin:   DefaultPublicOrigin,
		StateDir:       DefaultStateDir(),
		ResponseMode:   DefaultResponseMode,
		AllowDCR:       false,
		EnableProbe:    true,
		SmartWaitSecs:  DefaultSmartWaitSecs,
		MinWaitSecs:    DefaultWaitMinSecs,
		MaxConcurrency: DefaultMaxConcurrency,
		PathEnv:        DefaultPathEnv,
		NoProxyEnv:     DefaultNoProxyEnv,
		DefaultProject: "gemini-mcp",
		Projects: []Project{
			{ID: "gemini-mcp", Name: "gemini-mcp", Path: filepath.Join(home, "Documents/project/gemini-mcp")},
			{ID: "kb", Name: "个人知识库系统", Path: filepath.Join(home, "Documents/project/个人知识库系统")},
			{ID: "wuren", Name: "wuren-projects", Path: filepath.Join(home, "Documents/project/wuren-projects")},
			{ID: "miniapp", Name: "小程序上线", Path: filepath.Join(home, "Documents/project/wuren-projects/小程序上线")},
			{ID: "sop", Name: "沟通记录和SOP的整理", Path: filepath.Join(home, "Documents/project/wuren-projects/小程序上线/沟通记录和SOP的整理")},
			{ID: "self-upgrade", Name: "线上系统自研升级", Path: filepath.Join(home, "Documents/project/个人知识库系统/02-项目管理/线上系统自研升级")},
			{ID: "tangzai-app", Name: "tangzai-app", Path: filepath.Join(home, ".codex/worktrees/system-v2-upgrade/tangzai-app")},
		},
		AllowedRoots: []string{
			filepath.Join(home, "Documents/project"),
			filepath.Join(home, ".codex/worktrees"),
			filepath.Join(home, ".skillshub"),
		},
		SSHHosts:       []string{"pub-118", "pub-47", "pub-14", "pub-47-84", "pub-43", "pub-43-106"},
		SkillsRoots:    []string{filepath.Join(home, ".skillshub")},
		BrowserHarness: filepath.Join(home, ".local/bin/browser-harness"),
		CodexCuBin:     filepath.Join(home, ".local/state/webcodex/codex-cu-mcp/bin/codex-cu-mcp"),
		Agents: []AgentProvider{
			{
				ID:            "codex",
				Name:          "Codex",
				DefaultModel:  "gpt-6.3-astra",
				Engine:        "acp",
				ACPCommand:    "/opt/homebrew/bin/node",
				ACPArgs:       []string{"/opt/homebrew/bin/codex-acp"},
				CLICommand:    "/opt/homebrew/bin/codex",
				AllowFallback: true,
			},
			{
				ID:            "claude",
				Name:          "Claude Code",
				Engine:        "acp",
				ACPCommand:    "/opt/homebrew/bin/node",
				ACPArgs:       []string{"/opt/homebrew/bin/claude-agent-acp"},
				CLICommand:    filepath.Join(home, ".local/bin/claude"),
				DefaultModel:  "qoder/mmodel_latest",
				AllowFallback: true,
			},
		},
	}
}

func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cfg := DefaultConfig()
	cfg.Projects = nil
	cfg.AllowedRoots = nil
	cfg.SSHHosts = nil
	cfg.SkillsRoots = nil
	cfg.Agents = nil
	if err := json.Unmarshal(raw, cfg); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	cfg.applyDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	cfg.ConfigPath = path
	return cfg, nil
}

func Save(path string, cfg *Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	cfg.ConfigPath = path
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, encoded, 0o600); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

func (cfg *Config) applyDefaults() {
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = DefaultListenAddr
	}
	if cfg.PublicOrigin == "" {
		cfg.PublicOrigin = DefaultPublicOrigin
	}
	cfg.PublicOrigin = strings.TrimRight(cfg.PublicOrigin, "/")
	if cfg.StateDir == "" {
		cfg.StateDir = DefaultStateDir()
	}
	if cfg.ResponseMode == "" {
		cfg.ResponseMode = DefaultResponseMode
	}
	if cfg.SmartWaitSecs <= 0 {
		cfg.SmartWaitSecs = DefaultSmartWaitSecs
	}
	if cfg.MinWaitSecs <= 0 {
		cfg.MinWaitSecs = DefaultWaitMinSecs
	}
	if cfg.MaxConcurrency <= 0 {
		cfg.MaxConcurrency = DefaultMaxConcurrency
	}
	if cfg.PathEnv == "" {
		cfg.PathEnv = DefaultPathEnv
	}
	if cfg.NoProxyEnv == "" {
		cfg.NoProxyEnv = DefaultNoProxyEnv
	}
}

func (cfg *Config) Validate() error {
	switch cfg.ResponseMode {
	case "text_only", "structured_only", "both":
	default:
		return fmt.Errorf("invalid response_mode %q", cfg.ResponseMode)
	}
	if !strings.HasPrefix(cfg.PublicOrigin, "https://") && !strings.HasPrefix(cfg.PublicOrigin, "http://127.0.0.1") {
		return fmt.Errorf("public_origin must use https:// or http://127.0.0.1, got %q", cfg.PublicOrigin)
	}
	return nil
}

func (cfg *Config) FindProject(selector string) (Project, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		selector = cfg.DefaultProject
	}
	for _, proj := range cfg.Projects {
		if proj.ID == selector || proj.Name == selector || proj.Path == selector {
			return proj, nil
		}
	}

	return Project{}, fmt.Errorf("unknown project %q", selector)
}

func (cfg *Config) FindAgent(id string) (AgentProvider, error) {
	normalized := strings.ToLower(strings.TrimSpace(id))
	if normalized == "claude-code" {
		normalized = "claude"
	}
	for _, agent := range cfg.Agents {
		if strings.ToLower(agent.ID) == normalized {
			return agent, nil
		}
	}
	return AgentProvider{}, fmt.Errorf("unknown agent %q", id)
}

func (cfg *Config) IsAllowedSSHHost(host string) bool {
	for _, allowed := range cfg.SSHHosts {
		if allowed == host {
			return true
		}
	}
	return false
}

func (cfg *Config) ValidatePath(target string) (string, error) {
	if strings.TrimSpace(target) == "" {
		return "", errors.New("empty path")
	}
	cleaned := filepath.Clean(target)
	if !filepath.IsAbs(cleaned) {
		return "", fmt.Errorf("path must be absolute: %q", target)
	}
	resolved, err := evalExistingPath(cleaned)
	if err != nil {
		return "", err
	}
	for _, root := range cfg.allAllowedRoots() {
		resolvedRoot, rootErr := evalExistingPath(filepath.Clean(root))
		if rootErr != nil {
			continue
		}
		if isWithinRoot(resolved, resolvedRoot) {
			return resolved, nil
		}
	}
	return "", fmt.Errorf("path outside allowed roots: %q", target)
}

func (cfg *Config) ResolveProjectPath(projectSelector, relOrAbs string) (string, error) {
	proj, err := cfg.FindProject(projectSelector)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(relOrAbs) == "" || relOrAbs == "." {
		return cfg.ValidatePath(proj.Path)
	}
	candidate := relOrAbs
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(proj.Path, relOrAbs)
	}
	resolved, err := cfg.ValidatePath(candidate)
	if err != nil {
		return "", err
	}
	projRoot, err := evalExistingPath(filepath.Clean(proj.Path))
	if err != nil {
		return "", err
	}
	if !isWithinRoot(resolved, projRoot) {
		return "", fmt.Errorf("path %q escapes project root %q", relOrAbs, proj.ID)
	}
	return resolved, nil
}

func (cfg *Config) SubprocessEnv() []string {
	base := os.Environ()
	filtered := make([]string, 0, len(base)+4)
	for _, entry := range base {
		key := strings.SplitN(entry, "=", 2)[0]
		switch key {
		case "HOME", "USER", "LOGNAME", "LANG", "LC_ALL", "TMPDIR", "SSH_AUTH_SOCK", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy":
		default:
			continue
		}
		filtered = append(filtered, entry)
	}
	filtered = append(filtered,
		"PATH="+cfg.PathEnv,
		"NO_PROXY="+cfg.NoProxyEnv,
		"no_proxy="+cfg.NoProxyEnv,
	)
	return filtered
}

func (cfg *Config) allAllowedRoots() []string {
	roots := make([]string, 0, len(cfg.AllowedRoots)+len(cfg.Projects))
	roots = append(roots, cfg.AllowedRoots...)
	for _, proj := range cfg.Projects {
		if proj.Path != "" {
			roots = append(roots, proj.Path)
		}
	}
	return roots
}

func evalExistingPath(path string) (string, error) {
	if realPath, err := filepath.EvalSymlinks(path); err == nil {
		return realPath, nil
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return "", fmt.Errorf("unresolved path %q", path)
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path, nil
	}
	resolvedParent, err := evalExistingPath(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolvedParent, filepath.Base(path)), nil
}

func isWithinRoot(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != "..")
}
