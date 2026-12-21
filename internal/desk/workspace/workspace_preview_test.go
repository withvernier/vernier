package workspace

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"
)

func TestWorkspacePreviewServer(t *testing.T) {
	if os.Getenv("PORT") == "" {
		return
	}
	if len(os.Args) < 3 || os.Args[2] != "preview-child" {
		return
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:"+os.Getenv("PORT"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		_ = conn.Close()
	}
}

func TestWorkspacePreviewLifecycle(t *testing.T) {
	var manager workspacePreviews
	defer manager.close()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := []string{exe, "-test.run=^TestWorkspacePreviewServer$", "preview-child"}
	a, b := previewKey{1, false}, previewKey{1, true}
	first, second := t.TempDir(), t.TempDir()
	ready := func(key previewKey) int {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(40 * time.Millisecond) {
			st := manager.status(key)
			if st.Status == "ready" && st.Port > 0 {
				return st.Port
			}
			if st.Status == "failed" {
				t.Fatal("preview failed")
			}
		}
		t.Fatal("no preview")
		return 0
	}
	if err := manager.start(a, "feat", first, "a", cmd, false); err != nil {
		t.Fatal(err)
	}
	if err := manager.start(b, "feat", second, "b", cmd, false); err != nil {
		t.Fatal(err)
	}
	p1, p2 := ready(a), ready(b)
	if p1 == p2 {
		t.Fatal("ports collided")
	}
	if err := manager.start(a, "feat", first, "c", cmd, false); err == nil {
		t.Fatal("implicit restart")
	}
	if err := manager.start(a, "feat", first, "c", cmd, true); err != nil {
		t.Fatal(err)
	}
	_ = ready(a)
	if manager.status(a).Head != "c" {
		t.Fatal("wrong head")
	}
	manager.stopBranch("feat")
	if manager.status(a).Status != "idle" || manager.status(b).Status != "idle" {
		t.Fatal("merge leaked processes")
	}
	if c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(p2), time.Second); err == nil {
		c.Close()
		t.Fatal("port still open")
	}
	manager.close()
	if err := manager.start(a, "feat", first, "a", cmd, false); err == nil {
		t.Fatal("start after close")
	}
}

func TestWorkspacePreviewExitServer(t *testing.T) {
	if os.Getenv("PORT") == "" {
		return
	}
	if len(os.Args) < 3 || os.Args[2] != "preview-child-exit" {
		return
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:"+os.Getenv("PORT"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if tcpLn, ok := ln.(*net.TCPListener); ok {
		_ = tcpLn.SetDeadline(time.Now().Add(3 * time.Second))
	}
	conn, err := ln.Accept()
	if err == nil {
		_ = conn.Close()
	}
}

func startTestDialListener(t *testing.T) (int, <-chan struct{}) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	dialed := make(chan struct{})
	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr == nil {
			_ = conn.Close()
			close(dialed)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, dialed
}

func runMonitorExitRace(t *testing.T, key previewKey, port int, waitDial func(), onExit func(*previewProcess)) previewState {
	t.Helper()
	p := &previewProcess{
		branch:  "feat",
		root:    t.TempDir(),
		state:   previewState{Status: "starting", Port: port, Head: "h1"},
		done:    make(chan struct{}),
		lastUse: time.Now(),
	}
	manager := &workspacePreviews{items: map[previewKey]*previewProcess{key: p}}
	manager.mu.Lock()
	unlocked := false
	defer func() {
		if !unlocked {
			select {
			case <-p.done:
			default:
				close(p.done)
			}
			manager.mu.Unlock()
		}
	}()
	monitorDone := make(chan struct{})
	go func() {
		defer close(monitorDone)
		manager.monitor(key, p, strconv.Itoa(port))
	}()

	waitDial()
	onExit(p)
	manager.mu.Unlock()
	unlocked = true

	select {
	case <-monitorDone:
	case <-time.After(2 * time.Second):
		t.Fatal("monitor did not exit after process termination")
	}
	return manager.status(key)
}

func TestWorkspacePreviewMonitorDoesNotOverwriteExitedState(t *testing.T) {
	t.Run("ready_after_exit", func(t *testing.T) {
		t.Parallel()
		port, dialed := startTestDialListener(t)
		st := runMonitorExitRace(t, previewKey{run: 42, base: false}, port, func() {
			select {
			case <-dialed:
			case <-time.After(3 * time.Second):
				t.Fatal("monitor did not dial preview port")
			}
			time.Sleep(20 * time.Millisecond)
		}, func(p *previewProcess) {
			close(p.done)
			p.state.Status = "failed"
			p.state.Port = 0
		})
		if st.Status == "ready" && st.Port == 0 {
			t.Fatalf("exited preview regressed to ready with port 0: %+v", st)
		}
		if st.Status != "failed" || st.Port != 0 {
			t.Fatalf("expected failed status with port 0, got %+v", st)
		}
	})

	t.Run("starting_after_exit", func(t *testing.T) {
		t.Parallel()
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()
		st := runMonitorExitRace(t, previewKey{run: 43, base: false}, port, func() {
			time.Sleep(550 * time.Millisecond)
		}, func(p *previewProcess) {
			close(p.done)
			p.state.Status = "failed"
			p.state.Port = 0
		})
		if st.Status != "failed" || st.Port != 0 {
			t.Fatalf("expected failed status with port 0, got %+v", st)
		}
	})

	t.Run("done_closed_before_failed_state", func(t *testing.T) {
		t.Parallel()
		port, dialed := startTestDialListener(t)
		st := runMonitorExitRace(t, previewKey{run: 44, base: false}, port, func() {
			select {
			case <-dialed:
			case <-time.After(3 * time.Second):
				t.Fatal("monitor did not dial preview port")
			}
			time.Sleep(20 * time.Millisecond)
		}, func(p *previewProcess) {
			close(p.done)
		})
		if st.Status == "ready" {
			t.Fatalf("monitor promoted exited preview to ready: %+v", st)
		}
	})
}

func TestWorkspacePreviewExitedProcessStaysFailed(t *testing.T) {
	var manager workspacePreviews
	defer manager.close()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := []string{exe, "-test.run=^TestWorkspacePreviewExitServer$", "preview-child-exit"}
	key := previewKey{run: 77, base: false}
	if err := manager.start(key, "feat", t.TempDir(), "h-exit", cmd, false); err != nil {
		t.Fatal(err)
	}

	stopPoll := make(chan struct{})
	var (
		wg        sync.WaitGroup
		errMu     sync.Mutex
		violation string
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			st := manager.status(key)
			if (st.Status == "ready" || st.Status == "starting") && st.Port == 0 {
				errMu.Lock()
				if violation == "" {
					violation = fmt.Sprintf("invalid preview state with port 0: %+v", st)
				}
				errMu.Unlock()
			}
			select {
			case <-stopPoll:
				return
			case <-time.After(2 * time.Millisecond):
			}
		}
	}()

	failed := false
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		st := manager.status(key)
		if st.Status == "failed" {
			if st.Port != 0 {
				close(stopPoll)
				wg.Wait()
				t.Fatalf("failed preview has non-zero port: %+v", st)
			}
			failed = true
			break
		}
	}
	if !failed {
		close(stopPoll)
		wg.Wait()
		t.Fatalf("preview did not transition to failed, last status: %+v", manager.status(key))
	}

	// Keep polling past another monitor tick interval to verify exited status stays failed with port 0.
	for deadline := time.Now().Add(600 * time.Millisecond); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		st := manager.status(key)
		if st.Status != "failed" || st.Port != 0 {
			close(stopPoll)
			wg.Wait()
			t.Fatalf("exited preview status changed after exit: %+v", st)
		}
	}

	close(stopPoll)
	wg.Wait()
	errMu.Lock()
	defer errMu.Unlock()
	if violation != "" {
		t.Fatal(violation)
	}
}
