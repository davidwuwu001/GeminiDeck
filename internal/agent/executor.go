package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/david0077/agentmesh/internal/config"
)

func (mgr *Manager) executeRun(ctx context.Context, rec *RunRecord, provider config.AgentProvider, spec TaskSpec) {
	defer rec.cancelFn()
	defer func() {
		rec.mu.Lock()
		rec.FinishedAt = time.Now()
		if rec.logFile != nil {
			_ = rec.logFile.Close()
			rec.logFile = nil
		}
		status := rec.Status
		rec.mu.Unlock()
		mgr.persistRun(rec)
		close(rec.doneCh)
		mgr.broadcast(HUDUpdate{
			Type:   "run_finished",
			RunID:  rec.ID,
			Agent:  rec.Agent,
			Status: status,
			TS:     time.Now().UnixMilli(),
		})
	}()

	queueStart := time.Now()
	select {
	case mgr.sem <- struct{}{}:
		defer func() { <-mgr.sem }()
	case <-ctx.Done():
		rec.mu.Lock()
		rec.Status = "cancelled"
		rec.Error = ctx.Err().Error()
		rec.mu.Unlock()
		return
	}

	rec.mu.Lock()
	rec.Status = "running"
	rec.Timings.QueueMS = time.Since(queueStart).Milliseconds()
	forceCLI := rec.forceCLIResume
	rec.mu.Unlock()

	// 基线在任务 goroutine 内捕获，不阻塞派发；失败不阻止任务，但完成态会标记不确定。
	base, baseErr := captureBaseline(ctx, mgr.cfg, rec.Cwd)
	if baseErr != nil {
		base = nil
		mgr.appendEvent(rec, "system", "baseline unavailable: "+baseErr.Error())
	} else {
		defer base.Close()
	}

	sink := func(kind, text string) {
		mgr.appendEvent(rec, kind, text)
	}

	engine := strings.ToLower(strings.TrimSpace(spec.Engine))
	if engine == "" {
		engine = strings.ToLower(strings.TrimSpace(provider.Engine))
	}
	if engine == "" {
		engine = "acp"
	}

	var runErr error
	provider, runErr = mgr.executeWithModelFallback(ctx, rec, provider, spec, sink, engine, forceCLI)

	if runErr == nil && strings.TrimSpace(spec.VerifyCmd) != "" {
		maxRetries := spec.MaxRetries
		if maxRetries < 0 {
			maxRetries = 0
		}
		if maxRetries > maxVerifyRetries {
			maxRetries = maxVerifyRetries
		}
		verifyCmd := strings.TrimSpace(spec.VerifyCmd)
		var totalVerifyMS int64
		var lastVerify *VerifyResult
		for attempt := 1; attempt <= maxRetries+1; attempt++ {
			mgr.appendEvent(rec, "system", fmt.Sprintf("verify[%d]: %s", attempt, verifyCmd))
			vres := runVerifyCommand(ctx, mgr.cfg, rec.Cwd, verifyCmd)
			vres.Attempts = attempt
			totalVerifyMS += vres.DurationMS
			lastVerify = vres
			if vres.Passed {
				mgr.appendEvent(rec, "system", fmt.Sprintf("verify[%d] passed in %dms", attempt, vres.DurationMS))
				break
			}
			mgr.appendEvent(rec, "system", fmt.Sprintf("verify[%d] failed (exit=%d)", attempt, vres.ExitCode))
			if attempt <= maxRetries && ctx.Err() == nil {
				retryPrompt := buildRetryPrompt(verifyCmd, vres, attempt)
				rec.mu.Lock()
				engUsed := rec.EngineUsed
				rec.mu.Unlock()
				var fixErr error
				if engUsed == "acp" {
					fixErr = mgr.executeViaACP(ctx, rec, provider, sink, retryPrompt)
				} else {
					fixErr = mgr.executeViaCLI(ctx, rec, provider, sink, retryPrompt)
				}
				if fixErr != nil {
					runErr = fmt.Errorf("auto-retry %d failed: %w", attempt, fixErr)
					break
				}
			}
		}
		rec.mu.Lock()
		rec.VerifyResult = lastVerify
		rec.Timings.VerifyMS = totalVerifyMS
		rec.mu.Unlock()
		if runErr == nil && lastVerify != nil && !lastVerify.Passed {
			runErr = fmt.Errorf("verify_cmd failed (exit %d) after %d attempt(s)", lastVerify.ExitCode, lastVerify.Attempts)
		}
	}

	diffStart := time.Now()
	var stats []FileStat
	var diffText string
	if base != nil {
		var collected []FileStat
		var status string
		collected, status, baseErr = collectRunChanges(context.Background(), mgr.cfg, rec.Cwd, base)
		stats = collected
		diffText = status
	} else {
		stats, diffText = collectGitChanges(context.Background(), mgr.cfg, rec.Cwd)
		diffText = "uncertain: baseline unavailable\n" + diffText
	}
	rec.mu.Lock()
	rec.Timings.DiffMS = time.Since(diffStart).Milliseconds()
	rec.ChangedFiles = stats
	rec.diffCache = diffText
	if strings.HasPrefix(diffText, "uncertain:") {
		rec.ChangeScope = "uncertain"
	} else if len(stats) > 0 {
		rec.ChangeScope = "workspace"
	} else {
		rec.ChangeScope = "none"
	}
	rec.ChangeWarning = firstStatusLine(diffText)
	if runErr == nil && ctx.Err() != nil {
		runErr = ctx.Err()
	}
	if runErr != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			rec.Status = "cancelled"
		} else if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			rec.Status = "timed_out"
		} else {
			rec.Status = "failed"
		}
		errMsg := runErr.Error()
		if rec.lastPermissionIssue != "" && !strings.Contains(errMsg, "approval_") && !strings.Contains(errMsg, "permission") {
			errMsg = errMsg + " (" + rec.lastPermissionIssue + ")"
		}
		rec.Error = errMsg
	} else {
		rec.Status = "completed"
	}
	rec.mu.Unlock()
}

func isACPProcessDeadErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "acp process exited") || strings.Contains(msg, "acp process closed")
}

func (mgr *Manager) executeViaACP(ctx context.Context, rec *RunRecord, provider config.AgentProvider, sink EventSink, promptOverride string) error {
	acqStart := time.Now()
	proc, release, err := mgr.pool.Acquire(provider)
	if err != nil {
		return err
	}
	defer func() {
		if release != nil {
			release()
		}
	}()
	acqMS := time.Since(acqStart).Milliseconds()
	rec.mu.Lock()
	if rec.process != nil && rec.process != proc {
		rec.mu.Unlock()
		return errors.New("ACP process changed")
	}
	hadProcess := rec.process != nil
	rec.process = proc
	sessionID := rec.SessionID
	cwd := rec.Cwd
	model := rec.Model
	mode := rec.Mode
	instruction := rec.Instruction
	if promptOverride != "" {
		instruction = promptOverride
	}
	rec.mu.Unlock()

	setup, finish := context.WithTimeout(ctx, 30*time.Second)
	defer finish()
	if sessionID == "" {
		newSID, err := proc.NewSession(setup, cwd)
		if err != nil && !hadProcess && isACPProcessDeadErr(err) && ctx.Err() == nil {
			// 尚未发送任何 prompt，若常驻进程刚崩溃则安全重建一次并重试 session/new。
			mgr.pool.Invalidate(provider.ID, proc)
			release()
			release = nil
			retryProc, retryRelease, retryErr := mgr.pool.Acquire(provider)
			if retryErr != nil {
				return retryErr
			}
			proc = retryProc
			release = retryRelease
			rec.mu.Lock()
			rec.process = proc
			rec.mu.Unlock()
			newSID, err = proc.NewSession(setup, cwd)
		}
		if err != nil {
			return fmt.Errorf("acp session/new %s: %w", provider.ID, err)
		}
		sessionID = newSID
		rec.mu.Lock()
		rec.SessionID = sessionID
		rec.mu.Unlock()
	}
	if model != "" {
		if err := proc.SetConfigOption(setup, sessionID, "model", model); err != nil {
			return fmt.Errorf("model configuration rejected: %w", err)
		}
	}
	if mode != "" {
		if err := proc.SetConfigOption(setup, sessionID, "mode", mode); err != nil {
			return fmt.Errorf("mode configuration rejected: %w", err)
		}
	}

	promptStart := time.Now()
	turn, cancel := context.WithCancel(ctx)
	defer cancel()
	activityCh := make(chan struct{}, 1)
	var once sync.Once
	var ttftMS int64
	proc.SetSink(sessionID, func(kind, text string) {
		select {
		case activityCh <- struct{}{}:
		default:
		}
		if kind != "system" {
			once.Do(func() {
				ttftMS = time.Since(promptStart).Milliseconds()
			})
		}
		sink(kind, text)
	})
	defer proc.SetSink(sessionID, nil)

	idleTimeout := mgr.acpIdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = defaultACPIdleTimout
	}
	stalled := make(chan struct{}, 1)
	go func() {
		timer := time.NewTimer(idleTimeout)
		defer timer.Stop()
		for {
			select {
			case <-activityCh:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(idleTimeout)
			case <-turn.Done():
				return
			case <-timer.C:
				select {
				case stalled <- struct{}{}:
				default:
				}
				cancel()
				return
			}
		}
	}()

	stop, err := proc.Prompt(turn, sessionID, instruction)
	execMS := time.Since(promptStart).Milliseconds()
	rec.mu.Lock()
	rec.Timings.ACPAcquireMS += acqMS
	if rec.Timings.TTFTMS == 0 && ttftMS > 0 {
		rec.Timings.TTFTMS = ttftMS
	}
	rec.Timings.ExecMS += execMS
	rec.mu.Unlock()
	if turn.Err() != nil {
		proc.Cancel(sessionID)
		if ctx.Err() == nil {
			select {
			case <-stalled:
				return fmt.Errorf("ACP stalled: no activity for %s; cancelled, verify provider and workspace before retry", idleTimeout)
			default:
				return fmt.Errorf("no ACP output within %s; cancelled, verify provider and workspace before retry", idleTimeout)
			}
		}
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("prompt failed (not replayed): %w", err)
	}
	if stop != "end_turn" {
		return fmt.Errorf("ACP stopped: %s", stop)
	}
	return nil
}

func (mgr *Manager) executeViaCLI(ctx context.Context, rec *RunRecord, provider config.AgentProvider, sink EventSink, promptOverride string) error {
	rec.mu.Lock()
	sid := rec.SessionID
	cwd := rec.Cwd
	model := rec.Model
	mode := rec.Mode
	instruction := rec.Instruction
	if promptOverride != "" {
		instruction = promptOverride
	}
	rec.mu.Unlock()

	newSID, _, err := runNativeCLI(ctx, mgr.cfg, provider, cwd, instruction, sid, model, mode, sink)
	if newSID != "" {
		rec.mu.Lock()
		rec.SessionID = newSID
		rec.mu.Unlock()
	}
	return err
}
