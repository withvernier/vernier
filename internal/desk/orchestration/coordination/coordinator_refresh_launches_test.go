package coordination

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/tmaxmax/go-sse"

	"vernier/internal/coordinator"
	"vernier/internal/desk/coord"
	"vernier/internal/desk/dbgen"
	"vernier/internal/schedule"
)

func TestRefreshPreservesQueuedLaunches(t *testing.T) {
	t.Run("partial SyncCompatibleDeferred error still launches already-queued dispatches", func(t *testing.T) {
		partialErr := errors.New("transient db failure on second part")
		db := &refreshLaunchesDB{
			t:             t,
			statuses:      make(map[int64]string),
			failUpsertFor: "VRN-2",
			failUpsertErr: partialErr,
		}
		q, sup, stream, eng, dispatcher := newRefreshLaunchFixture(t, db)
		settings := dbgen.CoordinatorSetting{Mode: coordinator.ModeArmed, MaxParallel: 2, DefaultProfile: "codex"}
		parts := []schedule.Part{
			{Task: "VRN-1", Part: "R1", Plan: 1, Repo: "vernier"},
			{Task: "VRN-2", Part: "R1", Plan: 1, Repo: "vernier"},
		}
		tasks := map[string]schedule.Task{
			"VRN-1": {Branch: "main"},
			"VRN-2": {Branch: "main"},
		}

		_, err := eng.refreshWith(t.Context(), q, "refresh", func(ctx context.Context, trigger string) (refreshOutcome, error) {
			return syncDeferredOutcome(ctx, dispatcher, q, settings, parts, tasks, trigger, 77, nil, nil)
		})
		if !errors.Is(err, partialErr) {
			t.Fatalf("refreshWith error = %v, want %v", err, partialErr)
		}
		if len(sup.started) != 1 || sup.started[0].ID != 1 {
			t.Fatalf("started dispatches = %+v, want dispatch ID 1 to be launched", sup.started)
		}
		if got := db.statuses[1]; got != coordinator.DispatchRunning {
			t.Fatalf("dispatch 1 status = %q, want %q", got, coordinator.DispatchRunning)
		}
		if len(stream.events) != 1 || stream.events[0].Kind != "coordinator" || stream.events[0].Rev != 77 {
			t.Fatalf("published events = %+v, want single coordinator event at rev 77", stream.events)
		}
	})

	t.Run("canceled context finalizes accumulated queued dispatches as stopped without launching", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		db := &refreshLaunchesDB{
			t:                t,
			statuses:         make(map[int64]string),
			afterWaveIncOnce: cancel,
		}
		q, sup, _, eng, dispatcher := newRefreshLaunchFixture(t, db)
		settings := dbgen.CoordinatorSetting{Mode: coordinator.ModeArmed, MaxParallel: 2, DefaultProfile: "codex"}
		parts := []schedule.Part{
			{Task: "VRN-1", Part: "R1", Plan: 1, Repo: "vernier"},
			{Task: "VRN-2", Part: "R1", Plan: 1, Repo: "vernier"},
		}
		tasks := map[string]schedule.Task{
			"VRN-1": {Branch: "main"},
			"VRN-2": {Branch: "main"},
		}

		_, err := eng.refreshWith(ctx, q, "refresh", func(rCtx context.Context, trigger string) (refreshOutcome, error) {
			out, syncErr := syncDeferredOutcome(rCtx, dispatcher, q, settings, parts, tasks, trigger, 88, nil, nil)
			if syncErr == nil {
				syncErr = rCtx.Err()
			}
			return out, syncErr
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("refreshWith error = %v, want context.Canceled", err)
		}
		if len(sup.started) != 0 {
			t.Fatalf("supervisor unexpectedly launched %d dispatches on canceled context", len(sup.started))
		}
		if got := db.statuses[1]; got != coordinator.DispatchStopped {
			t.Fatalf("dispatch 1 status = %q, want %q", got, coordinator.DispatchStopped)
		}
		if !strings.Contains(db.finishMsgs[1], context.Canceled.Error()) {
			t.Fatalf("dispatch 1 finish message = %q, want context canceled details", db.finishMsgs[1])
		}
	})
}

func TestRefreshPreservesQueuedLaunchesOnDeadline(t *testing.T) {
	expiredCtx, expiredCancel := context.WithTimeout(t.Context(), 0)
	<-expiredCtx.Done()
	defer expiredCancel()

	db := &refreshLaunchesDB{
		t:        t,
		statuses: map[int64]string{1: coordinator.DispatchQueued},
	}
	q := dbgen.New(db)
	sup := &refreshLaunchesSupervisor{db: db}
	d := coord.Dispatcher{Supervisor: sup, Runtime: refreshLaunchesRuntime{}}
	launches := []coord.PendingDispatchLaunch{{
		Row:        dbgen.CoordinatorDispatch{ID: 1, TaskKey: "VRN-1", PartKey: "R1", Status: coordinator.DispatchQueued},
		Profile:    coordinator.RunnerProfile{Binary: "codex"},
		HasProfile: true,
	}}

	launchPendingDispatches(expiredCtx, d, q, launches)
	if len(sup.started) != 1 || sup.started[0].ID != 1 {
		t.Fatalf("started dispatches = %+v, want dispatch ID 1", sup.started)
	}
	if got := db.statuses[1]; got != coordinator.DispatchRunning {
		t.Fatalf("dispatch 1 status = %q, want %q", got, coordinator.DispatchRunning)
	}
}

func TestRefreshPreservesQueuedLaunchesSkipsNonQueued(t *testing.T) {
	db := &refreshLaunchesDB{
		t:        t,
		statuses: map[int64]string{1: coordinator.DispatchStopped},
	}
	q := dbgen.New(db)
	sup := &refreshLaunchesSupervisor{db: db}
	d := coord.Dispatcher{Supervisor: sup, Runtime: refreshLaunchesRuntime{}}
	launches := []coord.PendingDispatchLaunch{{
		Row:        dbgen.CoordinatorDispatch{ID: 1, TaskKey: "VRN-1", PartKey: "R1", Status: coordinator.DispatchQueued},
		Profile:    coordinator.RunnerProfile{Binary: "codex"},
		HasProfile: true,
	}}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	launchPendingDispatches(ctx, d, q, launches)
	if len(sup.started) != 0 {
		t.Fatalf("unexpected supervisor launch: %+v", sup.started)
	}
	if db.finishCalls != 0 {
		t.Fatalf("unexpected finish calls = %d, want 0", db.finishCalls)
	}
}

func newRefreshLaunchFixture(t *testing.T, db *refreshLaunchesDB) (*dbgen.Queries, *refreshLaunchesSupervisor, *recordingEventStream, *Engine, coord.Dispatcher) {
	t.Helper()
	q := dbgen.New(db)
	sup := &refreshLaunchesSupervisor{db: db}
	stream := &recordingEventStream{}
	eng := &Engine{app: &Services{Host: Host{EventStream: stream}}}
	dispatcher := coord.Dispatcher{
		Runners:    coordinator.DefaultRunnersConfig(),
		Supervisor: sup,
		Runtime:    refreshLaunchesRuntime{},
	}
	return q, sup, stream, eng, dispatcher
}

type recordingEventStream struct {
	mu     sync.Mutex
	events []StreamEvent
}

func (s *recordingEventStream) Publish(ev StreamEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, ev)
}

func (s *recordingEventStream) Subscribe(context.Context, sse.Subscription) error { return nil }

type refreshLaunchesRuntime struct {
	coord.DispatchRuntime
}

func (refreshLaunchesRuntime) LookPath(bin string) (string, error) { return "/usr/local/bin/" + bin, nil }
func (refreshLaunchesRuntime) RetryCap() int                       { return 2 }
func (refreshLaunchesRuntime) ReportErr(string, error, ...error)   {}
func (refreshLaunchesRuntime) TryResume(context.Context, *dbgen.Queries, schedule.Part, dbgen.CoordinatorSetting, coordinator.RunnersConfig, func(string) (string, error), coord.Supervisor, int64, *int32) (bool, int32, error) {
	return false, 0, nil
}

type refreshLaunchesSupervisor struct {
	coord.Supervisor
	mu      sync.Mutex
	db      *refreshLaunchesDB
	started []coordinator.Dispatch
}

func (s *refreshLaunchesSupervisor) StartDispatch(_ context.Context, d coordinator.Dispatch, _ coordinator.RunnerProfile) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.started = append(s.started, d)
	if s.db != nil {
		s.db.mu.Lock()
		s.db.statuses[d.ID] = coordinator.DispatchRunning
		s.db.mu.Unlock()
	}
	return nil
}

type refreshLaunchesDB struct {
	dbgen.DBTX
	mu               sync.Mutex
	t                *testing.T
	statuses         map[int64]string
	finishMsgs       map[int64]string
	finishCalls      int
	failUpsertFor    string
	failUpsertErr    error
	afterWaveIncOnce func()
	waveIncCalled    bool
}

func (db *refreshLaunchesDB) Query(ctx context.Context, _ string, _ ...any) (pgx.Rows, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return emptyRefreshRows{}, nil
}

type emptyRefreshRows struct{ pgx.Rows }

func (emptyRefreshRows) Next() bool  { return false }
func (emptyRefreshRows) Err() error  { return nil }
func (emptyRefreshRows) Close()      {}

func (db *refreshLaunchesDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return refreshLaunchesRow(func(dest ...any) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		db.mu.Lock()
		defer db.mu.Unlock()
		name, _, _ := strings.Cut(strings.TrimPrefix(sql, "-- name: "), " :")
		switch name {
		case "CoordinatorCountRunningDispatches":
			var running int32
			for _, st := range db.statuses {
				if st == coordinator.DispatchQueued || st == coordinator.DispatchRunning || st == coordinator.DispatchStalled {
					running++
				}
			}
			*dest[0].(*int32) = running
		case "CoordinatorHasSkippedForPlan":
			*dest[0].(*bool) = false
		case "CoordinatorCountFailedForPlan":
			*dest[0].(*int64) = 0
		case "CoordinatorUpsertPendingDispatch":
			taskKey := args[1].(string)
			if db.failUpsertFor != "" && taskKey == db.failUpsertFor {
				return db.failUpsertErr
			}
			id := int64(1)
			if taskKey == "VRN-2" {
				id = 2
			}
			if db.statuses[id] == "" {
				db.statuses[id] = coordinator.DispatchPendingConfirm
			}
			*dest[0].(*int64) = id
			*dest[2].(*string) = taskKey
			*dest[4].(*string) = args[3].(string)
			*dest[10].(*string) = db.statuses[id]
		case "CoordinatorApproveDispatch":
			id := args[0].(int64)
			db.statuses[id] = coordinator.DispatchQueued
			*dest[0].(*int64) = id
			*dest[10].(*string) = coordinator.DispatchQueued
		case "CoordinatorIncrementWaveUsed":
			if db.afterWaveIncOnce != nil && !db.waveIncCalled {
				db.waveIncCalled = true
				db.afterWaveIncOnce()
			}
		case "CoordinatorGetDispatchByID":
			id := args[0].(int64)
			*dest[0].(*int64) = id
			*dest[10].(*string) = db.statuses[id]
		case "CoordinatorFinishDispatch":
			id := args[0].(int64)
			db.statuses[id] = args[1].(string)
			if db.finishMsgs == nil {
				db.finishMsgs = make(map[int64]string)
			}
			db.finishMsgs[id] = args[3].(string)
			db.finishCalls++
			*dest[0].(*int64) = id
			*dest[10].(*string) = db.statuses[id]
		default:
			db.t.Fatalf("unexpected query %q", name)
		}
		return nil
	})
}

type refreshLaunchesRow func(...any) error

func (r refreshLaunchesRow) Scan(dest ...any) error { return r(dest...) }
