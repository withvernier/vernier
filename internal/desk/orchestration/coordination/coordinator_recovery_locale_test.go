package coordination

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"vernier/internal/desk/dbgen"
)

func TestDefaultInspectPGIDProcessesUsesCLocale(t *testing.T) {
	t.Run("real_ps_under_non_english_locale", func(t *testing.T) {
		t.Setenv("LC_ALL", "ru_RU.UTF-8")
		t.Setenv("LC_TIME", "ru_RU.UTF-8")
		t.Setenv("LANG", "ru_RU.UTF-8")

		selfPID := os.Getpid()
		selfPGID := syscall.Getpgrp()

		procs, err := defaultInspectPGIDProcesses(selfPID, selfPGID)
		if err != nil {
			t.Fatalf("defaultInspectPGIDProcesses failed: %v", err)
		}

		var found *OrphanProcInfo
		for i := range procs {
			if procs[i].PID == selfPID {
				found = &procs[i]
				break
			}
		}
		if found == nil {
			t.Fatalf("current process pid=%d pgid=%d not found in %+v", selfPID, selfPGID, procs)
		}
		if found.PGID != selfPGID {
			t.Fatalf("unexpected pgid: got %d, want %d", found.PGID, selfPGID)
		}
		if found.StartedAt.IsZero() {
			t.Fatalf("expected non-zero StartedAt parsed from C-locale lstart, got %+v", *found)
		}
		if found.Comm == "" || found.Args == "" {
			t.Fatalf("expected non-empty Comm and Args, got %+v", *found)
		}
		if found.StartedAt.After(time.Now().Add(time.Minute)) {
			t.Fatalf("unexpected future StartedAt %v (now=%v)", found.StartedAt, time.Now())
		}
	})

	t.Run("overrides_lc_all_env_for_ps", func(t *testing.T) {
		dir := t.TempDir()
		envCapturePath := filepath.Join(dir, "lc_all.txt")
		fakePS := filepath.Join(dir, "ps")
		script := "#!/bin/sh\n" +
			"printf '%s' \"${LC_ALL:-}\" > \"$VRN_TEST_LC_ALL_OUT\"\n" +
			"if [ \"${LC_ALL:-}\" = \"C\" ]; then\n" +
			"  printf '  4242   4242 Fri Dec 25 18:10:00 2026 worker worker --flag value\\n'\n" +
			"else\n" +
			"  printf '  4242   4242 пятница, 25 декабря 2026 г. 18:10:00 worker worker --flag value\\n'\n" +
			"fi\n"
		if err := os.WriteFile(fakePS, []byte(script), 0o755); err != nil {
			t.Fatalf("write fake ps: %v", err)
		}

		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
		t.Setenv("VRN_TEST_LC_ALL_OUT", envCapturePath)
		t.Setenv("LC_ALL", "ru_RU.UTF-8")
		t.Setenv("LC_TIME", "ru_RU.UTF-8")
		t.Setenv("LANG", "ru_RU.UTF-8")

		procs, err := defaultInspectPGIDProcesses(4242, 4242)
		if err != nil {
			t.Fatalf("defaultInspectPGIDProcesses failed: %v", err)
		}

		captured, err := os.ReadFile(envCapturePath)
		if err != nil {
			t.Fatalf("read captured LC_ALL: %v", err)
		}
		if string(captured) != "C" {
			t.Fatalf("expected ps to run with LC_ALL=C, got %q", string(captured))
		}

		if len(procs) != 1 {
			t.Fatalf("expected 1 proc, got %d (%+v)", len(procs), procs)
		}
		wantStart := time.Date(2026, time.December, 25, 18, 10, 0, 0, time.Local)
		p := procs[0]
		if p.PID != 4242 || p.PGID != 4242 {
			t.Fatalf("unexpected PID/PGID: %+v", p)
		}
		if !p.StartedAt.Equal(wantStart) {
			t.Fatalf("unexpected StartedAt: got %v, want %v", p.StartedAt, wantStart)
		}
		if p.Comm != "worker" || p.Args != "worker --flag value" {
			t.Fatalf("unexpected Comm/Args: %+v", p)
		}

		dispatchStart := wantStart.Add(-2 * time.Second)
		if !isVerifiedOrphanGroup(procs, dbgen.CoordinatorDispatch{
			Pid:       4242,
			Pgid:      4242,
			StartedAt: &dispatchStart,
		}) {
			t.Fatalf("expected orphan group to verify by parsed StartedAt: %+v", p)
		}
	})
}
