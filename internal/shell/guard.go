package shell

import (
	"fmt"
	"regexp"
	"strings"
)

type safetyRule struct {
	id          string
	name        string
	title       string
	description string
	examples    string
	pattern     *regexp.Regexp
}

// RedlineDescriptor 描述不可被白名单覆盖的底层硬红线，供 macOS App 只读展示。
type RedlineDescriptor struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Examples    string `json:"examples"`
}

var commandSafetyRules = []safetyRule{
	{
		id:          "destructive_delete",
		name:        "destructive root/home delete",
		title:       "毁灭性删根目录 / 家目录",
		description: "拦截对系统根目录 / 或用户家目录 ~ / $HOME 的递归强制删除",
		examples:    "rm -rf / · rm -rf ~ · rm -rf $HOME",
		pattern:     regexp.MustCompile(`(?i)\brm\s+(?:(?:-[a-z]*[rf][a-z]*|--recursive|--force)\s+)+(?:/(?:\*|\s|$)|~(?:/?\s|/?$)|\$HOME(?:/?\s|/?$)|\$\{HOME\}(?:/?\s|/?$))`),
	},
	{
		id:          "disk_wipe",
		name:        "raw disk format or wipe",
		title:       "底层磁盘格式化或覆写",
		description: "拦截磁盘擦除、文件系统格式化与直接向 /dev/ 块设备写入",
		examples:    "diskutil eraseDisk · mkfs.* · dd of=/dev/*",
		pattern:     regexp.MustCompile(`(?i)\b(?:mkfs\.[a-z0-9]+|diskutil\s+erase(?:Disk|Volume)|dd\s+[^\n]*\bof=/dev/)`),
	},
	{
		id:          "fork_bomb",
		name:        "fork bomb",
		title:       "Fork 炸弹",
		description: "拦截会导致系统进程耗尽死机的经典 Shell Fork 炸弹",
		examples:    ":(){ :|:& };:",
		pattern:     regexp.MustCompile(`:\(\)\s*\{\s*:\s*\|\s*:\s*&\s*\}\s*;\s*:`),
	},
	{
		id:          "sensitive_credentials",
		name:        "sensitive credential file access",
		title:       "读取敏感凭据与私钥",
		description: "拦截访问 OAuth 密钥、SSH 私钥、AWS 凭据与 macOS Keychain 密码",
		examples:    "auth-secret.json · ~/.ssh/id_ed25519 · security find-*-password",
		pattern:     regexp.MustCompile(`(?i)(?:auth-secret\.json|oauth-state\.json|cloudflared\.yml|\.ssh/id_(?:rsa|ed25519|ecdsa|dsa)\b|\.aws/credentials\b|\bsecurity\s+find-(?:generic|internet)-password\b)`),
	},
	{
		id:          "force_push_main",
		name:        "force push to protected branch",
		title:       "强推受保护主分支",
		description: "拦截向 main 或 master 分支执行 --force / -f / +ref 强推",
		examples:    "git push -f origin main · git push --force origin master",
		pattern:     regexp.MustCompile(`(?i)\bgit\s+push\b[^\n]*(?:(?:--force(?:-with-lease)?\b|-f\b)[^\n]*\b(?:main|master)\b|\+(?:HEAD:)?(?:main|master)\b)`),
	},
}

// RedlinesCatalog 返回所有底层硬红线清单供界面只读展示。
func RedlinesCatalog() []RedlineDescriptor {
	out := make([]RedlineDescriptor, 0, len(commandSafetyRules))
	for _, r := range commandSafetyRules {
		out = append(out, RedlineDescriptor{
			ID:          r.id,
			Title:       r.title,
			Description: r.description,
			Examples:    r.examples,
		})
	}
	return out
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
