package shell

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/david0077/agentmesh/internal/config"
)

func TestHostCommandPolicyThreeTiers(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.json")
	cfg := config.DefaultConfig()
	cfg.StateDir = filepath.Join(tmp, "state")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	runner := NewRunner(loaded)

	// 配置：默认需要审批（ask），开启 make_build 预设，自定义禁止 curl *
	_, err = runner.UpdatePolicy(config.HostPolicyConfig{
		DefaultAction: "ask",
		Presets:       []string{"make_build"},
		Rules: []config.CommandRule{
			{ID: "r1", Name: "禁止外部 curl", Pattern: "curl *", Action: "deny", Enabled: true},
			{ID: "r2", Name: "放行 echo", Pattern: "echo *", Action: "allow", Enabled: true},
		},
	})
	if err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}

	// 1. 命中红线硬护栏，即便加了 allow 也永远拦截
	if dec, rule := runner.EvaluatePolicy("rm -rf /"); dec != "deny" || rule != "safety_guard" {
		t.Fatalf("expected safety_guard deny, got %s (%s)", dec, rule)
	}

	// 2. 命中显式 deny 规则
	if dec, _ := runner.EvaluatePolicy("curl https://example.com"); dec != "deny" {
		t.Fatalf("expected deny for curl, got %s", dec)
	}

	// 3. 命中 preset 放行
	if dec, rule := runner.EvaluatePolicy("make all"); dec != "allow" || !strings.HasPrefix(rule, "preset:") {
		t.Fatalf("expected preset allow for make all, got %s (%s)", dec, rule)
	}

	// 4. 命中显式 allow 规则
	if dec, _ := runner.EvaluatePolicy("echo hello"); dec != "allow" {
		t.Fatalf("expected allow for echo hello, got %s", dec)
	}

	// 5. 未命中任何规则 -> 默认 ask
	if dec, _ := runner.EvaluatePolicy("python3 script.py"); dec != "ask" {
		t.Fatalf("expected ask for unapproved command, got %s", dec)
	}

	// 6. ask 模式下无审批器应 fail-closed 拒绝并写入审计日志
	if _, err := runner.Execute(context.Background(), Request{Command: "python3 -c 'print(1)'"}); err == nil {
		t.Fatalf("expected approval_unavailable error")
	}
	logs := runner.AuditLogs(10)
	if len(logs) == 0 || logs[0].Status != "approval_unavailable" {
		t.Fatalf("expected audit log with approval_unavailable, got %+v", logs)
	}

	// 7. 持久化校验
	reloaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.HostPolicy.DefaultAction != "ask" || len(reloaded.HostPolicy.Presets) != 1 || len(reloaded.HostPolicy.Rules) != 2 {
		t.Fatalf("unexpected persisted host_policy: %+v", reloaded.HostPolicy)
	}
}
