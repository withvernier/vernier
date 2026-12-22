package coordination_test

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/dbgen/crashdb"
	"vernier/internal/desk/orchestration/coordination"
)

func int64Set(ids ...int64) map[int64]struct{} {
	out := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		out[id] = struct{}{}
	}
	return out
}

func TestChiefIntakeWatermarkOutOfOrder(t *testing.T) {
	// Job 1 is still in-flight (minPendingID=1), Job 2 completed and was synthesized.
	wm1, rem1 := coordination.ComputeSafeIntakeWatermark(0, []int64{2}, nil, 1)
	if wm1 != 0 {
		t.Fatalf("step 1 watermark = %d, want 0", wm1)
	}
	if !maps.Equal(rem1, int64Set(2)) {
		t.Fatalf("step 1 remaining = %v, want {2}", rem1)
	}

	// Job 1 now completes and is synthesized; no in-flight jobs remain.
	origAbove := maps.Clone(rem1)
	wm2, rem2 := coordination.ComputeSafeIntakeWatermark(wm1, []int64{1}, rem1, 0)
	if wm2 != 2 {
		t.Fatalf("step 2 watermark = %d, want 2", wm2)
	}
	if len(rem2) != 0 {
		t.Fatalf("step 2 remaining = %v, want empty", rem2)
	}
	if !maps.Equal(rem1, origAbove) {
		t.Fatalf("ComputeSafeIntakeWatermark mutated input synthesizedAbove: got %v want %v", rem1, origAbove)
	}
}

func TestChiefIntakeWatermarkMultipleHoles(t *testing.T) {
	// 1 in-flight, 2 done, 3 in-flight, 4 done.
	wm1, rem1 := coordination.ComputeSafeIntakeWatermark(0, []int64{2, 4}, nil, 1)
	if wm1 != 0 || !maps.Equal(rem1, int64Set(2, 4)) {
		t.Fatalf("step 1 got (%d, %v), want (0, {2,4})", wm1, rem1)
	}

	// 1 completes while 3 is still in-flight -> watermark advances to 2, keeping {4}.
	wm2, rem2 := coordination.ComputeSafeIntakeWatermark(wm1, []int64{1}, rem1, 3)
	if wm2 != 2 || !maps.Equal(rem2, int64Set(4)) {
		t.Fatalf("step 2 got (%d, %v), want (2, {4})", wm2, rem2)
	}

	// 3 completes with nothing pending -> watermark advances to 4 and remaining clears.
	wm3, rem3 := coordination.ComputeSafeIntakeWatermark(wm2, []int64{3}, rem2, 0)
	if wm3 != 4 || len(rem3) != 0 {
		t.Fatalf("step 3 got (%d, %v), want (4, {})", wm3, rem3)
	}
}

func TestChiefIntakeWatermarkRestartRecovery(t *testing.T) {
	// Before restart: job 1 in-flight, job 2 synthesized -> persisted watermark stays 0.
	persistedWM, _ := coordination.ComputeSafeIntakeWatermark(0, []int64{2}, nil, 1)
	if persistedWM != 0 {
		t.Fatalf("persisted watermark before restart = %d, want 0", persistedWM)
	}

	// After restart: in-memory synthesizedAbove is empty; job 1 completes so query id > 0 sees [1, 2].
	afterWM, rem := coordination.ComputeSafeIntakeWatermark(persistedWM, []int64{1, 2}, nil, 0)
	if afterWM != 2 || len(rem) != 0 {
		t.Fatalf("after restart got (%d, %v), want (2, {})", afterWM, rem)
	}
}

func TestChiefIntakeWatermarkEdgeCases(t *testing.T) {
	t.Run("earlier in-flight job fails while higher job already synthesized", func(t *testing.T) {
		wm, rem := coordination.ComputeSafeIntakeWatermark(0, nil, int64Set(2), 0)
		if wm != 2 || len(rem) != 0 {
			t.Fatalf("got (%d, %v), want (2, {})", wm, rem)
		}
	})

	t.Run("private or failed gap between completed public jobs does not block watermark", func(t *testing.T) {
		wm, rem := coordination.ComputeSafeIntakeWatermark(0, []int64{1, 3}, nil, 0)
		if wm != 3 || len(rem) != 0 {
			t.Fatalf("got (%d, %v), want (3, {})", wm, rem)
		}
	})

	t.Run("partial batch stops before unsynthesized completed job", func(t *testing.T) {
		// Jobs 1 & 2 both completed while 3 was already synthesized; packet only fit job 1 (blockingID=2).
		wm, rem := coordination.ComputeSafeIntakeWatermark(0, []int64{1}, int64Set(3), 2)
		if wm != 1 || !maps.Equal(rem, int64Set(3)) {
			t.Fatalf("got (%d, %v), want (1, {3})", wm, rem)
		}
	})

	t.Run("stale synthesizedAbove entries at or below sinceID are pruned", func(t *testing.T) {
		wm, rem := coordination.ComputeSafeIntakeWatermark(5, []int64{7}, int64Set(3, 5, 8), 6)
		if wm != 5 || !maps.Equal(rem, int64Set(7, 8)) {
			t.Fatalf("got (%d, %v), want (5, {7,8})", wm, rem)
		}
	})
}

func newOrderIntakeExecutor(delayMarker string, startedCh chan<- struct{}, releaseCh <-chan struct{}) coordinator.IntakeExecutor {
	return stubDeskIntakeExec{fn: func(ctx context.Context, prof coordinator.RunnerProfile, prompt string) (string, error) {
		if err := coordinator.ValidateZeroToolProfile(prof); err != nil {
			return "", err
		}
		if delayMarker != "" && strings.Contains(prompt, delayMarker) {
			if startedCh != nil {
				select {
				case startedCh <- struct{}{}:
				default:
				}
			}
			if releaseCh != nil {
				select {
				case <-releaseCh:
				case <-ctx.Done():
					return "", ctx.Err()
				}
			}
		}
		summary := "Публичная сводка intake"
		if strings.Contains(prompt, "DELAYED_JOB_ONE") {
			summary = "Сводка задержанного задания 1"
		} else if strings.Contains(prompt, "FAST_JOB_TWO") {
			summary = "Сводка быстрого задания 2"
		}
		raw, _ := json.Marshal(coordinator.ChunkExtract{
			ChunkIndex: 0, SuggestedTaskKey: "VRN-990", Intent: "clarification",
			Claims: []coordinator.IntakeClaim{{Statement: summary, QuoteSpan: coordinator.QuoteSpan{Start: 0, End: 10}, Polarity: "asserts"}},
		})
		return string(raw), nil
	}}
}

func newOrderChiefExecutor(ephemeralPrompts *[]string) *stubChiefExecutor {
	return &stubChiefExecutor{fn: func(_ context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		if req.Ephemeral {
			*ephemeralPrompts = append(*ephemeralPrompts, req.Prompt)
			return coordinator.ChiefExecResult{
				Output: chiefVrnActionsOutput("Синтез intake выполнен", true, nil),
			}, nil
		}
		return coordinator.ChiefExecResult{
			SessionID: "main-order-sess",
			Output:    chiefVrnActionsOutput("Основной ход", true, nil),
		}, nil
	}}
}

func TestChiefIntakeOutOfOrderWithDB(t *testing.T) {
	f := newChiefFixture(t)
	ctx := t.Context()
	q := dbgen.New(f.app.db)

	job1Started := make(chan struct{}, 1)
	job1Release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-job1Release:
		default:
			close(job1Release)
		}
	})
	f.app.coordination().SetCoordinatorIntakeExecutor(newOrderIntakeExecutor("DELAYED_JOB_ONE", job1Started, job1Release))

	var ephPrompts []string
	f.app.coordination().SetCoordinatorChiefExecutor(newOrderChiefExecutor(&ephPrompts))

	// 1. Enqueue job 1 asynchronously so background drain moves it into mapping and blocks.
	rec1 := f.doOperator(t, http.MethodPost, "/api/coordinator/intake/enqueue", coordination.CoordinatorIntakeEnqueueRequest{
		SourceKind: "eml", SourceRef: "eml:order-job-1", Body: "DELAYED_JOB_ONE внешнее письмо 1", Confidentiality: "public", Sync: false,
	})
	if rec1.Code != http.StatusAccepted {
		t.Fatalf("enqueue job 1 = %d %s", rec1.Code, rec1.Body.String())
	}
	var job1 coordination.CoordinatorIntakeJobView
	if err := json.Unmarshal(rec1.Body.Bytes(), &job1); err != nil {
		t.Fatalf("decode job 1: %v", err)
	}
	select {
	case <-job1Started:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for job 1 to enter mapping")
	}

	// Wait until DB reflects mapping status for job 1.
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		row, err := q.CoordinatorIntakeGetJobByID(ctx, job1.ID)
		if err == nil && row.Status == coordinator.IntakeStatusMapping {
			break
		}
	}

	// 2. Enqueue job 2 synchronously so it finishes BEFORE job 1 (out-of-order completion).
	rec2 := f.doOperator(t, http.MethodPost, "/api/coordinator/intake/enqueue", coordination.CoordinatorIntakeEnqueueRequest{
		SourceKind: "eml", SourceRef: "eml:order-job-2", Body: "FAST_JOB_TWO внешнее письмо 2", Confidentiality: "public", Sync: true,
	})
	if rec2.Code != http.StatusAccepted {
		t.Fatalf("enqueue job 2 = %d %s", rec2.Code, rec2.Body.String())
	}
	var job2 coordination.CoordinatorIntakeJobView
	if err := json.Unmarshal(rec2.Body.Bytes(), &job2); err != nil {
		t.Fatalf("decode job 2: %v", err)
	}
	if job2.Status != coordinator.IntakeStatusCompleted || job2.ID <= job1.ID {
		t.Fatalf("expected completed job2.ID > job1.ID, got job1=%d job2=%+v", job1.ID, job2)
	}

	// 3. Wake #1: job 2 is synthesized, but durable watermark MUST stay 0 because job 1 is still in-flight.
	resp1, err := f.app.coordination().ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: "tick 1"})
	if err != nil {
		t.Fatalf("wake #1: %v", err)
	}
	if resp1.EphemeralTurn == nil || len(ephPrompts) != 1 || !strings.Contains(ephPrompts[0], "eml:order-job-2") {
		t.Fatalf("expected ephemeral turn with job 2 only, resp=%+v prompts=%d", resp1.EphemeralTurn, len(ephPrompts))
	}
	if wm, err := crashdb.New(f.app.db).CrashGetLastSynthesizedIntakeID(ctx); err != nil || wm != 0 {
		t.Fatalf("last_synthesized_intake_id while job 1 in-flight = %d (err=%v), want 0", wm, err)
	}

	// 4. Wake #2 while job 1 is STILL in-flight: must NOT synthesize job 2 again.
	resp2, err := f.app.coordination().ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: "tick 2"})
	if err != nil {
		t.Fatalf("wake #2: %v", err)
	}
	if resp2.EphemeralTurn != nil || len(ephPrompts) != 1 {
		t.Fatalf("expected no duplicate ephemeral turn for job 2, resp=%+v prompts=%d", resp2.EphemeralTurn, len(ephPrompts))
	}

	// 5. Release job 1 and wait for completion.
	close(job1Release)
	completed := false
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		if row, gErr := q.CoordinatorIntakeGetJobByID(ctx, job1.ID); gErr == nil && row.Status == coordinator.IntakeStatusCompleted {
			completed = true
			break
		}
	}
	if !completed {
		t.Fatalf("job 1 (%d) did not complete after release", job1.ID)
	}

	// 6. Wake #3: job 1 is synthesized (job 2 skipped), watermark advances straight to job2.ID.
	resp3, err := f.app.coordination().ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: "tick 3"})
	if err != nil {
		t.Fatalf("wake #3: %v", err)
	}
	if resp3.EphemeralTurn == nil || len(ephPrompts) != 2 {
		t.Fatalf("expected ephemeral turn for job 1, resp=%+v prompts=%d", resp3.EphemeralTurn, len(ephPrompts))
	}
	if !strings.Contains(ephPrompts[1], "eml:order-job-1") || strings.Contains(ephPrompts[1], "eml:order-job-2") {
		t.Fatalf("wake #3 prompt should include only job 1, got:\n%s", ephPrompts[1])
	}
	if wm, err := crashdb.New(f.app.db).CrashGetLastSynthesizedIntakeID(ctx); err != nil || wm != job2.ID {
		t.Fatalf("last_synthesized_intake_id after job 1 completed = %d (err=%v), want %d", wm, err, job2.ID)
	}

	// 7. Wake #4: nothing left to synthesize.
	resp4, err := f.app.coordination().ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: "tick 4"})
	if err != nil {
		t.Fatalf("wake #4: %v", err)
	}
	if resp4.EphemeralTurn != nil {
		t.Fatalf("expected no ephemeral turn after watermark caught up, got %+v", resp4.EphemeralTurn)
	}
}

func TestChiefIntakeOutOfOrderRestartDB(t *testing.T) {
	dataDir, repoDir, cfgDir, _ := initRecoveryTestEnv(t)
	ctx := t.Context()

	// App 1: job 1 remains queued (in-flight), job 2 completes synchronously and is synthesized.
	app1 := reopenRecoveryApp(t, dataDir, repoDir, cfgDir)
	app1.coordination().SetCoordinatorIntakeExecutor(newOrderIntakeExecutor("", nil, nil))
	var prompts1 []string
	app1.coordination().SetCoordinatorChiefExecutor(newOrderChiefExecutor(&prompts1))
	allowRecoveryProfiles(app1, "claude")

	// Do not start background drain on app1 so job 1 stays queued deterministically.
	job1, err := app1.coordination().EnqueueCoordinatorIntake(ctx, coordination.CoordinatorIntakeEnqueueRequest{
		SourceKind: "eml", SourceRef: "eml:restart-job-1", Body: "DELAYED_JOB_ONE письмо до рестарта", Confidentiality: "public", Sync: false,
	})
	if err != nil {
		t.Fatalf("enqueue job 1: %v", err)
	}
	job2, err := app1.coordination().EnqueueCoordinatorIntake(ctx, coordination.CoordinatorIntakeEnqueueRequest{
		SourceKind: "eml", SourceRef: "eml:restart-job-2", Body: "FAST_JOB_TWO письмо до рестарта", Confidentiality: "public", Sync: true,
	})
	if err != nil {
		t.Fatalf("enqueue job 2: %v", err)
	}

	resp1, err := app1.coordination().ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: "before restart"})
	if err != nil || resp1.EphemeralTurn == nil {
		t.Fatalf("app1 wake: resp=%+v err=%v", resp1, err)
	}
	if wm, err := crashdb.New(app1.db).CrashGetLastSynthesizedIntakeID(ctx); err != nil || wm != 0 {
		t.Fatalf("watermark before restart = %d (err=%v), want 0", wm, err)
	}
	app1.Close()

	// App 2 (fresh ChiefEngine, empty synthesizedAboveWatermark): job 1 completes -> MUST NOT be skipped.
	app2 := reopenRecoveryApp(t, dataDir, repoDir, cfgDir)
	defer app2.Close()
	app2.coordination().SetCoordinatorIntakeExecutor(newOrderIntakeExecutor("", nil, nil))
	var prompts2 []string
	app2.coordination().SetCoordinatorChiefExecutor(newOrderChiefExecutor(&prompts2))
	allowRecoveryProfiles(app2, "claude")

	doneJob1, err := app2.coordination().ProcessCoordinatorIntakeJob(ctx, job1.ID)
	if err != nil || doneJob1.Status != coordinator.IntakeStatusCompleted {
		t.Fatalf("process job 1 after restart: job=%+v err=%v", doneJob1, err)
	}
	resp2, err := app2.coordination().ChiefEngine().Wake(ctx, coordination.CoordinatorChiefWakeRequest{Instruction: "after restart"})
	if err != nil {
		t.Fatalf("app2 wake: %v", err)
	}
	if resp2.EphemeralTurn == nil || len(prompts2) != 1 {
		t.Fatalf("expected ephemeral turn after restart, resp=%+v prompts=%d", resp2.EphemeralTurn, len(prompts2))
	}
	if !strings.Contains(prompts2[0], "eml:restart-job-1") {
		t.Fatalf("delayed job 1 was lost across restart; prompt:\n%s", prompts2[0])
	}
	if wm, err := crashdb.New(app2.db).CrashGetLastSynthesizedIntakeID(ctx); err != nil || wm != job2.ID {
		t.Fatalf("watermark after restart synthesis = %d (err=%v), want %d", wm, err, job2.ID)
	}
}
