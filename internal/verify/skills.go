package verify

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/david0077/agentmesh/internal/config"
)

const maxSkillChars = 16000

type SkillRequest struct {
	Offset  int    `json:"offset,omitempty"`
	Action  string `json:"action"`
	Query   string `json:"query,omitempty"`
	Name    string `json:"name,omitempty"`
	Section string `json:"section,omitempty"`
}

type SkillEntry struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type SkillsService struct {
	cfg *config.Config
}

func NewSkillsService(cfg *config.Config) *SkillsService {
	return &SkillsService{cfg: cfg}
}

func (svc *SkillsService) Handle(req SkillRequest) (map[string]any, error) {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		if req.Name != "" {
			action = "read"
		} else {
			action = "index"
		}
	}
	switch action {
	case "index":
		all := svc.listSkills(req.Query)
		start := min(max(req.Offset, 0), len(all))
		entries := all[start:min(start+60, len(all))]
		return map[string]any{
			"count": len(entries), "total": len(all),
			"skills": entries,
		}, nil
	case "read":
		if strings.TrimSpace(req.Name) == "" {
			return nil, fmt.Errorf("name is required for skills_use read")
		}
		content, path, err := svc.readSkill(req.Name, req.Section)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"name":    req.Name,
			"path":    path,
			"section": req.Section,
			"content": content,
		}, nil
	default:
		return nil, fmt.Errorf("unsupported skills_use action %q", req.Action)
	}
}

func safeSkill(root, path string) bool {
	base, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	actual, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(base, actual)
	if err != nil || !filepath.IsLocal(rel) {
		return false
	}
	st, err := os.Stat(actual)
	return err == nil && st.Mode().IsRegular() && st.Size() <= 4<<20
}
func (svc *SkillsService) listSkills(query string) []SkillEntry {
	q := strings.ToLower(strings.TrimSpace(query))
	seen := make(map[string]bool)
	entries := make([]SkillEntry, 0, 64)
	for _, root := range svc.cfg.SkillsRoots {
		dirEntries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, de := range dirEntries {
			if strings.HasPrefix(de.Name(), ".") || seen[de.Name()] {
				continue
			}
			skillFile := filepath.Join(root, de.Name(), "SKILL.md")
			if !safeSkill(root, skillFile) {
				continue
			}
			if info, err := os.Stat(skillFile); err != nil || info.IsDir() {
				continue
			}
			desc := extractFrontmatterDesc(skillFile)
			if q != "" && !strings.Contains(strings.ToLower(de.Name()), q) && !strings.Contains(strings.ToLower(desc), q) {
				continue
			}
			seen[de.Name()] = true
			entries = append(entries, SkillEntry{Name: de.Name(), Description: desc})
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })

	return entries
}

func (svc *SkillsService) readSkill(name, section string) (string, string, error) {
	if strings.Contains(name, "/") || strings.Contains(name, "..") {
		return "", "", fmt.Errorf("invalid skill name %q", name)
	}
	for _, root := range svc.cfg.SkillsRoots {
		skillFile := filepath.Join(root, name, "SKILL.md")
		if !safeSkill(root, skillFile) {
			continue
		}
		raw, err := os.ReadFile(skillFile)
		if err != nil {
			continue
		}
		text := string(raw)
		if strings.TrimSpace(section) != "" {
			extracted := extractMarkdownSection(text, section)
			if extracted != "" {
				text = extracted
			}
		}
		if len(text) > maxSkillChars {
			text = text[:maxSkillChars] + "\n...[truncated; pass section to read specific heading]"
		}
		return text, skillFile, nil
	}
	return "", "", fmt.Errorf("skill %q not found", name)
}

func extractFrontmatterDesc(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	inFM := false
	for i := 0; i < 30 && scanner.Scan(); i++ {
		line := strings.TrimSpace(scanner.Text())
		if i == 0 && line == "---" {
			inFM = true
			continue
		}
		if inFM && line == "---" {
			break
		}
		if inFM && strings.HasPrefix(line, "description:") {
			desc := strings.TrimSpace(strings.TrimPrefix(line, "description:"))
			desc = strings.Trim(desc, `"'`)
			if desc == ">-" || desc == ">" || desc == "|" {
				if scanner.Scan() {
					desc = strings.TrimSpace(scanner.Text())
				}
			}
			if len(desc) > 120 {
				return desc[:120] + "..."
			}
			return desc
		}
	}
	return ""
}

func extractMarkdownSection(doc, heading string) string {
	target := strings.ToLower(strings.TrimSpace(heading))
	lines := strings.Split(doc, "\n")
	start := -1
	level := 0
	for idx, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			hashes := 0
			for hashes < len(trimmed) && trimmed[hashes] == '#' {
				hashes++
			}
			title := strings.ToLower(strings.TrimSpace(trimmed[hashes:]))
			if start < 0 && strings.Contains(title, target) {
				start = idx
				level = hashes
				continue
			}
			if start >= 0 && hashes <= level {
				return strings.Join(lines[start:idx], "\n")
			}
		}
	}
	if start >= 0 {
		return strings.Join(lines[start:], "\n")
	}
	return ""
}
