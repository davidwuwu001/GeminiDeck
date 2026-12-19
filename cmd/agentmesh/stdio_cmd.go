package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/david0077/agentmesh/internal/agent"
	"github.com/david0077/agentmesh/internal/config"
	"github.com/david0077/agentmesh/internal/mcp"
	"github.com/david0077/agentmesh/internal/shell"
	"github.com/david0077/agentmesh/internal/verify"
	"github.com/david0077/agentmesh/internal/workspace"
)

func cmdStdio(args []string) {
	// Strict stdout hygiene: stdout is exclusively NDJSON JSON-RPC.
	log.SetOutput(os.Stderr)

	fs := flag.NewFlagSet("stdio", flag.ExitOnError)
	fs.SetOutput(os.Stderr)
	cfgPath := fs.String("config", config.DefaultConfigPath(), "config file path")
	standalone := fs.Bool("standalone", false, "run an in-process MCP server instead of attaching to the shared local daemon")
	noAutostart := fs.Bool("no-autostart", false, "do not auto-start the local AgentMesh daemon if offline")
	tokenFlag := fs.String("token", "", "optional local bearer token override (defaults to auth-secret.json)")
	_ = fs.Parse(args)

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		if os.IsNotExist(err) {
			cfg = config.DefaultConfig()
		} else {
			fmt.Fprintf(os.Stderr, "[agentmesh stdio] load config failed: %v\n", err)
			os.Exit(1)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if *standalone {
		agentMgr := agent.NewManager(cfg)
		defer agentMgr.Close()
		wsSvc := workspace.NewService(cfg)
		shRunner := shell.NewRunner(cfg)
		brSvc := verify.NewBrowserService(cfg)
		dtSvc := verify.NewDesktopService(cfg)
		defer dtSvc.Close()
		skSvc := verify.NewSkillsService(cfg)

		mcpSrv := mcp.NewServer(cfg, nil, agentMgr, wsSvc, shRunner, brSvc, dtSvc, skSvc)
		agentMgr.WarmupDefaults()
		if err := mcpSrv.ServeStdio(ctx, os.Stdin, os.Stdout, os.Stderr); err != nil && ctx.Err() == nil {
			fmt.Fprintf(os.Stderr, "[agentmesh stdio] standalone exited: %v\n", err)
			os.Exit(1)
		}
		return
	}

	baseURL := localLoopbackOrigin(cfg.ListenAddr)
	token := strings.TrimSpace(*tokenFlag)
	if token == "" {
		token = strings.TrimSpace(os.Getenv("AGENTMESH_LOCAL_BEARER"))
	}
	if token == "" {
		if loaded, readErr := loadLocalBearer(cfg.StateDir); readErr == nil {
			token = loaded
		} else {
			fmt.Fprintf(os.Stderr, "[agentmesh stdio] warning: cannot read local_bearer from %s (%v); grant full file access in Gemini Local MCP if sandboxed\n",
				filepath.Join(cfg.StateDir, "auth-secret.json"), readErr)
		}
	}

	var ensureFn func(context.Context) error
	if !*noAutostart {
		ensureFn = func(callCtx context.Context) error {
			return ensureLocalDaemon(callCtx, baseURL, *cfgPath, cfg.StateDir)
		}
	}

	err = mcp.RunStdioBridge(ctx, mcp.StdioBridgeConfig{
		Endpoint:     baseURL + "/mcp",
		BearerToken:  token,
		EnsureDaemon: ensureFn,
		Stderr:       os.Stderr,
	}, os.Stdin, os.Stdout)
	if err != nil && ctx.Err() == nil {
		fmt.Fprintf(os.Stderr, "[agentmesh stdio] bridge exited: %v\n", err)
		os.Exit(1)
	}
}

func localLoopbackOrigin(listenAddr string) string {
	addr := strings.TrimSpace(listenAddr)
	if addr == "" {
		return "http://127.0.0.1:57100"
	}
	if strings.HasPrefix(addr, ":") {
		return "http://127.0.0.1" + addr
	}
	if strings.HasPrefix(addr, "localhost:") {
		return "http://127.0.0.1:" + strings.TrimPrefix(addr, "localhost:")
	}
	if strings.HasPrefix(addr, "0.0.0.0:") {
		return "http://127.0.0.1:" + strings.TrimPrefix(addr, "0.0.0.0:")
	}
	return "http://" + addr
}

func loadLocalBearer(stateDir string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(stateDir, "auth-secret.json"))
	if err != nil {
		return "", err
	}
	var sec struct {
		LocalBearer string `json:"local_bearer"`
	}
	if err := json.Unmarshal(raw, &sec); err != nil {
		return "", err
	}
	if strings.TrimSpace(sec.LocalBearer) == "" {
		return "", fmt.Errorf("local_bearer is empty")
	}
	return strings.TrimSpace(sec.LocalBearer), nil
}

func ensureLocalDaemon(ctx context.Context, baseURL, cfgPath, stateDir string) error {
	if isDaemonHealthy(ctx, baseURL) {
		return nil
	}

	// 1. Try LaunchAgent kickstart first if installed on macOS.
	uid := os.Getuid()
	_ = exec.CommandContext(ctx, "/bin/launchctl", "kickstart", fmt.Sprintf("gui/%d/local.zhuanz.agentmesh", uid)).Run()
	if waitForDaemon(ctx, baseURL, 2*time.Second) {
		return nil
	}

	// 2. Fallback: spawn detached `agentmesh serve` directly.
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}
	cmd := exec.Command(exe, "serve", "--config", cfgPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := os.MkdirAll(stateDir, 0o700); err == nil {
		if logFile, openErr := os.OpenFile(filepath.Join(stateDir, "daemon-autostart.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); openErr == nil {
			cmd.Stdout = logFile
			cmd.Stderr = logFile
			defer logFile.Close()
		}
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("spawn daemon: %w", err)
	}
	_ = cmd.Process.Release()

	if !waitForDaemon(ctx, baseURL, 8*time.Second) {
		return fmt.Errorf("daemon did not become healthy at %s/healthz within 8s", baseURL)
	}
	return nil
}

func isDaemonHealthy(ctx context.Context, baseURL string) bool {
	c := &http.Client{Timeout: 1500 * time.Millisecond}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/healthz", nil)
	if err != nil {
		return false
	}
	resp, err := c.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func waitForDaemon(ctx context.Context, baseURL string, maxWait time.Duration) bool {
	deadline := time.Now().Add(maxWait)
	for time.Now().Before(deadline) {
		if isDaemonHealthy(ctx, baseURL) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(200 * time.Millisecond):
		}
	}
	return false
}
