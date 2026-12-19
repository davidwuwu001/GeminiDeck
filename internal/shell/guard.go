package shell

import (
	"fmt"
	"regexp"
	"strings"
)

type safetyRule struct {
	name    string
	pattern *regexp.Regexp
}

var commandSafetyRules = []safetyRule{
	{
		name:    "destructive root/home delete",
		pattern: regexp.MustCompile(`(?i)\brm\s+(?:(?:-[a-z]*[rf][a-z]*|--recursive|--force)\s+)+(?:/(?:\*|\s|$)|~(?:/?\s|/?$)|\$HOME(?:/?\s|/?$)|\$\{HOME\}(?:/?\s|/?$))`),
	},
	{
		name:    "raw disk format or wipe",
		pattern: regexp.MustCompile(`(?i)\b(?:mkfs\.[a-z0-9]+|diskutil\s+erase(?:Disk|Volume)|dd\s+[^\n]*\bof=/dev/)`),
	},
	{
		name:    "fork bomb",
		pattern: regexp.MustCompile(`:\(\)\s*\{\s*:\s*\|\s*:\s*&\s*\}\s*;\s*:`),
	},
	{
		name:    "sensitive credential file access",
		pattern: regexp.MustCompile(`(?i)(?:auth-secret\.json|oauth-state\.json|cloudflared\.yml|\.ssh/id_(?:rsa|ed25519|ecdsa|dsa)\b|\.aws/credentials\b|\bsecurity\s+find-(?:generic|internet)-password\b)`),
	},
	{
		name:    "force push to protected branch",
		pattern: regexp.MustCompile(`(?i)\bgit\s+push\b[^\n]*(?:(?:--force(?:-with-lease)?\b|-f\b)[^\n]*\b(?:main|master)\b|\+(?:HEAD:)?(?:main|master)\b)`),
	},
}

// checkCommandSafety 在真正 exec 前做代码层硬护栏校验，阻断高危毁灭操作与敏感凭据访问。
func checkCommandSafety(command string) error {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return nil
	}
	for _, rule := range commandSafetyRules {
		if rule.pattern.MatchString(trimmed) {
			return fmt.Errorf("blocked by safety guard (%s); confirm and run manually in terminal if truly intended", rule.name)
		}
	}
	return nil
}
