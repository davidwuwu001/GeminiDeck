package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/david0077/agentmesh/internal/config"
)

func TestModelFallbackSwitchesToBackupModel(t *testing.T) {
	projDir := t.TempDir()
	initGitRepo(t, projDir)
	stateDir := t.TempDir()

	// Rejects primary model "bad-model", accepts "good-backup-model".
	fakeACP := filepath.Join(stateDir, "model-fallback-acp.py")
	script := `#!/usr/bin/env python3
import sys, json
cur_model = ""
for line in sys.stdin:
    msg = json.loads(line)
    mid = msg.get("id")
    method = msg.get("method")
    if method == "initialize":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"protocolVersion":1}}), flush=True)
    elif method == "session/new":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"sessionId":"sess_fb1"}}), flush=True)
    elif method == "session/set_config_option":
        if msg["params"].get("configId") == "model":
            cur_model = msg["params"].get("value", "")
            if cur_model == "bad-model":
                print(json.dumps({"jsonrpc":"2.0","id":mid,"error":{"code":-32000,"message":"403 model not allowed"}}), flush=True)
                continue
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{}}), flush=True)
    elif method == "session/prompt":
        sid = msg["params"]["sessionId"]
        print(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":sid,"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"OK_WITH:" + cur_model}}}}), flush=True)
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"stopReason":"end_turn"}}), flush=True)
`
	if err := os.WriteFile(fakeACP, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.StateDir = stateDir
	cfg.DefaultProject = "test"
	cfg.Projects = []config.Project{{ID: "test", Name: "Test", Path: projDir}}
	cfg.AllowedRoots = []string{projDir}
	cfg.Agents = []config.AgentProvider{{
		ID:             "codex",
		Name:           "Codex",
		Engine:         "acp",
		ACPCommand:     "python3",
		ACPArgs:        []string{fakeACP},
		DefaultModel:   "bad-model",
		FallbackModels: []string{"good-backup-model"},
	}}
	mgr := NewManager(cfg)
	defer mgr.Close()

	res, err := mgr.RunTasks(context.Background(), RunRequest{
		Tasks:    []TaskSpec{{Agent: "codex", Project: "test", Instruction: "run"}},
		WaitSecs: 10,
	})
	if err != nil {
		t.Fatalf("RunTasks err: %v", err)
	}
	run0 := res["runs"].([]map[string]any)[0]
	if run0["status"] != "completed" {
		t.Fatalf("expected completed via backup model, got %+v", run0)
	}
	if run0["model"] != "good-backup-model" {
		t.Fatalf("expected final model good-backup-model, got %+v", run0["model"])
	}
	if !strings.Contains(run0["summary"].(string), "OK_WITH:good-backup-model") {
		t.Fatalf("unexpected summary: %+v", run0["summary"])
	}
	hist, ok := run0["fallback_history"].([]string)
	if !ok || len(hist) != 1 || !strings.Contains(hist[0], "bad-model -> codex:good-backup-model") {
		t.Fatalf("expected fallback_history entry, got %+v", run0["fallback_history"])
	}
}

func TestModelFallbackSwitchesToFallbackAgent(t *testing.T) {
	projDir := t.TempDir()
	initGitRepo(t, projDir)
	stateDir := t.TempDir()

	// Codex CLI always fails with 429 quota exceeded.
	codexFail := filepath.Join(stateDir, "codex-429.sh")
	if err := os.WriteFile(codexFail, []byte("#!/bin/sh\necho 'HTTP 429 usage limit reached' >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Claude CLI succeeds and echoes its permission mode & model.
	claudeOK := filepath.Join(stateDir, "claude-ok.sh")
	if err := os.WriteFile(claudeOK, []byte("#!/bin/sh\nprintf '{\"session_id\":\"cls_fb\"}\\n'\nprintf '{\"type\":\"result\",\"result\":\"CLAUDE_RESCUED:%s\"}\\n' \"$*\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.StateDir = stateDir
	cfg.DefaultProject = "test"
	cfg.Projects = []config.Project{{ID: "test", Name: "Test", Path: projDir}}
	cfg.AllowedRoots = []string{projDir}
	cfg.Agents = []config.AgentProvider{
		{
			ID:             "codex",
			Name:           "Codex",
			Engine:         "cli",
			CLICommand:     codexFail,
			DefaultModel:   "codex-m1",
			FallbackModels: []string{"codex-m2"},
			FallbackAgent:  "claude",
		},
		{
			ID:           "claude",
			Name:         "Claude Code",
			Engine:       "cli",
			CLICommand:   claudeOK,
			DefaultModel: "qoder/mmodel_latest",
		},
	}
	mgr := NewManager(cfg)
	defer mgr.Close()

	res, err := mgr.RunTasks(context.Background(), RunRequest{
		Tasks:    []TaskSpec{{Agent: "codex", Project: "test", Mode: "read-only", Instruction: "check"}},
		WaitSecs: 10,
	})
	if err != nil {
		t.Fatalf("RunTasks err: %v", err)
	}
	run0 := res["runs"].([]map[string]any)[0]
	if run0["status"] != "completed" {
		t.Fatalf("expected completed via fallback agent, got %+v", run0)
	}
	if run0["agent"] != "claude" || run0["mode"] != "plan" || run0["model"] != "qoder/mmodel_latest" {
		t.Fatalf("expected switched to claude/plan/qoder/mmodel_latest, got %+v", run0)
	}
	if !strings.Contains(run0["summary"].(string), "CLAUDE_RESCUED") {
		t.Fatalf("unexpected summary: %+v", run0["summary"])
	}
	hist, ok := run0["fallback_history"].([]string)
	if !ok || len(hist) != 2 {
		t.Fatalf("expected 2 fallback steps (backup model + backup agent), got %+v", run0["fallback_history"])
	}
}

func TestUpdateFallbackConfigsPersistsAndValidates(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.json")
	cfg := config.DefaultConfig()
	cfg.StateDir = tmp
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatalf("save initial config: %v", err)
	}
	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	mgr := NewManager(loaded)
	defer mgr.Close()

	// Reject self-fallback
	if _, err := mgr.UpdateFallbackConfigs([]AgentFallbackConfig{{
		ID:            "codex",
		FallbackAgent: "codex",
	}}); err == nil {
		t.Fatal("expected self-fallback to fail")
	}

	// Valid update persists to disk
	updated, err := mgr.UpdateFallbackConfigs([]AgentFallbackConfig{
		{
			ID:             "codex",
			DefaultModel:   "gpt-6.3-astra",
			FallbackModels: []string{"gpt-5.3-codex", "gpt-5.3-codex", "gpt-6.3-astra"},
			FallbackAgent:  "claude",
		},
		{
			ID:             "claude",
			DefaultModel:   "qoder/mmodel_latest",
			FallbackModels: []string{"claude-sonnet-4-5"},
			FallbackAgent:  "codex",
		},
	})
	if err != nil {
		t.Fatalf("UpdateFallbackConfigs err: %v", err)
	}
	if len(updated[0].FallbackModels) != 1 || updated[0].FallbackModels[0] != "gpt-5.3-codex" {
		t.Fatalf("expected deduped fallback models, got %+v", updated[0].FallbackModels)
	}

	reloaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	codex, err := reloaded.FindAgent("codex")
	if err != nil || codex.FallbackAgent != "claude" || len(codex.FallbackModels) != 1 || codex.FallbackModels[0] != "gpt-5.3-codex" {
		t.Fatalf("persisted config mismatch: %+v err=%v", codex, err)
	}
}
