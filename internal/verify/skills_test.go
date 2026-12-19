package verify

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/david0077/agentmesh/internal/config"
)

func TestSkillsIndexReadSectionAndSecurity(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	writeSkill := func(dir, name, content string) {
		t.Helper()
		skillDir := filepath.Join(dir, name)
		if err := os.MkdirAll(skillDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	writeSkill(root, "alpha-tool", "---\nname: alpha-tool\ndescription: \"Fast browser verifier\"\n---\n# Alpha\nIntro\n## Usage\nRun alpha\n### Flags\n--fast\n## Troubleshooting\nCheck logs\n")
	writeSkill(root, "beta-guide", "---\nname: beta-guide\ndescription: >-\n  Folded summary for deployment\n---\n# Beta\nBody text\n")
	writeSkill(root, ".hidden-skill", "---\ndescription: hidden\n---\nsecret\n")
	writeSkill(outside, "escaped", "---\ndescription: outside\n---\nsecret\n")
	if err := os.Symlink(filepath.Join(outside, "escaped"), filepath.Join(root, "symlink-escape")); err != nil {
		t.Fatal(err)
	}

	svc := NewSkillsService(&config.Config{SkillsRoots: []string{root}})

	// Default action without Name -> index; hidden & symlink-escape excluded
	idxRes, err := svc.Handle(SkillRequest{})
	if err != nil {
		t.Fatalf("index failed: %v", err)
	}
	if idxRes["total"] != 2 || idxRes["count"] != 2 {
		t.Fatalf("unexpected index counts: %+v", idxRes)
	}
	entries := idxRes["skills"].([]SkillEntry)
	if entries[0].Name != "alpha-tool" || entries[0].Description != "Fast browser verifier" {
		t.Fatalf("unexpected first entry: %+v", entries[0])
	}
	if entries[1].Name != "beta-guide" || entries[1].Description != "Folded summary for deployment" {
		t.Fatalf("unexpected second entry: %+v", entries[1])
	}

	// Query filter + offset
	qRes, err := svc.Handle(SkillRequest{Action: "index", Query: "deploy"})
	if err != nil {
		t.Fatalf("query index failed: %v", err)
	}
	if qRes["total"] != 1 {
		t.Fatalf("expected 1 match for deploy, got %+v", qRes)
	}
	offRes, err := svc.Handle(SkillRequest{Action: "index", Offset: 1})
	if err != nil {
		t.Fatalf("offset index failed: %v", err)
	}
	if offRes["count"] != 1 || offRes["total"] != 2 {
		t.Fatalf("unexpected offset result: %+v", offRes)
	}

	// Section extraction stops at same-level heading and includes subheadings
	secRes, err := svc.Handle(SkillRequest{Name: "alpha-tool", Section: "usage"})
	if err != nil {
		t.Fatalf("section read failed: %v", err)
	}
	content := secRes["content"].(string)
	if !strings.Contains(content, "Run alpha") || !strings.Contains(content, "--fast") {
		t.Fatalf("expected Usage and subheading content, got %q", content)
	}
	if strings.Contains(content, "Troubleshooting") {
		t.Fatalf("section should stop before next ## heading, got %q", content)
	}

	// Path traversal and symlink escape rejected
	if _, err := svc.Handle(SkillRequest{Action: "read", Name: "../escaped"}); err == nil {
		t.Fatal("expected traversal error")
	}
	if _, err := svc.Handle(SkillRequest{Action: "read", Name: "symlink-escape"}); err == nil {
		t.Fatal("expected symlink escape to be rejected")
	}
	if _, err := svc.Handle(SkillRequest{Action: "read"}); err == nil {
		t.Fatal("expected missing name error")
	}
	if _, err := svc.Handle(SkillRequest{Action: "unknown"}); err == nil {
		t.Fatal("expected unsupported action error")
	}
}
