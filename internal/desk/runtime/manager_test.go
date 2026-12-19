package runtime

import (
	"fmt"
	"testing"
)

func TestManagerTrimsFinishedHistoryAndKeepsActiveSessions(t *testing.T) {
	mgr := NewManager()
	defer mgr.cancel()
	// Verify finished session window cap (64) while preserving active running sessions.
	mgr.mu.Lock()
	mgr.sessions["active-keep"] = &runnerProcess{session: RunnerSession{ID: "active-keep", Status: StatusRunning}, logBuf: NewLogBuffer(64)}
	mgr.order = append(mgr.order, "active-keep")
	for i := range 70 {
		id := fmt.Sprintf("fin-%02d", i)
		mgr.sessions[id] = &runnerProcess{session: RunnerSession{ID: id, Status: StatusExited}, logBuf: NewLogBuffer(64)}
		mgr.order = append(mgr.order, id)
	}
	mgr.trimFinishedLocked()
	_, activeKept := mgr.sessions["active-keep"]
	finishedLeft := 0
	for _, rp := range mgr.sessions {
		if rp.isFinished() {
			finishedLeft++
		}
	}
	_, newestKept := mgr.sessions["fin-69"]
	_, oldestDropped := mgr.sessions["fin-00"]
	mgr.mu.Unlock()
	if !activeKept || finishedLeft != maxFinishedSessions || !newestKept || oldestDropped {
		t.Fatalf("cap invariant failed: active=%v finished=%d newest=%v oldestDropped=%v", activeKept, finishedLeft, newestKept, !oldestDropped)
	}
}
