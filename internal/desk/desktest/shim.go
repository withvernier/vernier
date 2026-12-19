package desktest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func (c *Cluster) installPGToolShim(blankData string) error {
	shimRoot := filepath.Join(c.dir, "shim")
	shimBin := filepath.Join(shimRoot, "bin")
	if err := os.MkdirAll(shimBin, 0700); err != nil {
		return err
	}
	if realLib := filepath.Clean(filepath.Join(filepath.Dir(c.realBin), "lib")); isDir(realLib) {
		_ = os.Symlink(realLib, filepath.Join(shimRoot, "lib"))
	}
	entries, err := os.ReadDir(c.realBin)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if name := entry.Name(); name != "initdb" && name != "pg_ctl" {
			_ = os.Symlink(filepath.Join(c.realBin, name), filepath.Join(shimBin, name))
		}
	}
	if err := os.WriteFile(filepath.Join(shimBin, "initdb"), []byte(buildInitdbShimScript(c.realBin, blankData)), 0700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(shimBin, "pg_ctl"), []byte(buildPGCtlShimScript(c.realBin, c.trackedFile)), 0700); err != nil {
		return err
	}
	c.shimBin = shimBin
	return nil
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func buildInitdbShimScript(realBin, blankData string) string {
	cloneCmd := `cp -R "$BLANK" "$PGDATA"`
	if runtime.GOOS == "darwin" {
		cloneCmd = `cp -cR "$BLANK" "$PGDATA" 2>/dev/null || cp -R "$BLANK" "$PGDATA"`
	}
	return fmt.Sprintf(`#!/bin/sh
set -eu
REAL_BIN=%s; BLANK=%s; PGDATA=''; PREV=''
for arg in "$@"; do
  if [ "$PREV" = "-D" ]; then PGDATA="$arg"; PREV=""; continue; fi
  case "$arg" in -D) PREV="-D" ;; -D*) PGDATA="${arg#-D}" ;; esac
done
if [ -n "$PGDATA" ] && [ -d "$BLANK" ] && [ ! -e "$PGDATA" ]; then
  if %s; then chmod 0700 "$PGDATA"; exit 0; fi
  rm -rf "$PGDATA"
fi
exec "$REAL_BIN/initdb" "$@"
`, shellSingleQuote(realBin), shellSingleQuote(blankData), cloneCmd)
}

func buildPGCtlShimScript(realBin, trackedFile string) string {
	return fmt.Sprintf(`#!/bin/sh
set -eu
umask 077
REAL_BIN=%s; TRACKED=%s; CLUSTER=%s; PGDATA=''; LOGFILE='/dev/null'; ACTION=''; PREV=''
for arg in "$@"; do
  if [ "$PREV" = "-D" ]; then PGDATA="$arg"; PREV=""; continue; fi
  if [ "$PREV" = "-l" ]; then LOGFILE="$arg"; PREV=""; continue; fi
  case "$arg" in
    -D|-l) PREV="$arg" ;;
    -D*) PGDATA="${arg#-D}" ;;
    -l*) LOGFILE="${arg#-l}" ;;
    start|stop|status|restart|reload|init|initdb|promote|kill) ACTION="$arg" ;;
  esac
done
if [ "$ACTION" = "status" ] && [ -n "$PGDATA" ] && [ ! -f "$PGDATA/postmaster.pid" ]; then exit 3; fi
if [ "$ACTION" != "start" ] || [ -z "$PGDATA" ]; then exec "$REAL_BIN/pg_ctl" "$@"; fi
printf '%%s\n' "$PGDATA" >> "$TRACKED"
"$REAL_BIN/postgres" -D "$PGDATA" -c "cluster_name=$CLUSTER" -c fsync=off -c synchronous_commit=off -c full_page_writes=off -c autovacuum=off -c wal_level=minimal -c max_wal_senders=0 -c checkpoint_timeout=30min -c jit=off </dev/null >>"$LOGFILE" 2>&1 &
PGPID=$!
i=0
while [ "$i" -lt 3000 ]; do
  if ! kill -0 "$PGPID" 2>/dev/null; then tail -n 40 "$LOGFILE" >&2 2>/dev/null || true; exit 1; fi
  if [ -f "$PGDATA/postmaster.pid" ]; then
    pid1=$(sed -n '1p' "$PGDATA/postmaster.pid" 2>/dev/null | tr -d ' \r\n' || true)
    state=$(sed -n '8p' "$PGDATA/postmaster.pid" 2>/dev/null | tr -d ' \r\n' || true)
    if [ "$pid1" = "$PGPID" ] && [ "$state" = "ready" ]; then exit 0; fi
  fi
  sleep 0.01; i=$((i + 1))
done
# The child may have exited during the timeout. Never signal a reused PID.
case "$(ps -p "$PGPID" -o args= 2>/dev/null || true)" in
  "$REAL_BIN/postgres -D $PGDATA -c cluster_name=$CLUSTER -c fsync=off "*) kill -INT "$PGPID" 2>/dev/null || true ;;
esac
tail -n 40 "$LOGFILE" >&2 2>/dev/null || true
exit 1
`, shellSingleQuote(realBin), shellSingleQuote(trackedFile), shellSingleQuote(filepath.Base(filepath.Dir(trackedFile))))
}

func clonePGDataDir(src, dst string) error {
	if runtime.GOOS == "darwin" {
		if _, err := exec.Command("cp", "-cR", src, dst).CombinedOutput(); err == nil {
			return os.Chmod(dst, 0700)
		}
		_ = os.RemoveAll(dst)
	}
	if out, err := exec.Command("cp", "-R", src, dst).CombinedOutput(); err != nil {
		return fmt.Errorf("cp -R %s %s: %w: %s", src, dst, err, strings.TrimSpace(string(out)))
	}
	return os.Chmod(dst, 0700)
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}
