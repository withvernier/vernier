package traceimport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/ncruces/go-sqlite3"

	"vernier/plugins/trace-import/internal/coordinator"
)

const (
	cursorTraceDB             = "state.vscdb"
	cursorTraceWorkspaceIndex = "composer.composerData"
	cursorTraceGlobalIndex    = "composer.composerHeaders"
	maxCursorTraceIndexBytes  = 1 << 20
)

type cursorTraceWorkspace struct {
	folder string
	owner  string
	skip   error
}

type cursorTraceSession struct {
	workspace cursorTraceWorkspace
	createdAt int64
}

// importCursorTraceSessions accepts the Cursor User directory. The global
// snapshot stays pinned while the adjacent workspace indexes are read and
// their membership claims are reconciled with the global headers.
func importCursorTraceSessions(ctx context.Context, scope traceImportScope, root string) (traceJSONLBatch, error) {
	if scope.repo.commonDir == "" {
		return traceJSONLBatch{}, traceImportCheckoutUnverified
	}
	if !filepath.IsAbs(root) || !cursorTraceDirectory(filepath.Join(root, "globalStorage")) {
		return traceJSONLBatch{}, traceImportSourceUnavailable
	}
	var batch traceJSONLBatch
	err := withTraceSQLite(ctx, filepath.Join(root, "globalStorage"), cursorTraceDB,
		func(ctx context.Context, query traceSQLiteQuery) error {
			var err error
			batch, err = readCursorTraceSessions(ctx, scope, root, query)
			return err
		})
	if err != nil {
		return traceJSONLBatch{}, err
	}
	return batch, nil
}

func cursorTraceDirectory(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}

func readCursorTraceSessions(ctx context.Context, scope traceImportScope, root string, query traceSQLiteQuery) (traceJSONLBatch, error) {
	if err := requireCursorTraceTable(query, "cursorDiskKV"); err != nil {
		return traceJSONLBatch{}, err
	}
	headers, err := readCursorTraceIndex(query, cursorTraceGlobalIndex)
	if err != nil {
		return traceJSONLBatch{}, err
	}

	var batch traceJSONLBatch
	sessions := make(map[string]cursorTraceSession)
	workspaces, err := readCursorTraceWorkspaces(ctx, &batch, root, sessions)
	if err != nil {
		return traceJSONLBatch{}, err
	}
	for _, header := range headers {
		workspaceID := cursorTraceWorkspaceID(header)
		workspace, found := workspaces[workspaceID]
		if !found {
			workspace.skip = traceImportOwnershipMissing
		}
		addCursorTraceSession(sessions, header, workspaceID, workspace)
	}
	if len(sessions) > maxTraceJSONLDiscoveryEntries {
		return traceJSONLBatch{}, traceImportBatchLimit
	}
	return projectCursorTraceSessions(ctx, scope, query, batch, sessions)
}

func requireCursorTraceTable(query traceSQLiteQuery, name string) error {
	return requireTraceSQLiteSchema(query, []traceSQLiteTable{{
		name: name, columns: map[string]string{"key": "TEXT", "value": "BLOB"},
	}})
}

func readCursorTraceIndex(query traceSQLiteQuery, key string) ([]traceJSONObject, error) {
	if err := requireCursorTraceTable(query, "ItemTable"); err != nil {
		return nil, err
	}
	var headers []traceJSONObject
	found := false
	err := query(`
		SELECT CASE WHEN typeof(value) IN ('text', 'blob') AND length(CAST(value AS BLOB)) <= ?2
		            THEN CAST(value AS TEXT) END
		FROM main.ItemTable WHERE key = ?1 COLLATE BINARY LIMIT 2`,
		[]any{key, maxCursorTraceIndexBytes}, func(row *sqlite3.Stmt) error {
			if found {
				return traceImportOwnershipConflict
			}
			found = true
			if row.ColumnType(0) == sqlite3.NULL {
				return traceImportOwnershipMalformed
			}
			var err error
			headers, err = parseCursorTraceIndex(row.ColumnRawText(0), key)
			return err
		})
	return headers, err
}

func parseCursorTraceIndex(raw []byte, key string) ([]traceJSONObject, error) {
	object, ok := parseTraceJSONObject(raw)
	if !ok {
		return nil, traceImportOwnershipMalformed
	}
	entries := object["allComposers"]
	if entries == nil && key == cursorTraceWorkspaceIndex {
		// In the migrated layout, this row can contain only selected tab IDs.
		return nil, nil
	}
	var rows []json.RawMessage
	if json.Unmarshal(entries, &rows) != nil || rows == nil {
		return nil, traceImportOwnershipMalformed
	}
	if len(rows) > maxTraceJSONLDiscoveryEntries {
		return nil, traceImportBatchLimit
	}
	headers := make([]traceJSONObject, 0, len(rows))
	for _, row := range rows {
		header, ok := parseTraceJSONObject(row)
		if !ok {
			return nil, traceImportOwnershipMalformed
		}
		headers = append(headers, header)
	}
	return headers, nil
}

func readCursorTraceWorkspaces(ctx context.Context, batch *traceJSONLBatch, root string,
	sessions map[string]cursorTraceSession,
) (map[string]cursorTraceWorkspace, error) {
	workspaces := make(map[string]cursorTraceWorkspace)
	storage := filepath.Join(root, "workspaceStorage")
	info, err := os.Lstat(storage)
	if errors.Is(err, fs.ErrNotExist) {
		return workspaces, nil
	}
	if err != nil || !info.IsDir() {
		return nil, traceImportSourceUnavailable
	}
	dir, err := os.OpenRoot(storage)
	if err != nil {
		return nil, traceImportSourceUnavailable
	}
	defer dir.Close()
	remaining := maxTraceJSONLDiscoveryEntries
	entries, err := readClaudeTraceDirectory(dir, ".", &remaining)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			return nil, traceImportSQLiteSnapshot
		}
		id := entry.Name()
		if !entry.IsDir() || !validTraceJSONLID(id) {
			continue
		}
		workspace, headers, err := readCursorTraceWorkspace(ctx, filepath.Join(storage, id))
		if err != nil {
			workspace = cursorTraceWorkspace{skip: err}
			batch.add(traceJSONLEpisode{}, err)
		}
		workspaces[id] = workspace
		for _, header := range headers {
			addCursorTraceSession(sessions, header, id, workspace)
		}
		if len(sessions) > maxTraceJSONLDiscoveryEntries {
			return nil, traceImportBatchLimit
		}
	}
	return workspaces, nil
}

func readCursorTraceWorkspace(ctx context.Context, path string) (cursorTraceWorkspace, []traceJSONObject, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		return cursorTraceWorkspace{}, nil, traceImportSourceUnavailable
	}
	var workspace cursorTraceWorkspace
	var headers []traceJSONObject
	if _, err := os.Lstat(filepath.Join(path, cursorTraceDB)); errors.Is(err, fs.ErrNotExist) {
		// A global header can bind directly to workspace metadata.
		workspace = readCursorTraceWorkspaceFile(path)
	} else {
		err := withTraceSQLite(ctx, path, cursorTraceDB, func(_ context.Context, query traceSQLiteQuery) error {
			workspace = readCursorTraceWorkspaceFile(path)
			var err error
			headers, err = readCursorTraceIndex(query, cursorTraceWorkspaceIndex)
			return err
		})
		if err != nil {
			return cursorTraceWorkspace{}, nil, err
		}
	}
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, after) || !after.ModTime().Equal(info.ModTime()) {
		return cursorTraceWorkspace{}, nil, traceImportSourceUnavailable
	}
	return workspace, headers, nil
}

func readCursorTraceWorkspaceFile(path string) cursorTraceWorkspace {
	name := filepath.Join(path, "workspace.json")
	before, err := os.Lstat(name)
	if err != nil || !before.Mode().IsRegular() {
		return cursorTraceWorkspace{skip: traceImportOwnershipMissing}
	}
	file, err := openTraceImportSource(path, "workspace.json")
	if err != nil {
		return cursorTraceWorkspace{skip: err}
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxTraceImportMetadataBytes+1))
	if err != nil {
		return cursorTraceWorkspace{skip: traceImportOwnershipMalformed}
	}
	if len(raw) > maxTraceImportMetadataBytes {
		return cursorTraceWorkspace{skip: traceImportOwnershipOversized}
	}
	opened, statErr := file.Stat()
	after, pathErr := os.Lstat(name)
	if statErr != nil || pathErr != nil || !os.SameFile(before, opened) || !os.SameFile(opened, after) ||
		before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return cursorTraceWorkspace{skip: traceImportOwnershipMalformed}
	}
	meta, ok := parseTraceJSONObject(raw)
	if !ok {
		return cursorTraceWorkspace{skip: traceImportOwnershipMalformed}
	}
	if meta["workspace"] != nil {
		return cursorTraceWorkspace{skip: traceImportOwnershipConflict}
	}
	folder := cursorTraceLocalFile(traceJSONField[string](meta, "folder"))
	if folder == "" {
		return cursorTraceWorkspace{skip: traceImportOwnershipMalformed}
	}
	owner, err := filepath.EvalSymlinks(folder)
	if err != nil || !validTraceImportOwnerPath(owner) {
		return cursorTraceWorkspace{skip: traceImportOwnershipMalformed}
	}
	return cursorTraceWorkspace{folder: folder, owner: owner}
}

func cursorTraceLocalFile(raw string) string {
	if !strings.HasPrefix(raw, "file:///") || strings.ContainsAny(raw, "?#") {
		return ""
	}
	uri, err := url.Parse(raw)
	if err != nil || strings.HasPrefix(uri.Path, "//") {
		return ""
	}
	path := filepath.FromSlash(uri.Path)
	if runtime.GOOS == "windows" {
		path = strings.TrimPrefix(path, `\`)
		if len(filepath.VolumeName(path)) != 2 || strings.Contains(uri.Path, `\`) {
			return ""
		}
	}
	if !validTraceImportOwnerPath(path) {
		return ""
	}
	return path
}

func cursorTraceWorkspaceID(header traceJSONObject) string {
	identifier, _ := parseTraceJSONObject(header["workspaceIdentifier"])
	return traceJSONField[string](identifier, "id")
}

func cursorTraceWorkspaceAgrees(header traceJSONObject, workspaceID string, workspace cursorTraceWorkspace) bool {
	raw := header["workspaceIdentifier"]
	if raw == nil {
		return true
	}
	identifier, ok := parseTraceJSONObject(raw)
	if !ok || traceJSONField[string](identifier, "id") != workspaceID {
		return false
	}
	if identifier["uri"] == nil {
		return true
	}
	uri, ok := parseTraceJSONObject(identifier["uri"])
	if !ok || traceJSONField[string](uri, "scheme") != "file" ||
		(uri["authority"] != nil && traceJSONField[*string](uri, "authority") == nil) ||
		traceJSONField[string](uri, "authority") != "" {
		return false
	}
	if uri["external"] != nil && cursorTraceLocalFile(traceJSONField[string](uri, "external")) != workspace.folder {
		return false
	}
	if uri["fsPath"] != nil && traceJSONField[string](uri, "fsPath") != workspace.folder {
		return false
	}
	folderPath := filepath.ToSlash(workspace.folder)
	if runtime.GOOS == "windows" {
		folderPath = "/" + folderPath
	}
	return uri["path"] == nil || traceJSONField[string](uri, "path") == folderPath
}

func addCursorTraceSession(sessions map[string]cursorTraceSession, header traceJSONObject, workspaceID string,
	workspace cursorTraceWorkspace,
) {
	id := traceJSONField[string](header, "composerId")
	if !validTraceJSONLID(id) {
		return
	}
	if workspace.skip == nil && !cursorTraceWorkspaceAgrees(header, workspaceID, workspace) {
		workspace.skip = traceImportOwnershipConflict
	}
	created := traceJSONField[int64](header, "createdAt")
	if earlier, found := sessions[id]; found {
		if workspace.owner != earlier.workspace.owner || earlier.workspace.skip != nil || workspace.skip != nil {
			workspace.skip = traceImportOwnershipConflict
		}
		if earlier.createdAt > 0 && (created <= 0 || earlier.createdAt < created) {
			created = earlier.createdAt
		}
	}
	sessions[id] = cursorTraceSession{workspace: workspace, createdAt: created}
}

func projectCursorTraceSessions(ctx context.Context, scope traceImportScope, query traceSQLiteQuery,
	batch traceJSONLBatch, sessions map[string]cursorTraceSession,
) (traceJSONLBatch, error) {
	ids := make([]string, 0, len(sessions))
	for id := range sessions {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for i, id := range ids {
		if i >= maxTraceJSONLSessions {
			batch.add(traceJSONLEpisode{}, traceImportBatchLimit)
			break
		}
		session := sessions[id]
		if session.workspace.skip != nil {
			batch.add(traceJSONLEpisode{}, session.workspace.skip)
			continue
		}
		var episode traceJSONLEpisode
		var payloadErr error
		err := scope.readPayload(ctx, []string{session.workspace.owner}, func() error {
			episode, payloadErr = readCursorTraceTools(query, id, session.createdAt)
			return payloadErr
		})
		if errors.Is(payloadErr, traceImportSQLiteSnapshot) || errors.Is(payloadErr, traceImportSQLiteUnsupported) {
			return traceJSONLBatch{}, payloadErr
		}
		if payloadErr != nil {
			err = payloadErr
		}
		batch.add(episode, err)
	}
	return batch, nil
}

// The binary range covers exactly one composer's bubble keys. CASE gates
// JSON inspection on that same range even if SQLite uses a table scan.
const cursorTraceToolRows = `
	SELECT key, CAST(value AS TEXT)
	FROM main.cursorDiskKV
	WHERE key >= ?1 COLLATE BINARY AND key < ?2 COLLATE BINARY
	AND CASE WHEN key >= ?1 COLLATE BINARY AND key < ?2 COLLATE BINARY THEN
	  CASE WHEN typeof(value) IN ('text', 'blob') AND length(CAST(value AS BLOB)) <= ?3 THEN
	    CASE WHEN json_valid(CAST(value AS TEXT)) THEN
	      json_extract(CAST(value AS TEXT), '$.type') = 2 AND json_type(CAST(value AS TEXT), '$.toolFormerData') = 'object'
	    END
	  END
	END
	ORDER BY key COLLATE BINARY
	LIMIT ?4`

type cursorTraceTool struct {
	when        time.Time
	id, command string
	shell       bool
	outcome     coordinator.EpisodeImportEventKind
}

func readCursorTraceTools(query traceSQLiteQuery, sessionID string, createdAt int64) (traceJSONLEpisode, error) {
	if createdAt <= 0 || createdAt >= 253402300800000 {
		return traceJSONLEpisode{}, traceImportNoEvidence
	}
	base := "bubbleId:" + sessionID
	var count, size int
	var previous string
	var calls []cursorTraceTool
	err := query(cursorTraceToolRows, []any{base + ":", base + ";", maxTraceJSONLLineBytes, maxTraceJSONLRecords + 1},
		func(row *sqlite3.Stmt) error {
			key := row.ColumnText(0)
			raw := row.ColumnRawText(1)
			count++
			size += len(raw)
			if count > maxTraceJSONLRecords || size > maxTraceJSONLBytes || key == previous {
				return traceImportPayloadUnavailable
			}
			previous = key
			bubbleID, _ := strings.CutPrefix(key, base+":")
			if !validTraceJSONLID(bubbleID) {
				return nil
			}
			call, ok := decodeCursorTraceTool(raw, bubbleID)
			if ok {
				calls = append(calls, call)
			}
			return nil
		})
	if err != nil {
		return traceJSONLEpisode{}, err
	}
	sort.SliceStable(calls, func(i, j int) bool { return calls[i].when.Before(calls[j].when) })
	var tools traceJSONLTools
	for _, call := range calls {
		tools.call(call.id, call.shell, call.command)
		tools.result(call.id, call.outcome)
	}
	return projectTraceJSONLEpisode(sessionID, time.UnixMilli(createdAt), tools.events)
}

func decodeCursorTraceTool(raw []byte, bubbleID string) (cursorTraceTool, bool) {
	bubble, ok := parseTraceJSONObject(raw)
	if !ok || traceJSONField[int](bubble, "type") != 2 || traceJSONField[string](bubble, "bubbleId") != bubbleID {
		return cursorTraceTool{}, false
	}
	tool, ok := parseTraceJSONObject(bubble["toolFormerData"])
	id := traceJSONField[string](tool, "toolCallId")
	name := traceJSONField[string](tool, "name")
	if !ok || !validTraceJSONLID(id) || name == "" {
		return cursorTraceTool{}, false
	}
	call := cursorTraceTool{
		when: traceJSONField[time.Time](bubble, "createdAt"), id: id,
		outcome: coordinator.EpisodeImportInconclusive,
	}
	if name == "run_terminal_command_v2" && traceJSONField[int](tool, "tool") == 15 {
		call.shell = true
		params, _ := parseTraceJSONObject([]byte(traceJSONField[string](tool, "params")))
		call.command = traceJSONField[string](params, "command")
		if traceJSONField[string](tool, "status") == "completed" {
			result, _ := parseTraceJSONObject([]byte(traceJSONField[string](tool, "result")))
			if exit := traceJSONField[*int](result, "exitCode"); exit != nil {
				call.outcome = traceJSONLExitOutcome(*exit)
			}
		}
	}
	return call, true
}
