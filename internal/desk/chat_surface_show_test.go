package desk

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/desk/dbgen"
	"vernier/pkg/pluginapi"
)

func insertTestShowLetter(
	t *testing.T,
	ctx context.Context,
	q *dbgen.Queries,
	taskID, extID, title, body string,
	private bool,
	confidentiality string,
) int64 {
	t.Helper()
	msgID, err := q.SubmitInsertMessage(ctx, dbgen.SubmitInsertMessageParams{
		Account:    "local",
		ExternalID: extID,
	})
	if err != nil {
		t.Fatalf("SubmitInsertMessage: %v", err)
	}
	if err := q.SubmitInsertLetter(ctx, dbgen.SubmitInsertLetterParams{
		ID:      msgID,
		Sender:  "Оператор",
		Title:   title,
		Body:    body,
		Private: private,
		Status:  "linked",
	}); err != nil {
		t.Fatalf("SubmitInsertLetter: %v", err)
	}
	if err := q.SubmitInsertMessageTask(ctx, dbgen.SubmitInsertMessageTaskParams{
		MessageID: msgID,
		TaskID:    taskID,
	}); err != nil {
		t.Fatalf("SubmitInsertMessageTask: %v", err)
	}
	if confidentiality != "" {
		actor := "operator:test"
		if err := q.InsertAttributedMessageProvenance(ctx, dbgen.InsertAttributedMessageProvenanceParams{
			MessageID:          msgID,
			Channel:            "local",
			SenderKind:         "human",
			IngressPrincipalID: &actor,
			AuthorPrincipalID:  &actor,
			Integrity:          "trusted",
			Confidentiality:    confidentiality,
			AuditFindings:      json.RawMessage("[]"),
			Authorship:         "human_direct",
		}); err != nil {
			t.Fatalf("InsertAttributedMessageProvenance: %v", err)
		}
	}
	return msgID
}

func TestChatSurfaceShowDetailsSummaryAndMetadataOnly(t *testing.T) {
	requireDeskPostgres(t)
	f := newProjectFixture(t)
	a := f.app
	ctx := t.Context()
	facade := newAppChatSurfaceFacade(a)
	q := dbgen.New(a.db)

	taskID, _ := mustApplyOperatorCmd(t, a, ctx, Command{
		Action: "create",
		Repo:   a.project,
		Title:  "Сводка /show для задачи с частями",
	})
	taskKey := fmt.Sprintf("VRN-%d", chatCloseTaskNumberByID(t, a, ctx, taskID))

	insertTestShowLetter(t, ctx, q, taskID, "show-public-desc-1",
		"Описание задачи",
		"Публичное описание задачи для сводки Telegram /show.",
		false, "public",
	)

	_, planReq := mustApplyOperatorCmd(t, a, ctx, Command{
		Action: "plan",
		Task:   taskID,
		Rows: []Criteria{
			{
				Text:           "Реализовать парсер команды /show в плагине",
				Paths:          []string{"plugins/telegram/show_cmd.go"},
				RequiredChecks: []string{"go test ./plugins/telegram -run TestShow"},
			},
			{
				Text:           "Собрать Markdown-сводку в desk",
				Paths:          []string{"internal/desk/chat_surface_show.go"},
				Depends:        []string{"R1"},
				RequiredChecks: []string{"go test ./internal/desk -run TestChatSurfaceShow"},
			},
		},
	})
	mustApplyOperatorCmd(t, a, ctx, Command{Action: "approve", ID: planReq})
	wtDir := filepath.Join(t.TempDir(), "wt-show-r1")
	f.git("worktree", "add", "-b", "feat/show-r1", wtDir)
	wtDir = canonicalPathForTest(t, wtDir)
	mustApplyOperatorCmd(t, a, ctx, Command{
		Action: "start",
		Task:   taskID,
		Part:   "R1",
		Root:   wtDir,
		Branch: "feat/show-r1",
		SHA:    runGitInDirForTest(t, wtDir, "rev-parse", "HEAD"),
		Holder: "agent-show-r1",
	})

	projectName := projectDisplayName(a.project, a.repos[a.project])

	// 1. Summary mode: включает проект, статус, описание, части, критерии, пути, проверки и активный запуск.
	summaryMsg, err := facade.GetTaskDetails(ctx, taskKey, pluginapi.NotifyRedactionSummary)
	if err != nil {
		t.Fatalf("GetTaskDetails(summary): %v", err)
	}
	if summaryMsg.Format != pluginapi.ChatFormatMarkdown {
		t.Fatalf("format = %q, want markdown", summaryMsg.Format)
	}
	for _, want := range []string{
		"[" + projectName + "] " + taskKey,
		"Сводка /show для задачи с частями",
		"results_due",
		"Публичное описание задачи для сводки Telegram /show.",
		"`R1`",
		"`R2`",
		"Реализовать парсер команды /show в плагине",
		"Собрать Markdown-сводку в desk",
		"plugins/telegram/show_cmd.go",
		"internal/desk/chat_surface_show.go",
		"go test ./plugins/telegram -run TestShow",
		"go test ./internal/desk -run TestChatSurfaceShow",
		"agent-show-r1",
		"feat/show-r1",
	} {
		if !strings.Contains(summaryMsg.Text, want) {
			t.Fatalf("summary output missing %q:\n%s", want, summaryMsg.Text)
		}
	}

	// 2. Metadata-only mode: сохраняет метаданные, но скрывает заголовок, описание и тексты критериев.
	metaMsg, err := facade.GetTaskDetails(ctx, taskKey, pluginapi.NotifyRedactionMetadataOnly)
	if err != nil {
		t.Fatalf("GetTaskDetails(metadata_only): %v", err)
	}
	for _, want := range []string{
		"[" + projectName + "] " + taskKey,
		"results_due",
		"metadata_only",
		"`R1`",
		"`R2`",
		"plugins/telegram/show_cmd.go",
		"internal/desk/chat_surface_show.go",
		"go test ./plugins/telegram -run TestShow",
		"agent-show-r1",
	} {
		if !strings.Contains(metaMsg.Text, want) {
			t.Fatalf("metadata_only output missing %q:\n%s", want, metaMsg.Text)
		}
	}
	for _, forbidden := range []string{
		"Сводка /show для задачи с частями",
		"Публичное описание задачи для сводки Telegram /show.",
		"Реализовать парсер команды /show в плагине",
		"Собрать Markdown-сводку в desk",
	} {
		if strings.Contains(metaMsg.Text, forbidden) {
			t.Fatalf("metadata_only output must hide %q:\n%s", forbidden, metaMsg.Text)
		}
	}
}

func TestChatSurfaceShowPrivateLettersAndSecretsHardDrop(t *testing.T) {
	requireDeskPostgres(t)
	f := newProjectFixture(t)
	a := f.app
	ctx := t.Context()
	facade := newAppChatSurfaceFacade(a)
	q := dbgen.New(a.db)

	taskID, _ := mustApplyOperatorCmd(t, a, ctx, Command{
		Action: "create",
		Repo:   a.project,
		Title:  "Проверка 2D IFC и секретов",
	})
	taskKey := fmt.Sprintf("VRN-%d", chatCloseTaskNumberByID(t, a, ctx, taskID))

	const (
		privateFlagMarker = "TOP-SECRET-PRIVATE-FLAG-LETTER"
		privateIFCMarker  = "TOP-SECRET-IFC-PROVENANCE-LETTER"
		leakedToken       = "ghp_" + "1234567890abcdefghijklmnopqrstuvwxyzABCD"
	)

	// 1. Приватное письмо по флагу l.private = true.
	insertTestShowLetter(t, ctx, q, taskID, "show-priv-1",
		"Приватное письмо",
		privateFlagMarker,
		true, "private",
	)
	// 2. Письмо с l.private = false, но confidentiality = 'private' в message_provenance (2D IFC).
	insertTestShowLetter(t, ctx, q, taskID, "show-priv-2",
		"Приватное по provenance",
		privateIFCMarker,
		false, "private",
	)
	// 3. Публичное письмо, содержащее секрет в тексте.
	insertTestShowLetter(t, ctx, q, taskID, "show-pub-secret",
		"Публичное с токеном",
		"Безопасная строка\nТокен доступа: "+leakedToken,
		false, "public",
	)

	// План с критерием, содержащим секрет.
	mustApplyOperatorCmd(t, a, ctx, Command{
		Action: "plan",
		Task:   taskID,
		Rows: []Criteria{
			{
				Text:  "Проверить очистку секрета " + leakedToken,
				Paths: []string{"internal/desk/chat_surface_show.go"},
			},
		},
	})

	for _, mode := range []pluginapi.NotifyRedactionMode{
		pluginapi.NotifyRedactionSummary,
		pluginapi.NotifyRedactionMetadataOnly,
	} {
		msg, err := facade.GetTaskDetails(ctx, taskKey, mode)
		if err != nil {
			t.Fatalf("GetTaskDetails(%s): %v", mode, err)
		}
		for _, forbidden := range []string{privateFlagMarker, privateIFCMarker, leakedToken} {
			if strings.Contains(msg.Text, forbidden) {
				t.Fatalf("mode=%s leaked forbidden content %q:\n%s", mode, forbidden, msg.Text)
			}
		}
		if mode != pluginapi.NotifyRedactionMetadataOnly {
			if !strings.Contains(msg.Text, "Безопасная строка") {
				t.Fatalf("mode=%s should preserve safe public description line:\n%s", mode, msg.Text)
			}
			if !strings.Contains(msg.Text, "[REDACTED:") {
				t.Fatalf("mode=%s should redact secret line with marker:\n%s", mode, msg.Text)
			}
		}
	}
}

func TestChatSurfaceShowInvalidKeyAndNotFound(t *testing.T) {
	requireDeskPostgres(t)
	a := openSharedProjectApp(t, filepath.Join(t.TempDir(), "data"), "", "main")
	ctx := t.Context()
	facade := newAppChatSurfaceFacade(a)

	if _, err := facade.GetTaskDetails(ctx, "bad-key", pluginapi.NotifyRedactionSummary); err == nil || !strings.Contains(err.Error(), "некорректный ключ задачи") {
		t.Fatalf("expected invalid key error, got %v", err)
	}
	if _, err := facade.GetTaskDetails(ctx, "VRN-999999", pluginapi.NotifyRedactionSummary); err == nil || !strings.Contains(err.Error(), "не найдена") {
		t.Fatalf("expected not-found error, got %v", err)
	}
}
