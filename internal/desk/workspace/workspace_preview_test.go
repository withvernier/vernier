package workspace

import (
	"net"
	"os"
	"strconv"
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
