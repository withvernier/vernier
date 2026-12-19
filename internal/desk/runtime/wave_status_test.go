package runtime

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"vernier/internal/desk/dbgen"
)

type waveReaderFixture struct {
	rows               []dbgen.WaveListWorkersByWaveIDRow
	parent             dbgen.WaveGetParentRunTaintRow
	readErr, parentErr error
	wave               string
	parentID           int64
}

func (f *waveReaderFixture) WaveListWorkersByWaveID(_ context.Context, id string) ([]dbgen.WaveListWorkersByWaveIDRow, error) {
	f.wave = id
	return f.rows, f.readErr
}
func (f *waveReaderFixture) WaveGetParentRunTaint(_ context.Context, id int64) (dbgen.WaveGetParentRunTaintRow, error) {
	f.parentID = id
	return f.parent, f.parentErr
}

func TestWaveStatusLineage(t *testing.T) {
	now := time.Now()
	before := now.Add(-time.Hour)
	n := int32(42)
	f := &waveReaderFixture{
		rows: []dbgen.WaveListWorkersByWaveIDRow{
			{ID: 10, ParentRunID: 9, TaskID: "t", Number: &n, Part: "R2", AllowedPaths: []byte(`["a/"]`), SessionMode: "wave_worker", Tainted: true, TaintedAt: &now, TaintEndorsedBy: "operator", TaintEndorsedAt: &before},
			{ID: 11, ParentRunID: 9, TaskID: "t", Number: &n, Part: "R2", SessionMode: "quarantine_spoke", EndedAt: &now, Tainted: true, TaintedAt: &before, TaintEndorsedAt: &now, TaintEndorsedBy: "operator"},
		},
		parent: dbgen.WaveGetParentRunTaintRow{Tainted: true, TaintSource: "parent", TaintedAt: &now},
	}
	got, err := WaveStatus(t.Context(), f, "wave")
	if err != nil || got.Status != "active" || got.TaskKey != "VRN-42" || got.Part != "R2" || got.TaskID != "t" || f.wave != "wave" || f.parentID != 9 {
		t.Fatalf("wave: %+v, %v", got, err)
	}
	if len(got.Workers) != 2 || !slices.Equal(got.Workers[0].AllowedPaths, []string{"a/"}) || got.Workers[1].AllowedPaths == nil {
		t.Fatalf("worker paths: %+v", got.Workers)
	}
	if !got.LineageTainted || !got.ParentTainted || len(got.TaintedRuns) != 2 || got.TaintedRuns[0].RunID != 10 || got.TaintedRuns[1].RunID != 9 || got.TaintedRuns[1].TaintSource != "parent" {
		t.Fatalf("unexpected lineage: %+v", got)
	}
	f.rows[0].EndedAt = &now
	f.rows[0].TaintEndorsedAt = &now
	f.parent.Tainted = false
	got, err = WaveStatus(t.Context(), f, "wave")
	if err != nil || got.Status != "completed" || got.LineageTainted || got.ParentTainted || got.TaintedRuns == nil || len(got.TaintedRuns) != 0 {
		t.Fatalf("completed wave: %+v, %v", got, err)
	}
}

func TestWaveStatusRejectsIncompleteData(t *testing.T) {
	f := &waveReaderFixture{readErr: context.Canceled}
	if _, err := WaveStatus(t.Context(), f, "missing"); !errors.Is(err, context.Canceled) {
		t.Fatalf("worker read: %v", err)
	}
	f.readErr = nil
	if _, err := WaveStatus(t.Context(), f, "missing"); !errors.Is(err, ErrWaveNotFound) {
		t.Fatalf("empty wave: %v", err)
	}
	f.rows = []dbgen.WaveListWorkersByWaveIDRow{{ID: 1, ParentRunID: 2, AllowedPaths: []byte("malformed")}}
	if _, err := WaveStatus(t.Context(), f, "wave"); err == nil || f.parentID != 0 {
		t.Fatalf("malformed paths: %v", err)
	}
	f.rows[0].AllowedPaths = nil
	f.parentErr = context.DeadlineExceeded
	if got, err := WaveStatus(t.Context(), f, "wave"); !errors.Is(err, f.parentErr) || f.parentID != 2 || got.Status != "" || got.Workers != nil {
		t.Fatalf("missing parent taint must not look clean: %+v, %v", got, err)
	}
}
