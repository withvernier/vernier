package transaction_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func testSyntheticGitHubPAT() string {
	return "ghp_" + "9xK2mPqR7vN4wL8sT3bF6hJ1cD5zA0yE2uW4"
}

func testSyntheticAWSKey() string {
	return "AKIA" + "4T7R6Q2M3N5P7K6L"
}

func testSyntheticPEMKey() string {
	return strings.Join([]string{
		"-----BEGIN " + "RSA PRIVATE KEY-----",
		"MIIEowIBAAKCAQEA0Z3VS5JJcds3xfn/ygWyF8PbnGy0AHB7Mhgw5n8s9k2l3m4n",
		"-----END " + "RSA PRIVATE KEY-----",
	}, "\n")
}

func postCommandRaw(t *testing.T, h http.Handler, cmd Command) (int, string) {
	t.Helper()
	raw, err := json.Marshal(cmd)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, origin+"/api/action", bytes.NewReader(raw))
	req.Header.Set("X-VRN-Desk", "1")
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	attachOperatorSession(req, h, testHost)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func TestDeskSecretGuardBlocksNotesLettersAndQuestionsWithoutLeaking(t *testing.T) {
	a := featureProject(t, "")
	h := a.Handler(testHost)
	c := client{handler: h}
	c.read(t)

	taskID := c.post(t, Command{Action: "create", Title: "Задача без секретов"}, 200)
	c.read(t)
	baseRev := c.Rev

	ghp := testSyntheticGitHubPAT()
	aws := testSyntheticAWSKey()
	pem := testSyntheticPEMKey()

	cases := []struct {
		name   string
		cmd    Command
		secret string
	}{
		{
			name:   "note body with github pat",
			cmd:    Command{Action: "note", Title: "Заметка", Body: "Токен: " + ghp, Rev: baseRev},
			secret: ghp,
		},
		{
			name:   "note title with aws key",
			cmd:    Command{Action: "note", Title: "Ключ " + aws, Body: "Обычный текст", Rev: baseRev},
			secret: aws,
		},
		{
			name:   "receive letter with pem key",
			cmd:    Command{Action: "receive", Task: taskID, Title: "Ключ доступа", Body: pem, Rev: baseRev},
			secret: "MIIEowIBAAKCAQEA0Z3VS5JJcds3xfn/ygWyF8PbnGy0AHB7Mhgw5n8s9k2l3m4n",
		},
		{
			name:   "receive letter title with github pat",
			cmd:    Command{Action: "receive", Task: taskID, Title: "Token " + ghp, Body: "Посмотри детали", Rev: baseRev},
			secret: ghp,
		},
		{
			name: "ask question with secret in option",
			cmd: Command{
				Action:  "ask",
				Task:    taskID,
				Title:   "Выбор варианта",
				Body:    "Какой ключ использовать?",
				Options: []string{"Использовать конфиг", "Вшить " + aws},
				Rev:     baseRev,
			},
			secret: aws,
		},
		{
			name: "ask question with secret in body",
			cmd: Command{
				Action:  "ask",
				Task:    taskID,
				Title:   "Уточнение",
				Body:    "Вот токен: " + ghp,
				Options: []string{"Да", "Нет"},
				Rev:     baseRev,
			},
			secret: ghp,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, body := postCommandRaw(t, h, tc.cmd)
			if code != http.StatusBadRequest {
				t.Fatalf("got HTTP %d, want 400: %s", code, body)
			}
			if strings.Contains(body, tc.secret) {
				t.Fatalf("error response leaked raw secret: %s", body)
			}
			if !strings.Contains(body, "секрет") {
				t.Fatalf("expected clear secret rejection message, got: %s", body)
			}
		})
	}

	// Verify nothing was written to PostgreSQL.
	c.read(t)
	if len(c.Sources) != 0 || len(c.Letters) != 0 || c.Rev != baseRev {
		t.Fatalf("rejected commands mutated state: sources=%d letters=%d rev=%d (want %d)", len(c.Sources), len(c.Letters), c.Rev, baseRev)
	}

	// Benign Russian & English note, letter, and question succeed without false positives.
	c.post(t, Command{Action: "note", Title: "Заметка по архитектуре", Body: "Обычный текст на русском и English without any real tokens."}, 200)
	c.post(t, Command{Action: "receive", Task: taskID, Title: "Обсуждение контракта", Body: "Проверь ADR-0004 и спецификацию mail."}, 200)
	c.post(t, Command{Action: "ask", Task: taskID, Title: "Вариант хранения", Body: "Какой подход выбираем?", Options: []string{"Вариант А", "Вариант Б"}}, 200)
	c.read(t)
	if len(c.Sources) != 1 || len(c.Letters) != 2 {
		t.Fatalf("expected benign writes to succeed, got sources=%d letters=%d", len(c.Sources), len(c.Letters))
	}
}
