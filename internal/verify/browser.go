package verify

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/david0077/agentmesh/internal/config"
)

const (
	browserActionTimeout  = 35 * time.Second
	browserOutputMaxBytes = 64 << 10
	browserConsoleWindow  = 1500 * time.Millisecond
)

var browserConsoleScript = fmt.Sprintf(`import json, time
target = requested or current_tab()["targetId"]
sid = cdp("Target.attachToTarget", targetId=target, flatten=True)["sessionId"]
events = []
try:
    cdp("Runtime.enable", session_id=sid)
    cdp("Log.enable", session_id=sid)
    deadline = time.monotonic() + %.2f
    drain_events()
    while time.monotonic() < deadline:
        events.extend(drain_events())
        time.sleep(0.1)
    events.extend(drain_events())
finally:
    cdp("Target.detachFromTarget", sessionId=sid)
picked = []
for e in events:
    if e.get("session_id") != sid:
        continue
    m = e.get("method", "")
    p = e.get("params", {})
    t = time.time()
    if m == "Runtime.consoleAPICalled":
        picked.append({"type": p.get("type"), "text": " ".join(str(a.get("value", a.get("description"))) for a in p.get("args", [])), "ts": t})
    elif m == "Log.entryAdded":
        p2 = p.get("entry", {})
        picked.append({"type": p2.get("level"), "text": p2.get("text"), "ts": t})
    elif m == "Runtime.exceptionThrown":
        d = (p.get("exceptionDetails") or {}).get("exception", {}).get("description")
        picked.append({"type": "error", "text": d, "ts": t})
    else:
        continue
    if len(picked) >= 200:
        break
print(json.dumps({"events": picked, "window_ms": %d, "source": "cdp", "tab_id": target}, ensure_ascii=False))`,
	browserConsoleWindow.Seconds(), browserConsoleWindow.Milliseconds())

type ImageBlock struct {
	MimeType string
	Base64   string
	Bytes    int
}

type BrowserRequest struct {
	Action   string `json:"action"`
	Code     string `json:"code,omitempty"`
	URL      string `json:"url,omitempty"`
	TabID    string `json:"tab_id,omitempty"`
	MaxWidth int    `json:"max_width,omitempty"`
}

type BrowserService struct {
	cfg  *config.Config
	slot chan struct{}
}

func NewBrowserService(cfg *config.Config) *BrowserService {
	return &BrowserService{cfg: cfg, slot: make(chan struct{}, 1)}
}

func (svc *BrowserService) Handle(ctx context.Context, req BrowserRequest) (map[string]any, *ImageBlock, error) {
	bin := svc.cfg.BrowserHarness
	if bin == "" {
		return nil, nil, fmt.Errorf("browser_harness_bin not configured")
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = "tabs"
	}

	var imgTmp string
	pyScript, err := buildBrowserScript(action, req, svc.cfg.StateDir, &imgTmp)
	if err != nil {
		return nil, nil, err
	}
	if imgTmp != "" {
		defer os.Remove(imgTmp)
	}

	runCtx, cancel := context.WithTimeout(ctx, browserActionTimeout)
	defer cancel()
	select {
	case svc.slot <- struct{}{}:
		defer func() { <-svc.slot }()
	case <-runCtx.Done():
		return nil, nil, runCtx.Err()
	}
	stdout, stderr, runErr := runBrowserHarness(runCtx, bin, svc.cfg, pyScript)
	if runErr != nil {
		if runCtx.Err() != nil {
			return nil, nil, fmt.Errorf("browser-harness timed out after %s (%s)", browserActionTimeout, strings.TrimSpace(stderr))
		}
		return nil, nil, fmt.Errorf("browser-harness failed: %w (%s)", runErr, strings.TrimSpace(stderr))
	}

	if action == "console" {
		var sample struct {
			Events []json.RawMessage `json:"events"`
			Source string            `json:"source"`
		}
		if json.Unmarshal([]byte(stdout), &sample) != nil || sample.Source != "cdp" || sample.Events == nil {
			return nil, nil, fmt.Errorf("invalid or truncated console response")
		}
	}
	out := map[string]any{
		"action": action,
		"output": strings.TrimSpace(stdout),
	}
	if stderrStr := strings.TrimSpace(stderr); stderrStr != "" {
		out["stderr"] = stderrStr
	}

	var imgBlock *ImageBlock
	if imgTmp != "" {
		if _, statErr := os.Stat(imgTmp); statErr != nil {
			return nil, nil, fmt.Errorf("browser screenshot failed: no image was written to %s (harness returned no error; the target tab may be internal or unresponsive)", imgTmp)
		}
		maxW := req.MaxWidth
		if maxW <= 0 {
			maxW = 1280
		}
		compressed, mime, compErr := compressImageToJPEG(ctx, imgTmp, maxW)
		if compErr != nil || len(compressed) == 0 {
			return nil, nil, fmt.Errorf("browser screenshot compression failed: %v", compErr)
		}
		imgBlock = &ImageBlock{
			MimeType: mime,
			Base64:   base64.StdEncoding.EncodeToString(compressed),
			Bytes:    len(compressed),
		}
		out["image_bytes"] = len(compressed)
	}
	return out, imgBlock, nil
}

func buildBrowserScript(action string, req BrowserRequest, stateDir string, imgTmp *string) (string, error) {
	tabPrefix := func() string {
		if req.TabID != "" {
			return fmt.Sprintf("switch_tab(%q)\n", req.TabID)
		}
		if req.URL != "" {
			return fmt.Sprintf("new_tab(%q)\nwait_for_load()\n", req.URL)
		}
		return ""
	}
	switch action {
	case "tabs":
		return `import json
tabs = list_tabs()
print(json.dumps([{"id": t.get("targetId") or t.get("target_id") or t.get("id"), "title": (t.get("title") or "")[:80], "url": (t.get("url") or "")[:160]} for t in tabs[:25]], ensure_ascii=False))`, nil
	case "console":
		if req.TabID == "" && req.URL != "" {
			return "", fmt.Errorf("browser_verify console requires tab_id when url is set")
		}
		return fmt.Sprintf("requested = %q\n", req.TabID) + browserConsoleScript, nil
	case "eval":
		if strings.TrimSpace(req.Code) == "" {
			return "", fmt.Errorf("code is required for browser_verify eval")
		}
		return tabPrefix() + fmt.Sprintf("import json\nprint(json.dumps(js(%q), ensure_ascii=False))", req.Code), nil
	case "script":
		if strings.TrimSpace(req.Code) == "" {
			return "", fmt.Errorf("code is required for browser_verify script")
		}
		return req.Code, nil
	case "screenshot":
		tmpDir := filepath.Join(stateDir, "tmp")
		if err := os.MkdirAll(tmpDir, 0o700); err != nil {
			return "", fmt.Errorf("browser screenshot tmp dir: %w", err)
		}
		*imgTmp = filepath.Join(tmpDir, fmt.Sprintf("bh-%d.png", time.Now().UnixNano()))
		return tabPrefix() + fmt.Sprintf("capture_screenshot(%q)\nprint(page_info())", *imgTmp), nil
	}
	return "", fmt.Errorf("unsupported browser_verify action %q", req.Action)
}

func runBrowserHarness(ctx context.Context, bin string, cfg *config.Config, script string) (string, string, error) {
	cmd := exec.CommandContext(ctx, bin)
	cmd.Env = browserEnv(cfg)
	cmd.Stdin = strings.NewReader(script + "\n")
	cmd.WaitDelay = 2 * time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	limitedOut := &limitedBuffer{max: browserOutputMaxBytes}
	limitedErr := &limitedBuffer{max: browserOutputMaxBytes}
	cmd.Stdout = limitedOut
	cmd.Stderr = limitedErr
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	if err := cmd.Run(); err != nil {
		return "", limitedErr.String(), fmt.Errorf("run: %w", err)
	}
	return limitedOut.String(), limitedErr.String(), nil
}

func (b *limitedBuffer) String() string { return b.buf.String() }

type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len() >= b.max {
		return len(p), nil
	}
	room := b.max - b.buf.Len()
	if len(p) > room {
		_, _ = b.buf.Write(p[:room])
		return len(p), nil
	}
	return b.buf.Write(p)
}

func browserEnv(cfg *config.Config) []string {
	base := cfg.SubprocessEnv()
	out := make([]string, 0, len(base))
	for _, entry := range base {
		key := strings.ToUpper(strings.SplitN(entry, "=", 2)[0])
		switch key {
		case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY":
			continue
		}
		out = append(out, entry)
	}
	return append(out, "NO_PROXY=127.0.0.1,localhost,::1", "no_proxy=127.0.0.1,localhost,::1")
}

func compressImageToJPEG(ctx context.Context, srcPath string, maxWidth int) ([]byte, string, error) {
	outPath := srcPath + ".jpg"
	defer os.Remove(outPath)
	runCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "/usr/bin/sips",
		"-s", "format", "jpeg",
		"-s", "formatOptions", "65",
		"-Z", fmt.Sprintf("%d", maxWidth),
		srcPath, "--out", outPath,
	)
	if err := cmd.Run(); err == nil {
		if data, readErr := os.ReadFile(outPath); readErr == nil && len(data) > 0 {
			return data, "image/jpeg", nil
		}
	}
	raw, err := os.ReadFile(srcPath)
	if err != nil {
		return nil, "", err
	}
	mime := "image/png"
	if len(raw) >= 2 && raw[0] == 0xff && raw[1] == 0xd8 {
		mime = "image/jpeg"
	}
	return raw, mime, nil
}
