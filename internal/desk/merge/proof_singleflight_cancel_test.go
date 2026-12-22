package merge

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vernier/internal/gitcheck"
)

func waitForFile(t *testing.T, path string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", path)
}

func waitForFlightState(t *testing.T, flightKey string, timeout time.Duration, check func(*proofFlight) bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		integrationProofCache.mu.Lock()
		f := integrationProofCache.flights[flightKey]
		matched := check(f)
		integrationProofCache.mu.Unlock()
		if matched {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for flight state on %q", flightKey)
}

func testFlightKey(t *testing.T, repo gitcheck.Repository, head, suiteID string) string {
	t.Helper()
	tree, err := repo.CommitTreeSHA(t.Context(), head)
	if err != nil {
		t.Fatalf("CommitTreeSHA: %v", err)
	}
	policyCommit, err := repo.Head(t.Context(), repo.Branch)
	if err != nil {
		t.Fatalf("Head: %v", err)
	}
	policyBlob, err := resolvePolicyBlob(t.Context(), repo, policyCommit)
	if err != nil {
		t.Fatalf("resolvePolicyBlob: %v", err)
	}
	return fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%s", repo.Key, repo.Path, repo.Branch, tree, suiteID+"@"+policyBlob)
}

func countLines(path string) int {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return 0
	}
	return len(strings.Split(trimmed, "\n"))
}

func TestSuiteRunSurvivesCanceledConcurrentRunCancelable(t *testing.T) {
	repo, runGit, _ := initSuiteGitRepo(t)
	head := runGit("rev-parse", "HEAD")

	tmp := t.TempDir()
	started := filepath.Join(tmp, "started")
	release := filepath.Join(tmp, "release")
	runsLog := filepath.Join(tmp, "runs.log")
	cmd := fmt.Sprintf("echo run >> '%s'; touch '%s'; while [ ! -f '%s' ]; do sleep 0.02; done", runsLog, started, release)

	suite := Suite{
		ID:        "sf-cancel-live-" + head,
		Timeout:   10 * time.Second,
		Commands:  []string{cmd},
		Scenarios: []string{"*"},
	}
	flightKey := testFlightKey(t, repo, head, suite.ID)

	prewarmCtx, cancelPrewarm := context.WithCancel(context.Background())
	defer cancelPrewarm()

	type outcome struct {
		proof gitcheck.IntegrationProof
		err   error
	}
	prewarmDone := make(chan outcome, 1)
	go func() {
		p, err := suite.RunCancelable(repo)(prewarmCtx, head)
		prewarmDone <- outcome{proof: p, err: err}
	}()
	waitForFile(t, started, 5*time.Second)

	liveDone := make(chan outcome, 1)
	go func() {
		p, err := suite.Run(repo)(context.Background(), head)
		liveDone <- outcome{proof: p, err: err}
	}()
	waitForFlightState(t, flightKey, 5*time.Second, func(f *proofFlight) bool {
		return f != nil && f.pinned && f.cancelableWaiters == 1
	})

	cancelPrewarm()
	select {
	case res := <-prewarmDone:
		if res.err == nil || !strings.Contains(res.err.Error(), "прервана") {
			t.Fatalf("expected cancellation error for RunCancelable, got proof=%+v err=%v", res.proof, res.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("RunCancelable did not unblock after cancellation")
	}

	if err := os.WriteFile(release, []byte("go\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-liveDone:
		if res.err != nil || !res.proof.Passed {
			t.Fatalf("live Suite.Run failed after RunCancelable cancellation: proof=%+v err=%v", res.proof, res.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("live Suite.Run did not complete")
	}

	if got := countLines(runsLog); got != 1 {
		t.Fatalf("expected single deduplicated evaluation, got %d runs", got)
	}
}

func TestSuiteRunCancelableEvictsAndCancelsFlightWhenSoleWaiter(t *testing.T) {
	repo, runGit, _ := initSuiteGitRepo(t)
	head := runGit("rev-parse", "HEAD")

	tmp := t.TempDir()
	started := filepath.Join(tmp, "started")
	release := filepath.Join(tmp, "release")
	cmd := fmt.Sprintf("touch '%s'; while [ ! -f '%s' ]; do sleep 0.02; done", started, release)

	suite := Suite{
		ID:        "sf-cancel-sole-" + head,
		Timeout:   10 * time.Second,
		Commands:  []string{cmd},
		Scenarios: []string{"*"},
	}
	flightKey := testFlightKey(t, repo, head, suite.ID)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := suite.RunCancelable(repo)(ctx, head)
		done <- err
	}()
	waitForFile(t, started, 5*time.Second)

	cancel()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "прервана") {
			t.Fatalf("expected cancellation error, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("sole RunCancelable did not unblock after cancel")
	}

	// The canceled flight must be evicted immediately so a subsequent Suite.Run starts fresh.
	waitForFlightState(t, flightKey, 2*time.Second, func(f *proofFlight) bool {
		return f == nil
	})

	if err := os.WriteFile(release, []byte("go\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	proof, err := suite.Run(repo)(context.Background(), head)
	if err != nil || !proof.Passed {
		t.Fatalf("subsequent Suite.Run failed after canceled RunCancelable: proof=%+v err=%v", proof, err)
	}
}

func TestSuiteRunCancelableSiblingSurvivesPeerCancel(t *testing.T) {
	repo, runGit, _ := initSuiteGitRepo(t)
	head := runGit("rev-parse", "HEAD")

	tmp := t.TempDir()
	started := filepath.Join(tmp, "started")
	release := filepath.Join(tmp, "release")
	runsLog := filepath.Join(tmp, "runs.log")
	cmd := fmt.Sprintf("echo run >> '%s'; touch '%s'; while [ ! -f '%s' ]; do sleep 0.02; done", runsLog, started, release)

	suite := Suite{
		ID:        "sf-cancel-peer-" + head,
		Timeout:   10 * time.Second,
		Commands:  []string{cmd},
		Scenarios: []string{"*"},
	}
	flightKey := testFlightKey(t, repo, head, suite.ID)

	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()

	type outcome struct {
		proof gitcheck.IntegrationProof
		err   error
	}
	done1 := make(chan outcome, 1)
	done2 := make(chan outcome, 1)
	go func() {
		p, err := suite.RunCancelable(repo)(ctx1, head)
		done1 <- outcome{proof: p, err: err}
	}()
	waitForFile(t, started, 5*time.Second)

	go func() {
		p, err := suite.RunCancelable(repo)(ctx2, head)
		done2 <- outcome{proof: p, err: err}
	}()
	waitForFlightState(t, flightKey, 5*time.Second, func(f *proofFlight) bool {
		return f != nil && f.cancelableWaiters == 2 && !f.pinned
	})

	cancel1()
	select {
	case res := <-done1:
		if res.err == nil || !strings.Contains(res.err.Error(), "прервана") {
			t.Fatalf("expected cancellation error for first RunCancelable, got proof=%+v err=%v", res.proof, res.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("first RunCancelable did not unblock after cancel")
	}

	if err := os.WriteFile(release, []byte("go\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-done2:
		if res.err != nil || !res.proof.Passed {
			t.Fatalf("second RunCancelable failed when peer canceled: proof=%+v err=%v", res.proof, res.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("second RunCancelable did not complete")
	}

	if got := countLines(runsLog); got != 1 {
		t.Fatalf("expected single deduplicated evaluation across peers, got %d runs", got)
	}
}
