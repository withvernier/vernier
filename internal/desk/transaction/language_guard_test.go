package transaction_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/internal/desk/transaction"
)

func TestLanguageGuardBlocksAskTitleAndBody(t *testing.T) {
	f := newProjectFixture(t)
	setCommunicationPolicy(t, f, "ru", "block")
	task := f.post(t, Command{Action: "create", Title: "Question fixture"}, http.StatusOK)
	cmd := Command{Action: "ask", Task: task, Title: "Выбор варианта", Body: "Какой вариант выбрать?", Options: []string{"first", "second"}}
	wrongTitle := cmd
	wrongTitle.Title = "Choose an option"
	assertLanguageBlocked(t, f, wrongTitle, "заголовок вопроса")
	wrongBody := cmd
	wrongBody.Body = "Which option should we choose?"
	assertLanguageBlocked(t, f, wrongBody, "текст вопроса")

	res, _ := postActionExpect(t, f, cmd, http.StatusOK)
	if res.Letter == 0 || len(res.Warnings) != 0 {
		t.Fatalf("expected question without warnings, got %+v", res)
	}
}

func TestLanguageGuardWarnsOnBothAskFields(t *testing.T) {
	f := newProjectFixture(t)
	setCommunicationPolicy(t, f, "ru", "warn")
	task := f.post(t, Command{Action: "create", Title: "Question fixture"}, http.StatusOK)
	res, _ := postActionExpect(t, f, Command{
		Action: "ask", Task: task, Title: "Choose an option", Body: "Which option should we choose?",
		Options: []string{"Первый", "Второй"},
	}, http.StatusOK)
	if res.Letter == 0 {
		t.Fatalf("expected persisted question, got %+v", res)
	}
	assertLanguageWarnings(t, res, []string{"заголовок вопроса", "текст вопроса"}, []string{"", ""})
}

func TestLanguageGuardChecksEachPlanRow(t *testing.T) {
	f := newProjectFixture(t)
	setCommunicationPolicy(t, f, "ru", "block")
	task := f.post(t, Command{Action: "create", Title: "Plan fixture"}, http.StatusOK)
	cmd := Command{Action: "plan", Task: task, Rows: []Criteria{
		{Text: "Проверить сборку командой `go test`"},
		{Text: "Document the expected response"},
		{Text: "Verify the actual response"},
	}}
	assertLanguageBlocked(t, f, cmd, "текст критерия R2")

	setCommunicationPolicy(t, f, "ru", "warn")
	res, _ := postActionExpect(t, f, cmd, http.StatusOK)
	if res.Request == 0 {
		t.Fatalf("expected persisted plan, got %+v", res)
	}
	assertLanguageWarnings(t, res, []string{"текст критерия R2", "текст критерия R3"}, []string{"R2", "R3"})
}

func TestLanguageGuardChecksSubmitBody(t *testing.T) {
	f := newProjectFixture(t)
	setCommunicationPolicy(t, f, "ru", "block")
	task := f.post(t, Command{Action: "create", Repo: "none", Title: "Submit fixture"}, http.StatusOK)
	plan, _ := postActionExpect(t, f, Command{
		Action: "plan", Task: task, Rows: []Criteria{{Text: "Проверить результат"}},
	}, http.StatusOK)
	postActionExpect(t, f, Command{Action: "approve", ID: plan.Request}, http.StatusOK)

	cmd := Command{Action: "submit", Task: task, Part: "R1", Body: "Verified the expected result"}
	assertLanguageBlocked(t, f, cmd, "текст результата")

	setCommunicationPolicy(t, f, "ru", "warn")
	res, _ := postActionExpect(t, f, cmd, http.StatusOK)
	if res.Request == 0 {
		t.Fatalf("expected persisted result, got %+v", res)
	}
	assertLanguageWarnings(t, res, []string{"текст результата"}, []string{"R1"})
}

func TestLanguageGuardSkipsDisabledOrUnsetCommunication(t *testing.T) {
	f := newProjectFixture(t)
	task := f.post(t, Command{Action: "create", Title: "Optional language fixture"}, http.StatusOK)
	cmd := Command{Action: "ask", Task: task, Title: "Choose a mode", Body: "Which mode should we choose?", Options: []string{"first", "second"}}
	for _, policy := range []struct{ locale, mode string }{{"ru", "off"}, {"", "block"}} {
		setCommunicationPolicy(t, f, policy.locale, policy.mode)
		res, _ := postActionExpect(t, f, cmd, http.StatusOK)
		if res.Letter == 0 || len(res.Warnings) != 0 {
			t.Fatalf("expected question without warnings for %+v, got %+v", policy, res)
		}
	}
}

func setCommunicationPolicy(t *testing.T, f *projectFixture, locale, mode string) {
	t.Helper()
	policy := filepath.Join(f.app.repos[f.app.project].Path, ".vernier", "policy.yaml")
	if err := os.MkdirAll(filepath.Dir(policy), 0o700); err != nil {
		t.Fatal(err)
	}
	content := fmt.Sprintf("version: 1\nlanguages:\n  document: ru\n  communication: %q\n  enforce: %s\n", locale, mode)
	if err := os.WriteFile(policy, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertLanguageBlocked(t *testing.T, f *projectFixture, cmd Command, field string) {
	t.Helper()
	_, detail := postActionExpect(t, f, cmd, http.StatusBadRequest)
	if !strings.Contains(detail, "Перепишите "+field+" на языке ru") {
		t.Fatalf("expected language correction for %s, got %s", field, detail)
	}
	before := f.Rev
	f.read(t)
	if f.Rev != before {
		t.Fatalf("blocked %s advanced desk revision from %d to %d", cmd.Action, before, f.Rev)
	}
}

func assertLanguageWarnings(t *testing.T, res transaction.Result, fields, parts []string) {
	t.Helper()
	if len(res.Warnings) != len(fields) {
		t.Fatalf("expected %d language warnings, got %+v", len(fields), res.Warnings)
	}
	for i, warning := range res.Warnings {
		if warning.Code != "language_mismatch" || warning.Part != parts[i] || !strings.Contains(warning.Message, "Перепишите "+fields[i]+" на языке ru") {
			t.Fatalf("unexpected language warning for %s: %+v", fields[i], warning)
		}
	}
}
