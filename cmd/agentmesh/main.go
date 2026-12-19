package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/david0077/agentmesh/internal/agent"
	"github.com/david0077/agentmesh/internal/config"
	"github.com/david0077/agentmesh/internal/hud"
	"github.com/david0077/agentmesh/internal/mcp"
	"github.com/david0077/agentmesh/internal/oauth"
	"github.com/david0077/agentmesh/internal/shell"
	"github.com/david0077/agentmesh/internal/verify"
	"github.com/david0077/agentmesh/internal/workspace"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "serve":
		cmdServe(os.Args[2:])
	case "stdio":
		cmdStdio(os.Args[2:])
	case "init":
		cmdInit(os.Args[2:])
	case "oauth":
		cmdOAuth(os.Args[2:])
	case "host-run":
		cmdHostRun(os.Args[2:])
	case "version", "--version":
		fmt.Printf("%s %s\n", mcp.ServerName, mcp.ServerVersion)
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `agentmesh %s
Usage:
  agentmesh init [--config PATH]
  agentmesh serve [--config PATH]
  agentmesh stdio [--config PATH] [--standalone] [--no-autostart]
  agentmesh oauth add-redirect-uri --uri URL [--client-id ID] [--config PATH]
  agentmesh oauth stats [--config PATH]
  agentmesh version
`, mcp.ServerVersion)
}

func cmdInit(args []string) {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	cfgPath := fs.String("config", config.DefaultConfigPath(), "config file path")
	_ = fs.Parse(args)

	var cfg *config.Config
	if _, err := os.Stat(*cfgPath); err == nil {
		loaded, err := config.Load(*cfgPath)
		if err != nil {
			log.Fatalf("load existing config: %v", err)
		}
		cfg = loaded
	} else {
		cfg = config.DefaultConfig()
		if err := config.Save(*cfgPath, cfg); err != nil {
			log.Fatalf("save default config: %v", err)
		}
	}

	defer lockState(cfg.StateDir).Close()
	authSrv, _, err := oauth.NewServer(cfg.PublicOrigin, cfg.StateDir, cfg.AllowDCR)
	if err != nil {
		log.Fatalf("init oauth: %v", err)
	}
	out := map[string]any{
		"config_path":   *cfgPath,
		"state_dir":     cfg.StateDir,
		"listen_addr":   cfg.ListenAddr,
		"public_origin": cfg.PublicOrigin,
		"oauth_stats":   authSrv.Stats(),
	}
	enc, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(enc))
}

func lockState(dir string) *os.File {
	if err := os.MkdirAll(dir, 0700); err != nil {
		log.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, "server.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		log.Fatal(err)
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		log.Fatal("OAuth state busy: stop AgentMesh before updating redirects")
	}
	return f
}
func cmdOAuth(args []string) {
	if len(args) < 1 {
		usage()
		os.Exit(2)
	}
	switch args[0] {
	case "add-redirect-uri":
		fs := flag.NewFlagSet("add-redirect-uri", flag.ExitOnError)
		cfgPath := fs.String("config", config.DefaultConfigPath(), "config file path")
		clientID := fs.String("client-id", "", "optional client_id (defaults to shared gemini client)")
		uri := fs.String("uri", "", "redirect URI to add")
		_ = fs.Parse(args[1:])
		if strings.TrimSpace(*uri) == "" {
			log.Fatal("--uri is required")
		}
		cfg, err := config.Load(*cfgPath)
		if err != nil {
			log.Fatalf("load config: %v", err)
		}
		defer lockState(cfg.StateDir).Close()
		authSrv, _, err := oauth.NewServer(cfg.PublicOrigin, cfg.StateDir, cfg.AllowDCR)
		if err != nil {
			log.Fatalf("load oauth: %v", err)
		}
		if err := authSrv.AddRedirectURI(*clientID, *uri); err != nil {
			log.Fatalf("add redirect uri: %v", err)
		}
		fmt.Printf("Added redirect_uri successfully. Stats: %+v\n", authSrv.Stats())
	case "stats":
		fs := flag.NewFlagSet("stats", flag.ExitOnError)
		cfgPath := fs.String("config", config.DefaultConfigPath(), "config file path")
		_ = fs.Parse(args[1:])
		cfg, err := config.Load(*cfgPath)
		if err != nil {
			log.Fatalf("load config: %v", err)
		}
		authSrv, _, err := oauth.NewServer(cfg.PublicOrigin, cfg.StateDir, cfg.AllowDCR)
		if err != nil {
			log.Fatalf("load oauth: %v", err)
		}
		enc, _ := json.MarshalIndent(authSrv.Stats(), "", "  ")
		fmt.Println(string(enc))
	default:
		usage()
		os.Exit(2)
	}
}

func cmdServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	cfgPath := fs.String("config", config.DefaultConfigPath(), "config file path")
	_ = fs.Parse(args)

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		if os.IsNotExist(err) {
			cfg = config.DefaultConfig()
			if saveErr := config.Save(*cfgPath, cfg); saveErr != nil {
				log.Fatalf("create default config: %v", saveErr)
			}
		} else {
			log.Fatalf("load config: %v", err)
		}
	}

	defer lockState(cfg.StateDir).Close()
	authSrv, _, err := oauth.NewServer(cfg.PublicOrigin, cfg.StateDir, cfg.AllowDCR)
	if err != nil {
		log.Fatalf("init oauth: %v", err)
	}

	agentMgr := agent.NewManager(cfg)
	defer agentMgr.Close()
	wsSvc := workspace.NewService(cfg)
	shRunner := shell.NewRunner(cfg)
	shRunner.SetApprover(agentMgr.RequestCommandApproval)
	brSvc := verify.NewBrowserService(cfg)
	dtSvc := verify.NewDesktopService(cfg)
	defer dtSvc.Close()
	skSvc := verify.NewSkillsService(cfg)

	mcpSrv := mcp.NewServer(cfg, authSrv, agentMgr, wsSvc, shRunner, brSvc, dtSvc, skSvc)
	hudHandler := hud.NewHandler(authSrv, agentMgr, strings.HasPrefix(cfg.PublicOrigin, "https://"))
	hudHandler.SetShellRunner(shRunner)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":            true,
			"name":          mcp.ServerName,
			"version":       mcp.ServerVersion,
			"response_mode": cfg.ResponseMode,
			"pool":          agentMgr.PoolStatus(),
		})
	})
	authSrv.RegisterRoutes(mux)
	mcpSrv.RegisterRoutes(mux)
	hudHandler.RegisterRoutes(mux)

	httpSrv := &http.Server{
		Addr: cfg.ListenAddr,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Frame-Options", "DENY")
			// Keep Origin on same-site form POSTs while omitting OAuth query parameters.
			w.Header().Set("Referrer-Policy", "same-origin")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			origin := r.Header.Get("Origin")
			publicOrigin := authSrv.PublicOrigin()
			localHUD := r.Host == cfg.ListenAddr && strings.HasPrefix(r.URL.Path, "/hud/") && oauth.DirectLocal(r)
			form := r.Method == "POST" && (strings.HasPrefix(r.URL.Path, "/hud/") || r.URL.Path == "/oauth/authorize")
			if (r.Host != cfg.ListenAddr && "https://"+r.Host != publicOrigin) || (origin != "" && origin != publicOrigin) || (form && origin != publicOrigin && !localHUD) {
				http.Error(w, "forbidden", 403)
				return
			}
			if r.URL.Path != "/mcp" {
				r.Body = http.MaxBytesReader(w, r.Body, 65536)
			}
			mux.ServeHTTP(w, r)
		}),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// 服务启动时即异步预热 ACP 进程，消除首单冷启动延迟。
	agentMgr.WarmupDefaults()

	go func() {
		log.Printf("agentmesh %s listening on http://%s (public: %s)", mcp.ServerVersion, cfg.ListenAddr, cfg.PublicOrigin)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("listen failed: %v", err)
		}
	}()

	<-ctx.Done()
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutCtx)
}
