package verify

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/david0077/agentmesh/internal/config"
)

type DesktopRequest struct {
	Action   string `json:"action"`
	App      string `json:"app,omitempty"`
	Code     string `json:"code,omitempty"`
	MaxWidth int    `json:"max_width,omitempty"`
}

type DesktopService struct {
	cfg *config.Config

	mu          sync.Mutex
	cmd         *exec.Cmd
	stdin       io.WriteCloser
	stdout      *bufio.Reader
	nextID      atomic.Int64
	initialized bool
	hasState    bool
}

func NewDesktopService(cfg *config.Config) *DesktopService {
	return &DesktopService{cfg: cfg}
}

func (svc *DesktopService) Close() {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	svc.closeLocked()
}

func (svc *DesktopService) Handle(ctx context.Context, req DesktopRequest) (map[string]any, *ImageBlock, error) {
	svc.mu.Lock()
	defer svc.mu.Unlock()

	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = "state"
	}
	if err := svc.ensureProcessLocked(); err != nil {
		return nil, nil, err
	}

	switch action {
	case "reset":
		_, err := svc.callToolLocked("js_reset", map[string]any{})
		svc.hasState = false
		if err != nil {
			return nil, nil, err
		}
		return map[string]any{"reset": true}, nil, nil
	case "state":
		if svc.hasState {
			_, _ = svc.callToolLocked("js_reset", map[string]any{})
			svc.hasState = false
		}
		code := "await cua.getState();"
		if req.App != "" {
			code = fmt.Sprintf("let app = await cua.getApp(%q);", req.App)
		}
		res, err := svc.callToolLocked("js", map[string]any{"code": code})
		if err != nil {
			return nil, nil, err
		}
		svc.hasState = true
		return svc.parseCuaResult(ctx, res, req.MaxWidth)
	case "screenshot":
		if req.App != "" {
			_, _ = svc.callToolLocked("js_reset", map[string]any{})
			if _, err := svc.callToolLocked("js", map[string]any{"code": fmt.Sprintf("let app = await cua.getApp(%q);", req.App)}); err != nil {
				return nil, nil, err
			}
			svc.hasState = true
		}
		res, err := svc.callToolLocked("js", map[string]any{"code": "await app.getScreenshot();"})
		if err != nil {
			return nil, nil, err
		}
		return svc.parseCuaResult(ctx, res, req.MaxWidth)
	case "js":
		if strings.TrimSpace(req.Code) == "" {
			return nil, nil, errors.New("code is required for desktop_control js")
		}
		res, err := svc.callToolLocked("js", map[string]any{"code": req.Code})
		if err != nil {
			return nil, nil, err
		}
		svc.hasState = true
		return svc.parseCuaResult(ctx, res, req.MaxWidth)
	default:
		return nil, nil, fmt.Errorf("unsupported desktop_control action %q", req.Action)
	}
}

func (svc *DesktopService) ensureProcessLocked() error {
	if svc.cmd != nil && svc.cmd.Process != nil && svc.initialized {
		return nil
	}
	svc.closeLocked()
	if svc.cfg.CodexCuBin == "" {
		return errors.New("codex_cu_bin not configured")
	}
	cmd := exec.Command(svc.cfg.CodexCuBin)
	cmd.Env = svc.cfg.SubprocessEnv()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start codex-cu-mcp: %w", err)
	}
	go io.Copy(io.Discard, stderr)

	svc.cmd = cmd
	svc.stdin = stdin
	svc.stdout = bufio.NewReaderSize(stdout, 256*1024)

	if _, err := svc.rpcLocked("initialize", map[string]any{
		"protocolVersion": "2025-03-26",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "agentmesh", "version": "1.0"},
	}); err != nil {
		svc.closeLocked()
		return fmt.Errorf("initialize codex-cu-mcp: %w", err)
	}
	_ = svc.writeLocked(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	svc.initialized = true
	return nil
}

func (svc *DesktopService) closeLocked() {
	if svc.stdin != nil {
		_ = svc.stdin.Close()
		svc.stdin = nil
	}
	if svc.cmd != nil && svc.cmd.Process != nil {
		_ = svc.cmd.Process.Kill()
		_ = svc.cmd.Wait()
	}
	svc.cmd = nil
	svc.stdout = nil
	svc.initialized = false
	svc.hasState = false
}

func (svc *DesktopService) callToolLocked(name string, args map[string]any) (json.RawMessage, error) {
	res, err := svc.rpcLocked("tools/call", map[string]any{
		"name":      name,
		"arguments": args,
	})
	if err != nil {
		svc.closeLocked()
		return nil, err
	}
	return res, nil
}

func (svc *DesktopService) rpcLocked(method string, params any) (json.RawMessage, error) {
	child := svc.cmd.Process
	timer := time.AfterFunc(45*time.Second, func() { _ = child.Kill() })
	defer timer.Stop()
	id := svc.nextID.Add(1)
	if err := svc.writeLocked(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}); err != nil {
		return nil, err
	}
	for {
		line, err := svc.stdout.ReadBytes('\n')
		if err != nil {
			return nil, err
		}
		trimmed := strings.TrimSpace(string(line))
		if trimmed == "" {
			continue
		}
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(trimmed), &msg) != nil {
			continue
		}
		if strings.TrimSpace(string(msg.ID)) != fmt.Sprintf("%d", id) {
			continue
		}
		if msg.Error != nil {
			return nil, fmt.Errorf("codex-cu rpc %d: %s", msg.Error.Code, msg.Error.Message)
		}
		return msg.Result, nil
	}
}

func (svc *DesktopService) writeLocked(payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	_, err = svc.stdin.Write(raw)
	return err
}

func (svc *DesktopService) parseCuaResult(ctx context.Context, raw json.RawMessage, maxWidth int) (map[string]any, *ImageBlock, error) {
	var res struct {
		IsError bool `json:"isError"`
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Data     string `json:"data"`
			MimeType string `json:"mimeType"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, nil, err
	}
	var texts []string
	var imgBlock *ImageBlock
	for _, block := range res.Content {
		switch block.Type {
		case "text":
			// Strip the 20KB boilerplate Computer Use guide emitted on first call
			if strings.HasPrefix(block.Text, "## Computer Use") && len(block.Text) > 5000 {
				continue
			}
			texts = append(texts, block.Text)
		case "image":
			if block.Data != "" {
				rawImg, decErr := base64.StdEncoding.DecodeString(block.Data)
				if decErr == nil && len(rawImg) > 0 {
					imgBlock = svc.recompressBytes(ctx, rawImg, block.MimeType, maxWidth)
				}
			}
		}
	}
	combined := strings.TrimSpace(strings.Join(texts, "\n"))
	if len(combined) > 12000 {
		combined = combined[:12000] + "\n...[truncated]"
	}
	out := map[string]any{"ok": !res.IsError}
	if combined != "" {
		out["text"] = combined
	}
	if imgBlock != nil {
		out["image_bytes"] = imgBlock.Bytes
	}
	if res.IsError {
		return out, imgBlock, errors.New(combined)
	}
	return out, imgBlock, nil
}

func (svc *DesktopService) recompressBytes(ctx context.Context, raw []byte, origMime string, maxWidth int) *ImageBlock {
	if maxWidth <= 0 {
		maxWidth = 1280
	}
	if len(raw) <= 45000 {
		return &ImageBlock{MimeType: origMime, Base64: base64.StdEncoding.EncodeToString(raw), Bytes: len(raw)}
	}
	tmpDir := filepath.Join(svc.cfg.StateDir, "tmp")
	_ = os.MkdirAll(tmpDir, 0o700)
	src := filepath.Join(tmpDir, fmt.Sprintf("cua-%d.img", time.Now().UnixNano()))
	defer os.Remove(src)
	if os.WriteFile(src, raw, 0o600) == nil {
		if comp, mime, err := compressImageToJPEG(ctx, src, maxWidth); err == nil && len(comp) < len(raw) {
			return &ImageBlock{MimeType: mime, Base64: base64.StdEncoding.EncodeToString(comp), Bytes: len(comp)}
		}
	}
	return &ImageBlock{MimeType: origMime, Base64: base64.StdEncoding.EncodeToString(raw), Bytes: len(raw)}
}
