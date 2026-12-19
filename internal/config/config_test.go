package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidatePathAndEscapeRejection(t *testing.T) {
	rootDir := t.TempDir()
	projectDir := filepath.Join(rootDir, "proj-a")
	outsideDir := t.TempDir()
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	cfg := DefaultConfig()
	cfg.DefaultProject = "proj-a"
	cfg.Projects = []Project{{ID: "proj-a", Name: "Project A", Path: projectDir}}
	cfg.AllowedRoots = []string{projectDir}

	okPath, err := cfg.ResolveProjectPath("proj-a", "sub/file.go")
	if err != nil {
		t.Fatalf("expected valid subpath, got err: %v", err)
	}
	expectedRoot, _ := filepath.EvalSymlinks(projectDir)
	if okPath != filepath.Join(expectedRoot, "sub/file.go") {
		t.Fatalf("unexpected resolved path: %s", okPath)
	}

	if _, err := cfg.ResolveProjectPath("proj-a", "../../etc/passwd"); err == nil {
		t.Fatalf("expected .. escape to be rejected")
	}

	symlinkPath := filepath.Join(projectDir, "evil-link")
	if err := os.Symlink(outsideDir, symlinkPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if _, err := cfg.ResolveProjectPath("proj-a", "evil-link/secret.txt"); err == nil {
		t.Fatalf("expected symlink escape outside allowed roots to be rejected")
	}

	if err := os.Symlink(filepath.Join(outsideDir, "missing"), filepath.Join(projectDir, "dangling")); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.ResolveProjectPath("proj-a", "dangling"); err == nil {
		t.Fatal("dangling symlink")
	}
	if _, err := cfg.FindProject(filepath.Join(projectDir, "unknown")); err == nil {
		t.Fatal("unregistered project")
	}
	if _, err := cfg.ValidatePath("/etc/passwd"); err == nil {
		t.Fatalf("expected /etc/passwd to be rejected")
	}
}

func TestSaveAndLoadRoundTrip(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.json")
	cfg := DefaultConfig()
	cfg.ListenAddr = "127.0.0.1:57999"
	if err := Save(cfgPath, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.ListenAddr != "127.0.0.1:57999" || loaded.ResponseMode != DefaultResponseMode {
		t.Fatalf("unexpected loaded config: %+v", loaded)
	}
}

func TestDefaultConfigIsDepersonalized(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.PublicOrigin != "http://127.0.0.1:57100" {
		t.Fatalf("expected generic local default public_origin, got %q", cfg.PublicOrigin)
	}
	if len(cfg.Projects) != 0 || cfg.DefaultProject != "" {
		t.Fatalf("expected empty default projects, got %+v (default=%q)", cfg.Projects, cfg.DefaultProject)
	}
	if len(cfg.SSHHosts) != 0 {
		t.Fatalf("expected empty default ssh hosts, got %+v", cfg.SSHHosts)
	}
	if len(cfg.Agents) < 2 {
		t.Fatalf("expected default codex & claude providers, got %+v", cfg.Agents)
	}
}
