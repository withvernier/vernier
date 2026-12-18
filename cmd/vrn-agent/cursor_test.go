package main

import (
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/gofrs/flock"
)

func TestUpdatePositionConcurrentFlockAndRenameio(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("VRN_AGENT_STATE_DIR", stateDir)

	scope := inboxScope("proj-1", "default")
	const workers = 16

	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	start := make(chan struct{})

	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			err := updatePosition(scope, func(p *position) (bool, error) {
				if p.Acked.Items == nil {
					p.Acked.Items = make(map[string]string)
				}
				p.Acked.Rev++
				p.Acked.Items[fmt.Sprintf("item-%02d", idx)] = fmt.Sprintf("hash-%02d", idx)
				return true, nil
			})
			if err != nil {
				errCh <- err
			}
		}(i)
	}

	close(start)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("concurrent updatePosition error: %v", err)
	}

	path, err := positionPath(scope)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read position file: %v", err)
	}
	var got position
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("corrupted position JSON: %v\nraw=%s", err, string(raw))
	}
	if got.Acked.Rev != workers || len(got.Acked.Items) != workers {
		t.Fatalf("lost updates under concurrent flock: rev=%d items=%d (want %d)", got.Acked.Rev, len(got.Acked.Items), workers)
	}
	for i := range workers {
		k := fmt.Sprintf("item-%02d", i)
		if got.Acked.Items[k] != fmt.Sprintf("hash-%02d", i) {
			t.Fatalf("missing or wrong item %q: %+v", k, got.Acked.Items)
		}
	}

	// Verify file permissions are 0600 and no stray temp files remain in stateDir.
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("position file permissions = %04o, want 0600", perm)
	}
	entries, err := os.ReadDir(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("expected only <scope>.json and <scope>.json.lock, got %v", names)
	}
}

func TestUpdatePositionWaitsForExternalFlock(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("VRN_AGENT_STATE_DIR", stateDir)

	scope := watchScope("proj-1", "default", "task-1", "VRN-1", 1)
	path, err := positionPath(scope)
	if err != nil {
		t.Fatal(err)
	}

	ext := flock.New(path+".lock", flock.SetPermissions(0o600))
	if err := ext.Lock(); err != nil {
		t.Fatalf("external lock: %v", err)
	}

	done := make(chan error, 1)
	started := time.Now()
	go func() {
		done <- updatePosition(scope, func(p *position) (bool, error) {
			p.Pending.Rev = 7
			return true, nil
		})
	}()

	time.Sleep(80 * time.Millisecond)
	select {
	case err := <-done:
		_ = ext.Unlock()
		t.Fatalf("updatePosition returned while external flock was held: %v", err)
	default:
	}

	if err := ext.Unlock(); err != nil {
		t.Fatalf("external unlock: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("updatePosition after unlock failed: %v", err)
	}
	if elapsed := time.Since(started); elapsed < 70*time.Millisecond {
		t.Fatalf("updatePosition did not wait for flock release (elapsed=%v)", elapsed)
	}
}
