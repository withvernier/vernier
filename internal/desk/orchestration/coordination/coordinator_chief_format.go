package coordination

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"vernier/internal/coordinator"
)

// Only the final, validated attempt may reach PersistActionCards. Keep the
// failed attempt separate for telemetry without duplicating session usage.
type chiefFormatAttempt struct {
	result   coordinator.ChiefExecResult
	started  time.Time
	execErr  error
	output   coordinator.ChiefTurnOutput
	parseErr error
}

func executeChiefAttempt(ctx context.Context, exec coordinator.ChiefExecutor, req coordinator.ChiefExecRequest) chiefFormatAttempt {
	a := chiefFormatAttempt{started: time.Now()}
	if a.execErr = ctx.Err(); a.execErr == nil {
		a.result, a.execErr = exec.ExecuteTurn(ctx, req)
	}
	if err := ctx.Err(); err != nil && a.execErr == nil {
		a.execErr = err
	}
	if ctx.Err() == context.DeadlineExceeded {
		a.result.TimedOut = true
	}
	if a.execErr == nil {
		a.output, a.parseErr = coordinator.ParseChiefTurnOutput(a.result.Output)
		if a.parseErr != nil && strings.HasPrefix(a.parseErr.Error(), "invalid vrn-actions JSON:") {
			slog.Warn(fmt.Sprintf("chief vrn-actions parse error: %v (%s)", a.parseErr, coordinator.DiagnoseChiefOutputFormat(a.result.Output)))
		}
	}
	return a
}

// The parser exposes framing errors as text. Never retry a schema, card,
// policy or transport failure as a formatting problem.
func (a chiefFormatAttempt) retryable() bool {
	if a.execErr != nil || a.parseErr == nil || a.result.TimedOut || a.result.ResumeFailed {
		return false
	}
	msg := a.parseErr.Error()
	return strings.HasPrefix(msg, "invalid vrn-actions JSON:") ||
		msg == "missing ```vrn-actions JSON block in chief output" || msg == "empty chief output"
}

const chiefFormatReminder = "\n\nOutput format correction: Return exactly one raw JSON object matching the vrn-actions schema. No Markdown fences, commentary, comments, or second object. Use the same input snapshot. Do not execute actions."

// A format correction consumes only the time left in this turn. Do not feed
// the rejected response back into the prompt or append another live stream
// to the partial summary already shown. FinishTurn supplies the final summary.
func executeChiefWithFormatRetry(ctx context.Context, exec coordinator.ChiefExecutor, req coordinator.ChiefExecRequest) (final chiefFormatAttempt, first *chiefFormatAttempt) {
	a := executeChiefAttempt(ctx, exec, req)
	if !a.retryable() || req.Ephemeral || ctx.Err() != nil {
		return a, nil
	}
	deadline := a.started.Add(req.Timeout)
	if parent, ok := ctx.Deadline(); ok && parent.Before(deadline) {
		deadline = parent
	}
	req.Timeout = time.Until(deadline)
	if req.Timeout <= 0 {
		return a, nil
	}
	retryCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	req.Prompt += chiefFormatReminder
	req.OnEvent = nil
	if a.result.SessionID != "" {
		req.ResumeSessionID = a.result.SessionID
	}
	b := executeChiefAttempt(retryCtx, exec, req)
	return b, &a
}
