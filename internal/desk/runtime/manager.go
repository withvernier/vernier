package runtime

import (
	"context"
	"errors"
	"strings"
	"sync"

	"vernier/internal/desk/deskkit"
)

const maxFinishedSessions = 64

var ErrRunnerNotFound = errors.New("запуск runner не найден")

const closedError = deskkit.Problem("Сервер Desk завершает работу; запуск CLI-агентов недоступен.")

// Manager owns process groups and a bounded history for one Desk instance.
type Manager struct {
	mu       sync.Mutex
	closed   bool
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	starting map[string]bool
	sessions map[string]*runnerProcess
	order    []string
}

func NewManager() *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{ctx: ctx, cancel: cancel, starting: make(map[string]bool), sessions: make(map[string]*runnerProcess)}
}

// Start runs an allowed preset and calls onExit once after the final status is visible.
// The caller owns work-run registration and cleanup on launch failure.
func (m *Manager) Start(spec StartSpec, onExit func(ctx context.Context, stopped bool)) (RunnerSession, error) {
	if m.Closed() {
		return RunnerSession{}, closedError
	}
	binary, args, err := spec.Presets.Command(spec.Preset, spec.Prompt)
	if err != nil {
		return RunnerSession{}, err
	}

	// Reserve a waiter under the same lock used to close admission. A launch
	// racing with Shutdown must be reaped even if it never joins the session list.
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return RunnerSession{}, closedError
	}
	if m.starting[spec.ID] || m.sessions[spec.ID] != nil {
		m.mu.Unlock()
		return RunnerSession{}, deskkit.Problem("Запуск runner с таким идентификатором уже существует.")
	}
	m.starting[spec.ID] = true
	m.wg.Add(1)
	m.mu.Unlock()
	rp, err := startProcess(spec, binary, args)
	m.mu.Lock()
	delete(m.starting, spec.ID)
	if err != nil {
		m.mu.Unlock()
		m.wg.Done()
		return RunnerSession{}, err
	}
	if m.closed {
		m.mu.Unlock()
		rp.abort()
		m.wg.Done()
		return RunnerSession{}, deskkit.Problem("Сервер Desk завершает работу; запуск CLI-агента отменён.")
	}
	m.sessions[spec.ID] = rp
	m.order = append(m.order, spec.ID)
	m.trimFinishedLocked()
	m.mu.Unlock()

	go m.wait(rp, onExit)
	return rp.snapshot(), nil
}

func (m *Manager) wait(rp *runnerProcess, onExit func(context.Context, bool)) {
	defer m.wg.Done()
	stopped := rp.wait()
	m.mu.Lock()
	m.trimFinishedLocked()
	m.mu.Unlock()
	if onExit != nil {
		onExit(m.ctx, stopped)
	}
}

// Stop terminates the requested process group and returns the last snapshot.
func (m *Manager) Stop(ctx context.Context, id string) (RunnerSession, error) {
	m.mu.Lock()
	rp := m.sessions[strings.TrimSpace(id)]
	m.mu.Unlock()
	if rp == nil {
		return RunnerSession{}, ErrRunnerNotFound
	}
	rp.stop(ctx)
	return rp.snapshot(), nil
}

// List returns independent snapshots, newest first.
func (m *Manager) List(taskFilter, partFilter string) []RunnerSession {
	taskFilter = strings.TrimSpace(taskFilter)
	partFilter = strings.ToUpper(strings.TrimSpace(partFilter))

	m.mu.Lock()
	ordered := make([]*runnerProcess, 0, len(m.order))
	for i := len(m.order) - 1; i >= 0; i-- {
		if rp, ok := m.sessions[m.order[i]]; ok {
			ordered = append(ordered, rp)
		}
	}
	m.mu.Unlock()

	runners := make([]RunnerSession, 0, len(ordered))
	for _, rp := range ordered {
		snap := rp.snapshot()
		if taskFilter != "" && !strings.EqualFold(snap.TaskID, taskFilter) && !strings.EqualFold(snap.TaskKey, taskFilter) {
			continue
		}
		if partFilter != "" && !strings.EqualFold(snap.Part, partFilter) {
			continue
		}
		runners = append(runners, snap)
	}
	return runners
}

// Closed reports whether new launches are rejected.
func (m *Manager) Closed() bool {
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	return closed
}

func (m *Manager) trimFinishedLocked() {
	const limit = maxFinishedSessions
	finished := 0
	for _, id := range m.order {
		if rp, ok := m.sessions[id]; ok && rp.isFinished() {
			finished++
		}
	}
	if finished <= limit {
		return
	}
	toDrop := finished - limit
	kept := make([]string, 0, len(m.order)-toDrop)
	for _, id := range m.order {
		rp, ok := m.sessions[id]
		if !ok {
			continue
		}
		if toDrop > 0 && rp.isFinished() {
			delete(m.sessions, id)
			toDrop--
			continue
		}
		kept = append(kept, id)
	}
	m.order = kept
}

// Shutdown prevents new launches, stops process groups and waits for exit handlers.
func (m *Manager) Shutdown(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	m.closed = true
	procs := make([]*runnerProcess, 0, len(m.sessions))
	for _, rp := range m.sessions {
		procs = append(procs, rp)
	}
	m.mu.Unlock()

	var wg sync.WaitGroup
	for _, rp := range procs {
		wg.Add(1)
		go func(p *runnerProcess) {
			defer wg.Done()
			p.stop(ctx)
		}(rp)
	}
	wg.Wait()
	m.cancel()
	waitDone := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
	case <-ctx.Done():
	}
}
