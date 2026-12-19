package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/david0077/agentmesh/internal/config"
)

func TestClassifyRunError(t *testing.T) {
	cases := []struct {
		status string
		errMsg string
		agent  string
		want   string
		retry  bool
	}{
		{"failed", "codex cli failed: exit status 1 (stderr: HTTP 429 rate limit exceeded)", "codex", "quota_exceeded", false},
		{"failed", "model configuration rejected: 403 forbidden", "claude", "model_rejected", false},
		{"failed", "ACP stopped: cancelled (approval_unavailable: no local HUD/App subscriber)", "claude", "approval_unavailable", true},
		{"failed", "ACP stalled: no activity for 90s; cancelled", "codex", "agent_stalled", true},
		{"failed", "verify_cmd failed (exit 1) after 2 attempt(s)", "codex", "verify_failed", true},
		{"skipped", "skipped: dependency step1 failed", "claude", "dependency_skipped", false},
	}
	for _, tc := range cases {
		d := classifyRunError(tc.status, tc.errMsg, tc.agent)
		if d == nil || d.Code != tc.want || d.Retryable != tc.retry || d.SuggestedAction == "" {
			t.Fatalf("classifyRunError(%q, %q) = %+v, want code=%q retry=%v", tc.status, tc.errMsg, d, tc.want, tc.retry)
		}
	}
}

func TestACPIdleWatchdogCancelsMidStreamStall(t *testing.T) {
	projDir := t.TempDir()
	initGitRepo(t, projDir)
	stateDir := t.TempDir()

	// Emits one chunk immediately, then hangs forever without finishing end_turn.
	stallACP := filepath.Join(stateDir, "stall-acp.py")
	script := `#!/usr/bin/env python3
import sys, json, time
for line in sys.stdin:
    msg = json.loads(line)
    mid = msg.get("id")
    method = msg.get("method")
    if method == "initialize":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"protocolVersion":1}}), flush=True)
    elif method == "session/new":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"sessionId":"sess_stall"}}), flush=True)
    elif method == "session/set_config_option":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{}}), flush=True)
    elif method == "session/prompt":
        sid = msg["params"]["sessionId"]
        print(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":sid,"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"started..."}}}}), flush=True)
        time.sleep(30)
`
	if err := os.WriteFile(stallACP, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.StateDir = stateDir
	cfg.DefaultProject = "test"
	cfg.Projects = []config.Project{{ID: "test", Name: "Test", Path: projDir}}
	cfg.AllowedRoots = []string{projDir}
	cfg.Agents = []config.AgentProvider{{
		ID:         "codex",
		Name:       "Stall Codex",
		Engine:     "acp",
		ACPCommand: "python3",
		ACPArgs:    []string{stallACP},
	}}
	mgr := NewManager(cfg)
	defer mgr.Close()
	mgr.acpIdleTimeout = 250 * time.Millisecond

	res, err := mgr.RunTasks(context.Background(), RunRequest{
		Tasks:    []TaskSpec{{Agent: "codex", Project: "test", Instruction: "do work"}},
		WaitSecs: 5,
	})
	if err != nil {
		t.Fatalf("RunTasks err: %v", err)
	}
	run0 := res["runs"].([]map[string]any)[0]
	if run0["status"] != "failed" || run0["error_code"] != "agent_stalled" {
		t.Fatalf("expected failed/agent_stalled, got %+v", run0)
	}
}

func TestVerifySelfHealPreservesInstructionAndWorksOnCLI(t *testing.T) {
	projDir := t.TempDir()
	initGitRepo(t, projDir)
	stateDir := t.TempDir()
	markerFile := filepath.Join(projDir, "cli_fixed.ok")

	cliScript := filepath.Join(stateDir, "heal-codex.sh")
	body := `#!/bin/sh
if echo "$*" | grep -q "resume"; then
  echo "ok" > "` + markerFile + `"
fi
printf '{"thread_id":"thr_heal"}\n'
printf '{"item":{"type":"agent_message","text":"handled"}}\n'
`
	if err := os.WriteFile(cliScript, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.StateDir = stateDir
	cfg.DefaultProject = "test"
	cfg.Projects = []config.Project{{ID: "test", Name: "Test", Path: projDir}}
	cfg.AllowedRoots = []string{projDir}
	cfg.Agents = []config.AgentProvider{{
		ID:         "codex",
		Name:       "CLI Codex",
		Engine:     "cli",
		CLICommand: cliScript,
	}}
	mgr := NewManager(cfg)
	defer mgr.Close()

	res, err := mgr.RunTasks(context.Background(), RunRequest{
		Tasks: []TaskSpec{{
			Agent:       "codex",
			Project:     "test",
			Instruction: "original user instruction",
			VerifyCmd:   "test -f cli_fixed.ok",
			MaxRetries:  1,
		}},
		WaitSecs:    10,
		IncludeDiff: true,
	})
	if err != nil {
		t.Fatalf("RunTasks err: %v", err)
	}
	run0 := res["runs"].([]map[string]any)[0]
	if run0["status"] != "completed" {
		t.Fatalf("expected completed after CLI self-heal, got %+v", run0)
	}
	vr := run0["verify"].(*VerifyResult)
	if !vr.Passed || vr.Attempts != 2 {
		t.Fatalf("expected verify passed on attempt 2, got %+v", vr)
	}
	if diffVal, ok := run0["diff"].(string); !ok || !strings.Contains(diffVal, "cli_fixed.ok") {
		t.Fatalf("expected inline diff to contain cli_fixed.ok, got %+v", run0["diff"])
	}
	rec, _ := mgr.getRun(run0["run_id"].(string))
	rec.mu.Lock()
	origInstr := rec.Instruction
	rec.mu.Unlock()
	if origInstr != "original user instruction" {
		t.Fatalf("original instruction was overwritten: %q", origInstr)
	}
}

func TestCrossProcessResumeFallsBackToCLI(t *testing.T) {
	projDir := t.TempDir()
	initGitRepo(t, projDir)
	stateDir := t.TempDir()

	fakeACP := filepath.Join(stateDir, "fake-acp.py")
	acpBody := `#!/usr/bin/env python3
import sys, json
for line in sys.stdin:
    msg = json.loads(line)
    mid = msg.get("id")
    method = msg.get("method")
    if method == "initialize":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"protocolVersion":1}}), flush=True)
    elif method == "session/new":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"sessionId":"sess_cross"}}), flush=True)
    elif method == "session/set_config_option":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{}}), flush=True)
    elif method == "session/prompt":
        sid = msg["params"]["sessionId"]
        print(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":sid,"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"FIRST"}}}}), flush=True)
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"stopReason":"end_turn"}}), flush=True)
`
	if err := os.WriteFile(fakeACP, []byte(acpBody), 0o700); err != nil {
		t.Fatal(err)
	}
	fakeCLI := filepath.Join(stateDir, "resume-codex.sh")
	cliBody := `#!/bin/sh
printf '{"thread_id":"sess_cross"}\n'
printf '{"item":{"type":"agent_message","text":"CLI_RESUMED:%s"}}\n' "$*"
`
	if err := os.WriteFile(fakeCLI, []byte(cliBody), 0o700); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.StateDir = stateDir
	cfg.DefaultProject = "test"
	cfg.Projects = []config.Project{{ID: "test", Name: "Test", Path: projDir}}
	cfg.AllowedRoots = []string{projDir}
	cfg.Agents = []config.AgentProvider{{
		ID:            "codex",
		Name:          "Codex",
		Engine:        "acp",
		ACPCommand:    "python3",
		ACPArgs:       []string{fakeACP},
		CLICommand:    fakeCLI,
		AllowFallback: true,
	}}
	mgr := NewManager(cfg)
	defer mgr.Close()

	res1, err := mgr.RunTasks(context.Background(), RunRequest{
		Tasks:    []TaskSpec{{Agent: "codex", Project: "test", Instruction: "step1"}},
		WaitSecs: 5,
	})
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	run1ID := res1["runs"].([]map[string]any)[0]["run_id"].(string)

	// Simulate ACP process dying / idle eviction before resume.
	rec1, _ := mgr.getRun(run1ID)
	rec1.process.Close()

	res2, err := mgr.Manage(context.Background(), ManageRequest{
		Action:   "resume",
		RunID:    run1ID,
		Message:  "step2",
		WaitSecs: 5,
	})
	if err != nil {
		t.Fatalf("cross-process resume failed: %v", err)
	}
	run2 := res2["runs"].([]map[string]any)[0]
	if run2["status"] != "completed" || run2["engine"] != "cli_resume" {
		t.Fatalf("expected cli_resume completed, got %+v", run2)
	}
	if !strings.Contains(run2["summary"].(string), "resume sess_cross") {
		t.Fatalf("expected resumed session id in CLI summary, got %+v", run2["summary"])
	}
}

func TestApprovalNeverFallsBackToRejectOptionAndCapturesStderr(t *testing.T) {
	// Reject-only options must never select reject option.
	if got := selectAllowOptionID([]PermissionOption{
		{OptionID: "opt_reject", Name: "Reject", Kind: "reject_once"},
	}); got != "" {
		t.Fatalf("expected empty allow option for reject-only list, got %q", got)
	}
	// Prefer allow_once over allow_always.
	if got := selectAllowOptionID([]PermissionOption{
		{OptionID: "opt_always", Name: "Allow always", Kind: "allow_always"},
		{OptionID: "opt_once", Name: "Allow once", Kind: "allow_once"},
	}); got != "opt_once" {
		t.Fatalf("expected opt_once, got %q", got)
	}

	// Verify CLI fallback captures stderr details on failure.
	tmp := t.TempDir()
	failCLI := filepath.Join(tmp, "fail-stderr.sh")
	if err := os.WriteFile(failCLI, []byte("#!/bin/sh\necho 'HTTP 429 quota exceeded' >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, _, err := runNativeCLI(context.Background(), &config.Config{StateDir: tmp}, config.AgentProvider{ID: "codex", CLICommand: failCLI}, tmp, "hi", "", "", "", nil)
	if err == nil || !strings.Contains(err.Error(), "HTTP 429 quota exceeded") {
		t.Fatalf("expected stderr detail in error, got %v", err)
	}

	// Verify running summary exposes next_action and recent_events.
	projDir := t.TempDir()
	initGitRepo(t, projDir)
	mgr := dispatchTestManager(t, projDir)
	defer mgr.Close()
	rec := &RunRecord{
		ID:        "run_live",
		Agent:     "codex",
		Project:   "test",
		Status:    "running",
		StartedAt: time.Now(),
		events:    []RunEvent{{Seq: 1, Kind: "tool", Text: "editing server.go"}},
		lastActivity: "editing server.go",
	}
	mgr.mu.Lock()
	mgr.runs[rec.ID] = rec
	mgr.mu.Unlock()
	sum := mgr.summarizeRun(rec)
	if !strings.Contains(sum["next_action"].(string), "run_live") {
		t.Fatalf("expected next_action with run_id, got %+v", sum["next_action"])
	}
	if evs, ok := sum["recent_events"].([]string); !ok || len(evs) != 1 {
		t.Fatalf("expected recent_events, got %+v", sum["recent_events"])
	}
	if act := mgr.ActiveActivitySummary(); !strings.Contains(act, "codex: editing server.go") {
		t.Fatalf("unexpected ActiveActivitySummary: %q", act)
	}
	_ = json.RawMessage(`{}`)
}
