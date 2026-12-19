package agentcli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/eval"
	"vernier/internal/security"
)

const (
	artifactMaxImageBytes = 2 << 20   // 2 MiB
	artifactMaxTextBytes  = 256 << 10 // 256 KiB
)

var (
	cliScrubBearerRe     = regexp.MustCompile(`(?i)\b(Bearer\s+)([A-Za-z0-9._~+/=-]{8,})`)
	cliScrubKnownTokenRe = regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9_]{20,}|github_pat_[A-Za-z0-9_]{20,}|AKIA[0-9A-Z]{16}|sk-[A-Za-z0-9_-]{20,})\b`)
	cliScrubKVSecretRe   = regexp.MustCompile(`(?i)\b([A-Za-z0-9_]*(?:password|passwd|secret|api_?key|access_token|refresh_token|client_secret|auth_token|private_key|token)\s*=\s*)([^\s&"'` + "`" + `;,}\]]+)`)
)

func init() {
	passthroughCommandHelp["artifact"] = `Использование:
  vrn agent artifact attach -kind KIND -file PATH [-run ID] [-request ID] [-task VRN-N] [-part R1] [-caption TEXT] [-group KEY] [-variant before|after|desktop|mobile] [-dir DIR]

Прикрепить доказательство приёмки (скриншот или лог) к активному запуску или запросу ревью.

Подкоманды:
  attach             Загрузить файл доказательства (PNG/WebP/JPEG <= 2 МиБ, text/plain или application/json <= 256 КиБ)

Виды (-kind):
  screenshot         Скриншот интерфейса (image/png, image/webp, image/jpeg)
  command_log        Лог выполнения команды (text/plain, application/json)
  http_trace         HTTP-трассировка (text/plain, application/json)
  terminal_capture   Вывод терминала/CLI (text/plain, application/json)`

	if !slices.Contains(publicAgentCommands, "artifact") {
		publicAgentCommands = append(publicAgentCommands, "artifact")
	}
}

func (c client) artifactCommand(ctx context.Context, args []string) (object, error) {
	if len(args) == 0 {
		return nil, errors.New("укажите подкоманду artifact: attach")
	}
	sub, tail := strings.ToLower(strings.TrimSpace(args[0])), args[1:]
	switch sub {
	case "attach":
		return c.artifactAttachCommand(ctx, tail)
	default:
		return nil, fmt.Errorf("неизвестная подкоманда artifact %q (доступно: attach)", sub)
	}
}

func (c client) artifactAttachCommand(ctx context.Context, args []string) (object, error) {
	f := flags("artifact attach")
	runID := f.Int64("run", 0, "")
	requestID := f.Int64("request", 0, "")
	taskFlag := f.String("task", "", "")
	partFlag := f.String("part", "", "")
	kindFlag := f.String("kind", "", "")
	filePath := f.String("file", "", "")
	caption := f.String("caption", "", "")
	groupKey := f.String("group", "", "")
	variantFlag := f.String("variant", "", "")
	dirFlag := f.String("dir", ".", "")
	if err := f.Parse(normalizeLegacySubFlags(args)); err != nil || f.NArg() != 0 {
		return nil, errors.New("использование: vrn agent artifact attach -kind KIND -file PATH [-run ID] [-request ID] [-task VRN-N] [-part R1] [-caption TEXT] [-group KEY] [-variant before|after|desktop|mobile] [-dir DIR]")
	}
	if *runID < 0 || *requestID < 0 {
		return nil, errors.New("значения -run и -request должны быть >= 0")
	}
	kind := strings.ToLower(strings.TrimSpace(*kindFlag))
	if !isAllowedCLIArtifactKind(kind) {
		return nil, fmt.Errorf("недопустимый -kind %q (ожидается screenshot, command_log, http_trace или terminal_capture)", *kindFlag)
	}
	variant := strings.ToLower(strings.TrimSpace(*variantFlag))
	if !isAllowedCLIArtifactVariant(variant) {
		return nil, fmt.Errorf("недопустимый -variant %q (ожидается before, after, desktop или mobile)", *variantFlag)
	}
	trimmedFile := strings.TrimSpace(*filePath)
	if trimmedFile == "" {
		return nil, errors.New("укажите путь к файлу через -file")
	}

	data, mediaType, err := readAndValidateArtifactFile(trimmedFile, kind)
	if err != nil {
		return nil, err
	}
	absDir := resolveEvalWorkDir(*dirFlag)
	treeSHA, err := detectGitTreeSHA(ctx, absDir)
	if err != nil {
		return nil, err
	}

	taskKey := strings.ToUpper(strings.TrimSpace(*taskFlag))
	partKey := strings.ToUpper(strings.TrimSpace(*partFlag))
	resolvedRun := *runID
	resolvedReq := *requestID
	if resolvedRun == 0 && resolvedReq == 0 && (taskKey == "" || partKey == "") {
		bound, _, _, stateErr, runErr := c.resolveHookRunWithTaint(ctx, absDir, taskKey, partKey, "", 0)
		if stateErr == nil && runErr == nil && bound != nil {
			resolvedRun = bound.RunID
			if taskKey == "" {
				taskKey = bound.TaskKey
			}
			if partKey == "" {
				partKey = bound.Part
			}
		}
	}
	if resolvedRun == 0 && resolvedReq == 0 && (taskKey == "" || partKey == "") {
		return nil, errors.New("укажите -run ID, -request ID или пару -task VRN-N -part R1 (активный запуск не найден)")
	}

	payload := object{
		"request_id":     resolvedReq,
		"run_id":         resolvedRun,
		"task_key":       taskKey,
		"part_key":       partKey,
		"tree_sha":       treeSHA,
		"kind":           kind,
		"provenance":     "agent_uploaded",
		"caption":        strings.TrimSpace(*caption),
		"group_key":      strings.TrimSpace(*groupKey),
		"variant":        variant,
		"media_type":     mediaType,
		"content_base64": base64.StdEncoding.EncodeToString(data),
	}
	return c.postReviewArtifact(ctx, payload)
}

func (c client) postReviewArtifact(ctx context.Context, payload object) (object, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	res, err := c.doDesk(ctx, http.MethodPost, "/api/review-artifacts", raw, "")
	if err != nil {
		return nil, deskclient.UnwrapProjectIsolationError(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusCreated {
		if reason := refusalReason(res); reason != "" {
			return nil, fmt.Errorf("POST /api/review-artifacts (HTTP %d): %s", res.StatusCode, reason)
		}
		if res.StatusCode >= 500 {
			return nil, fmt.Errorf("%w: HTTP %d", errTemporary, res.StatusCode)
		}
		return nil, fmt.Errorf("POST /api/review-artifacts: HTTP %d", res.StatusCode)
	}
	const limit = 1 << 20
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errTemporary, err)
	}
	var out object
	if len(body) > limit || json.Unmarshal(body, &out) != nil {
		return nil, errors.New("не удалось прочитать ответ Vernier")
	}
	return out, nil
}

func isAllowedCLIArtifactKind(kind string) bool {
	switch kind {
	case "screenshot", "command_log", "http_trace", "terminal_capture":
		return true
	default:
		return false
	}
}

func isAllowedCLIArtifactVariant(variant string) bool {
	switch variant {
	case "", "before", "after", "desktop", "mobile":
		return true
	default:
		return false
	}
}

func readAndValidateArtifactFile(filePath, kind string) ([]byte, string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, "", fmt.Errorf("не удалось открыть файл %q: %w", filePath, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, "", fmt.Errorf("не удалось прочитать метаданные %q: %w", filePath, err)
	}
	if info.IsDir() {
		return nil, "", fmt.Errorf("путь %q является каталогом, ожидается файл", filePath)
	}
	maxCap := artifactMaxTextBytes
	if kind == "screenshot" {
		maxCap = artifactMaxImageBytes
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(maxCap)+1))
	if err != nil {
		return nil, "", fmt.Errorf("не удалось прочитать файл %q: %w", filePath, err)
	}
	if len(data) == 0 {
		return nil, "", errors.New("файл артефакта пуст")
	}
	if len(data) > maxCap {
		return nil, "", fmt.Errorf("файл превышает лимит %d байт для kind=%s", maxCap, kind)
	}
	mediaType, err := detectCLIArtifactMediaType(filePath, kind, data)
	if err != nil {
		return nil, "", err
	}
	return data, mediaType, nil
}

func detectCLIArtifactMediaType(filePath, kind string, data []byte) (string, error) {
	ext := strings.ToLower(filepath.Ext(filePath))
	switch ext {
	case ".svg", ".svgz", ".html", ".htm", ".xhtml", ".js", ".mjs":
		return "", fmt.Errorf("запрещённый тип файла %q (разрешены только PNG, WebP, JPEG, text/plain, application/json)", ext)
	}
	if kind == "screenshot" {
		detected := http.DetectContentType(data)
		switch detected {
		case "image/png":
			if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
				return "image/png", nil
			}
		case "image/jpeg":
			if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
				return "image/jpeg", nil
			}
		case "image/webp":
			if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
				return "image/webp", nil
			}
		}
		return "", fmt.Errorf("содержимое %q не является валидным PNG, WebP или JPEG (обнаружен %s)", filePath, detected)
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return "", errors.New("текстовый артефакт должен быть валидным UTF-8 без NUL-байтов")
	}
	if ext == ".json" {
		if !json.Valid(data) {
			return "", errors.New("файл с расширением .json не содержит валидный JSON")
		}
		return "application/json", nil
	}
	if ext == "" && json.Valid(bytes.TrimSpace(data)) && (bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) || bytes.HasPrefix(bytes.TrimSpace(data), []byte("["))) {
		return "application/json", nil
	}
	return "text/plain", nil
}

func detectGitTreeSHA(ctx context.Context, dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		dir = "."
	}
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--verify", "HEAD^{tree}")
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("не удалось определить HEAD^{tree} в %q: %w", dir, err)
	}
	sha := strings.ToLower(strings.TrimSpace(string(out)))
	if !fullSHAPattern.MatchString(sha) {
		return "", fmt.Errorf("некорректный tree_sha %q", sha)
	}
	return sha, nil
}

// recordEvalReportArtifact best-effort uploads the full sanitized combined command log
// of an isolated evaluation run to POST /api/review-artifacts with provenance=harness_captured.
func (c client) recordEvalReportArtifact(ctx context.Context, dir string, report eval.Report) bool {
	if report.DirtyAfterEval || len(report.Checks) == 0 {
		return false
	}
	logText := formatEvalCombinedLog(report)
	caption := formatEvalArtifactCaption(formatEvalTestCommands(report.Checks), report.Passed)
	return c.postHarnessEvalArtifact(ctx, dir, report.CommitSHA, report.TreeSHA, caption, logText)
}

// recordRegressionReportArtifact best-effort uploads the sanitized combined regression log
// to POST /api/review-artifacts with provenance=harness_captured.
func (c client) recordRegressionReportArtifact(ctx context.Context, dir string, report eval.RegressionReport) bool {
	if report.HeadRun.DirtyAfterEval || report.BaseRun.DirtyAfterEval {
		return false
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Regression evaluate: %s\nverdict: %s\n", report.TestID, report.Verdict)
	fmt.Fprintf(&b, "base: commit=%s tree=%s exit=%d duration_ms=%d\n", report.Base.CommitSHA, report.Base.TreeSHA, report.BaseRun.ExitCode, report.BaseRun.DurationMS)
	if strings.TrimSpace(report.BaseRun.Output) != "" {
		b.WriteString(report.BaseRun.Output)
		if !strings.HasSuffix(report.BaseRun.Output, "\n") {
			b.WriteByte('\n')
		}
	}
	fmt.Fprintf(&b, "\nhead: commit=%s tree=%s exit=%d duration_ms=%d\n", report.Head.CommitSHA, report.Head.TreeSHA, report.HeadRun.ExitCode, report.HeadRun.DurationMS)
	if strings.TrimSpace(report.HeadRun.Output) != "" {
		b.WriteString(report.HeadRun.Output)
		if !strings.HasSuffix(report.HeadRun.Output, "\n") {
			b.WriteByte('\n')
		}
	}
	caption := formatEvalArtifactCaption("regression "+report.TestID, report.Passed && report.Verdict == eval.VerdictConfirmed)
	return c.postHarnessEvalArtifact(ctx, dir, report.Head.CommitSHA, report.Head.TreeSHA, caption, b.String())
}

func formatEvalCombinedLog(report eval.Report) string {
	var b strings.Builder
	status := "FAIL"
	if report.Passed {
		status = "PASS"
	}
	fmt.Fprintf(&b, "evaluate status=%s commit=%s tree=%s evidence=%s\n", status, report.CommitSHA, report.TreeSHA, report.EvidenceSHA256)
	for i, ch := range report.Checks {
		chStatus := "FAIL"
		if ch.Passed {
			chStatus = "PASS"
		}
		fmt.Fprintf(&b, "\n=== [%d] %s (%s, exit=%d, %dms) ===\n", i+1, ch.Command, chStatus, ch.ExitCode, ch.DurationMS)
		if ch.Output != "" {
			b.WriteString(ch.Output)
			if !strings.HasSuffix(ch.Output, "\n") {
				b.WriteByte('\n')
			}
		}
	}
	return b.String()
}

func formatEvalArtifactCaption(cmdSummary string, passed bool) string {
	verdict := "FAIL"
	if passed {
		verdict = "PASS"
	}
	cmdSummary = strings.Join(strings.Fields(strings.ReplaceAll(cmdSummary, "\x00", "")), " ")
	caption := fmt.Sprintf("evaluate %s: %s", verdict, cmdSummary)
	if utf8.RuneCountInString(caption) > 220 {
		runes := []rune(caption)
		caption = string(runes[:217]) + "..."
	}
	return caption
}

func trimTailUTF8(raw string, maxBytes int) string {
	clean := strings.ReplaceAll(raw, "\x00", "")
	clean = strings.ToValidUTF8(clean, "")
	if len(clean) <= maxBytes {
		return clean
	}
	const prefix = "...[truncated head; tail preserved]...\n"
	keep := maxBytes - len(prefix)
	if keep <= 0 {
		return clean[len(clean)-maxBytes:]
	}
	tail := clean[len(clean)-keep:]
	for len(tail) > 0 && !utf8.ValidString(tail) {
		tail = tail[1:]
	}
	return prefix + tail
}

func (c client) postHarnessEvalArtifact(ctx context.Context, dir, commitSHA, treeSHA, caption, logText string) bool {
	commitSHA = strings.ToLower(strings.TrimSpace(commitSHA))
	treeSHA = strings.ToLower(strings.TrimSpace(treeSHA))
	if !fullSHAPattern.MatchString(commitSHA) || !fullSHAPattern.MatchString(treeSHA) {
		return false
	}
	absDir := resolveEvalWorkDir(dir)
	if absDir == "" {
		return false
	}
	if redacted, _, err := security.Redact(ctx, logText); err == nil {
		logText = redacted
	}
	logText = cliScrubKnownTokenRe.ReplaceAllString(logText, "[REDACTED:token]")
	logText = cliScrubBearerRe.ReplaceAllString(logText, "${1}[REDACTED:bearer]")
	logText = cliScrubKVSecretRe.ReplaceAllString(logText, "${1}[REDACTED:secret]")
	logText = trimTailUTF8(logText, artifactMaxTextBytes)
	if strings.TrimSpace(logText) == "" {
		return false
	}

	reqCtx, cancel := context.WithTimeout(ctx, evalOutcomeSyncTimeout)
	defer cancel()

	bound, _, _, stateErr, runErr := c.resolveHookRunWithTaint(reqCtx, absDir, "", "", "", 0)
	if stateErr != nil || runErr != nil || bound == nil {
		return false
	}
	if bound.HeadSHA != "" && !strings.EqualFold(strings.TrimSpace(bound.HeadSHA), commitSHA) {
		return false
	}

	payload := object{
		"request_id":     int64(0),
		"run_id":         bound.RunID,
		"task_key":       bound.TaskKey,
		"part_key":       bound.Part,
		"tree_sha":       treeSHA,
		"kind":           "command_log",
		"provenance":     "harness_captured",
		"caption":        caption,
		"group_key":      "",
		"variant":        "",
		"media_type":     "text/plain",
		"content_base64": base64.StdEncoding.EncodeToString([]byte(logText)),
	}
	out, err := c.postReviewArtifact(reqCtx, payload)
	if err != nil {
		return false
	}
	if idVal, ok := out["id"].(float64); ok && idVal > 0 {
		return true
	}
	return false
}
