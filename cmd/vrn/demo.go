package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"vernier/internal/agentcli/deskclient"
)

const defaultDemoPort = 8792

var (
	demoOpenReadyTimeout = 90 * time.Second
	runDemoDeskFn        = runDemoDesk
	isPortListeningFn    = isPortListening
)

// DemoCmd launches a zero-config local training Sliding Desk without requiring
// manual PostgreSQL 17 setup in PATH.
type DemoCmd struct {
	Data   string `name:"data" help:"Каталог данных учебного Desk (по умолчанию ~/.vernier-demo)."`
	PGMode string `name:"pg-mode" default:"auto" help:"Режим PostgreSQL 17: auto, system или managed."`
	UIDir  string `name:"ui-dir" help:"Каталог живых файлов UI на диске вместо встроенных ресурсов."`
	Open   bool   `name:"open" help:"Открыть учебный Sliding Desk в браузере после запуска."`
	Reset  bool   `name:"reset" help:"Очистить каталог данных учебного Desk перед запуском."`
}

func (c *DemoCmd) Run(env *ctxRunEnv) error {
	port, err := resolveDemoPort(env.port, env.portExplicit)
	if err != nil {
		return err
	}
	pgMode, err := normalizeDemoPGMode(c.PGMode)
	if err != nil {
		return err
	}
	dataDir, err := resolveDemoDataDir(c.Data)
	if err != nil {
		return err
	}
	demoURL := deskclient.LocalBaseURL(port) + "/#inbox"
	if isPortListeningFn(port) {
		if c.Reset {
			return fmt.Errorf("порт %d уже занят; остановите учебный сервер командой \"vrn desk stop --port %d\" перед --reset", port, port)
		}
		return fmt.Errorf("порт %d уже занят; откройте %s или остановите сервер командой \"vrn desk stop --port %d\"", port, demoURL, port)
	}
	if c.Reset {
		if err := resetDemoDataDir(dataDir); err != nil {
			return err
		}
	}

	deskArgs := []string{
		"-port", strconv.Itoa(port),
		"-data", dataDir,
		"-pg-mode", pgMode,
	}
	if uiDir := strings.TrimSpace(c.UIDir); uiDir != "" {
		deskArgs = append(deskArgs, "-ui-dir", uiDir)
	}

	fmt.Fprintf(env.out, "Vernier demo -> %s (data: %s, pg-mode: %s)\n", demoURL, dataDir, pgMode)

	runCtx, cancel := context.WithCancel(env.ctx)
	defer cancel()

	var openDone chan struct{}
	if c.Open {
		probeCtx := withProbeDataDir(runCtx, dataDir)
		openDone = make(chan struct{})
		go func() {
			defer close(openDone)
			if _, err := waitDeskReady(probeCtx, port, nil, demoOpenReadyTimeout); err == nil {
				_ = openBrowserURLFn(runCtx, demoURL)
			}
		}()
	}

	err = runDemoDeskFn(runCtx, deskArgs, pgMode, env.in, env.out, env.errOut)
	cancel()
	if openDone != nil {
		<-openDone
	}
	return err
}

func resolveDemoPort(rootPort int, explicit bool) (int, error) {
	port := defaultDemoPort
	if explicit {
		port = rootPort
	}
	if port < 1 || port > 65535 {
		return 0, errors.New("порт должен быть в диапазоне 1..65535")
	}
	return port, nil
}

func normalizeDemoPGMode(raw string) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(raw))
	if mode == "" {
		return "auto", nil
	}
	switch mode {
	case "auto", "system", "managed":
		return mode, nil
	default:
		return "", fmt.Errorf("некорректный --pg-mode %q (доступны: auto, system, managed)", raw)
	}
}

func resolveDemoDataDir(explicit string) (string, error) {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return filepath.Abs(trimmed)
	}
	if envDir := strings.TrimSpace(os.Getenv("VRN_DEMO_DATA_DIR")); envDir != "" {
		return filepath.Abs(envDir)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("не удалось определить домашний каталог; укажите --data")
	}
	return filepath.Join(home, ".vernier-demo"), nil
}

func resolvePathForResetGuard(path string) string {
	clean := filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved)
	}
	return clean
}

func isSameOrSubpath(path, base string) bool {
	cleanPath := filepath.Clean(path)
	cleanBase := filepath.Clean(base)
	return cleanPath == cleanBase || strings.HasPrefix(cleanPath, cleanBase+string(filepath.Separator))
}

func checkDemoResetPathSafe(cleanDir string) error {
	resolvedDir := resolvePathForResetGuard(cleanDir)
	if cleanDir == "/" || cleanDir == "." || resolvedDir == "/" || resolvedDir == "." {
		return fmt.Errorf("отказ очищать небезопасный каталог %q", cleanDir)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cleanHome := filepath.Clean(home)
		resolvedHome := resolvePathForResetGuard(cleanHome)
		if cleanDir == cleanHome || resolvedDir == resolvedHome {
			return errors.New("отказ очищать домашний каталог через --reset")
		}
		prodDir := filepath.Join(cleanHome, ".vernier")
		resolvedProd := resolvePathForResetGuard(prodDir)
		if isSameOrSubpath(cleanDir, prodDir) || isSameOrSubpath(resolvedDir, resolvedProd) {
			return errors.New("отказ очищать рабочий каталог ~/.vernier через vrn demo --reset")
		}
	}
	return nil
}

func checkLivePostmasterPID(cleanDir string) error {
	pidPath := filepath.Join(cleanDir, "postgres", "postmaster.pid")
	raw, err := os.ReadFile(pidPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("чтение %s: %w", pidPath, err)
	}
	firstLine, _, _ := strings.Cut(string(raw), "\n")
	pid, err := strconv.Atoi(strings.TrimSpace(firstLine))
	if err != nil {
		return nil
	}
	if pid < 0 {
		pid = -pid
	}
	if pid > 0 && isProcessAlive(pid) {
		return fmt.Errorf("в каталоге %q обнаружен активный кластер PostgreSQL (postmaster.pid, PID %d); остановите сервер перед --reset", cleanDir, pid)
	}
	return nil
}

func isProcessAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func resetDemoDataDir(dir string) error {
	cleanDir := filepath.Clean(dir)
	if err := checkDemoResetPathSafe(cleanDir); err != nil {
		return err
	}
	entries, err := os.ReadDir(cleanDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	if _, err := os.Stat(filepath.Join(cleanDir, "desk.v1")); err != nil {
		return fmt.Errorf("каталог %q не содержит маркер Vernier (desk.v1); очистка через --reset отменена", cleanDir)
	}

	// Non-blocking exclusive flock on desk.lock to prevent wiping a live vrn-desk data dir.
	lockPath := filepath.Join(cleanDir, "desk.lock")
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return fmt.Errorf("не удалось открыть %s для проверки блокировки: %w", lockPath, err)
	}
	defer lockFile.Close()
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("каталог %q занят запущенным процессом vrn-desk (desk.lock); остановите сервер перед --reset", cleanDir)
	}
	defer func() { _ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN) }()

	if err := checkLivePostmasterPID(cleanDir); err != nil {
		return err
	}
	return os.RemoveAll(cleanDir)
}

func runDemoDesk(ctx context.Context, subArgs []string, pgMode string, in io.Reader, out, errOut io.Writer) error {
	bin, err := resolveDeskBinaryFn()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, bin, subArgs...)
	cmd.Env = append(os.Environ(), "VRN_PG_MODE="+pgMode)
	cmd.Stdin = in
	cmd.Stdout = out
	cmd.Stderr = errOut
	return cmd.Run()
}

func hasExplicitPortFlag(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return false
		}
		if a == "-port" || a == "--port" || strings.HasPrefix(a, "-port=") || strings.HasPrefix(a, "--port=") {
			return true
		}
	}
	return false
}
