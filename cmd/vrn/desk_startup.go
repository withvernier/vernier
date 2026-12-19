package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"vernier/internal/runtimeconfig"
)

const deskMigrationIdleTimeout = runtimeconfig.MigrationIdle

func startupIdle(dir string, fallback time.Duration) time.Duration {
	raw, err := os.ReadFile(filepath.Join(dir, "migration-idle-ms"))
	if err != nil {
		return fallback
	}
	ms, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil || ms < 1000 || ms > 86400000 {
		return fallback
	}
	return time.Duration(ms) * time.Millisecond
}

// Newest phase first. vrn-desk publishes these markers in the private directory
// for this launch. Only a phase change or growth of the dump extends the wait.
var deskStartupPhases = [...]string{"complete", "migrate", "verify", "backup"}

type deskStartupDeadline struct {
	phase        int
	lastGrowth   time.Time
	at           time.Time
	timeout      time.Duration
	readyTimeout time.Duration
	idleTimeout  time.Duration
}

func newDeskStartupDeadline(now time.Time, readyTimeout, idleTimeout time.Duration) deskStartupDeadline {
	return deskStartupDeadline{
		phase: len(deskStartupPhases), at: now.Add(readyTimeout), timeout: readyTimeout,
		readyTimeout: readyTimeout, idleTimeout: idleTimeout,
	}
}

func (d *deskStartupDeadline) observe(dir string, now time.Time) {
	if dir == "" {
		return
	}
	for rank, phase := range deskStartupPhases {
		if rank > d.phase {
			return
		}
		marker, err := os.Stat(filepath.Join(dir, phase))
		if err != nil || !marker.IsDir() {
			continue
		}
		if rank == d.phase && (phase != "backup" || !marker.ModTime().After(d.lastGrowth)) {
			return
		}
		d.phase, d.lastGrowth = rank, marker.ModTime()
		d.timeout = startupIdle(dir, d.idleTimeout)
		if phase == "complete" {
			d.timeout = d.readyTimeout
		}
		d.at = now.Add(d.timeout)
		return
	}
}

func waitDeskReady(ctx context.Context, port int, exitCh <-chan error, timeout time.Duration) (int64, error) {
	return waitDeskReadyWithProgress(ctx, port, exitCh, "", timeout)
}

func waitDeskReadyWithProgress(ctx context.Context, port int, exitCh <-chan error, startupDir string, timeout time.Duration) (int64, error) {
	deadline := newDeskStartupDeadline(time.Now(), timeout, deskMigrationIdleTimeout)
	for {
		select {
		case exitErr := <-exitCh:
			return 0, deskExitBeforeReady(exitErr)
		case <-ctx.Done():
			return 0, ctx.Err()
		default:
		}

		rev, status, err := probeDeskRevisionFn(ctx, port)
		select {
		case exitErr := <-exitCh:
			return 0, deskExitBeforeReady(exitErr)
		case <-ctx.Done():
			return 0, ctx.Err()
		default:
		}
		if err == nil && status == http.StatusOK {
			return rev, nil
		}
		now := time.Now()
		deadline.observe(startupDir, now)
		if !now.Before(deadline.at) {
			if err == nil {
				err = fmt.Errorf("HTTP %d", status)
			}
			return 0, fmt.Errorf("vrn-desk на порту %d не стал готов за %s (%v)", port, deadline.timeout, err)
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case exitErr := <-exitCh:
			return 0, deskExitBeforeReady(exitErr)
		case <-time.After(deskPollInterval):
		}
	}
}

func deskExitBeforeReady(err error) error {
	if err != nil {
		return fmt.Errorf("vrn-desk завершился до готовности: %w", err)
	}
	return errors.New("vrn-desk завершился до готовности (код 0)")
}
