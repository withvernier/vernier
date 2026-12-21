package workspace

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type previewKey struct {
	run  int64
	base bool
}
type previewProcess struct {
	branch  string
	root    string
	cmd     *exec.Cmd
	state   previewState
	done    chan struct{}
	lastUse time.Time
}
type workspacePreviews struct {
	mu     sync.Mutex
	items  map[previewKey]*previewProcess
	closed bool
}

func (m *workspacePreviews) status(key previewKey) previewState {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.items[key]; p != nil {
		p.lastUse = time.Now()
		return p.state
	}
	return previewState{Status: "idle"}
}

func (m *workspacePreviews) start(key previewKey, branch, root, head string, argv []string, restart bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || len(argv) == 0 {
		return errors.New("preview unavailable")
	}
	if p := m.items[key]; p != nil {
		if !restart && p.state.Status != "failed" {
			return errors.New("preview already running")
		}
		m.stopLocked(key)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	value := strconv.Itoa(port)
	var args []string
	for _, arg := range argv[1:] {
		args = append(args, strings.ReplaceAll(arg, "{port}", value))
	}
	cmd := exec.Command(argv[0], args...)
	cmd.Dir = root
	cmd.Env = append(workspaceEnv(), "HOST=127.0.0.1", "PORT="+value)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err = listener.Close(); err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	p := &previewProcess{branch: branch, root: root, cmd: cmd, state: previewState{Status: "starting", Port: port, Head: head}, done: make(chan struct{}), lastUse: time.Now()}
	if m.items == nil {
		m.items = make(map[previewKey]*previewProcess)
	}
	m.items[key] = p
	go func() {
		_ = cmd.Wait()
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		close(p.done)
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.items[key] == p {
			p.state.Status = "failed"
			p.state.Port = 0
			time.AfterFunc(30*time.Minute, func() {
				m.mu.Lock()
				defer m.mu.Unlock()
				if m.items[key] == p {
					delete(m.items, key)
				}
			})
		}
	}()
	go m.monitor(key, p, value)
	return nil
}

func (m *workspacePreviews) monitor(key previewKey, p *previewProcess, port string) {
	started := time.Now()
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-p.done:
			return
		case <-ticker.C:
		}
		conn, err := net.DialTimeout("tcp4", "127.0.0.1:"+port, 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
		}
		select {
		case <-p.done:
			return
		default:
		}
		_, rootErr := os.Stat(p.root)
		m.mu.Lock()
		select {
		case <-p.done:
			m.mu.Unlock()
			return
		default:
		}
		if m.items[key] != p || p.state.Status == "failed" || p.state.Port == 0 {
			m.mu.Unlock()
			return
		}
		switch {
		case rootErr != nil || time.Since(p.lastUse) > 30*time.Minute:
			m.stopLocked(key)
			m.mu.Unlock()
			return
		case err == nil:
			p.state.Status = "ready"
			ticker.Reset(3 * time.Second)
		case time.Since(started) > 60*time.Second:
			p.terminate()
			p.state.Status = "failed"
			p.state.Port = 0
			m.mu.Unlock()
			return
		default:
			p.state.Status = "starting"
		}
		m.mu.Unlock()
	}
}

func (p *previewProcess) terminate() {
	select {
	case <-p.done:
		return
	default:
	}
	_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGTERM)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	select {
	case <-p.done:
	case <-ctx.Done():
		_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
	}
}

func (m *workspacePreviews) stopLocked(key previewKey) {
	if p := m.items[key]; p != nil {
		delete(m.items, key)
		p.terminate()
	}
}

func (m *workspacePreviews) stop(key previewKey) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopLocked(key)
}

func (m *workspacePreviews) stopBranch(branch string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, p := range m.items {
		if p.branch == branch {
			m.stopLocked(key)
			m.stopLocked(previewKey{key.run, !key.base})
		}
	}
}

func (m *workspacePreviews) close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	for key := range m.items {
		m.stopLocked(key)
	}
}
