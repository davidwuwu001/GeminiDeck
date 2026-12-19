package agent

import "strings"

// ErrorDetail 提供给主控 Agent（如 Gemini）的结构化错误分类与下一步恢复建议，
// 避免主控只能靠猜纯文本错误信息而盲目重试或错误放弃。
type ErrorDetail struct {
	Code            string `json:"error_code"`
	Retryable       bool   `json:"retryable"`
	SuggestedAction string `json:"suggested_action"`
}

func classifyRunError(status, errText, agentID string) *ErrorDetail {
	lower := strings.ToLower(strings.TrimSpace(errText))
	otherAgent := "claude"
	if strings.EqualFold(agentID, "claude") {
		otherAgent = "codex"
	}

	switch status {
	case "skipped":
		return &ErrorDetail{
			Code:            "dependency_skipped",
			Retryable:       false,
			SuggestedAction: "inspect the failed upstream dependency first before re-running this task",
		}
	case "cancelled":
		return &ErrorDetail{
			Code:            "cancelled",
			Retryable:       true,
			SuggestedAction: "check workspace state (git_status/diff) before starting a fresh task",
		}
	case "timed_out":
		return &ErrorDetail{
			Code:            "timeout",
			Retryable:       true,
			SuggestedAction: "split the task into smaller steps, raise timeout_secs, or check workspace state before retrying",
		}
	}

	if lower == "" {
		return nil
	}

	switch {
	case strings.Contains(lower, "429") ||
		strings.Contains(lower, "rate limit") ||
		strings.Contains(lower, "quota") ||
		strings.Contains(lower, "usage limit") ||
		strings.Contains(lower, "too many requests"):
		return &ErrorDetail{
			Code:            "quota_exceeded",
			Retryable:       false,
			SuggestedAction: "switch to agent '" + otherAgent + "' or wait for the rate-limit window to reset",
		}
	case strings.Contains(lower, "403") ||
		strings.Contains(lower, "model configuration rejected") ||
		strings.Contains(lower, "unsupported model") ||
		strings.Contains(lower, "model not found"):
		return &ErrorDetail{
			Code:            "model_rejected",
			Retryable:       false,
			SuggestedAction: "omit model to use the default, pick an allowed model, or switch to agent '" + otherAgent + "'",
		}
	case strings.Contains(lower, "approval_unavailable") || strings.Contains(lower, "no local hud/app subscriber"):
		return &ErrorDetail{
			Code:            "approval_unavailable",
			Retryable:       true,
			SuggestedAction: "open the local AgentMesh macOS App to approve interactive permissions, or re-run in read-only mode",
		}
	case strings.Contains(lower, "approval_timed_out") || strings.Contains(lower, "permission timed out"):
		return &ErrorDetail{
			Code:            "approval_timed_out",
			Retryable:       true,
			SuggestedAction: "confirm with the user in the local AgentMesh App and retry the task",
		}
	case strings.Contains(lower, "permission") && (strings.Contains(lower, "denied") || strings.Contains(lower, "rejected") || strings.Contains(lower, "cancelled")):
		return &ErrorDetail{
			Code:            "permission_denied",
			Retryable:       false,
			SuggestedAction: "confirm the requested operation with the user or re-scope to read-only inspection",
		}
	case strings.Contains(lower, "acp stalled") || strings.Contains(lower, "no acp output"):
		return &ErrorDetail{
			Code:            "agent_stalled",
			Retryable:       true,
			SuggestedAction: "inspect workspace state and retry, or pass engine:'cli' if ACP remains unresponsive",
		}
	case strings.Contains(lower, "verify_cmd failed"):
		return &ErrorDetail{
			Code:            "verify_failed",
			Retryable:       true,
			SuggestedAction: "inspect verify.output and changed_files, then use agent_manage(action:'resume') or dispatch a targeted fix",
		}
	case strings.Contains(lower, "spawn acp") || strings.Contains(lower, "acp initialize") || strings.Contains(lower, "acp process exited"):
		return &ErrorDetail{
			Code:            "acp_unavailable",
			Retryable:       true,
			SuggestedAction: "retry once or pass engine:'cli' / switch to agent '" + otherAgent + "'",
		}
	case strings.Contains(lower, "worktree") || strings.Contains(lower, "conflict"):
		return &ErrorDetail{
			Code:            "worktree_conflict",
			Retryable:       false,
			SuggestedAction: "inspect git_status/diff and resolve conflicts before merging or cleaning up the worktree",
		}
	default:
		return &ErrorDetail{
			Code:            "agent_error",
			Retryable:       true,
			SuggestedAction: "inspect error and agent_manage(action:'log') before retrying or switching to '" + otherAgent + "'",
		}
	}
}

// isModelFallbackEligible 判断错误是否属于模型不可用/被拒或额度限流，适合自动切换到备用模型或兜底 Agent。
func isModelFallbackEligible(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	for _, kw := range []string{
		"model configuration rejected",
		"unsupported model",
		"model not found",
		"invalid model",
		"unknown model",
		"does not exist",
		"403",
		"429",
		"rate limit",
		"quota",
		"usage limit",
		"too many requests",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

