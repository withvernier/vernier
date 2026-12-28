package traceimport

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"vernier/plugins/trace-import/internal/coordinator"
)

const (
	maxTraceJSONLBytes            = 4 << 20
	maxTraceJSONLLineBytes        = 256 << 10
	maxTraceJSONLRecords          = 16 << 10
	maxTraceJSONLDiscoveryEntries = 4096
	maxTraceJSONLSessions         = 256

	traceImportNoEvidence traceImportSkip = "no_tool_evidence"
	traceImportBatchLimit traceImportSkip = "batch_limit"
)

type traceJSONLEpisode struct {
	SessionDigest string
	ObservedAt    time.Time
	Trace         coordinator.EpisodeTrace
}

type traceJSONLBatch struct {
	Episodes []traceJSONLEpisode
	Skipped  map[traceImportSkip]int
}

func (b *traceJSONLBatch) add(episode traceJSONLEpisode, err error) {
	if err == nil {
		b.Episodes = append(b.Episodes, episode)
		return
	}
	var reason traceImportSkip
	if !errors.As(err, &reason) {
		reason = traceImportPayloadUnavailable
	}
	if b.Skipped == nil {
		b.Skipped = make(map[traceImportSkip]int)
	}
	b.Skipped[reason]++
}

// importClaudeTraceSessions reads the supported direct project/session.jsonl
// layout. The lossy project directory names only locate candidate envelopes.
func importClaudeTraceSessions(ctx context.Context, scope traceImportScope, projectsRoot string) (traceJSONLBatch, error) {
	if scope.repo.commonDir == "" {
		return traceJSONLBatch{}, traceImportCheckoutUnverified
	}
	sessions, err := discoverClaudeTraceSessions(projectsRoot)
	if err != nil {
		return traceJSONLBatch{}, err
	}
	ids := make([]string, 0, len(sessions))
	for id := range sessions {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	var batch traceJSONLBatch
	for i, id := range ids {
		switch {
		case sessions[id] == "":
			batch.add(traceJSONLEpisode{}, traceImportOwnershipConflict)
		case ctx.Err() != nil || i >= maxTraceJSONLSessions:
			batch.add(traceJSONLEpisode{}, traceImportBatchLimit)
		default:
			episode, err := readClaudeTraceSession(ctx, scope, projectsRoot, sessions[id], id)
			batch.add(episode, err)
		}
	}
	return batch, nil
}

func discoverClaudeTraceSessions(projectsRoot string) (map[string]string, error) {
	if !filepath.IsAbs(projectsRoot) {
		return nil, traceImportSourceUnavailable
	}
	root, err := os.OpenRoot(projectsRoot)
	if err != nil {
		return nil, traceImportSourceUnavailable
	}
	defer root.Close()
	remaining := maxTraceJSONLDiscoveryEntries
	dirs, err := readClaudeTraceDirectory(root, ".", &remaining)
	if err != nil {
		return nil, err
	}
	sessions := make(map[string]string)
	for _, dir := range dirs {
		if !dir.IsDir() || !strings.HasPrefix(dir.Name(), "-") {
			continue
		}
		files, err := readClaudeTraceDirectory(root, dir.Name(), &remaining)
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			id, ok := strings.CutSuffix(file.Name(), ".jsonl")
			if !ok || file.IsDir() || !validTraceJSONLID(id) {
				continue
			}
			if _, duplicate := sessions[id]; duplicate {
				sessions[id] = ""
			} else {
				sessions[id] = filepath.Join(dir.Name(), file.Name())
			}
		}
	}
	return sessions, nil
}

func readClaudeTraceDirectory(root *os.Root, name string, remaining *int) ([]os.DirEntry, error) {
	dir, err := root.Open(name)
	if err != nil {
		return nil, traceImportSourceUnavailable
	}
	defer dir.Close()
	entries, err := dir.ReadDir(*remaining + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, traceImportSourceUnavailable
	}
	if len(entries) > *remaining {
		return nil, traceImportBatchLimit
	}
	*remaining -= len(entries)
	return entries, nil
}

type claudeTraceRow struct {
	kind       string
	message    json.RawMessage
	bashResult json.RawMessage
}

func readClaudeTraceSession(ctx context.Context, scope traceImportScope, root, name, id string) (traceJSONLEpisode, error) {
	file, err := openTraceImportSource(root, name)
	if err != nil {
		return traceJSONLEpisode{}, err
	}
	defer file.Close()

	// Retain opaque message blocks from the same scan that proves ownership.
	// No tool body is decoded until every envelope claim has been checked.
	owners := make(map[string]bool)
	var rows []claudeTraceRow
	var observed time.Time
	var prefixBytes int
	err = scanTraceJSONL(ctx, file, func(line []byte) error {
		prefixBytes += len(line) + 1
		if len(owners) == 0 && prefixBytes > maxTraceImportMetadataBytes {
			return traceImportOwnershipOversized
		}
		if len(bytes.TrimSpace(line)) == 0 {
			return nil
		}
		record, ok := parseTraceJSONObject(line)
		if !ok {
			return traceImportOwnershipMalformed
		}
		kind := traceJSONField[string](record, "type")
		if err := verifyClaudeTraceEnvelope(ctx, scope, owners, id, kind, record); err != nil {
			return err
		}
		if len(owners) == 0 || !claudeTraceSessionRecord(kind) || record["sessionId"] == nil {
			return nil
		}
		when := traceJSONField[time.Time](record, "timestamp").UTC()
		if observed.IsZero() && !when.IsZero() {
			observed = when
		}
		if kind == "assistant" || kind == "user" {
			rows = append(rows, claudeTraceRow{kind, record["message"], record["toolUseResult"]})
		}
		return nil
	})
	if err != nil {
		return traceJSONLEpisode{}, err
	}
	if len(owners) == 0 {
		return traceJSONLEpisode{}, traceImportOwnershipMissing
	}
	var tools traceJSONLTools
	for _, row := range rows {
		decodeClaudeTraceTools(&tools, row)
	}
	return projectTraceJSONLEpisode(id, observed, tools.events)
}

func verifyClaudeTraceEnvelope(ctx context.Context, scope traceImportScope, owners map[string]bool, id, kind string, record traceJSONObject) error {
	if record["sessionId"] != nil {
		claimed := traceJSONField[string](record, "sessionId")
		if !validTraceJSONLID(claimed) {
			return traceImportOwnershipMalformed
		}
		if claimed != id {
			return traceImportOwnershipConflict
		}
	}
	if len(owners) == 0 && (!claudeTraceSessionRecord(kind) || record["cwd"] == nil || record["sessionId"] == nil) {
		switch kind {
		case "file-history-snapshot", "queue-operation":
			if record["cwd"] == nil {
				return nil
			}
		}
		return traceImportOwnershipMissing
	}
	if record["cwd"] == nil {
		return nil
	}
	cwd := traceJSONField[string](record, "cwd")
	if owners[cwd] {
		return nil
	}
	if len(owners) >= maxTraceImportOwnerPaths {
		return traceImportOwnershipOversized
	}
	err := scope.readPayload(ctx, []string{cwd}, func() error { return nil })
	if errors.Is(err, traceImportRepositoryMismatch) && len(owners) != 0 {
		return traceImportOwnershipConflict
	}
	if err != nil {
		return err
	}
	owners[cwd] = true
	return nil
}

func claudeTraceSessionRecord(kind string) bool {
	return kind == "user" || kind == "assistant" || kind == "system"
}

func decodeClaudeTraceTools(tools *traceJSONLTools, row claudeTraceRow) {
	message, ok := parseTraceJSONObject(row.message)
	if !ok || traceJSONField[string](message, "role") != row.kind {
		return
	}
	blocks := traceJSONField[[]json.RawMessage](message, "content")
	for _, raw := range blocks {
		block, ok := parseTraceJSONObject(raw)
		if !ok {
			continue
		}
		switch blockType := traceJSONField[string](block, "type"); {
		case row.kind == "assistant" && blockType == "tool_use":
			id := traceJSONField[string](block, "id")
			input, _ := parseTraceJSONObject(block["input"])
			if validTraceJSONLID(id) {
				tools.call(id, traceJSONField[string](block, "name") == "Bash", traceJSONField[string](input, "command"))
			}
		case row.kind == "user" && blockType == "tool_result":
			id := traceJSONField[string](block, "tool_use_id")
			if validTraceJSONLID(id) {
				tools.result(id, claudeTraceResult(block, row.bashResult, len(blocks) == 1))
			}
		}
	}
}

func claudeTraceResult(block traceJSONObject, rawBashResult json.RawMessage, singleBlock bool) coordinator.EpisodeImportEventKind {
	isError := traceJSONField[*bool](block, "is_error")
	exitCode := traceJSONField[*int](block, "exit_code")
	if singleBlock && rawBashResult != nil {
		result, ok := parseTraceJSONObject(rawBashResult)
		if !ok {
			return coordinator.EpisodeImportInconclusive
		}
		interrupted := traceJSONField[*bool](result, "interrupted")
		if interrupted == nil || *interrupted || traceJSONField[*string](result, "stdout") == nil {
			return coordinator.EpisodeImportInconclusive
		}
		if result["exitCode"] != nil {
			nativeCode := traceJSONField[*int](result, "exitCode")
			if nativeCode == nil || (block["exit_code"] != nil && (exitCode == nil || *exitCode != *nativeCode)) {
				return coordinator.EpisodeImportInconclusive
			}
			exitCode = nativeCode
		}
		// Native Bash result objects can supply the successful completion
		// evidence even when the tool_result block omits its exit status.
		if block["exit_code"] == nil && result["exitCode"] == nil && isError != nil && !*isError {
			return coordinator.EpisodeImportSucceeded
		}
	}
	if isError == nil || exitCode == nil || *isError != (*exitCode != 0) {
		return coordinator.EpisodeImportInconclusive
	}
	return traceJSONLExitOutcome(*exitCode)
}

type traceJSONObject map[string]json.RawMessage

// Parse only the object's outer keys. Nested values remain opaque until their
// callers explicitly decode a fixture-supported field.
func parseTraceJSONObject(raw []byte) (traceJSONObject, bool) {
	if !utf8.Valid(raw) {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	token, err := dec.Token()
	if err != nil || token != json.Delim('{') {
		return nil, false
	}
	object := make(traceJSONObject)
	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		if err != nil || !ok || object[key] != nil {
			return nil, false
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return nil, false
		}
		object[key] = value
	}
	token, err = dec.Token()
	return object, err == nil && token == json.Delim('}') &&
		len(bytes.TrimSpace(raw[dec.InputOffset():])) == 0
}

func traceJSONField[T any](object traceJSONObject, key string) T {
	var value T
	if raw := object[key]; raw != nil && json.Unmarshal(raw, &value) != nil {
		var zero T
		return zero
	}
	return value
}

func scanTraceJSONL(ctx context.Context, r io.Reader, visit func([]byte) error) error {
	limited := &io.LimitedReader{R: r, N: maxTraceJSONLBytes + 1}
	scan := bufio.NewScanner(limited)
	scan.Buffer(nil, maxTraceJSONLLineBytes)
	for n := 0; scan.Scan(); n++ {
		if ctx.Err() != nil || n >= maxTraceJSONLRecords {
			return traceImportPayloadUnavailable
		}
		if err := visit(scan.Bytes()); err != nil {
			return err
		}
	}
	if scan.Err() != nil || limited.N == 0 {
		return traceImportPayloadUnavailable
	}
	return nil
}

func validTraceJSONLID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for _, c := range id {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') &&
			(c < '0' || c > '9') && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

type traceJSONLToolCall struct {
	command    string
	kind       coordinator.EpisodeImportEventKind
	pytestExit bool
}

type traceJSONLTools struct {
	calls  map[string]traceJSONLToolCall
	events []coordinator.EpisodeImportEvent
}

func (t *traceJSONLTools) call(id string, shell bool, command string) {
	if t.calls == nil {
		t.calls = make(map[string]traceJSONLToolCall)
	}
	kind := classifyTraceJSONLCall(shell, command)
	args := strings.Fields(command)
	call := traceJSONLToolCall{command: command, kind: kind, pytestExit: kind == coordinator.EpisodeImportTestCall &&
		len(args) > 0 && args[0] == "pytest"}
	if earlier, exists := t.calls[id]; exists && earlier != call {
		call = traceJSONLToolCall{kind: coordinator.EpisodeImportOtherCall}
	}
	t.calls[id] = call
	t.events = append(t.events, coordinator.EpisodeImportEvent{CallID: id, Kind: call.kind})
}

func (t *traceJSONLTools) result(id string, kind coordinator.EpisodeImportEventKind) {
	// pytest reserves exit 1 for failed tests. For other runners an exit
	// status of 1 can also describe setup errors, so it remains inconclusive.
	if kind == coordinator.EpisodeImportFailed && !t.calls[id].pytestExit {
		kind = coordinator.EpisodeImportInconclusive
	}
	t.events = append(t.events, coordinator.EpisodeImportEvent{CallID: id, Kind: kind})
}

func classifyTraceJSONLCall(shell bool, command string) coordinator.EpisodeImportEventKind {
	// An exit status for a compound shell program cannot prove the outcome
	// of one command inside it.
	if shell && !strings.ContainsAny(command, "|&;<>()`$\\\"'\r\n") {
		if coordinator.IsTestCommand(command) {
			return coordinator.EpisodeImportTestCall
		}
		args := strings.Fields(command)
		if len(args) == 4 && args[0] == "git" && args[1] == "restore" && args[2] == "--" &&
			filepath.IsLocal(args[3]) && len(coordinator.ExtractGitRevertTargets(command)) > 0 {
			return coordinator.EpisodeImportRevertCall
		}
	}
	return coordinator.EpisodeImportOtherCall
}

func traceJSONLExitOutcome(code int) coordinator.EpisodeImportEventKind {
	switch code {
	case 0:
		return coordinator.EpisodeImportSucceeded
	case 1:
		return coordinator.EpisodeImportFailed
	default:
		return coordinator.EpisodeImportInconclusive
	}
}

func projectTraceJSONLEpisode(id string, when time.Time, events []coordinator.EpisodeImportEvent) (traceJSONLEpisode, error) {
	trace := coordinator.ProjectImportedEpisode(events)
	if trace.TotalSteps == 0 || when.IsZero() {
		return traceJSONLEpisode{}, traceImportNoEvidence
	}
	digest := sha256.Sum256([]byte(id))
	return traceJSONLEpisode{SessionDigest: hex.EncodeToString(digest[:]), ObservedAt: when.UTC(), Trace: trace}, nil
}
