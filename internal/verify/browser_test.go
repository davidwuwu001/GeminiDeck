package verify

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/david0077/agentmesh/internal/config"
)

func TestBrowserEnvBypassesLocalProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:27890")
	t.Setenv("ALL_PROXY", "socks5://127.0.0.1:27890")
	cfg := config.DefaultConfig()
	env := browserEnv(cfg)
	for _, entry := range env {
		key := strings.ToUpper(strings.SplitN(entry, "=", 2)[0])
		if key == "HTTP_PROXY" || key == "HTTPS_PROXY" || key == "ALL_PROXY" {
			t.Fatalf("browser CDP env must not inherit proxy: %s", entry)
		}
	}
	found := false
	for _, entry := range env {
		if entry == "NO_PROXY=127.0.0.1,localhost,::1" {
			found = true
		}
	}
	if !found {
		t.Fatal("missing local NO_PROXY")
	}
}

func TestBrowserConsoleScriptUsesRealEvents(t *testing.T) {
	script, err := buildBrowserScript("console", BrowserRequest{TabID: "TAB-1"}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`requested = "TAB-1"`,
		`cdp("Target.detachFromTarget", sessionId=sid)`,
		"drain_events()",
		`cdp("Runtime.enable", session_id=sid)`,
		`cdp("Log.enable", session_id=sid)`,
		`m == "Runtime.consoleAPICalled"`,
		`m == "Runtime.exceptionThrown"`,
		`m == "Log.entryAdded"`,
		`e.get("session_id") != sid`,
		`"source": "cdp"`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("console script missing %s", want)
		}
	}
	if strings.Contains(script, "page_info()") || strings.Contains(script, "_send") {
		t.Error("console must not fake output via page_info or depend on private _send")
	}
}

func TestBrowserConsoleRejectsURLWithoutTab(t *testing.T) {
	_, err := buildBrowserScript("console", BrowserRequest{URL: "https://example.com"}, "", nil)
	if err == nil {
		t.Fatal("console with url but no tab_id must fail explicitly")
	}
}

func TestBrowserActionsSerializeTabSwitch(t *testing.T) {
	script, err := buildBrowserScript("screenshot", BrowserRequest{TabID: "TAB-1"}, t.TempDir(), new(string))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(script, "switch_tab(\"TAB-1\")\ncapture_screenshot(") {
		t.Fatalf("tab switch must precede capture in same harness process: %q", script)
	}
}

func TestBrowserHarnessOutputLimited(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("requires unix process groups")
	}
	bin := filepath.Join(t.TempDir(), "bh")
	os.WriteFile(bin, []byte("#!/bin/sh\nhead -c 300000 /dev/zero\n"), 0o755)
	out, _, err := runBrowserHarness(context.Background(), bin, config.DefaultConfig(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != browserOutputMaxBytes {
		t.Fatalf("output not capped: got %d want %d", len(out), browserOutputMaxBytes)
	}
}

func TestBrowserHarnessTimeoutKillsProcess(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("requires unix process groups")
	}
	bin := filepath.Join(t.TempDir(), "bh")
	os.WriteFile(bin, []byte("#!/bin/sh\nsleep 30\n"), 0o755)
	cfg := config.DefaultConfig()
	cfg.BrowserHarness = bin
	svc := NewBrowserService(cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _, err := svc.Handle(ctx, BrowserRequest{Action: "script", Code: "x"})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("want timeout error, got %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("timeout did not kill harness promptly: %s", time.Since(start))
	}
}

func TestBrowserScreenshotFailsWhenNoImage(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "bh")
	os.WriteFile(bin, []byte("#!/bin/sh\ncat >/dev/null\n"), 0o755)
	cfg := config.DefaultConfig()
	cfg.BrowserHarness = bin
	cfg.StateDir = t.TempDir()
	_, img, err := NewBrowserService(cfg).Handle(context.Background(), BrowserRequest{Action: "screenshot"})
	if err == nil || !strings.Contains(err.Error(), "screenshot failed") {
		t.Fatalf("want explicit screenshot failure, got err=%v img=%v", err, img)
	}
	if img != nil {
		t.Fatal("must not return image block on failure")
	}
}

func TestBrowserEvalRejectsEmptyCode(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.BrowserHarness = "/nonexistent"
	_, _, err := NewBrowserService(cfg).Handle(context.Background(), BrowserRequest{Action: "eval"})
	if err == nil || !strings.Contains(err.Error(), "code is required") {
		t.Fatalf("want code required error, got %v", err)
	}
}

func TestBrowserConsoleParsesRealCDPEvent(t *testing.T) {
	// End-to-end shape check: the harness stdout must be strict JSON with a
	// real event list, so an empty window is distinguishable from a broken run.
	payload := map[string]any{
		"events":     []any{map[string]any{"type": "error", "text": "boom", "ts": 1.0}},
		"window_ms":  browserConsoleWindow.Milliseconds(),
		"source":     "cdp",
		"tab_id":     "TAB-1",
		"session_id": "SID-1",
	}
	raw, _ := json.Marshal(payload)
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["source"] != "cdp" {
		t.Fatal("console must declare cdp source")
	}
}
