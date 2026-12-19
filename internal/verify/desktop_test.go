package verify

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/david0077/agentmesh/internal/config"
)

func TestDesktopHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_DESKTOP_HELPER") != "1" {
		return
	}
	imgB64 := base64.StdEncoding.EncodeToString([]byte("fake-png-bytes"))
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &req) != nil || len(req.ID) == 0 {
			continue
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-03-26"}
		case "tools/call":
			switch req.Params.Name {
			case "js_reset":
				result = map[string]any{
					"isError": false,
					"content": []map[string]any{{"type": "text", "text": "reset_ok"}},
				}
			case "js":
				code, _ := req.Params.Arguments["code"].(string)
				switch {
				case strings.Contains(code, "getScreenshot"):
					result = map[string]any{
						"isError": false,
						"content": []map[string]any{
							{"type": "text", "text": "shot_ok"},
							{"type": "image", "data": imgB64, "mimeType": "image/png"},
						},
					}
				case strings.Contains(code, "TRIGGER_ERR"):
					result = map[string]any{
						"isError": true,
						"content": []map[string]any{{"type": "text", "text": "boom_js"}},
					}
				default:
					result = map[string]any{
						"isError": false,
						"content": []map[string]any{{"type": "text", "text": "state_ok"}},
					}
				}
			}
		}
		resp, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result":  result,
		})
		fmt.Println(string(resp))
	}
	os.Exit(0)
}

func writeFakeCodexCu(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(t.TempDir(), "fake-codex-cu.sh")
	script := fmt.Sprintf("#!/bin/sh\nexport GO_WANT_DESKTOP_HELPER=1\nexec %q -test.run=^TestDesktopHelperProcess$\n", exe)
	if err := os.WriteFile(scriptPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return scriptPath
}

func TestDesktopServiceActionsAndErrorHandling(t *testing.T) {
	// Missing binary returns clear error
	noBinSvc := NewDesktopService(&config.Config{StateDir: t.TempDir()})
	if _, _, err := noBinSvc.Handle(context.Background(), DesktopRequest{Action: "state"}); err == nil {
		t.Fatal("expected error when codex_cu_bin is empty")
	}

	svc := NewDesktopService(&config.Config{
		CodexCuBin: writeFakeCodexCu(t),
		StateDir:   t.TempDir(),
	})
	defer svc.Close()

	// Default action -> state
	res, img, err := svc.Handle(context.Background(), DesktopRequest{})
	if err != nil {
		t.Fatalf("state failed: %v", err)
	}
	if res["ok"] != true || res["text"] != "state_ok" || img != nil {
		t.Fatalf("unexpected state result: %+v, img=%+v", res, img)
	}

	// Screenshot with image block
	shotRes, shotImg, err := svc.Handle(context.Background(), DesktopRequest{Action: "screenshot", App: "Finder"})
	if err != nil {
		t.Fatalf("screenshot failed: %v", err)
	}
	if shotImg == nil || shotImg.MimeType != "image/png" || shotImg.Bytes != len("fake-png-bytes") {
		t.Fatalf("unexpected image block: %+v", shotImg)
	}
	if shotRes["image_bytes"] != len("fake-png-bytes") {
		t.Fatalf("expected image_bytes in response, got %+v", shotRes)
	}

	// JS action with empty code rejected
	if _, _, err := svc.Handle(context.Background(), DesktopRequest{Action: "js"}); err == nil {
		t.Fatal("expected error for empty js code")
	}

	// JS tool error propagated
	if _, _, err := svc.Handle(context.Background(), DesktopRequest{Action: "js", Code: "TRIGGER_ERR"}); err == nil || !strings.Contains(err.Error(), "boom_js") {
		t.Fatalf("expected boom_js error, got %v", err)
	}

	// Reset action
	resetRes, _, err := svc.Handle(context.Background(), DesktopRequest{Action: "reset"})
	if err != nil || resetRes["reset"] != true {
		t.Fatalf("reset failed: res=%+v err=%v", resetRes, err)
	}

	// Unsupported action
	if _, _, err := svc.Handle(context.Background(), DesktopRequest{Action: "bogus"}); err == nil {
		t.Fatal("expected unsupported action error")
	}
}

func TestParseCuaResultStripsBoilerplate(t *testing.T) {
	svc := NewDesktopService(&config.Config{StateDir: t.TempDir()})
	boilerplate := "## Computer Use\n" + strings.Repeat("a", 6000)
	raw := []byte(`{"isError":false,"content":[{"type":"text","text":"` + strings.ReplaceAll(boilerplate, "\n", `\n`) + `"},{"type":"text","text":"actual_output"}]}`)
	out, _, err := svc.parseCuaResult(context.Background(), raw, 1280)
	if err != nil {
		t.Fatalf("parseCuaResult failed: %v", err)
	}
	if out["text"] != "actual_output" {
		t.Fatalf("expected boilerplate stripped, got %q", out["text"])
	}
}
