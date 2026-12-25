package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"vernier/internal/agentcli"
	"vernier/internal/agentcli/deskclient"
)

var (
	errDeskNotRunning      = errors.New("vrn-desk не запущен")
	deskPortReleaseTimeout = 5 * time.Second
	deskReadyTimeout       = 10 * time.Second
	deskPollInterval       = 100 * time.Millisecond

	resolveDeskBinaryFn   = resolveDeskBinary
	openBrowserURLFn      = openBrowserURL
	findDeskPIDsOnPortFn  = findDeskPIDsOnPort
	signalDeskPIDFn       = signalDeskPID
	waitPortReleasedFn    = waitPortReleased
	startDeskBackgroundFn = startDeskBackground
	probeDeskRevisionFn   = probeDeskRevision
	openTaskKeyRe         = regexp.MustCompile(`^(?:VRN|vrn|task|TASK)-([1-9][0-9]*)$`)
	openReviewKeyRe       = regexp.MustCompile(`^(?:review|REVIEW)-([1-9][0-9]*)$`)
	openMsgKeyRe          = regexp.MustCompile(`^(?:msg|MSG)-([1-9][0-9]*)$`)
)

func resolveDeskBinary() (string, error) {
	if explicit := strings.TrimSpace(os.Getenv("VRN_DESK_BIN")); explicit != "" {
		if st, err := os.Stat(explicit); err == nil && !st.IsDir() {
			return explicit, nil
		}
		return "", fmt.Errorf("VRN_DESK_BIN=%q не найден", explicit)
	}
	if exe, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		sibling := filepath.Join(filepath.Dir(exe), "vrn-desk")
		if st, err := os.Stat(sibling); err == nil && !st.IsDir() {
			return sibling, nil
		}
	}
	if path, err := exec.LookPath("vrn-desk"); err == nil {
		return path, nil
	}
	return "", errors.New(`бинарник "vrn-desk" не найден рядом с vrn или в PATH (задайте VRN_DESK_BIN или установите vrn-desk)`)
}

func runDeskDelegated(ctx context.Context, subArgs []string, in io.Reader, out, errOut io.Writer) error {
	bin, err := resolveDeskBinaryFn()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, bin, subArgs...)
	cmd.Stdin = in
	cmd.Stdout = out
	cmd.Stderr = errOut
	return cmd.Run()
}

func runDeskCommandEnv(env *ctxRunEnv, args []string) error {
	if agentcli.WantsHelp(args) {
		return printOperatorHelp(env.out, "desk")
	}
	if len(args) == 0 {
		return errors.New("использование: vrn desk <start|stop|restart|status> [флаги vrn-desk]")
	}
	if env.target.Remote {
		switch args[0] {
		case "status":
			return runRemoteDeskStatus(env)
		case "start", "serve", "stop", "restart":
			return formatRemoteDeskUnsupported(args[0])
		default:
			return fmt.Errorf("неизвестная подкоманда vrn desk %q (доступны: start, stop, restart, status)", args[0])
		}
	}
	if env.targetErr != nil {
		switch args[0] {
		case "start", "serve", "restart":
			// Команды запуска сервера сохраняют дефолт 8791, когда живой Desk ещё не запущен.
		case "stop":
			if !hasPortFlag(args[1:]) {
				_ = json.NewEncoder(env.out).Encode(map[string]any{
					"ok": false, "stopped": false, "running": false, "error": env.targetErr.Error(),
				})
				return env.targetErr
			}
		case "status":
			_ = json.NewEncoder(env.out).Encode(map[string]any{
				"ok": false, "running": false, "error": env.targetErr.Error(),
			})
			return env.targetErr
		}
	}
	return runDeskCommand(env.ctx, env.port, args, env.in, env.out, env.errOut)
}

func runDeskCommand(ctx context.Context, port int, args []string, in io.Reader, out, errOut io.Writer) error {
	if agentcli.WantsHelp(args) {
		return printOperatorHelp(out, "desk")
	}
	if len(args) == 0 {
		return errors.New("использование: vrn desk <start|stop|restart|status> [флаги vrn-desk]")
	}
	switch args[0] {
	case "status":
		return runDeskStatus(ctx, port, out)
	case "start", "serve":
		_, rest, err := normalizeDeskArgs(port, args[1:])
		if err != nil {
			return err
		}
		return runDeskDelegated(ctx, rest, in, out, errOut)
	case "stop":
		return runDeskStop(ctx, port, args[1:], out)
	case "restart":
		return runDeskRestart(ctx, port, args[1:], out)
	default:
		return fmt.Errorf("неизвестная подкоманда vrn desk %q (доступны: start, stop, restart, status)", args[0])
	}
}

func normalizeDeskArgs(defaultPort int, args []string) (int, []string, error) {
	effectivePort := defaultPort
	hasPort := false
	out := make([]string, 0, len(args)+2)
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-port" || a == "--port":
			if i+1 >= len(args) {
				return 0, nil, errors.New("флаг -port требует номер порта")
			}
			p, err := parseValidPort(args[i+1])
			if err != nil {
				return 0, nil, err
			}
			effectivePort = p
			hasPort = true
			out = append(out, "-port", args[i+1])
			i++
		case strings.HasPrefix(a, "-port=") || strings.HasPrefix(a, "--port="):
			_, val, _ := strings.Cut(a, "=")
			p, err := parseValidPort(val)
			if err != nil {
				return 0, nil, err
			}
			effectivePort = p
			hasPort = true
			out = append(out, "-port="+val)
		case a == "--ui-dir":
			out = append(out, "-ui-dir")
		case strings.HasPrefix(a, "--ui-dir="):
			out = append(out, "-"+a[2:])
		case a == "--pg-mode":
			out = append(out, "-pg-mode")
		case strings.HasPrefix(a, "--pg-mode="):
			out = append(out, "-"+a[2:])
		default:
			out = append(out, a)
		}
	}
	if !hasPort && effectivePort > 0 {
		out = append([]string{"-port", strconv.Itoa(effectivePort)}, out...)
	}
	return effectivePort, out, nil
}

func parseValidPort(raw string) (int, error) {
	p, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || p < 1 || p > 65535 {
		return 0, fmt.Errorf("некорректный порт %q (ожидается 1..65535)", raw)
	}
	return p, nil
}

func stopDeskOnPort(ctx context.Context, port int) ([]int, error) {
	pids, err := findDeskPIDsOnPortFn(ctx, port)
	if err != nil {
		return nil, err
	}
	for _, pid := range pids {
		if sigErr := signalDeskPIDFn(pid); sigErr != nil {
			return pids, fmt.Errorf("не удалось остановить vrn-desk (PID %d): %w", pid, sigErr)
		}
	}
	if err := waitPortReleasedFn(ctx, port, deskPortReleaseTimeout); err != nil {
		return pids, err
	}
	return pids, nil
}

func waitPortReleased(ctx context.Context, port int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if !isPortListening(port) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("порт %d не освободился за %s после остановки vrn-desk", port, timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(deskPollInterval):
		}
	}
}

func runDeskStop(ctx context.Context, port int, args []string, out io.Writer) error {
	effectivePort, _, err := normalizeDeskArgs(port, args)
	if err != nil {
		return err
	}
	pids, stopErr := stopDeskOnPort(ctx, effectivePort)
	deskURL := deskclient.LocalBaseURL(effectivePort)
	if errors.Is(stopErr, errDeskNotRunning) {
		return json.NewEncoder(out).Encode(map[string]any{
			"ok":      true,
			"stopped": false,
			"running": false,
			"url":     deskURL,
		})
	}
	if stopErr != nil {
		_ = json.NewEncoder(out).Encode(map[string]any{
			"ok":      false,
			"stopped": false,
			"url":     deskURL,
			"error":   stopErr.Error(),
		})
		return stopErr
	}
	return json.NewEncoder(out).Encode(map[string]any{
		"ok":           true,
		"stopped":      true,
		"running":      false,
		"stopped_pids": pids,
		"url":          deskURL,
	})
}

func runDeskRestart(ctx context.Context, port int, args []string, out io.Writer) error {
	effectivePort, forwarded, err := normalizeDeskArgs(port, args)
	if err != nil {
		return err
	}
	bin, err := resolveDeskBinaryFn()
	if err != nil {
		return err
	}
	stoppedPIDs, stopErr := stopDeskOnPort(ctx, effectivePort)
	if stopErr != nil && !errors.Is(stopErr, errDeskNotRunning) {
		return stopErr
	}
	startupDir, _ := os.MkdirTemp("", "vrn-desk-startup-")
	if startupDir != "" {
		defer os.RemoveAll(startupDir)
	}
	pid, logPath, exitCh, err := startDeskBackgroundFn(bin, forwarded, effectivePort, startupDir)
	if err != nil {
		return err
	}
	probeCtx := withProbeDataDir(ctx, extractDataDirFromArgs(forwarded))
	rev, err := waitDeskReadyWithProgress(probeCtx, effectivePort, exitCh, startupDir, deskReadyTimeout)
	deskURL := deskclient.LocalBaseURL(effectivePort)
	if err != nil {
		_ = json.NewEncoder(out).Encode(map[string]any{
			"ok":           false,
			"restarted":    false,
			"stopped_pids": stoppedPIDs,
			"pid":          pid,
			"url":          deskURL,
			"log_path":     logPath,
			"error":        err.Error(),
		})
		return err
	}
	payload := map[string]any{
		"ok":           true,
		"restarted":    true,
		"stopped_pids": stoppedPIDs,
		"pid":          pid,
		"url":          deskURL,
		"rev":          rev,
		"args":         forwarded,
	}
	if logPath != "" {
		payload["log_path"] = logPath
	}
	return json.NewEncoder(out).Encode(payload)
}

func deskLogFilePath(port int) string {
	dir := strings.TrimSpace(os.Getenv("VRN_DATA_DIR"))
	if dir == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			dir = filepath.Join(home, ".vernier")
		} else {
			dir = os.TempDir()
		}
	}
	return filepath.Join(dir, fmt.Sprintf("vrn-desk-%d.log", port))
}

func startDeskBackground(bin string, args []string, port int, startupDir string) (int, string, <-chan error, error) {
	logPath := deskLogFilePath(port)
	var logFile *os.File
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err == nil {
		if f, ferr := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); ferr == nil {
			logFile = f
		}
	}
	if logFile == nil {
		logPath = ""
		if f, ferr := os.OpenFile(os.DevNull, os.O_WRONLY, 0); ferr == nil {
			logFile = f
		}
	}

	cmd := exec.Command(bin, args...)
	configureDetachedDeskCmd(cmd)
	cmd.Env = append(os.Environ(), "VRN_DESK_STARTUP_DIR="+startupDir)
	cmd.Stdin = nil
	if logFile != nil {
		cmd.Stdout = logFile
		cmd.Stderr = logFile
	}
	if err := cmd.Start(); err != nil {
		if logFile != nil {
			_ = logFile.Close()
		}
		return 0, logPath, nil, fmt.Errorf("не удалось запустить vrn-desk: %w", err)
	}
	if logFile != nil {
		_ = logFile.Close()
	}
	exitCh := make(chan error, 1)
	go func() {
		exitCh <- cmd.Wait()
	}()
	return cmd.Process.Pid, logPath, exitCh, nil
}

type probeDataDirCtxKey struct{}

func withProbeDataDir(ctx context.Context, dataDir string) context.Context {
	trimmed := strings.TrimSpace(dataDir)
	if trimmed == "" {
		return ctx
	}
	return context.WithValue(ctx, probeDataDirCtxKey{}, trimmed)
}

func probeDataDirFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(probeDataDirCtxKey{}).(string)
	return strings.TrimSpace(v)
}

func extractDataDirFromArgs(args []string) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-data" || a == "--data" {
			if i+1 < len(args) {
				return strings.TrimSpace(args[i+1])
			}
			return ""
		}
		if strings.HasPrefix(a, "-data=") || strings.HasPrefix(a, "--data=") {
			_, val, _ := strings.Cut(a, "=")
			return strings.TrimSpace(val)
		}
	}
	return ""
}

func loadOperatorTokenCandidates(port int, dataDir string) []string {
	var paths []string
	if dir := strings.TrimSpace(dataDir); dir != "" {
		paths = append(paths, filepath.Join(dir, "operator.token"))
	}
	if dir := strings.TrimSpace(os.Getenv("VRN_DATA_DIR")); dir != "" {
		paths = append(paths, filepath.Join(dir, "operator.token"))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		workTok := filepath.Join(home, ".vernier", "operator.token")
		demoTok := filepath.Join(home, ".vernier-demo", "operator.token")
		if port == defaultDemoPort {
			paths = append(paths, demoTok, workTok)
		} else {
			paths = append(paths, workTok, demoTok)
		}
	}
	seenPath := map[string]bool{}
	seenTok := map[string]bool{}
	var tokens []string
	for _, path := range paths {
		clean := filepath.Clean(path)
		if seenPath[clean] {
			continue
		}
		seenPath[clean] = true
		raw, err := os.ReadFile(clean)
		if err != nil {
			continue
		}
		tok := strings.TrimSpace(string(raw))
		if len(tok) < 32 || seenTok[tok] {
			continue
		}
		seenTok[tok] = true
		tokens = append(tokens, tok)
	}
	return tokens
}

func doProbeDeskRevision(ctx context.Context, hc *http.Client, url, bearerToken string, asAgent bool) (int64, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, 0, err
	}
	req.Header.Set("X-VRN-Desk", "1")
	if bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+bearerToken)
	} else if asAgent {
		req.Header.Set("X-VRN-Actor", "agent")
	}
	res, err := hc.Do(req)
	if err != nil {
		return 0, 0, err
	}
	defer res.Body.Close()
	var rev int64
	_ = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&rev)
	return rev, res.StatusCode, nil
}

func probeDeskRevision(ctx context.Context, port int) (int64, int, error) {
	probeURL := deskclient.LocalBaseURL(port) + "/api/revision"
	tr, err := deskclient.BuildHTTPTransport("")
	if err != nil {
		tr = &http.Transport{Proxy: http.ProxyFromEnvironment}
	}
	defer tr.CloseIdleConnections()
	hc := &http.Client{Timeout: 3 * time.Second, Transport: tr}
	dataDir := probeDataDirFromContext(ctx)

	for _, tok := range loadOperatorTokenCandidates(port, dataDir) {
		rev, status, err := doProbeDeskRevision(ctx, hc, probeURL, tok, false)
		if err != nil {
			return 0, 0, err
		}
		if status == http.StatusOK {
			return rev, status, nil
		}
		if status != http.StatusUnauthorized && status != http.StatusForbidden {
			return rev, status, nil
		}
	}
	// Fallback to read-only agent allowlist on GET /api/revision when no matching operator.token exists.
	return doProbeDeskRevision(ctx, hc, probeURL, "", true)
}

func runRemoteDeskStatus(env *ctxRunEnv) error {
	deskURL := env.baseURL()
	c, err := env.deskClient("operator")
	if err != nil {
		_ = json.NewEncoder(env.out).Encode(map[string]any{
			"ok": false, "running": false, "url": deskURL, "error": err.Error(),
		})
		return err
	}
	defer c.Close()
	res, err := c.DoDesk(env.ctx, http.MethodGet, "/api/revision", nil, "")
	if err != nil {
		unwrapped := deskclient.UnwrapProjectIsolationError(err)
		_ = json.NewEncoder(env.out).Encode(map[string]any{
			"ok": false, "running": false, "url": deskURL, "error": unwrapped.Error(),
		})
		return unwrapped
	}
	defer res.Body.Close()
	var rev int64
	_ = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&rev)
	ok := res.StatusCode == http.StatusOK
	_ = json.NewEncoder(env.out).Encode(map[string]any{
		"ok": ok, "running": ok, "url": deskURL, "rev": rev, "status": res.StatusCode,
	})
	if !ok {
		return fmt.Errorf("vrn-desk HTTP %d", res.StatusCode)
	}
	return nil
}

func runDeskStatus(ctx context.Context, port int, out io.Writer) error {
	deskURL := deskclient.LocalBaseURL(port)
	rev, statusCode, err := probeDeskRevisionFn(ctx, port)
	if err != nil {
		_ = json.NewEncoder(out).Encode(map[string]any{
			"ok":      false,
			"running": false,
			"url":     deskURL,
			"error":   err.Error(),
		})
		return err
	}
	ok := statusCode == http.StatusOK
	_ = json.NewEncoder(out).Encode(map[string]any{
		"ok":      ok,
		"running": ok,
		"url":     deskURL,
		"rev":     rev,
		"status":  statusCode,
	})
	if !ok {
		return fmt.Errorf("vrn-desk HTTP %d", statusCode)
	}
	return nil
}

func runBackupCommand(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) error {
	if agentcli.WantsHelp(args) {
		return printOperatorHelp(out, "backup")
	}
	if len(args) == 0 {
		return errors.New("использование: vrn backup <create|verify|restore|prune> [флаги]")
	}
	return runDeskDelegated(ctx, append([]string{"backup"}, args...), in, out, errOut)
}

func mailSectionURLForBase(baseURL, section string) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	sec := strings.TrimSpace(strings.TrimPrefix(section, "#"))
	if sec == "" {
		sec = "inbox"
	}
	lower := strings.ToLower(sec)
	switch lower {
	case "inbox", "tasks", "proposals", "knowledge", "threads", "mail", "day":
		return fmt.Sprintf("%s/#%s", base, lower), nil
	case "activity", "tasks/activity":
		return fmt.Sprintf("%s/#tasks/activity", base), nil
	}
	if m := openTaskKeyRe.FindStringSubmatch(sec); len(m) == 2 {
		return fmt.Sprintf("%s/#task-%s", base, m[1]), nil
	}
	if m := openReviewKeyRe.FindStringSubmatch(sec); len(m) == 2 {
		return fmt.Sprintf("%s/#review-%s", base, m[1]), nil
	}
	if m := openMsgKeyRe.FindStringSubmatch(sec); len(m) == 2 {
		return fmt.Sprintf("%s/#msg-%s", base, m[1]), nil
	}
	return "", fmt.Errorf("неизвестная цель Почты %q (доступны: inbox, tasks, proposals, knowledge, threads, mail, day, activity, VRN-N, review-N, msg-N)", section)
}

func openBrowserURL(ctx context.Context, url string) error {
	var name string
	var args []string
	switch runtime.GOOS {
	case "darwin":
		name = "open"
		args = []string{url}
	case "windows":
		name = "cmd"
		args = []string{"/c", "start", "", url}
	default:
		name = "xdg-open"
		args = []string{url}
	}
	return exec.CommandContext(ctx, name, args...).Start()
}
