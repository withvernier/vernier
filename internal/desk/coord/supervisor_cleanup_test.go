package coord

import (
	"testing"
	"time"

	"vernier/internal/coordinator"
)

func TestFastFailureExcludesTimeoutStopAndLongRuns(t *testing.T) {
	start := time.Now()
	res := coordinator.RunResult{ExitCode: 1, StartedAt: start, EndedAt: start.Add(time.Second)}
	if !IsFastFailedDispatch(res, coordinator.DispatchFailed, false, time.Second) {
		t.Fatal("failed run at boundary not recognized")
	}
	if IsFastFailedDispatch(res, coordinator.DispatchFailed, true, time.Second) || IsFastFailedDispatch(res, coordinator.DispatchFailed, false, time.Millisecond) {
		t.Fatal("timeout or long run marked as fast failure")
	}
	res.Stopped = true
	if IsFastFailedDispatch(res, coordinator.DispatchFailed, false, 0) {
		t.Fatal("stopped run marked as fast failure")
	}
}
