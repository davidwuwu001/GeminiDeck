package shell

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/david0077/agentmesh/internal/config"
)

// PresetDescriptor 描述内置的场景权限预设，供 macOS App 可视化一键开关。
type PresetDescriptor struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Patterns    []string `json:"patterns"`
}

// AuditEntry 记录每次宿主命令评估与执行结果，供 App 审计日志展示。
type AuditEntry struct {
	ID        string `json:"id"`
	Timestamp string `json:"timestamp"`
	Source    string `json:"source"`
	Command   string `json:"command"`
	Cwd       string `json:"cwd,omitempty"`
	Decision  string `json:"decision"`
	Rule      string `json:"rule"`
	Status    string `json:"status"`
	ExitCode  int    `json:"exit_code"`
}

// CommandApprover 在命令命中 "ask" 策略时触发实时人工审批（接入 ApprovalHub）。
type CommandApprover func(ctx context.Context, command, cwd, rule string) (allowed bool, reason string)

var builtinPresets = []PresetDescriptor{
	{
		ID:          "make_build",
		Name:        "Make / Go 构建与测试",
		Description: "允许执行 make、go test、go build、go vet",
		Patterns:    []string{"make *", "go test*", "go build*", "go vet*", "gofmt *"},
	},
	{
		ID:          "swift_xcode",
		Name:        "Swift / Xcode 构建",
		Description: "允许执行 swift build、swift test、swiftc、xcodebuild",
		Patterns:    []string{"swift build*", "swift test*", "swiftc *", "xcodebuild*", "./macapp/build-macos-app.sh*"},
	},
	{
		ID:          "node_frontend",
		Name:        "Node / 前端构建",
		Description: "允许执行 npm / pnpm / yarn / bun 构建与测试脚本",
		Patterns:    []string{"npm run *", "npm test*", "pnpm *", "yarn *", "bun *"},
	},
	{
		ID:          "docker",
		Name:        "Docker / 容器管理",
		Description: "允许执行 docker ps / logs / compose 启停",
		Patterns:    []string{"docker ps*", "docker logs*", "docker compose *"},
	},
	{
		ID:          "homebrew",
		Name:        "Homebrew 包管理",
		Description: "允许执行 brew list / info / install / upgrade",
		Patterns:    []string{"brew list*", "brew info*", "brew install *", "brew upgrade*"},
	},
	{
		ID:          "launchctl",
		Name:        "本机服务与 LaunchAgent",
		Description: "允许执行 launchctl kickstart / list 与本地体检",
		Patterns:    []string{"launchctl list*", "launchctl kickstart*", "python3 scripts/agentmesh-doctor.py*"},
	},
	{
		ID:          "open_app",
		Name:        "打开本地桌面应用",
		Description: "允许使用 open 启动 .app 或查看目录",
		Patterns:    []string{"open *.app*", "open ./macapp/*"},
	},
	{
		ID:          "shell_readonly",
		Name:        "基础只读 Shell",
		Description: "允许常用目录查看、文本检索与进程状态命令",
		Patterns:    []string{"ls*", "pwd", "echo *", "cat *", "head *", "tail *", "find *", "rg *", "grep *", "wc *", "ps *", "lsof *", "which *"},
	},
	{
		ID:          "git_ops",
		Name:        "Git 日常操作",
		Description: "允许 status / diff / log / add / commit / push 等（强推主分支仍受硬红线拦截）",
		Patterns:    []string{"git status*", "git diff*", "git log*", "git branch*", "git checkout *", "git switch *", "git add *", "git commit *", "git stash*", "git pull*", "git fetch*", "git push*"},
	},
	{
		ID:          "http_curl",
		Name:        "Curl / HTTP 调试",
		Description: "允许使用 curl / wget 调试本地接口与网络请求",
		Patterns:    []string{"curl *", "wget *"},
	},
	{
		ID:          "script_exec",
		Name:        "Python / Shell 脚本",
		Description: "允许执行 python3 / bash / zsh / sh 脚本命令（能力范围较广，建议按需开启）",
		Patterns:    []string{"python3 *", "python *", "bash *", "zsh *", "sh *"},
	},
}

// PresetsCatalog 返回内置场景预设列表副本。
func PresetsCatalog() []PresetDescriptor {
	out := make([]PresetDescriptor, len(builtinPresets))
	copy(out, builtinPresets)
	return out
}

// SetApprover 注册人工审批回调，使策略为 "ask" 的命令通过 macOS App 弹窗审批。
func (r *Runner) SetApprover(fn CommandApprover) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.approver = fn
}

// PolicySnapshot 返回当前宿主命令权限策略的线程安全副本。
func (r *Runner) PolicySnapshot() config.HostPolicyConfig {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.cfg.HostPolicy
	if p.DefaultAction == "" {
		p.DefaultAction = "allow"
	}
	if p.Presets == nil {
		p.Presets = []string{}
	} else {
		p.Presets = append([]string(nil), p.Presets...)
	}
	if p.Rules == nil {
		p.Rules = []config.CommandRule{}
	} else {
		p.Rules = append([]config.CommandRule(nil), p.Rules...)
	}
	return p
}

// UpdatePolicy 热更新宿主命令权限策略并原子写入 config.json。
func (r *Runner) UpdatePolicy(next config.HostPolicyConfig) (config.HostPolicyConfig, error) {
	action := strings.ToLower(strings.TrimSpace(next.DefaultAction))
	if action == "" {
		action = "allow"
	}
	switch action {
	case "allow", "ask", "deny":
	default:
		return config.HostPolicyConfig{}, fmt.Errorf("invalid default_action %q (must be allow, ask, or deny)", next.DefaultAction)
	}

	knownPresets := make(map[string]bool, len(builtinPresets))
	for _, p := range builtinPresets {
		knownPresets[p.ID] = true
	}
	cleanPresets := make([]string, 0, len(next.Presets))
	seenPreset := map[string]bool{}
	for _, id := range next.Presets {
		id = strings.TrimSpace(id)
		if id == "" || seenPreset[id] {
			continue
		}
		if !knownPresets[id] {
			return config.HostPolicyConfig{}, fmt.Errorf("unknown preset %q", id)
		}
		seenPreset[id] = true
		cleanPresets = append(cleanPresets, id)
	}

	cleanRules := make([]config.CommandRule, 0, len(next.Rules))
	for i, rule := range next.Rules {
		pat := strings.TrimSpace(rule.Pattern)
		if pat == "" {
			continue
		}
		ra := strings.ToLower(strings.TrimSpace(rule.Action))
		if ra != "allow" && ra != "ask" && ra != "deny" {
			return config.HostPolicyConfig{}, fmt.Errorf("invalid action %q for rule %q", rule.Action, rule.Name)
		}
		id := strings.TrimSpace(rule.ID)
		if id == "" {
			id = fmt.Sprintf("rule-%d", i+1)
		}
		name := strings.TrimSpace(rule.Name)
		if name == "" {
			name = pat
		}
		cleanRules = append(cleanRules, config.CommandRule{
			ID:          id,
			Name:        name,
			Pattern:     pat,
			Action:      ra,
			Enabled:     rule.Enabled,
			ProjectOnly: rule.ProjectOnly,
		})
	}

	normalized := config.HostPolicyConfig{
		DefaultAction: action,
		Presets:       cleanPresets,
		Rules:         cleanRules,
	}

	r.mu.Lock()
	backup := r.cfg.HostPolicy
	r.cfg.HostPolicy = normalized
	cfgPath := r.cfg.ConfigPath
	var saveErr error
	if cfgPath != "" {
		saveErr = config.Save(cfgPath, r.cfg)
		if saveErr != nil {
			r.cfg.HostPolicy = backup
		}
	}
	r.mu.Unlock()

	if saveErr != nil {
		return config.HostPolicyConfig{}, fmt.Errorf("save config: %w", saveErr)
	}
	return normalized, nil
}

// EvaluatePolicy 按 3 级权限模型（红线硬拦截 > 显式拒绝 > 显式/预设放行 > 显式审批 > 默认策略）评估命令。
func (r *Runner) EvaluatePolicy(command string) (decision string, ruleName string) {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return "deny", "empty command"
	}
	// 1. 代码层硬红线（永远最高优先级，不可被白名单覆盖）
	if err := checkCommandSafety(trimmed); err != nil {
		return "deny", "safety_guard"
	}

	policy := r.PolicySnapshot()

	// 2. 显式拒绝规则优先
	for _, rule := range policy.Rules {
		if rule.Enabled && rule.Action == "deny" && matchCommandPattern(rule.Pattern, trimmed) {
			return "deny", "rule:" + rule.Name
		}
	}

	// 3. 显式放行规则
	for _, rule := range policy.Rules {
		if rule.Enabled && rule.Action == "allow" && matchCommandPattern(rule.Pattern, trimmed) {
			return "allow", "rule:" + rule.Name
		}
	}

	// 4. 已开启的场景预设
	enabledPresets := make(map[string]bool, len(policy.Presets))
	for _, id := range policy.Presets {
		enabledPresets[id] = true
	}
	for _, preset := range builtinPresets {
		if !enabledPresets[preset.ID] {
			continue
		}
		for _, pat := range preset.Patterns {
			if matchCommandPattern(pat, trimmed) {
				return "allow", "preset:" + preset.Name
			}
		}
	}

	// 5. 显式审批规则
	for _, rule := range policy.Rules {
		if rule.Enabled && rule.Action == "ask" && matchCommandPattern(rule.Pattern, trimmed) {
			return "ask", "rule:" + rule.Name
		}
	}

	// 6. 默认兜底策略
	return policy.DefaultAction, "default"
}

// AuditLogs 返回最近执行的宿主命令审计记录（按最新在前排序）。
func (r *Runner) AuditLogs(limit int) []AuditEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	if limit <= 0 || limit > len(r.audits) {
		limit = len(r.audits)
	}
	out := make([]AuditEntry, 0, limit)
	for i := len(r.audits) - 1; i >= len(r.audits)-limit; i-- {
		out = append(out, r.audits[i])
	}
	return out
}

func (r *Runner) recordAudit(entry AuditEntry) {
	if entry.ID == "" {
		entry.ID = fmt.Sprintf("aud_%d", time.Now().UnixNano())
	}
	if entry.Timestamp == "" {
		entry.Timestamp = time.Now().Format("15:04:05")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.audits = append(r.audits, entry)
	if len(r.audits) > 100 {
		r.audits = append([]AuditEntry(nil), r.audits[len(r.audits)-100:]...)
	}
}

// matchCommandPattern 支持通配符（如 "make *"、"swift build*"）或前缀精确匹配。
func matchCommandPattern(pattern, command string) bool {
	pattern = strings.TrimSpace(pattern)
	command = strings.TrimSpace(command)
	if pattern == "" || command == "" {
		return false
	}
	if pattern == "*" {
		return true
	}
	if strings.ContainsAny(pattern, "*?") {
		// 使用简单通配符匹配，支持跨空格和路径斜杠
		return wildcardMatch(strings.ToLower(pattern), strings.ToLower(command))
	}
	lowerPat := strings.ToLower(pattern)
	lowerCmd := strings.ToLower(command)
	if lowerCmd == lowerPat {
		return true
	}
	if strings.HasPrefix(lowerCmd, lowerPat+" ") {
		return true
	}
	// 兼容绝对路径可执行文件匹配（如 pattern="codex" 匹配 "/opt/homebrew/bin/codex ..."）
	firstTok := strings.Fields(lowerCmd)[0]
	return filepath.Base(firstTok) == lowerPat
}

func wildcardMatch(pattern, text string) bool {
	p, t := 0, 0
	starIdx, matchIdx := -1, 0
	for t < len(text) {
		if p < len(pattern) && (pattern[p] == '?' || pattern[p] == text[t]) {
			p++
			t++
		} else if p < len(pattern) && pattern[p] == '*' {
			starIdx = p
			matchIdx = t
			p++
		} else if starIdx != -1 {
			p = starIdx + 1
			matchIdx++
			t = matchIdx
		} else {
			return false
		}
	}
	for p < len(pattern) && pattern[p] == '*' {
		p++
	}
	return p == len(pattern)
}
