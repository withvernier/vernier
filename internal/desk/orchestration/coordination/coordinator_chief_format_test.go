package coordination

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"vernier/internal/coordinator"
)

type formatExecutor func(context.Context, coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error)

func (f formatExecutor) ExecuteTurn(ctx context.Context, r coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
	return f(ctx, r)
}

const formatGood = `{"turn_summary":"готово","silent":true,"action_cards":[]}`

func TestChiefFormatRetry(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second*15)
	defer cancel()
	req := coordinator.ChiefExecRequest{ProfileID: "sample", Prompt: "original", ResumeSessionID: "previous", Timeout: time.Minute, OnEvent: func(coordinator.ParsedEvent) {}}
	calls := 0
	exec := formatExecutor(func(c context.Context, r coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		calls++
		switch calls {
		case 1:
			return coordinator.ChiefExecResult{Output: formatGood + " " + `{"private":"not for the prompt"}`, SessionID: "s1"}, nil
		case 2:
			earlier, _ := ctx.Deadline()
			end, ok := c.Deadline()
			if !ok || end.After(earlier) || r.Timeout <= 0 || r.Timeout >= req.Timeout || r.ProfileID != req.ProfileID || r.ResumeSessionID != "s1" || r.OnEvent != nil {
				t.Fatalf("invalid retry request: %+v", r)
			}
			if !strings.HasPrefix(r.Prompt, req.Prompt) || !strings.Contains(r.Prompt, "vrn-actions") || strings.Contains(r.Prompt, "private") {
				t.Fatal(r.Prompt)
			}
			return coordinator.ChiefExecResult{Output: formatGood, SessionID: "s1"}, nil
		default:
			t.Fatal("more than one retry")
			return coordinator.ChiefExecResult{}, nil
		}
	})
	final, first := executeChiefWithFormatRetry(ctx, exec, req)
	if first == nil || first.parseErr == nil || first.output.TurnSummary != "" || final.output.TurnSummary != "готово" || final.execErr != nil || final.parseErr != nil || calls != 2 {
		t.Fatalf("calls=%d first=%+v final=%+v", calls, first, final)
	}
}

func TestChiefFormatBoundaries(t *testing.T) {
	for _, tt := range []struct {
		name, raw string
		count     int
		wantErr   bool
	}{
		{"valid", formatGood, 1, false},
		{"schema", `{"turn_summary":"bad","unexpected":true}`, 1, true},
		{"malformed", "```vrn-actions\n{} {}\n```", 2, true},
		{"missing", "plain text", 2, true},
		{"cancel", "plain text", 1, true},
		{"expired", "plain text", 1, true},
		{"ephemeral", "plain text", 1, true},
		{"transport", "plain text", 1, true},
		{"cancel-retry", "plain text", 2, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			req := coordinator.ChiefExecRequest{Timeout: time.Minute, Ephemeral: tt.name == "ephemeral"}
			if tt.name == "expired" {
				req.Timeout = time.Nanosecond
			}
			calls := 0
			exec := formatExecutor(func(_ context.Context, _ coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
				calls++
				if tt.name == "transport" {
					return coordinator.ChiefExecResult{}, errors.New("runner unavailable")
				}
				if tt.name == "cancel" || tt.name == "cancel-retry" && calls == 2 {
					cancel()
					return coordinator.ChiefExecResult{Output: formatGood}, nil
				}
				return coordinator.ChiefExecResult{Output: tt.raw}, nil
			})
			final, first := executeChiefWithFormatRetry(ctx, exec, req)
			if calls != tt.count || (first != nil) != (calls == 2) || (final.parseErr != nil || final.execErr != nil) != tt.wantErr {
				t.Fatalf("calls=%d first=%+v final=%+v", calls, first, final)
			}
			if tt.wantErr && (len(final.output.ActionCards) != 0 || final.output.TurnSummary != "") {
				t.Fatal("failed attempt leaked into output")
			}
		})
	}
}
