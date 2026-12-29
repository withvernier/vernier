package traceimport

import (
	"context"
	"errors"
	"time"

	"github.com/ncruces/go-sqlite3"

	"vernier/plugins/trace-import/internal/coordinator"
)

var openCodeTraceSchema = []traceSQLiteTable{
	{name: "session", primaryKey: "id", columns: map[string]string{
		"id": "TEXT", "project_id": "TEXT", "directory": "TEXT", "time_created": "INTEGER",
	}},
	{name: "project", primaryKey: "id", columns: map[string]string{"id": "TEXT", "worktree": "TEXT"}},
	{name: "message", primaryKey: "id", columns: map[string]string{"id": "TEXT", "session_id": "TEXT"}},
	{name: "part", primaryKey: "id", columns: map[string]string{
		"id": "TEXT", "session_id": "TEXT", "message_id": "TEXT", "time_created": "INTEGER", "data": "TEXT",
	}},
}

// OpenCode stores part types inside JSON. Examine that envelope only for
// parts whose session and message both match the admitted session ID.
const openCodeTraceParts = `
	SELECT p.data
	FROM main.part AS p JOIN main.message AS m ON m.id = p.message_id COLLATE BINARY
	WHERE p.session_id = ?1 COLLATE BINARY AND m.session_id = ?1 COLLATE BINARY
	  AND CASE WHEN p.session_id = ?1 COLLATE BINARY AND m.session_id = ?1 COLLATE BINARY THEN
	    CASE WHEN typeof(p.data) = 'text' AND length(CAST(p.data AS BLOB)) <= ?2 THEN
	      CASE WHEN json_valid(p.data) THEN json_extract(p.data, '$.type') = 'tool' END
	    END
	  END
	ORDER BY p.time_created, p.id COLLATE BINARY
	LIMIT ?3`

func importOpenCodeTraceSessions(ctx context.Context, scope traceImportScope, root string) (traceJSONLBatch, error) {
	if scope.repo.commonDir == "" {
		return traceJSONLBatch{}, traceImportCheckoutUnverified
	}
	var batch traceJSONLBatch
	err := withTraceSQLite(ctx, root, "opencode.db", func(ctx context.Context, query traceSQLiteQuery) error {
		var err error
		batch, err = readOpenCodeTraceSessions(ctx, scope, query)
		return err
	})
	if err != nil {
		return traceJSONLBatch{}, err
	}
	return batch, nil
}

type openCodeTraceSession struct {
	id, directory, worktree string
	observed                time.Time
	badOwnership            error
}

func readOpenCodeTraceSessions(ctx context.Context, scope traceImportScope, query traceSQLiteQuery) (traceJSONLBatch, error) {
	if err := requireTraceSQLiteSchema(query, openCodeTraceSchema); err != nil {
		return traceJSONLBatch{}, err
	}
	sessions, err := readOpenCodeTraceMetadata(query)
	if err != nil {
		return traceJSONLBatch{}, err
	}
	var batch traceJSONLBatch
	for i, session := range sessions {
		if i >= maxTraceJSONLSessions {
			batch.add(traceJSONLEpisode{}, traceImportBatchLimit)
			break
		}
		if session.badOwnership != nil {
			batch.add(traceJSONLEpisode{}, session.badOwnership)
			continue
		}
		var episode traceJSONLEpisode
		var payloadErr error
		err := scope.readPayload(ctx, []string{session.directory, session.worktree}, func() error {
			episode, payloadErr = readOpenCodeTraceParts(query, session)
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

func readOpenCodeTraceMetadata(query traceSQLiteQuery) ([]openCodeTraceSession, error) {
	var sessions []openCodeTraceSession
	err := query(`
		SELECT CASE WHEN typeof(s.id) = 'text' AND length(CAST(s.id AS BLOB)) <= 128 THEN s.id END,
		       CASE WHEN typeof(s.directory) = 'text' AND length(CAST(s.directory AS BLOB)) <= ?1 THEN s.directory END,
		       CASE WHEN typeof(p.worktree) = 'text' AND length(CAST(p.worktree AS BLOB)) <= ?1 THEN p.worktree END,
		       s.time_created, p.id IS NULL OR p.id = 'global' COLLATE BINARY,
		       (length(CAST(s.directory AS BLOB)) > ?1 OR length(CAST(p.worktree AS BLOB)) > ?1)
		FROM main.session AS s LEFT JOIN main.project AS p ON p.id = s.project_id COLLATE BINARY
		ORDER BY s.time_created DESC, s.id COLLATE BINARY
		LIMIT ?2`, []any{maxTraceImportOwnerPath, maxTraceJSONLSessions + 1}, func(row *sqlite3.Stmt) error {
		session := openCodeTraceSession{id: row.ColumnText(0), directory: row.ColumnText(1), worktree: row.ColumnText(2)}
		switch {
		case row.ColumnBool(4):
			session.badOwnership = traceImportOwnershipMissing
		case row.ColumnBool(5):
			session.badOwnership = traceImportOwnershipOversized
		case !validTraceJSONLID(session.id):
			session.badOwnership = traceImportOwnershipMalformed
		}
		if ms := row.ColumnInt64(3); row.ColumnType(3) == sqlite3.INTEGER && ms > 0 && ms < 253402300800000 {
			session.observed = time.UnixMilli(ms).UTC()
		}
		sessions = append(sessions, session)
		return nil
	})
	return sessions, err
}

func readOpenCodeTraceParts(query traceSQLiteQuery, session openCodeTraceSession) (traceJSONLEpisode, error) {
	if session.observed.IsZero() {
		return traceJSONLEpisode{}, traceImportNoEvidence
	}
	var tools traceJSONLTools
	var count, size int
	err := query(openCodeTraceParts, []any{session.id, maxTraceJSONLLineBytes, maxTraceJSONLRecords + 1},
		func(row *sqlite3.Stmt) error {
			raw := row.ColumnRawText(0)
			count++
			size += len(raw)
			if count > maxTraceJSONLRecords || size > maxTraceJSONLBytes {
				return traceImportPayloadUnavailable
			}
			decodeOpenCodeTraceTool(&tools, raw)
			return nil
		})
	if err != nil {
		return traceJSONLEpisode{}, err
	}
	return projectTraceJSONLEpisode(session.id, session.observed, tools.events)
}

func decodeOpenCodeTraceTool(tools *traceJSONLTools, raw []byte) {
	part, ok := parseTraceJSONObject(raw)
	if !ok || traceJSONField[string](part, "type") != "tool" {
		return
	}
	id := traceJSONField[string](part, "callID")
	name := traceJSONField[string](part, "tool")
	state, ok := parseTraceJSONObject(part["state"])
	if !ok || !validTraceJSONLID(id) || name == "" {
		return
	}
	input, _ := parseTraceJSONObject(state["input"])
	tools.call(id, name == "bash", traceJSONField[string](input, "command"))
	outcome := coordinator.EpisodeImportInconclusive
	if name == "bash" && traceJSONField[string](state, "status") == "completed" {
		metadata, _ := parseTraceJSONObject(state["metadata"])
		if code := traceJSONField[*int](metadata, "exit"); code != nil {
			outcome = traceJSONLExitOutcome(*code)
		}
	}
	tools.result(id, outcome)
}
