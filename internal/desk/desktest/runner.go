package desktest

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// RunOwner is called only by desk.test before the normal test flags are parsed.
// The owner uses real Desk migrations and seed data, without a production import
// of either testing or the desk package in any leaf.
func RunOwner(start func() (*Cluster, error), args []string, callerEnv []string) int {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer cancel()
	cluster, err := start()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer cluster.Close()
	if args[0] == "--desktest-serve" {
		// Standalone leaf package. EOF on the parent pipe also covers test crashes.
		fmt.Println(cluster.Socket())
		done := make(chan struct{})
		go func() { _, _ = io.Copy(io.Discard, os.Stdin); close(done) }()
		select {
		case <-done:
			return 0
		case <-ctx.Done():
			return 1
		}
	}
	if len(args) < 2 {
		return 2
	}
	cmd := exec.CommandContext(ctx, args[1], append([]string{"test"}, args[2:]...)...)
	cmd.Env = append(callerEnv, SocketEnv+"="+cluster.Socket())
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		if status, ok := err.(*exec.ExitError); ok {
			return status.ExitCode()
		}
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// Suite is package-scoped. Call Close after m.Run and use Database only in
// tests that need PostgreSQL. Pure tests never probe for PG or start a server.
type Suite struct {
	once    sync.Once
	cluster *Cluster
	err     error
}

func (s *Suite) Database(t testing.TB, template string) (string, *pgxpool.Pool) {
	t.Helper()
	skip := strings.TrimSpace(os.Getenv("VRN_SKIP_PG_TESTS"))
	if testing.Short() || skip == "1" || strings.EqualFold(skip, "true") {
		t.Skip("PostgreSQL integration test disabled")
	}
	s.once.Do(func() {
		if packageDirErr != nil {
			s.err = packageDirErr
			return
		}
		if s.err = trackFixtureInputs(packageDir); s.err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if dir := InheritedSocket(); dir != "" {
			s.cluster, s.err = Attach(ctx, dir)
		} else {
			s.cluster, s.err = standalone(ctx)
		}
	})
	if s.err != nil {
		t.Fatal(s.err)
	}
	return s.cluster.Database(t, template)
}

func (s *Suite) Close() {
	if s.cluster != nil {
		s.cluster.Close()
	}
}

func ownerTempBase() (string, error) {
	base := strings.TrimSpace(os.Getenv("GOTMPDIR"))
	if base == "" {
		return "", nil
	}
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", err
	}
	return base, nil
}

// Only an isolated 'go test ./internal/desk/<leaf>' needs a local owner.
// Do not use a partial copy of the schema to bootstrap an independent package.
func standalone(ctx context.Context) (*Cluster, error) {
	tmpBase, err := ownerTempBase()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(tmpBase, "vrn-owner-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	binary := filepath.Join(dir, "desk.test")
	build := exec.CommandContext(ctx, "go", "test", "-trimpath", "-c", "-o", binary, "vernier/internal/desk")
	if out, err := build.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("build test PG owner: %w: %s", err, out)
	}
	cmd := exec.Command(binary, "--desktest-serve")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, err
	}
	pgid := cmd.Process.Pid
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()
	var stopOnce sync.Once
	stop := func(immediate bool) {
		stopOnce.Do(func() {
			stopOwnerGroup(stdin, pgid, waitCh, immediate)
		})
	}
	ready := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(stdout).ReadString('\n')
		ready <- strings.TrimSpace(line)
	}()
	select {
	case <-ctx.Done():
		stop(true)
		return nil, ctx.Err()
	case socket := <-ready:
		c, err := Attach(ctx, socket)
		if err != nil {
			stop(true)
			return nil, err
		}
		c.externalStop = func() { stop(false) }
		return c, nil
	}
}

func stopOwnerGroup(stdin io.Closer, pgid int, waitCh <-chan error, immediate bool) {
	if stdin != nil {
		_ = stdin.Close()
	}
	exited := false
	if !immediate {
		select {
		case err := <-waitCh:
			exited = true
			if err == nil && (pgid <= 0 || syscall.Kill(-pgid, 0) == syscall.ESRCH) {
				return
			}
		case <-time.After(2 * time.Second):
		}
	}
	if pgid > 0 {
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
	}
	if !exited {
		select {
		case <-waitCh:
			exited = true
		case <-time.After(2 * time.Second):
		}
	} else if pgid > 0 && syscall.Kill(-pgid, 0) != syscall.ESRCH {
		time.Sleep(200 * time.Millisecond)
	}
	if pgid > 0 && (!exited || syscall.Kill(-pgid, 0) != syscall.ESRCH) {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
	}
	if !exited {
		select {
		case <-waitCh:
		case <-time.After(2 * time.Second):
		}
	}
}
