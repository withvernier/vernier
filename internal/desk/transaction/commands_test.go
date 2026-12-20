package transaction_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"vernier/internal/desk/commands"
	"vernier/internal/desk/transaction"
)

func TestIdempotentCommandsLifecycle(t *testing.T) {
	requireDeskPostgres(t)
	dir, err := os.MkdirTemp("/tmp", "ctx-cmd-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	app, err := Open(t.Context(), dir, "", "main")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer app.Close()

	const host = "127.0.0.1:8791"
	handler := app.Handler(host)

	getJSON := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://"+host+path, nil)
		req.Host = host
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Authorization", "Bearer "+app.OperatorToken())
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	postJSON := func(path string, body map[string]any) *httptest.ResponseRecorder {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		req := httptest.NewRequest(http.MethodPost, "http://"+host+path, bytes.NewReader(raw))
		req.Host = host
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("Origin", "http://"+host)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Authorization", "Bearer "+app.OperatorToken())
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	var st struct {
		Data struct {
			Rev int64 `json:"rev"`
		} `json:"data"`
	}
	if rec := getJSON("/api/state"); rec.Code != http.StatusOK {
		t.Fatalf("GET /api/state: %d %s", rec.Code, rec.Body.String())
	} else if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode state: %v", err)
	}

	// 1. First execution with command_id succeeds and records a receipt.
	payload := map[string]any{
		"command_id": "cmd-test-001",
		"action":     "receive",
		"rev":        st.Data.Rev,
		"sender":     "Анна",
		"title":      "Проверка идемпотентности",
		"body":       "Одно письмо при повторе команды",
	}
	first := postJSON("/api/action", payload)
	if first.Code != http.StatusOK {
		t.Fatalf("first POST /api/action = %d: %s", first.Code, first.Body.String())
	}
	var firstRes transaction.Result
	if err := json.Unmarshal(first.Body.Bytes(), &firstRes); err != nil {
		t.Fatalf("decode firstRes: %v", err)
	}
	if firstRes.Letter <= 0 {
		t.Fatalf("expected letter id > 0, got %+v", firstRes)
	}

	// 2. Exact replay with same command_id + same payload returns cached result without rev conflict or duplicate letter.
	replay := postJSON("/api/action", payload)
	if replay.Code != http.StatusOK {
		t.Fatalf("replay POST /api/action = %d: %s", replay.Code, replay.Body.String())
	}
	var replayRes transaction.Result
	if err := json.Unmarshal(replay.Body.Bytes(), &replayRes); err != nil {
		t.Fatalf("decode replayRes: %v", err)
	}
	if replayRes.Letter != firstRes.Letter {
		t.Fatalf("replay created duplicate letter: got %d want %d", replayRes.Letter, firstRes.Letter)
	}

	// 3. GET /api/commands/{id} returns succeeded receipt.
	statusRec := getJSON("/api/commands/cmd-test-001")
	if statusRec.Code != http.StatusOK {
		t.Fatalf("GET /api/commands/cmd-test-001 = %d: %s", statusRec.Code, statusRec.Body.String())
	}
	var rec commands.CommandRecord
	if err := json.Unmarshal(statusRec.Body.Bytes(), &rec); err != nil {
		t.Fatalf("decode commandRecord: %v", err)
	}
	if rec.Status != commandStatusSucceeded || rec.Operation != "action" || rec.CommandID != "cmd-test-001" {
		t.Fatalf("unexpected commandRecord: %+v", rec)
	}

	// 4. Reusing same command_id with altered payload fails with 409 Conflict.
	assertCommandConflictAndUncertainReceipt(t, st, postJSON, app, getJSON)
}

func assertCommandConflictAndUncertainReceipt(t *testing.T, st struct {
	Data struct {
		Rev int64 "json:\"rev\""
	} "json:\"data\""
}, postJSON func(path string, body map[string]any) *httptest.ResponseRecorder, app *App, getJSON func(path string) *httptest.ResponseRecorder) {
	t.Helper()
	mutated := map[string]any{
		"command_id": "cmd-test-001",
		"action":     "receive",
		"rev":        st.Data.Rev,
		"sender":     "Анна",
		"title":      "Другое письмо",
		"body":       "Другой текст",
	}
	conflict := postJSON("/api/action", mutated)
	if conflict.Code != http.StatusConflict {
		t.Fatalf("expected 409 on payload mismatch, got %d: %s", conflict.Code, conflict.Body.String())
	}

	// 5. Uncertain command rejects blind retry with 409 and exposes uncertain status.
	uncertainPayload := map[string]any{
		"command_id": "cmd-uncertain-001",
		"action":     "receive",
		"rev":        st.Data.Rev + 1,
		"sender":     "Анна",
		"title":      "Неопределённый исход",
		"body":       "Текст",
	}
	var hashCmd Command
	rawUnc, _ := json.Marshal(uncertainPayload)
	_ = json.Unmarshal(rawUnc, &hashCmd)
	hashCmd.CommandID = ""
	uncSHA, err := commands.CanonicalRequestSHA(hashCmd)
	if err != nil {
		t.Fatalf("canonicalRequestSHA: %v", err)
	}
	if _, err := app.db.Exec(t.Context(), `
		INSERT INTO desk_commands(command_id, actor, operation, request_sha256, status, error_text)
		VALUES ('cmd-uncertain-001', 'developer', 'action', $1, 'uncertain', 'timeout')
	`, uncSHA); err != nil {
		t.Fatalf("seed uncertain: %v", err)
	}
	if rec := postJSON("/api/action", uncertainPayload); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 for uncertain retry, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := getJSON("/api/commands/cmd-uncertain-001"); rec.Code != http.StatusOK {
		t.Fatalf("GET uncertain = %d: %s", rec.Code, rec.Body.String())
	} else {
		var cr commands.CommandRecord
		_ = json.Unmarshal(rec.Body.Bytes(), &cr)
		if cr.Status != commandStatusUncertain {
			t.Fatalf("expected uncertain status, got %q", cr.Status)
		}
	}

	// 6. Unknown command_id returns 404.
	if rec := getJSON("/api/commands/cmd-missing-999"); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown command, got %d: %s", rec.Code, rec.Body.String())
	}
}
