package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/david0077/agentmesh/internal/config"
)

// AgentFallbackConfig 表示单个 Sub-Agent 的默认模型与模型报错兜底配置，
// 可通过本机 macOS App 热更新并持久化到 config.json。
type AgentFallbackConfig struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	DefaultModel   string   `json:"default_model"`
	FallbackModels []string `json:"fallback_models"`
	FallbackAgent  string   `json:"fallback_agent"`
}

func (mgr *Manager) snapshotProvider(id string) (config.AgentProvider, error) {
	mgr.cfgMu.RLock()
	defer mgr.cfgMu.RUnlock()
	prov, err := mgr.cfg.FindAgent(id)
	if err != nil {
		return config.AgentProvider{}, err
	}
	prov.ACPArgs = append([]string(nil), prov.ACPArgs...)
	prov.FallbackModels = append([]string(nil), prov.FallbackModels...)
	return prov, nil
}

// GetFallbackConfigs 返回所有已配置 Agent 的模型与兜底策略快照。
func (mgr *Manager) GetFallbackConfigs() []AgentFallbackConfig {
	mgr.cfgMu.RLock()
	defer mgr.cfgMu.RUnlock()
	out := make([]AgentFallbackConfig, 0, len(mgr.cfg.Agents))
	for _, a := range mgr.cfg.Agents {
		models := append([]string(nil), a.FallbackModels...)
		if models == nil {
			models = []string{}
		}
		out = append(out, AgentFallbackConfig{
			ID:             a.ID,
			Name:           a.Name,
			DefaultModel:   a.DefaultModel,
			FallbackModels: models,
			FallbackAgent:  a.FallbackAgent,
		})
	}
	return out
}

// UpdateFallbackConfigs 热更新内存中的模型兜底策略，并在存在 ConfigPath 时原子落盘。
func (mgr *Manager) UpdateFallbackConfigs(updates []AgentFallbackConfig) ([]AgentFallbackConfig, error) {
	if len(updates) == 0 {
		return nil, fmt.Errorf("agents list is required")
	}
	mgr.cfgMu.Lock()
	defer mgr.cfgMu.Unlock()

	known := make(map[string]int, len(mgr.cfg.Agents))
	for i, a := range mgr.cfg.Agents {
		known[strings.ToLower(a.ID)] = i
	}

	// 先全量校验，避免部分更新。
	type cleanUpdate struct {
		idx            int
		defaultModel   string
		fallbackModels []string
		fallbackAgent  string
	}
	staged := make([]cleanUpdate, 0, len(updates))
	for _, item := range updates {
		id := strings.ToLower(strings.TrimSpace(item.ID))
		idx, ok := known[id]
		if !ok {
			return nil, fmt.Errorf("unknown agent %q", item.ID)
		}
		defModel := strings.TrimSpace(item.DefaultModel)
		seen := map[string]bool{}
		if defModel != "" {
			seen[defModel] = true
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
		fbAgent := strings.ToLower(strings.TrimSpace(item.FallbackAgent))
		if fbAgent == "claude-code" {
			fbAgent = "claude"
		}
		if fbAgent != "" {
			if fbAgent == id {
				return nil, fmt.Errorf("agent %q cannot fallback to itself", id)
			}
			if _, exists := known[fbAgent]; !exists {
				return nil, fmt.Errorf("unknown fallback_agent %q for agent %q", item.FallbackAgent, id)
			}
		}
		staged = append(staged, cleanUpdate{
			idx:            idx,
			defaultModel:   defModel,
			fallbackModels: cleanModels,
			fallbackAgent:  fbAgent,
		})
	}

	// 应用到内存配置；若持久化失败则回滚内存状态。
	backup := append([]config.AgentProvider(nil), mgr.cfg.Agents...)
	for _, u := range staged {
		mgr.cfg.Agents[u.idx].DefaultModel = u.defaultModel
		mgr.cfg.Agents[u.idx].FallbackModels = u.fallbackModels
		mgr.cfg.Agents[u.idx].FallbackAgent = u.fallbackAgent
	}
	if strings.TrimSpace(mgr.cfg.ConfigPath) != "" {
		if err := config.Save(mgr.cfg.ConfigPath, mgr.cfg); err != nil {
			mgr.cfg.Agents = backup
			return nil, fmt.Errorf("persist config: %w", err)
		}
	}

	out := make([]AgentFallbackConfig, 0, len(mgr.cfg.Agents))
	for _, a := range mgr.cfg.Agents {
		models := append([]string(nil), a.FallbackModels...)
		if models == nil {
			models = []string{}
		}
		out = append(out, AgentFallbackConfig{
			ID:             a.ID,
			Name:           a.Name,
			DefaultModel:   a.DefaultModel,
			FallbackModels: models,
			FallbackAgent:  a.FallbackAgent,
		})
	}
	return out, nil
}

func mapModeForAgent(fromMode, targetAgentID string) string {
	m := strings.ToLower(strings.TrimSpace(fromMode))
	switch strings.ToLower(strings.TrimSpace(targetAgentID)) {
	case "claude", "claude-code":
		if m == "read-only" || m == "plan" {
			return "plan"
		}
		return "default"
	case "codex":
		if m == "plan" || m == "read-only" {
			return "read-only"
		}
		return "workspace-write"
	default:
		return ""
	}
}

func (mgr *Manager) executeOnce(
	ctx context.Context,
	rec *RunRecord,
	provider config.AgentProvider,
	spec TaskSpec,
	sink EventSink,
	engine string,
	forceCLI bool,
) error {
	if forceCLI {
		mgr.appendEvent(rec, "system", "previous ACP process expired; resuming session via native CLI")
		rec.mu.Lock()
		rec.EngineUsed = "cli_resume"
		rec.mu.Unlock()
		return mgr.executeViaCLI(ctx, rec, provider, sink, "")
	}
	if engine == "acp" {
		rec.mu.Lock()
		rec.EngineUsed = "acp"
		rec.mu.Unlock()
		runErr := mgr.executeViaACP(ctx, rec, provider, sink, "")
		if runErr != nil && spec.parent == nil && provider.AllowFallback && ctx.Err() == nil && shouldFallbackToCLI(runErr) {
			mgr.appendEvent(rec, "system", "ACP unavailable, falling back to native CLI: "+runErr.Error())
			rec.mu.Lock()
			rec.EngineUsed = "cli_fallback"
			rec.mu.Unlock()
			runErr = mgr.executeViaCLI(ctx, rec, provider, sink, "")
		}
		return runErr
	}
	rec.mu.Lock()
	rec.EngineUsed = "cli"
	rec.mu.Unlock()
	return mgr.executeViaCLI(ctx, rec, provider, sink, "")
}

// executeWithModelFallback 在遇到模型报错（403/unsupported/model_rejected/429限流）时，
// 按「同 Agent 备用模型列表 → 跨 Agent 兜底」顺序自动切换重试，避免任务中断。
func (mgr *Manager) executeWithModelFallback(
	ctx context.Context,
	rec *RunRecord,
	provider config.AgentProvider,
	spec TaskSpec,
	sink EventSink,
	engine string,
	forceCLI bool,
) (config.AgentProvider, error) {
	// 读取当前最新的 provider 兜底配置（支持 App 热更新）。
	if latest, err := mgr.snapshotProvider(provider.ID); err == nil {
		provider = latest
	}

	runErr := mgr.executeOnce(ctx, rec, provider, spec, sink, engine, forceCLI)
	if runErr == nil || ctx.Err() != nil || spec.parent != nil || !isModelFallbackEligible(runErr) {
		return provider, runErr
	}

	tryModels := func(curProv config.AgentProvider, curEngine string, lastErr error) error {
		rec.mu.Lock()
		tried := map[string]bool{strings.TrimSpace(rec.Model): true}
		prevModel := rec.Model
		rec.mu.Unlock()

		for _, candidate := range curProv.FallbackModels {
			candidate = strings.TrimSpace(candidate)
			if candidate == "" || tried[candidate] {
				continue
			}
			tried[candidate] = true
			if ctx.Err() != nil {
				return ctx.Err()
			}
			step := fmt.Sprintf("%s:%s -> %s:%s", curProv.ID, prevModel, curProv.ID, candidate)
			mgr.appendEvent(rec, "system", fmt.Sprintf("model fallback (%s) due to: %s", step, clipText(lastErr.Error(), 180)))
			rec.mu.Lock()
			rec.Model = candidate
			rec.FallbackHistory = append(rec.FallbackHistory, step)
			rec.mu.Unlock()

			prevModel = candidate
			lastErr = mgr.executeOnce(ctx, rec, curProv, spec, sink, curEngine, false)
			if lastErr == nil || !isModelFallbackEligible(lastErr) {
				return lastErr
			}
		}
		return lastErr
	}

	// 1. 先尝试同 Agent 的备用模型列表。
	runErr = tryModels(provider, engine, runErr)
	if runErr == nil || ctx.Err() != nil || !isModelFallbackEligible(runErr) {
		return provider, runErr
	}

	// 2. 若同 Agent 模型均不可用且配置了跨 Agent 兜底，自动切换到备用 Agent。
	fbAgentID := strings.TrimSpace(provider.FallbackAgent)
	if fbAgentID == "" || strings.EqualFold(fbAgentID, provider.ID) {
		return provider, runErr
	}
	fbProv, err := mgr.snapshotProvider(fbAgentID)
	if err != nil {
		return provider, runErr
	}

	rec.mu.Lock()
	oldAgent := rec.Agent
	oldModel := rec.Model
	oldMode := rec.Mode
	newMode := mapModeForAgent(oldMode, fbProv.ID)
	step := fmt.Sprintf("%s:%s -> %s:%s", oldAgent, oldModel, fbProv.ID, fbProv.DefaultModel)
	rec.Agent = fbProv.ID
	rec.Model = fbProv.DefaultModel
	rec.Mode = newMode
	rec.SessionID = ""
	rec.process = nil
	rec.FallbackHistory = append(rec.FallbackHistory, step)
	rec.mu.Unlock()

	mgr.appendEvent(rec, "system", fmt.Sprintf("agent fallback (%s) due to: %s", step, clipText(runErr.Error(), 180)))

	fbEngine := strings.ToLower(strings.TrimSpace(spec.Engine))
	if fbEngine == "" {
		fbEngine = strings.ToLower(strings.TrimSpace(fbProv.Engine))
	}
	if fbEngine == "" {
		fbEngine = "acp"
	}

	runErr = mgr.executeOnce(ctx, rec, fbProv, spec, sink, fbEngine, false)
	if runErr != nil && ctx.Err() == nil && isModelFallbackEligible(runErr) {
		runErr = tryModels(fbProv, fbEngine, runErr)
	}
	return fbProv, runErr
}
