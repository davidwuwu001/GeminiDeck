package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// cmdHostRun 由 macOS LaunchAgent (WatchPaths) 唤醒，复用已获得 TCC 完全磁盘访问授权的
// agentmesh 签名二进制，按严格白名单执行 Makefile 构建/部署/打包/体检目标并写回日志。
func cmdHostRun(args []string) {
	fs := flag.NewFlagSet("host-run", flag.ExitOnError)
	repoRoot := fs.String("repo", "", "repository root path")
	_ = fs.Parse(args)

	root := strings.TrimSpace(*repoRoot)
	if root == "" {
		home, _ := os.UserHomeDir()
		root = filepath.Join(home, "Documents", "project", "gemini-mcp")
	}

	taskDir := filepath.Join(root, ".gemini-task")
	triggerFile := filepath.Join(taskDir, "build.trigger")
	nonceFile := filepath.Join(taskDir, "build.last-nonce")
	statusFile := filepath.Join(taskDir, "build.status")
	logFile := filepath.Join(taskDir, "build.log")
	lockDir := filepath.Join(taskDir, "build.lock")

	rawBytes, err := os.ReadFile(triggerFile)
	if err != nil {
		return
	}
	firstLine := strings.TrimSpace(strings.Split(strings.ReplaceAll(string(rawBytes), "\r", ""), "\n")[0])
	fields := strings.Fields(firstLine)
	if len(fields) != 2 {
		return
	}
	nonce, target := fields[0], fields[1]

	if prev, err := os.ReadFile(nonceFile); err == nil && strings.TrimSpace(string(prev)) == nonce {
		return
	}

	allowed := map[string]bool{
		"app":    true,
		"deploy": true,
		"all":    true,
		"dmg":    true,
		"doctor": true,
		"test":   true,
	}
	if !allowed[target] {
		_ = os.WriteFile(nonceFile, []byte(nonce+"\n"), 0o600)
		_ = os.WriteFile(statusFile, []byte(fmt.Sprintf("REJECTED %s invalid_target=%s\n", nonce, target)), 0o600)
		return
	}

	if err := os.Mkdir(lockDir, 0o700); err != nil {
		return
	}
	defer func() { _ = os.Remove(lockDir) }()

	_ = os.WriteFile(nonceFile, []byte(nonce+"\n"), 0o600)
	_ = os.WriteFile(statusFile, []byte(fmt.Sprintf("RUNNING %s %s %s\n", nonce, target, time.Now().Format("2006-01-02 15:04:05"))), 0o600)

	lf, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		_ = os.WriteFile(statusFile, []byte(fmt.Sprintf("DONE %s %s exit=1 %s\n", nonce, target, time.Now().Format("2006-01-02 15:04:05"))), 0o600)
		return
	}
	defer lf.Close()

	_, _ = fmt.Fprintf(lf, "=== START %s make %s (%s) ===\n", nonce, target, time.Now().Format("2006-01-02 15:04:05"))

	cmd := exec.Command("/usr/bin/make", target)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PATH=/opt/homebrew/bin:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin")
	cmd.Stdout = lf
	cmd.Stderr = lf

	exitCode := 0
	if runErr := cmd.Run(); runErr != nil {
		if ee, ok := runErr.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			exitCode = 1
			_, _ = fmt.Fprintf(lf, "exec error: %v\n", runErr)
		}
	}

	_, _ = fmt.Fprintf(lf, "=== EXIT_CODE: %d (%s) ===\n", exitCode, time.Now().Format("2006-01-02 15:04:05"))
	_ = os.WriteFile(statusFile, []byte(fmt.Sprintf("DONE %s %s exit=%d %s\n", nonce, target, exitCode, time.Now().Format("2006-01-02 15:04:05"))), 0o600)
}
