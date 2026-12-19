package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/david0077/agentmesh/internal/config"
)

func runNativeCLI(
	ctx context.Context,
	cfg *config.Config,
	provider config.AgentProvider,
	cwd string,
	instruction string,
	sessionID string,
	model string,
	mode string,
	sink EventSink,
) (string, string, error) {
	switch strings.ToLower(provider.ID) {
	case "codex":
		return runCodexCLI(ctx, cfg, provider, cwd, instruction, sessionID, model, mode, sink)
	case "claude", "claude-code":
		return runClaudeCLI(ctx, cfg, provider, cwd, instruction, sessionID, model, mode, sink)
	default:
		return "", "", fmt.Errorf("native CLI fallback unsupported for agent %q", provider.ID)
	}
}

func configureCLIProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if err == syscall.ESRCH {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second
}

func formatStderrTail(ring *stderrRing, maxChars int) string {
	if ring == nil {
		return ""
	}
	s := strings.TrimSpace(string(ring.Bytes()))
	if s == "" {
		return ""
	}
	s = strings.Join(strings.Fields(s), " ")
	if maxChars > 0 && len(s) > maxChars {
		s = "..." + s[len(s)-maxChars:]
	}
	return s
}

func runCodexCLI(
	ctx context.Context,
	cfg *config.Config,
	provider config.AgentProvider,
	cwd, instruction, sessionID, model, mode string,
	sink EventSink,
) (string, string, error) {
	args := []string{"exec"}
	if sessionID != "" {
		args = append(args, "resume", sessionID)
	}
	args = append(args, "--json")
	if model != "" {
		args = append(args, "-m", model)
	}
	if mode == "read-only" {
		args = append(args, "-s", "read-only")
	}
	args = append(args, "--", instruction)

	cmd := exec.CommandContext(ctx, provider.CLICommand, args...)
	cmd.Dir = cwd
	cmd.Env = cfg.SubprocessEnv()
	configureCLIProcessGroup(cmd)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", "", err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return "", "", err
	}
	if err := cmd.Start(); err != nil {
		return "", "", err
	}

	stderrBuf := &stderrRing{}
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(stderrBuf, stderrPipe)
	}()

	var reply strings.Builder
	observedSession := sessionID
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev map[string]any
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		if tid, ok := ev["thread_id"].(string); ok && tid != "" {
			observedSession = tid
		}
		if item, ok := ev["item"].(map[string]any); ok {
			if item["type"] == "agent_message" {
				if text, ok := item["text"].(string); ok && text != "" {
					reply.WriteString(text)
					if sink != nil {
						sink("message", text)
					}
				}
			}
		}
	}
	if scanner.Err() != nil {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		_ = cmd.Wait()
		<-stderrDone
		return observedSession, "", scanner.Err()
	}
	waitErr := cmd.Wait()
	<-stderrDone
	if waitErr != nil {
		if tail := formatStderrTail(stderrBuf, 600); tail != "" {
			return observedSession, reply.String(), fmt.Errorf("codex cli failed: %w (stderr: %s)", waitErr, tail)
		}
		return observedSession, reply.String(), fmt.Errorf("codex cli failed: %w", waitErr)
	}
	return observedSession, strings.TrimSpace(reply.String()), nil
}

func runClaudeCLI(
	ctx context.Context,
	cfg *config.Config,
	provider config.AgentProvider,
	cwd, instruction, sessionID, model, mode string,
	sink EventSink,
) (string, string, error) {
	args := []string{"-p", "--verbose", "--output-format", "stream-json"}
	if sessionID != "" {
		args = append(args, "--resume", sessionID)
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	if mode != "" {
		args = append(args, "--permission-mode", mode)
	}
	args = append(args, "--", instruction)

	cmd := exec.CommandContext(ctx, provider.CLICommand, args...)
	cmd.Dir = cwd
	cmd.Env = cfg.SubprocessEnv()
	configureCLIProcessGroup(cmd)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", "", err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return "", "", err
	}
	if err := cmd.Start(); err != nil {
		return "", "", err
	}

	stderrBuf := &stderrRing{}
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(stderrBuf, stderrPipe)
	}()

	var reply strings.Builder
	observedSession := sessionID
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev map[string]any
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		if sid, ok := ev["session_id"].(string); ok && sid != "" {
			observedSession = sid
		}
		if ev["type"] == "result" {
			if resText, ok := ev["result"].(string); ok && resText != "" {
				reply.Reset()
				reply.WriteString(resText)
				if sink != nil {
					sink("message", resText)
				}
			}
		}
	}
	if scanner.Err() != nil {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		_ = cmd.Wait()
		<-stderrDone
		return observedSession, "", scanner.Err()
	}
	waitErr := cmd.Wait()
	<-stderrDone
	if waitErr != nil {
		if tail := formatStderrTail(stderrBuf, 600); tail != "" {
			return observedSession, reply.String(), fmt.Errorf("claude cli failed: %w (stderr: %s)", waitErr, tail)
		}
		return observedSession, reply.String(), fmt.Errorf("claude cli failed: %w", waitErr)
	}
	return observedSession, strings.TrimSpace(reply.String()), nil
}
