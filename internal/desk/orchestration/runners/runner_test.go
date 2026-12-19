package runners

import (
	"sync"
	"testing"
)

func TestShutdownBeforeLaunchClosesOnlyOwnedManager(t *testing.T) {
	var first, second Manager
	first.Shutdown(t.Context())
	if !first.processManager().Closed() {
		t.Fatal("shutdown before first launch left the manager open")
	}
	if second.processManager().Closed() {
		t.Fatal("another application manager was closed")
	}
	second.Shutdown(t.Context())
}

func TestConcurrentFirstUseAndShutdown(t *testing.T) {
	var m Manager
	var wg sync.WaitGroup
	ctx := t.Context()
	for i := range 8 {
		wg.Go(func() {
			if i%2 == 0 {
				m.Shutdown(ctx)
				return
			}
			m.processManager().List("", "")
		})
	}
	wg.Wait()
	if !m.processManager().Closed() {
		t.Fatal("a late first use reopened a stopped manager")
	}
}
