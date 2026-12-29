package traceimport

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ncruces/go-sqlite3"

	"vernier/plugins/trace-import/internal/coordinator"
)

const (
	codexTraceHistoryDB = "thread_history_1.sqlite"
	codexTraceStateDB   = "state_5.sqlite"
)

type codexTraceSession struct {
	id, cwd   string
	when      time.Time
	paginated bool
}

// importCodexTraceSessions reads the supported layouts beneath CODEX_HOME.
func importCodexTraceSessions(ctx context.Context, scope traceImportScope, home string) (traceJSONLBatch, error) {
	if scope.repo.commonDir == "" {
		return traceJSONLBatch{}, traceImportCheckoutUnverified
	}
	if !filepath.IsAbs(home) {
		return traceJSONLBatch{}, traceImportSourceUnavailable
	}
	root := filepath.Join(home, "sessions")
	batch, rollouts, rolloutErr := importCodexTraceRollouts(ctx, scope, root)
	history, historyErr := importCodexTraceHistory(ctx, scope, home, rollouts, maxTraceJSONLSessions-len(batch.Episodes))
	if errors.Is(rolloutErr, traceImportSourceUnavailable) && errors.Is(historyErr, traceImportSourceUnavailable) {
		return traceJSONLBatch{}, traceImportSourceUnavailable
	}
	for _, err := range []error{rolloutErr, historyErr} {
		if err != nil && !errors.Is(err, traceImportSourceUnavailable) {
			batch.add(traceJSONLEpisode{}, err)
		}
	}
	batch.Episodes = append(batch.Episodes, history.Episodes...)
	for reason, count := range history.Skipped {
		if batch.Skipped == nil {
			batch.Skipped = make(map[traceImportSkip]int)
		}
		batch.Skipped[reason] += count
	}
	slices.SortFunc(batch.Episodes, func(a, b traceJSONLEpisode) int {
		return strings.Compare(a.SessionDigest, b.SessionDigest)
	})
	return batch, nil
}

func importCodexTraceRollouts(ctx context.Context, scope traceImportScope, root string) (traceJSONLBatch, map[string]bool, error) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return traceJSONLBatch{}, nil, traceImportSourceUnavailable
	}
	defer dir.Close()
	remaining := maxTraceJSONLDiscoveryEntries
	var paths []string
	if err := discoverCodexTraceRollouts(dir, ".", 0, &remaining, &paths); err != nil {
		return traceJSONLBatch{}, nil, err
	}
	slices.Sort(paths)
	var batch traceJSONLBatch
	admitted := make(map[string]bool)
	episodes := make(map[string]traceJSONLEpisode)
	for i, path := range paths {
		if i >= maxTraceJSONLSessions || ctx.Err() != nil {
			batch.add(traceJSONLEpisode{}, traceImportBatchLimit)
			break
		}
		id, episode, err := readCodexTraceRolloutFile(ctx, scope, dir.Name(), path)
		if err != nil {
			batch.add(traceJSONLEpisode{}, err)
			continue
		}
		if admitted[id] {
			delete(episodes, id)
			batch.add(traceJSONLEpisode{}, traceImportOwnershipConflict)
			continue
		}
		admitted[id] = true
		episodes[id] = episode
	}
	for _, episode := range episodes {
		batch.add(episode, nil)
	}
	return batch, admitted, nil
}

func discoverCodexTraceRollouts(root *os.Root, path string, depth int, remaining *int, paths *[]string) error {
	entries, err := readClaudeTraceDirectory(root, path, remaining)
	if err != nil {
		return err
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	for _, entry := range entries {
		name := entry.Name()
		child := filepath.Join(path, name)
		switch {
		case entry.IsDir() && depth < 3 && codexTraceDateDirectory(name, depth):
			if err := discoverCodexTraceRollouts(root, child, depth+1, remaining, paths); err != nil {
				return err
			}
		case entry.Type().IsRegular() && strings.HasPrefix(name, "rollout-") && strings.HasSuffix(name, ".jsonl"):
			*paths = append(*paths, child)
		}
	}
	return nil
}

func codexTraceDateDirectory(name string, depth int) bool {
	width := 2
	if depth == 0 {
		width = 4
	}
	return len(name) == width && strings.IndexFunc(name, func(c rune) bool { return c < '0' || c > '9' }) < 0
}

func readCodexTraceRolloutFile(ctx context.Context, scope traceImportScope, root, path string) (string, traceJSONLEpisode, error) {
	file, err := openTraceImportSource(root, path)
	if err != nil {
		return "", traceJSONLEpisode{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", traceJSONLEpisode{}, traceImportSourceUnavailable
	}
	return readCodexTraceRollout(ctx, scope, io.NewSectionReader(file, 0, info.Size()))
}

func readCodexTraceRollout(ctx context.Context, scope traceImportScope, r io.Reader) (string, traceJSONLEpisode, error) {
	session, err := readCodexTraceHeader(r)
	if err != nil {
		return "", traceJSONLEpisode{}, err
	}
	if err := scope.readPayload(ctx, []string{session.cwd}, func() error { return nil }); err != nil {
		return "", traceJSONLEpisode{}, err
	}
	tools := newCodexTraceTools(ctx, scope, session.cwd)
	if err := scanCodexTraceRollout(ctx, r, session, &tools); err != nil {
		return "", traceJSONLEpisode{}, err
	}
	episode, err := projectTraceJSONLEpisode(session.id, session.when, tools.events)
	return session.id, episode, err
}

func readCodexTraceHeader(r io.Reader) (codexTraceSession, error) {
	// Buffered reads can cross the header boundary before ownership is known.
	var line []byte
	var next [1]byte
	for len(line) < maxTraceImportMetadataBytes {
		if _, err := io.ReadFull(r, next[:]); err != nil {
			if len(line) == 0 {
				return codexTraceSession{}, traceImportOwnershipMissing
			}
			return codexTraceSession{}, traceImportOwnershipMalformed
		}
		if next[0] == '\n' {
			return parseCodexTraceHeader(line)
		}
		line = append(line, next[0])
	}
	return codexTraceSession{}, traceImportOwnershipOversized
}

func parseCodexTraceHeader(line []byte) (codexTraceSession, error) {
	record, ok := parseTraceJSONObject(line)
	if !ok {
		return codexTraceSession{}, traceImportOwnershipMalformed
	}
	if traceJSONField[string](record, "type") != "session_meta" {
		return codexTraceSession{}, traceImportOwnershipMissing
	}
	meta, ok := parseTraceJSONObject(record["payload"])
	if !ok {
		return codexTraceSession{}, traceImportOwnershipMalformed
	}
	id, cwd := traceJSONField[string](meta, "id"), traceJSONField[string](meta, "cwd")
	if meta["id"] == nil || meta["cwd"] == nil {
		return codexTraceSession{}, traceImportOwnershipMissing
	}
	when := traceJSONField[time.Time](meta, "timestamp")
	if meta["timestamp"] == nil {
		when = traceJSONField[time.Time](record, "timestamp")
	}
	if !validTraceJSONLID(id) || when.IsZero() {
		return codexTraceSession{}, traceImportOwnershipMalformed
	}
	mode := traceJSONField[string](meta, "history_mode")
	if meta["history_mode"] != nil && mode != "legacy" && mode != "paginated" {
		return codexTraceSession{}, traceImportPayloadUnavailable
	}
	return codexTraceSession{id: id, cwd: cwd, when: when, paginated: mode == "paginated"}, nil
}

func scanCodexTraceRollout(ctx context.Context, r io.Reader, session codexTraceSession, tools *codexTraceTools) error {
	limited := &io.LimitedReader{R: r, N: maxTraceJSONLBytes + 1}
	buffer := bufio.NewReaderSize(limited, maxTraceJSONLLineBytes)
	for n := 0; ; n++ {
		line, err := buffer.ReadSlice('\n')
		if len(line) > 0 && (ctx.Err() != nil || n >= maxTraceJSONLRecords || limited.N == 0) {
			return traceImportPayloadUnavailable
		}
		if err == io.EOF {
			return nil // Only newline-terminated records belong to the snapshot.
		}
		if err != nil {
			return traceImportPayloadUnavailable
		}
		record, ok := parseTraceJSONObject(line)
		if !ok {
			continue
		}
		switch traceJSONField[string](record, "type") {
		case "session_meta":
			return traceImportOwnershipConflict
		case "turn_context":
			turn, valid := parseTraceJSONObject(record["payload"])
			if !valid || !tools.localDirectory(turn["cwd"]) {
				return traceImportOwnershipConflict
			}
		case "response_item":
			if !session.paginated {
				tools.decodeResponse(record["payload"])
			}
		case "event_msg":
			event, _ := parseTraceJSONObject(record["payload"])
			if session.paginated && traceJSONField[string](event, "type") == "item_completed" &&
				traceJSONField[string](event, "thread_id") == session.id {
				tools.decodeCompleted(event["item"], "", true)
			}
		}
	}
}

type codexTraceTools struct {
	traceJSONLTools
	ctx    context.Context
	scope  traceImportScope
	owners map[string]bool
}

func newCodexTraceTools(ctx context.Context, scope traceImportScope, cwd string) codexTraceTools {
	return codexTraceTools{ctx: ctx, scope: scope, owners: map[string]bool{cwd: true}}
}

func (t *codexTraceTools) localDirectory(raw []byte) bool {
	if raw == nil || bytes.Equal(raw, []byte("null")) {
		return true // Older calls inherit the verified session cwd.
	}
	cwd := traceJSONField[string](traceJSONObject{"cwd": raw}, "cwd")
	if strings.HasPrefix(cwd, "file://") {
		u, err := url.Parse(cwd)
		if err != nil || u.Host != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
			return false
		}
		cwd = filepath.FromSlash(u.Path)
	}
	if local, known := t.owners[cwd]; known {
		return local
	}
	if len(t.owners) >= maxTraceImportOwnerPaths {
		return false
	}
	local := t.scope.readPayload(t.ctx, []string{cwd}, func() error { return nil }) == nil
	t.owners[cwd] = local
	return local
}

func (t *codexTraceTools) decodeResponse(raw []byte) {
	item, ok := parseTraceJSONObject(raw)
	id := traceJSONField[string](item, "call_id")
	if !ok || !validTraceJSONLID(id) {
		return
	}
	// Keep the legacy response IDs separate from the paginated item IDs.
	id = "response:" + id
	switch traceJSONField[string](item, "type") {
	case "function_call":
		args, valid := parseTraceJSONObject([]byte(traceJSONField[string](item, "arguments")))
		namespace := traceJSONField[string](item, "namespace")
		shell := valid && traceJSONField[string](item, "name") == "exec_command" &&
			(item["namespace"] == nil || bytes.Equal(item["namespace"], []byte("null")) || namespace == "functions") &&
			t.localDirectory(args["workdir"])
		t.call(id, shell, traceJSONField[string](args, "cmd"))
	case "custom_tool_call":
		t.call(id, false, "")
	case "function_call_output":
		t.result(id, codexTraceLegacyOutcome(traceJSONField[string](item, "output")))
	}
}

// Legacy exec_command output has a fixed harness envelope before process output.
// Anchor the match before subprocess text. Running sessions carry a different status line.
var codexTraceLegacyExit = regexp.MustCompile(`\AChunk ID: [0-9a-f]+\r?\nWall time: [0-9]+(?:\.[0-9]+)? seconds\r?\nProcess exited with code (-?[0-9]+)\r?\n(?:Original token count: [0-9]+\r?\n)?(?:Final output|Output):[ \t]*(?:\r?\n|\z)`)

func codexTraceLegacyOutcome(output string) coordinator.EpisodeImportEventKind {
	matches := codexTraceLegacyExit.FindStringSubmatch(output)
	if len(matches) == 2 {
		if code, err := strconv.Atoi(matches[1]); err == nil {
			return traceJSONLExitOutcome(code)
		}
	}
	return coordinator.EpisodeImportInconclusive
}

func (t *codexTraceTools) decodeCompleted(raw []byte, expectedID string, rollout bool) {
	item, ok := parseTraceJSONObject(raw)
	id := traceJSONField[string](item, "id")
	if !ok || !validTraceJSONLID(id) || (!rollout && id != expectedID) {
		return
	}
	var command, exitKey string
	switch traceJSONField[string](item, "type") {
	case "CommandExecution":
		if !rollout {
			return
		}
		command = codexTraceArgvCommand(traceJSONField[[]string](item, "command"))
		exitKey = "exit_code"
	case "commandExecution":
		if rollout {
			return
		}
		command = codexTraceProjectedCommand(traceJSONField[string](item, "command"))
		exitKey = "exitCode"
	default:
		return
	}
	source := traceJSONField[string](item, "source")
	shell := (item["source"] == nil || source == "agent" || source == "unified_exec_startup" ||
		source == "unifiedExecStartup") && t.localDirectory(item["cwd"])
	id = "item:" + id
	t.call(id, shell, command)
	outcome := coordinator.EpisodeImportInconclusive
	if code := traceJSONField[*int](item, exitKey); traceJSONField[string](item, "status") == "completed" && code != nil {
		outcome = traceJSONLExitOutcome(*code)
	}
	t.result(id, outcome)
}

func codexTraceShellWrapper(shell, option string) bool {
	return slices.Contains([]string{"bash", "sh", "zsh"}, filepath.Base(shell)) && (option == "-c" || option == "-lc")
}

func codexTraceArgvCommand(args []string) string {
	if len(args) == 3 && codexTraceShellWrapper(args[0], args[1]) {
		return args[2]
	}
	for _, arg := range args {
		if arg == "" || strings.ContainsAny(arg, " \t\r\n") {
			return ""
		}
	}
	return strings.Join(args, " ")
}

func codexTraceProjectedCommand(command string) string {
	// SQLite stores an argv shell-joined for presentation. Recognize the simple
	// single-quoted shell wrapper emitted for a command containing spaces.
	prefix, quoted, found := strings.Cut(command, " '")
	args := strings.Fields(prefix)
	if found && len(args) == 2 && codexTraceShellWrapper(args[0], args[1]) {
		if body, closed := strings.CutSuffix(quoted, "'"); closed && !strings.Contains(body, "'") {
			return body
		}
	}
	return command
}

var codexTraceProjectionSchema = []traceSQLiteTable{
	{name: "thread_history_projection_state", primaryKey: "thread_id", columns: map[string]string{"thread_id": "TEXT"}},
	{name: "thread_items", columns: map[string]string{
		"thread_id": "TEXT", "item_id": "TEXT", "rollout_ordinal": "INTEGER", "item_json": "TEXT",
	}},
}

var codexTraceStateSchema = []traceSQLiteTable{
	{name: "threads", primaryKey: "id", columns: map[string]string{"id": "TEXT", "cwd": "TEXT", "created_at": "INTEGER"}},
}

func importCodexTraceHistory(ctx context.Context, scope traceImportScope, home string, rollouts map[string]bool, limit int) (traceJSONLBatch, error) {
	var batch traceJSONLBatch
	stateOpened := false
	read := func(ctx context.Context, state traceSQLiteQuery) error {
		return withTraceSQLite(ctx, home, codexTraceHistoryDB, func(ctx context.Context, history traceSQLiteQuery) error {
			var err error
			batch, err = readCodexTraceHistory(ctx, scope, state, history, rollouts, limit)
			return err
		})
	}
	// The association and tool queries hold both read-only snapshots open.
	err := withTraceSQLite(ctx, home, codexTraceStateDB, func(ctx context.Context, state traceSQLiteQuery) error {
		stateOpened = true
		if err := requireTraceSQLiteSchema(state, codexTraceStateSchema); err != nil {
			return err
		}
		return read(ctx, state)
	})
	if !stateOpened && errors.Is(err, traceImportSourceUnavailable) {
		err = read(ctx, nil)
	}
	if err != nil {
		return traceJSONLBatch{}, err
	}
	return batch, nil
}

func readCodexTraceHistory(ctx context.Context, scope traceImportScope, state, history traceSQLiteQuery, rollouts map[string]bool, limit int) (traceJSONLBatch, error) {
	if err := requireTraceSQLiteSchema(history, codexTraceProjectionSchema); err != nil {
		return traceJSONLBatch{}, err
	}
	var ids []string
	err := history(`
		SELECT CASE WHEN typeof(thread_id) = 'text' AND length(CAST(thread_id AS BLOB)) <= 128 THEN thread_id END
		FROM main.thread_history_projection_state
		ORDER BY thread_id COLLATE BINARY LIMIT ?1`, []any{maxTraceJSONLSessions + 1}, func(row *sqlite3.Stmt) error {
		ids = append(ids, row.ColumnText(0))
		return nil
	})
	if err != nil {
		return traceJSONLBatch{}, err
	}
	var batch traceJSONLBatch
	for i, id := range ids {
		if i >= maxTraceJSONLSessions || ctx.Err() != nil {
			batch.add(traceJSONLEpisode{}, traceImportBatchLimit)
			break
		}
		if rollouts[id] {
			continue
		}
		if len(batch.Episodes) >= limit {
			batch.add(traceJSONLEpisode{}, traceImportBatchLimit)
			break
		}
		session, err := readCodexTraceAssociation(state, id)
		if err == nil {
			err = scope.readPayload(ctx, []string{session.cwd}, func() error { return nil })
		}
		var episode traceJSONLEpisode
		if err == nil {
			episode, err = readCodexTraceItems(ctx, scope, history, session)
		}
		if errors.Is(err, traceImportSQLiteSnapshot) || errors.Is(err, traceImportSQLiteUnsupported) {
			return traceJSONLBatch{}, err
		}
		batch.add(episode, err)
	}
	return batch, nil
}

func readCodexTraceAssociation(state traceSQLiteQuery, id string) (codexTraceSession, error) {
	if !validTraceJSONLID(id) {
		return codexTraceSession{}, traceImportOwnershipMalformed
	}
	if state == nil {
		return codexTraceSession{}, traceImportOwnershipMissing
	}
	var session codexTraceSession
	err := state(`
		SELECT CASE WHEN typeof(cwd) = 'text' AND length(CAST(cwd AS BLOB)) <= ?2 THEN cwd END,
		       created_at, length(CAST(cwd AS BLOB)) > ?2
		FROM main.threads WHERE id = ?1 COLLATE BINARY`, []any{id, maxTraceImportOwnerPath}, func(row *sqlite3.Stmt) error {
		if row.ColumnBool(2) {
			return traceImportOwnershipOversized
		}
		session = codexTraceSession{id: id, cwd: row.ColumnText(0)}
		if secs := row.ColumnInt64(1); row.ColumnType(1) == sqlite3.INTEGER && secs > 0 && secs < 253402300800 {
			session.when = time.Unix(secs, 0).UTC()
		}
		return nil
	})
	if err == nil && session.cwd == "" {
		err = traceImportOwnershipMissing
	}
	return session, err
}

const codexTraceItems = `
	SELECT item_id, rollout_ordinal, item_json
	FROM main.thread_items
	WHERE thread_id = ?1 COLLATE BINARY
	  AND CASE WHEN thread_id = ?1 COLLATE BINARY AND typeof(item_json) = 'text'
		  AND length(CAST(item_json AS BLOB)) <= ?2 THEN
	    CASE WHEN json_valid(item_json) THEN json_extract(item_json, '$.type') = 'commandExecution' END
	  END
	  AND typeof(item_id) = 'text' AND length(CAST(item_id AS BLOB)) <= 128
	ORDER BY rollout_ordinal LIMIT ?3`

func readCodexTraceItems(ctx context.Context, scope traceImportScope, query traceSQLiteQuery, session codexTraceSession) (traceJSONLEpisode, error) {
	if session.when.IsZero() {
		return traceJSONLEpisode{}, traceImportNoEvidence
	}
	tools := newCodexTraceTools(ctx, scope, session.cwd)
	var size, count int
	var lastOrdinal int64 = -1
	err := query(codexTraceItems, []any{session.id, maxTraceJSONLLineBytes, maxTraceJSONLRecords + 1}, func(row *sqlite3.Stmt) error {
		raw := row.ColumnRawText(2)
		count++
		size += len(raw)
		if count > maxTraceJSONLRecords || size > maxTraceJSONLBytes {
			return traceImportPayloadUnavailable
		}
		ordinal := row.ColumnInt64(1)
		if row.ColumnType(1) != sqlite3.INTEGER || ordinal <= lastOrdinal {
			return traceImportPayloadUnavailable
		}
		lastOrdinal = ordinal
		tools.decodeCompleted(raw, row.ColumnText(0), false)
		return nil
	})
	if err != nil {
		return traceJSONLEpisode{}, err
	}
	return projectTraceJSONLEpisode(session.id, session.when, tools.events)
}
