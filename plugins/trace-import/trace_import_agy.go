package traceimport

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"sort"
	"strconv"
	"time"

	"vernier/plugins/trace-import/internal/coordinator"
)

// importAgyTraceSessions supports workspaces.json (a list of workspacePath
// and conversationId associations) and conversations/<conversationId>.jsonl
// under the selected antigravity-cli root. Only the index grants admission.
func importAgyTraceSessions(ctx context.Context, scope traceImportScope, root string) (traceJSONLBatch, error) {
	if scope.repo.commonDir == "" {
		return traceJSONLBatch{}, traceImportCheckoutUnverified
	}
	owners, err := readAgyTraceOwners(root)
	if err != nil {
		return traceJSONLBatch{}, err
	}
	ids := make([]string, 0, len(owners))
	for id := range owners {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	var batch traceJSONLBatch
	for i, id := range ids {
		switch {
		case owners[id] == nil:
			batch.add(traceJSONLEpisode{}, traceImportOwnershipConflict)
		case ctx.Err() != nil || i >= maxTraceJSONLSessions:
			batch.add(traceJSONLEpisode{}, traceImportBatchLimit)
		default:
			var episode traceJSONLEpisode
			var payloadErr error
			err := scope.readPayload(ctx, owners[id], func() error {
				episode, payloadErr = readAgyTraceSession(ctx, root, id)
				return payloadErr
			})
			if payloadErr != nil {
				err = payloadErr
			}
			batch.add(episode, err)
		}
	}
	return batch, nil
}

func readAgyTraceOwners(root string) (map[string][]string, error) {
	file, err := openTraceImportSource(root, "workspaces.json")
	if err != nil {
		return nil, traceImportOwnershipMissing
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxTraceImportMetadataBytes+1))
	if err != nil {
		return nil, traceImportOwnershipMalformed
	}
	if len(raw) > maxTraceImportMetadataBytes {
		return nil, traceImportOwnershipOversized
	}
	var entries []json.RawMessage
	if json.Unmarshal(raw, &entries) != nil || entries == nil {
		return nil, traceImportOwnershipMalformed
	}
	owners := make(map[string][]string)
	for _, raw := range entries {
		entry, ok := parseTraceJSONObject(raw)
		id := traceJSONField[string](entry, "conversationId")
		if !ok || !validTraceJSONLID(id) {
			return nil, traceImportOwnershipMalformed
		}
		if _, duplicate := owners[id]; duplicate {
			owners[id] = nil
		} else {
			owners[id] = []string{traceJSONField[string](entry, "workspacePath")}
		}
	}
	return owners, nil
}

func readAgyTraceSession(ctx context.Context, root, id string) (traceJSONLEpisode, error) {
	file, err := openTraceImportSource(root, "conversations/"+id+".jsonl")
	if err != nil {
		return traceJSONLEpisode{}, err
	}
	defer file.Close()

	var observed time.Time
	var tools traceJSONLTools
	err = scanTraceJSONL(ctx, file, func(line []byte) error {
		if len(bytes.TrimSpace(line)) == 0 {
			return nil
		}
		record, ok := parseTraceJSONObject(line)
		if !ok {
			return traceImportPayloadUnavailable
		}
		if err := verifyAgyTraceID(record, id); err != nil {
			return err
		}
		if traceJSONField[string](record, "type") != "step_update" {
			return nil
		}
		step := record
		if raw := record["step_update"]; raw != nil {
			step, ok = parseTraceJSONObject(raw)
			if !ok {
				return traceImportPayloadUnavailable
			}
			if err := verifyAgyTraceID(step, id); err != nil {
				return err
			}
		}
		if record["conversation_id"] == nil && step["conversation_id"] == nil {
			// A redirected file must also identify itself before its tool
			// bodies can be attributed to the independently mapped session.
			return traceImportOwnershipMissing
		}
		before := len(tools.events)
		decodeAgyTraceTool(&tools, step)
		if len(tools.events) > before && observed.IsZero() {
			observed = traceJSONField[time.Time](record, "timestamp").UTC()
		}
		return nil
	})
	if err != nil {
		return traceJSONLEpisode{}, err
	}
	return projectTraceJSONLEpisode(id, observed, tools.events)
}

func verifyAgyTraceID(record traceJSONObject, id string) error {
	if record["conversation_id"] != nil && traceJSONField[string](record, "conversation_id") != id {
		return traceImportOwnershipConflict
	}
	return nil
}

func decodeAgyTraceTool(tools *traceJSONLTools, step traceJSONObject) {
	if traceJSONField[string](step, "step_type") != "tool" {
		return
	}
	id := traceJSONField[string](step, "tool_call_id")
	switch {
	case validTraceJSONLID(id):
		id = "id:" + id
	case step["tool_call_id"] == nil:
		idx := traceJSONField[*int](step, "step_index")
		if idx == nil || *idx < 0 {
			return
		}
		id = "step:" + strconv.Itoa(*idx)
	default:
		return
	}

	info, _ := parseTraceJSONObject(step["tool_info"])
	kind := coordinator.EpisodeImportInconclusive
	switch traceJSONField[string](step, "state") {
	case "ACTIVE":
		params, _ := parseTraceJSONObject(info["parameters"])
		tools.call(id, traceJSONField[string](step, "tool_name") == "run_command",
			traceJSONField[string](params, "CommandLine"))
		return
	case "DONE":
		if code := traceJSONField[*int](info, "exit_code"); code != nil && *code == 0 {
			kind = coordinator.EpisodeImportSucceeded
		}
	case "ERROR":
		if code := traceJSONField[*int](info, "exit_code"); code != nil && *code != 0 {
			kind = traceJSONLExitOutcome(*code)
		}
	case "DENIED", "REJECTED", "CANCELLED":
	default:
		return
	}
	tools.result(id, kind)
}
