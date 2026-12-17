package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/david0077/agentmesh/internal/config"
)

func TestDAGValidationAndExecutionOrder(t *testing.T) {
	projDir := t.TempDir()
	initGitRepo(t, projDir)
	mgr := dispatchTestManager(t, projDir)
	defer mgr.Close()

	// Cycle rejected before anything starts
	_, err := mgr.RunTasks(context.Background(), RunRequest{Tasks: []TaskSpec{
		{ID: "a", Agent: "codex", Project: "test", Instruction: "a", DependsOn: []string{"b"}},
		{ID: "b", Agent: "codex", Project: "test", Instruction: "b", DependsOn: []string{"a"}},
	}})
	if err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("expected cycle error, got %v", err)
	}
	if len(mgr.ListSnapshots(0)) != 0 {
		t.Fatal("cycle batch should not start any run")
	}

	// Valid DAG: a -> b
	res, err := mgr.RunTasks(context.Background(), RunRequest{
		Tasks: []TaskSpec{
			{ID: "step1", Agent: "codex", Project: "test", Instruction: "first", VerifyCmd: "echo OK"},
			{ID: "step2", Agent: "codex", Project: "test", Instruction: "second", DependsOn: []string{"step1"}},
		},
		WaitSecs: 10,
	})
	if err != nil {
		t.Fatalf("DAG run failed: %v", err)
	}
	runs := res["runs"].([]map[string]any)
	if runs[0]["status"] != "completed" || runs[1]["status"] != "completed" {
		t.Fatalf("expected both completed, got %+v", runs)
	}
	v, ok := runs[0]["verify"].(*VerifyResult)
	if !ok || !v.Passed || v.Attempts != 1 {
		t.Fatalf("expected verify passed on step1, got %+v", runs[0]["verify"])
	}

	// Failure cascades to skipped
	resFail, err := mgr.RunTasks(context.Background(), RunRequest{
		Tasks: []TaskSpec{
			{ID: "bad", Agent: "codex", Project: "test", Instruction: "will fail verify", VerifyCmd: "exit 2"},
			{ID: "after", Agent: "codex", Project: "test", Instruction: "should skip", DependsOn: []string{"bad"}},
		},
		WaitSecs: 10,
	})
	if err != nil {
		t.Fatalf("DAG fail cascade dispatch err: %v", err)
	}
	runsFail := resFail["runs"].([]map[string]any)
	if runsFail[0]["status"] != "failed" || runsFail[1]["status"] != "skipped" {
		t.Fatalf("expected failed + skipped, got %+v", runsFail)
	}
}

func TestVerifyAutoRetrySelfHealsSameSession(t *testing.T) {
	projDir := t.TempDir()
	initGitRepo(t, projDir)
	stateDir := t.TempDir()
	markerFile := filepath.Join(projDir, "fixed.ok")

	// Fake ACP that writes fixed.ok on the 2nd prompt (auto-retry)
	fakeACP := filepath.Join(stateDir, "heal-acp.py")
	script := `#!/usr/bin/env python3
import sys, json, os
prompt_count = 0
for line in sys.stdin:
    msg = json.loads(line)
    mid = msg.get("id")
    method = msg.get("method")
    if method == "initialize":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"protocolVersion":1}}), flush=True)
    elif method == "session/new":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"sessionId":"sess_heal"}}), flush=True)
    elif method == "session/set_config_option":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{}}), flush=True)
    elif method == "session/prompt":
        prompt_count += 1
        sid = msg["params"]["sessionId"]
        if prompt_count >= 2:
            with open(sys.argv[1], "w") as f:
                f.write("fixed\n")
        print(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":sid,"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":f"attempt-{prompt_count}"}}}}), flush=True)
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
	cfg.SmartWaitSecs = 10
	cfg.Agents = []config.AgentProvider{{
		ID:         "codex",
		Name:       "Heal Codex",
		Engine:     "acp",
		ACPCommand: "python3",
		ACPArgs:    []string{fakeACP, markerFile},
	}}
	mgr := NewManager(cfg)
	defer mgr.Close()

	res, err := mgr.RunTasks(context.Background(), RunRequest{
		Tasks: []TaskSpec{{
			Agent:       "codex",
			Project:     "test",
			Instruction: "fix it",
			VerifyCmd:   "test -f fixed.ok",
			MaxRetries:  1,
		}},
		WaitSecs: 10,
	})
	if err != nil {
		t.Fatalf("self-heal run err: %v", err)
	}
	run0 := res["runs"].([]map[string]any)[0]
	if run0["status"] != "completed" {
		t.Fatalf("expected self-healed completed, got %+v", run0)
	}
	vr := run0["verify"].(*VerifyResult)
	if !vr.Passed || vr.Attempts != 2 {
		t.Fatalf("expected verify passed on attempt 2, got %+v", vr)
	}
}

func TestManageWorktreeMergeAndCleanup(t *testing.T) {
	projDir := t.TempDir()
	initGitRepo(t, projDir)
	mgr := dispatchTestManager(t, projDir)
	defer mgr.Close()

	res, err := mgr.RunTasks(context.Background(), RunRequest{
		Tasks: []TaskSpec{{
			Agent:       "codex",
			Project:     "test",
			Instruction: "noop in wt",
			Worktree:    true,
		}},
		WaitSecs: 10,
	})
	if err != nil {
		t.Fatalf("worktree run err: %v", err)
	}
	run0 := res["runs"].([]map[string]any)[0]
	runID := run0["run_id"].(string)
	wtCwd := run0["worktree_cwd"].(string)
	if err := os.WriteFile(filepath.Join(wtCwd, "from_wt.txt"), []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	dry, err := mgr.Manage(context.Background(), ManageRequest{Action: "merge", RunID: runID, DryRun: true})
	if err != nil || !dry["dry_run"].(bool) {
		t.Fatalf("dry-run merge failed: %+v err=%v", dry, err)
	}
	merged, err := mgr.Manage(context.Background(), ManageRequest{Action: "merge", RunID: runID, Squash: true, Cleanup: true})
	if err != nil || !merged["merged"].(bool) || !merged["cleaned"].(bool) {
		t.Fatalf("real merge+cleanup failed: %+v err=%v", merged, err)
	}
	if _, err := os.Stat(filepath.Join(projDir, "from_wt.txt")); err != nil {
		t.Fatalf("merged file not found in main repo: %v", err)
	}
}
