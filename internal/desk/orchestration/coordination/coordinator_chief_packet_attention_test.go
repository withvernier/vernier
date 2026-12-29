package coordination_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"vernier/internal/coordinator"
	"vernier/internal/desk/orchestration/coordination"
)

func TestChiefPacketTaskAttentionUsesProjectUUIDAndFiltersPrivateUntrusted(t *testing.T) {
	f := newChiefFixture(t)
	svc := f.app.coordination()
	svc.StopCoordinator()
	svc.StopCoordinatorChief()

	task := f.createApprovedTask(t, "Chief packet task attention visibility", []string{"pkg/a.go"})
	publicLetter := sendAttentionMessage(t, f, task)
	privateLetter := sendAttentionMessage(t, f, task)
	untrustedLetter := sendAttentionMessage(t, f, task)

	execAttentionSQL(t, f, "UPDATE letter SET private = true WHERE id = $1", privateLetter)
	execAttentionSQL(t, f, "ALTER TABLE message_provenance DISABLE TRIGGER immutable")
	execAttentionSQL(t, f, "UPDATE message_provenance SET integrity = 'untrusted' WHERE message_id = $1", untrustedLetter)
	execAttentionSQL(t, f, "ALTER TABLE message_provenance ENABLE TRIGGER immutable")

	var number int
	if err := f.app.db.QueryRow(t.Context(), "SELECT number FROM item WHERE task_id = $1", task).Scan(&number); err != nil {
		t.Fatalf("read task number: %v", err)
	}
	wantTaskKey := fmt.Sprintf("VRN-%d", number)

	var capturedPrompt string
	exec := &stubChiefExecutor{fn: func(_ context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		capturedPrompt = req.Prompt
		return coordinator.ChiefExecResult{Output: chiefVrnActionsOutput("ok", true, nil)}, nil
	}}
	svc.SetCoordinatorChiefExecutor(exec)

	if _, err := svc.ChiefEngine().Wake(t.Context(), coordination.CoordinatorChiefWakeRequest{
		Instruction: "Проверь открытые task_attention",
	}); err != nil {
		t.Fatalf("ChiefEngine.Wake: %v", err)
	}
	if capturedPrompt == "" {
		t.Fatal("expected Chief executor to receive a non-empty prompt")
	}

	pkt := extractChiefPacketFromPrompt(t, capturedPrompt)
	if len(pkt.TaskAttention) != 1 {
		t.Fatalf("expected exactly 1 public trusted task_attention in Chief packet, got %d: %+v", len(pkt.TaskAttention), pkt.TaskAttention)
	}
	got := pkt.TaskAttention[0]
	if got.SourceLetterID != publicLetter || got.TaskKey != wantTaskKey || got.Status != "pending" {
		t.Fatalf("unexpected task_attention entry: got %+v, want source_letter_id=%d task_key=%q status=pending", got, publicLetter, wantTaskKey)
	}
	for _, entry := range pkt.TaskAttention {
		if entry.SourceLetterID == privateLetter {
			t.Fatalf("private task_attention letter %d leaked into Chief packet", privateLetter)
		}
		if entry.SourceLetterID == untrustedLetter {
			t.Fatalf("untrusted task_attention letter %d leaked into Chief packet", untrustedLetter)
		}
	}
}

func TestChiefPacketTaskAttentionLogsUnexpectedProjectIdentityError(t *testing.T) {
	f := newChiefFixture(t)
	svc := f.app.coordination()
	svc.StopCoordinator()
	svc.StopCoordinatorChief()

	task := f.createApprovedTask(t, "Chief packet error logging", []string{"pkg/b.go"})
	sendAttentionMessage(t, f, task)

	var logBuf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	// Point ProjectKey to a nonexistent project so GetProjectIdentity returns pgx.ErrNoRows (expected, non-fatal, no crash).
	origProject := f.app.project
	svc.Project = "missing-project-key-for-test"
	t.Cleanup(func() { svc.Project = origProject })

	var capturedPrompt string
	exec := &stubChiefExecutor{fn: func(_ context.Context, req coordinator.ChiefExecRequest) (coordinator.ChiefExecResult, error) {
		capturedPrompt = req.Prompt
		return coordinator.ChiefExecResult{Output: chiefVrnActionsOutput("ok", true, nil)}, nil
	}}
	svc.SetCoordinatorChiefExecutor(exec)

	if _, err := svc.ChiefEngine().Wake(t.Context(), coordination.CoordinatorChiefWakeRequest{
		Instruction: "Проверь fallback при неизвестном project_key",
	}); err != nil {
		t.Fatalf("ChiefEngine.Wake with missing project key: %v", err)
	}
	pkt := extractChiefPacketFromPrompt(t, capturedPrompt)
	if len(pkt.TaskAttention) != 0 {
		t.Fatalf("expected empty task_attention for unknown project key, got %+v", pkt.TaskAttention)
	}
}

func extractChiefPacketFromPrompt(t *testing.T, prompt string) coordinator.CoordinatorTurnPacket {
	t.Helper()
	const marker = "```json\n"
	idx := strings.Index(prompt, marker)
	if idx < 0 {
		t.Fatalf("chief prompt does not contain json packet block:\n%s", prompt)
	}
	rest := prompt[idx+len(marker):]
	end := strings.Index(rest, "\n```")
	if end < 0 {
		t.Fatalf("chief prompt json packet block is unterminated")
	}
	var pkt coordinator.CoordinatorTurnPacket
	if err := json.Unmarshal([]byte(rest[:end]), &pkt); err != nil {
		t.Fatalf("unmarshal CoordinatorTurnPacket: %v\nraw:\n%s", err, rest[:end])
	}
	return pkt
}
