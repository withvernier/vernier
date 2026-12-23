package knowledge

import (
	"encoding/json"
	"strings"
	"testing"

	"vernier/internal/security"
)

const signalV1ObserveJSON = `{"schema":"signal.v1","op":"observe","item":"ticket/42","revision":"z9","replaces":"","title":"Title","text":"a < b","author":{"label":"Reporter"}}`

func signalV1TestConnection() Connection {
	return Connection{Project: "project-a", ID: "tracker", State: ConnectionEnabled, Mode: ConnectionWatch}
}

func TestSignalV1Parse(t *testing.T) {
	connection := signalV1TestConnection()
	got, err := ParseSignalV1([]byte(signalV1ObserveJSON), connection)
	want := SignalV1{
		Schema: SignalV1Schema, Op: SignalV1Observe, Item: "ticket/42", Revision: "z9",
		Title: "Title", Text: "a < b", Author: SignalV1Author{Label: "Reporter", Kind: "unknown"},
	}
	if err != nil || got != want {
		t.Fatalf("ParseSignalV1 = %+v, %v; want %+v", got, err, want)
	}

	withdraw := `{"schema":"signal.v1","op":"withdraw","item":"ticket/42","revision":"done","replaces":"z9"}`
	got, err = ParseSignalV1([]byte(withdraw), connection)
	if err != nil || got.Op != SignalV1Withdraw || got.Replaces != "z9" || got.Author != (SignalV1Author{}) {
		t.Fatalf("withdrawal = %+v, %v", got, err)
	}

	want.Title = strings.Repeat("界", 180)
	want.Text = strings.Repeat("界", 4000)
	for _, kind := range []string{"human", "external_ai", "unknown"} {
		want.Author.Kind = kind
		got, err = ParseSignalV1(signalV1TestBody(t, want), connection)
		if err != nil || got != want {
			t.Fatalf("parse at Unicode limits for %s: %v", kind, err)
		}
	}
}

func TestSignalV1RejectsInvalidEnvelope(t *testing.T) {
	base := signalV1ObserveJSON
	for name, body := range map[string]string{
		"array":              "[]",
		"trailing JSON":      base + "{}",
		"invalid UTF-8":      strings.Replace(base, "Title", "\xff", 1),
		"unknown schema":     strings.Replace(base, "signal.v1", "signal.v2", 1),
		"unknown op":         strings.Replace(base, "observe", "replace", 1),
		"blank item":         strings.Replace(base, "ticket/42", " ", 1),
		"missing revision":   strings.Replace(base, `"revision":"z9",`, "", 1),
		"numeric revision":   strings.Replace(base, `"revision":"z9"`, `"revision":9`, 1),
		"self replacement":   strings.Replace(base, `"replaces":""`, `"replaces":"z9"`, 1),
		"missing replaces":   strings.Replace(base, `"replaces":"",`, "", 1),
		"null replaces":      strings.Replace(base, `"replaces":""`, `"replaces":null`, 1),
		"duplicate key":      strings.Replace(base, `"op":`, `"op":"withdraw","op":`, 1),
		"case-folded key":    strings.Replace(base, `"op":`, `"Op":`, 1),
		"missing title":      strings.Replace(base, `"title":"Title",`, "", 1),
		"blank text":         strings.Replace(base, "a < b", " ", 1),
		"long title":         strings.Replace(base, "Title", strings.Repeat("界", 181), 1),
		"long text":          strings.Replace(base, "a < b", strings.Repeat("界", 4001), 1),
		"binary text":        strings.Replace(base, "a < b", `x\u0000y`, 1),
		"markup":             strings.Replace(base, "a < b", "<p>text</p>", 1),
		"HTML comment":       strings.Replace(base, "a < b", "<!-- comment -->", 1),
		"missing author":     strings.Replace(base, `,"author":{"label":"Reporter"}`, "", 1),
		"missing label":      strings.Replace(base, `"label":"Reporter"`, `"kind":"human"`, 1),
		"null author":        strings.Replace(base, `{"label":"Reporter"}`, "null", 1),
		"null author kind":   strings.Replace(base, `"label":"Reporter"`, `"label":"Reporter","kind":null`, 1),
		"bad author kind":    strings.Replace(base, `"label":"Reporter"`, `"label":"Reporter","kind":"system"`, 1),
		"unknown author key": strings.Replace(base, `"label":"Reporter"`, `"label":"Reporter","role":"owner"`, 1),
		"duplicate label":    strings.Replace(base, `"label":"Reporter"`, `"label":"A","label":"B"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseSignalV1([]byte(body), signalV1TestConnection()); err == nil {
				t.Fatal("invalid envelope accepted")
			}
		})
	}
	for _, field := range []string{"project", "connection", "delivered_by", "integrity", "confidentiality", "command", "attachments"} {
		t.Run(field, func(t *testing.T) {
			body := strings.TrimSuffix(base, "}") + `,"` + field + `":"injected"}`
			var ledger SignalV1Ledger
			got, err := ledger.Receive(signalV1TestConnection(), DeliveredByBoundConnection, []byte(body))
			if err != nil || got != (SignalV1Receipt{Status: SignalV1InvalidRevision}) {
				t.Fatalf("Receive = %+v, %v; want invalid_revision", got, err)
			}
			accepted, err := ledger.Receive(signalV1TestConnection(), DeliveredByBoundConnection, []byte(base))
			if err != nil || accepted.Status != SignalV1Accepted {
				t.Fatalf("invalid envelope changed ledger: %+v, %v", accepted, err)
			}
		})
	}
}

func TestSignalV1Path(t *testing.T) {
	connection := signalV1TestConnection()
	for _, origin := range []string{"tracker.example:8443", "https://tracker.example:8443/"} {
		connection.OriginHost = origin
		for _, path := range []string{"issues/42", "/issues/42"} {
			body := strings.TrimSuffix(signalV1ObserveJSON, "}") + `,"path":"` + path + `"}`
			parsed, err := ParseSignalV1([]byte(body), connection)
			if err != nil {
				t.Fatal(err)
			}
			got, err := connection.ResolveSignalV1Path(parsed.Path)
			if err != nil || got != "https://tracker.example:8443/issues/42" {
				t.Fatalf("ResolveSignalV1Path(%q) = %q, %v", path, got, err)
			}
		}
	}
	for _, path := range []string{
		"https://outside.example", "//outside.example", "//", "%2f%2foutside.example", "/%2foutside.example",
		"\\outside.example", "%5coutside.example", "%00", "?q=a", "#anchor", "data:text/html,x",
	} {
		if _, err := connection.ResolveSignalV1Path(path); err == nil {
			t.Errorf("accepted invalid path %q", path)
		}
	}
	for _, origin := range []string{"", "http://tracker.example", "https://user@tracker.example", "tracker.example/base", "tracker.example:65536"} {
		connection.OriginHost = origin
		if _, err := connection.ResolveSignalV1Path("issues/42"); err == nil {
			t.Errorf("accepted invalid origin %q", origin)
		}
	}
}

func TestSignalV1Receipts(t *testing.T) {
	var ledger SignalV1Ledger
	connection := signalV1TestConnection()
	first := signalV1TestObservation(t)
	first.Thread = "topic/1"
	second := first
	second.Revision, second.Replaces, second.Text = "a1", first.Revision, "Changed"
	wrongHead := second
	wrongHead.Replaces = "other"
	wrongThread := second
	wrongThread.Thread = "topic/2"
	changedReplay := first
	changedReplay.Text = "Changed"
	replay := first
	replay.Author.Kind = ""

	for _, step := range []struct {
		name   string
		signal SignalV1
		status SignalV1Status
		head   string
		stale  string
	}{
		{"initial CAS", wrongHead, SignalV1RevisionConflict, "", ""},
		{"first delivery", first, SignalV1Accepted, "z9", ""},
		{"normalized replay", replay, SignalV1Duplicate, "z9", ""},
		{"key reuse", changedReplay, SignalV1KeyConflict, "z9", ""},
		{"wrong head", wrongHead, SignalV1RevisionConflict, "z9", ""},
		{"changed thread", wrongThread, SignalV1ThreadConflict, "z9", ""},
		{"next opaque revision", second, SignalV1Accepted, "a1", "z9"},
		{"historical replay", replay, SignalV1Duplicate, "a1", ""},
		{"historical key reuse", changedReplay, SignalV1KeyConflict, "a1", ""},
		{"current replay", second, SignalV1Duplicate, "a1", ""},
	} {
		t.Run(step.name, func(t *testing.T) {
			got := signalV1TestReceive(t, &ledger, connection, step.signal, step.status, step.head)
			if step.stale == "" {
				if got.Event != nil {
					t.Fatalf("unexpected invalidation: %+v", got.Event)
				}
				return
			}
			want := SignalV1Event{
				Kind: SignalV1StaleInput, Input: SignalV1ItemKey{connection.Project, connection.ID, first.Item},
				Revision: step.stale, NewRevision: step.head, Op: SignalV1Observe, Confidentiality: "private",
			}
			if got.Event == nil || *got.Event != want {
				t.Fatalf("event = %+v; want %+v", got.Event, want)
			}
		})
	}
}

func TestSignalV1Withdrawal(t *testing.T) {
	var ledger SignalV1Ledger
	connection := signalV1TestConnection()
	first := signalV1TestObservation(t)
	first.Thread = "topic/1"
	signalV1TestReceive(t, &ledger, connection, first, SignalV1Accepted, first.Revision)
	withdraw := SignalV1{Schema: SignalV1Schema, Op: SignalV1Withdraw, Item: first.Item, Revision: "end"}
	signalV1TestReceive(t, &ledger, connection, withdraw, SignalV1RevisionConflict, first.Revision)
	withdraw.Replaces = first.Revision
	connection.DefaultConfidentiality = "public"
	receipt := signalV1TestReceive(t, &ledger, connection, withdraw, SignalV1WithdrawalRecorded, "end")
	want := SignalV1Event{
		Kind: SignalV1StaleInput, Input: SignalV1ItemKey{connection.Project, connection.ID, first.Item},
		Revision: first.Revision, NewRevision: "end", Op: SignalV1Withdraw, Confidentiality: "private",
	}
	if receipt.Event == nil || *receipt.Event != want {
		t.Fatalf("event = %+v; want %+v", receipt.Event, want)
	}
	if got := signalV1TestReceive(t, &ledger, connection, withdraw, SignalV1Duplicate, "end"); got.Event != nil {
		t.Fatalf("withdrawal replay re-invalidated input: %+v", got.Event)
	}
	signalV1TestReceive(t, &ledger, connection, first, SignalV1Duplicate, "end")
	first.Revision, first.Replaces = "new", "end"
	signalV1TestReceive(t, &ledger, connection, first, SignalV1Withdrawn, "end")

	withdraw.Item, withdraw.Replaces = "unseen", ""
	if got := signalV1TestReceive(t, &ledger, connection, withdraw, SignalV1WithdrawalRecorded, "end"); got.Event != nil {
		t.Fatalf("initial withdrawal invalidated an input: %+v", got.Event)
	}
	first.Item, first.Replaces = withdraw.Item, ""
	signalV1TestReceive(t, &ledger, connection, first, SignalV1Withdrawn, "end")
}

func TestSignalV1ConnectionScopeAndProvenance(t *testing.T) {
	var ledger SignalV1Ledger
	connection := signalV1TestConnection()
	first := signalV1TestObservation(t)
	first.Author.Kind = "human"
	for _, state := range []ConnectionState{ConnectionPaused, ConnectionRevoked} {
		connection.State = state
		signalV1TestReceive(t, &ledger, connection, first, SignalV1Paused, "")
	}
	connection.State = ConnectionEnabled
	connection.Mode = ConnectionSnapshot
	signalV1TestReceive(t, &ledger, connection, first, SignalV1Accepted, first.Revision)
	body := signalV1TestBody(t, first)
	receipt, err := ledger.Receive(connection, DeliveredByAssistantRelay, body)
	if err != nil || receipt.Status != SignalV1Duplicate {
		t.Fatalf("replay through another channel = %+v, %v", receipt, err)
	}
	key := SignalV1ItemKey{connection.Project, connection.ID, first.Item}
	stored, ok := ledger.Revision(key, first.Revision)
	want := SignalV1Revision{first, DeliveredByBoundConnection, security.TrustUntrustedExternal, "private"}
	if !ok || stored != want {
		t.Fatalf("stored revision = %+v, %t; want %+v", stored, ok, want)
	}

	for _, scoped := range []Connection{
		{Project: "project-b", ID: connection.ID, State: ConnectionEnabled, Mode: ConnectionWatch, DefaultConfidentiality: "public"},
		{Project: connection.Project, ID: "other-tracker", State: ConnectionEnabled, Mode: ConnectionWatch, DefaultConfidentiality: "public"},
	} {
		scopedKey := SignalV1ItemKey{scoped.Project, scoped.ID, first.Item}
		if _, ok := ledger.Revision(scopedKey, first.Revision); ok {
			t.Fatalf("another binding could read the revision: %+v", scopedKey)
		}
		receipt, err := ledger.Receive(scoped, DeliveredByAssistantRelay, body)
		if err != nil || receipt.Status != SignalV1Accepted || receipt.Event != nil {
			t.Fatalf("scoped delivery = %+v, %v", receipt, err)
		}
		stored, ok := ledger.Revision(scopedKey, first.Revision)
		want := SignalV1Revision{first, DeliveredByAssistantRelay, security.TrustUntrustedExternal, "public"}
		if !ok || stored != want {
			t.Fatalf("scoped revision = %+v, %t; want %+v", stored, ok, want)
		}
	}

	second := first
	second.Revision, second.Replaces = "a1", first.Revision
	signalV1TestReceive(t, &ledger, connection, second, SignalV1Accepted, "a1")
	if got, ok := ledger.Revision(key, first.Revision); !ok || got != want {
		t.Fatalf("superseded revision = %+v, %t; want %+v", got, ok, want)
	}
}

func TestSignalV1ConcurrentCAS(t *testing.T) {
	var ledger SignalV1Ledger
	connection := signalV1TestConnection()
	first := signalV1TestObservation(t)
	signalV1TestReceive(t, &ledger, connection, first, SignalV1Accepted, first.Revision)

	type result struct {
		receipt SignalV1Receipt
		err     error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	for _, id := range []string{"left", "right"} {
		next := first
		next.Revision, next.Replaces = id, first.Revision
		body := signalV1TestBody(t, next)
		go func() {
			<-start
			got, err := ledger.Receive(connection, DeliveredByBoundConnection, body)
			results <- result{got, err}
		}()
	}
	close(start)
	counts := make(map[SignalV1Status]int)
	for range 2 {
		got := <-results
		if got.err != nil {
			t.Fatal(got.err)
		}
		counts[got.receipt.Status]++
		if (got.receipt.Event != nil) != (got.receipt.Status == SignalV1Accepted) {
			t.Fatalf("unexpected invalidation: %+v", got.receipt)
		}
	}
	if counts[SignalV1Accepted] != 1 || counts[SignalV1RevisionConflict] != 1 {
		t.Fatalf("concurrent delivery counts = %v", counts)
	}
}

func signalV1TestObservation(t *testing.T) SignalV1 {
	t.Helper()
	signal, err := ParseSignalV1([]byte(signalV1ObserveJSON), signalV1TestConnection())
	if err != nil {
		t.Fatal(err)
	}
	return signal
}

func signalV1TestBody(t *testing.T, signal SignalV1) []byte {
	t.Helper()
	body, err := json.Marshal(signal)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func signalV1TestReceive(t *testing.T, ledger *SignalV1Ledger, connection Connection, signal SignalV1, status SignalV1Status, head string) SignalV1Receipt {
	t.Helper()
	got, err := ledger.Receive(connection, DeliveredByBoundConnection, signalV1TestBody(t, signal))
	if err != nil || got.Status != status || got.Head != head {
		t.Fatalf("Receive(%s, %s) = %+v, %v; want %s at %q", signal.Op, signal.Revision, got, err, status, head)
	}
	return got
}
