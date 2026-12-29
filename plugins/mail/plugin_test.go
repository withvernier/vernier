package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/pkg/pluginapi"
)

type stubMailClient struct {
	folders     []Folder
	messages    []MessageSummary
	details     map[string]MessageDetail
	events      []CalendarEvent
	attachments map[string][]byte
	exportDir   string
}

func (s *stubMailClient) ListFolders(context.Context) ([]Folder, error) { return s.folders, nil }
func (s *stubMailClient) ListRecent(_ context.Context, _ string, limit, offset int) ([]MessageSummary, error) {
	if offset >= len(s.messages) {
		return nil, nil
	}
	end := min(offset+limit, len(s.messages))
	return s.messages[offset:end], nil
}
func (s *stubMailClient) SearchMessages(_ context.Context, _, query, _ string, _ int) ([]MessageSummary, error) {
	var out []MessageSummary
	for _, m := range s.messages {
		if strings.Contains(strings.ToLower(m.Subject), strings.ToLower(query)) {
			out = append(out, m)
		}
	}
	return out, nil
}
func (s *stubMailClient) GetMessage(_ context.Context, itemID string) (MessageDetail, error) {
	d, ok := s.details[itemID]
	if !ok {
		return MessageDetail{}, &APIError{Kind: ErrorKindNotFound, Message: "not found"}
	}
	return d, nil
}
func (s *stubMailClient) ListCalendar(context.Context, string, string) ([]CalendarEvent, error) {
	return s.events, nil
}
func (s *stubMailClient) FetchAttachment(_ context.Context, itemID, attachmentID, scratchDir string, _ bool) (FetchAttachmentResult, error) {
	raw, ok := s.attachments[attachmentID]
	if !ok {
		return FetchAttachmentResult{}, &APIError{Kind: ErrorKindNotFound, Message: "att not found"}
	}
	name := "report.pdf"
	mimeType := "application/pdf"
	hint := "vernier.office"
	textContent := ""
	if strings.HasSuffix(attachmentID, "csv") {
		name = "data.csv"
		mimeType = "text/csv"
		hint = ""
		textContent = string(raw)
	}
	staged := filepath.Join(scratchDir, name)
	if err := os.WriteFile(staged, raw, 0o600); err != nil {
		return FetchAttachmentResult{}, err
	}
	ref, err := pluginapi.NewFileRef(staged, mimeType)
	if err != nil {
		return FetchAttachmentResult{}, err
	}
	return FetchAttachmentResult{
		ItemID: itemID, AttachmentID: attachmentID,
		Meta:        AttachmentMeta{ID: attachmentID, Name: name, ContentType: mimeType, SizeBytes: int64(len(raw))},
		File:        &ref,
		TextContent: textContent,
		ExtractHint: hint,
	}, nil
}
func (s *stubMailClient) SaveAttachment(_ context.Context, itemID, attachmentID string, _ bool) (SaveAttachmentResult, error) {
	if strings.TrimSpace(s.exportDir) == "" {
		return SaveAttachmentResult{}, &APIError{Kind: ErrorKindForbidden, Message: "attachment_export_dir не настроен"}
	}
	raw := s.attachments[attachmentID]
	dst := filepath.Join(s.exportDir, "saved.pdf")
	if err := os.WriteFile(dst, raw, 0o600); err != nil {
		return SaveAttachmentResult{}, err
	}
	return SaveAttachmentResult{ItemID: itemID, AttachmentID: attachmentID, Path: dst, Filename: "saved.pdf", SHA256: strings.Repeat("a", 64), SizeBytes: int64(len(raw))}, nil
}

func newTestStubMailClient(exportDir string) *stubMailClient {
	return &stubMailClient{
		exportDir: exportDir,
		folders:   []Folder{{ID: "f1", Name: "Inbox", Total: 2, Unread: 1}},
		messages: []MessageSummary{
			{ID: "m1", ReceivedAt: "2026-12-29T10:00:00Z", From: Mailbox{Name: "Alice", Email: "alice@example.test"}, Subject: "Vernier Release Plan", HasAttachments: true, ConversationID: "conv-1"},
			{ID: "m2", ReceivedAt: "2026-12-29T09:00:00Z", From: Mailbox{Name: "Spam", Email: "promo@other.test"}, Subject: "Newsletter", ConversationID: "conv-2"},
		},
		details: map[string]MessageDetail{
			"m1": {
				ID: "m1", ReceivedAt: "2026-12-29T10:00:00Z",
				From: Mailbox{Name: "Alice", Email: "alice@example.test"},
				To:   []Mailbox{{Name: "Bob", Email: "bob@example.test"}},
				Subject: "Vernier Release Plan", BodyText: "Please review attached report.", ConversationID: "conv-1",
				Attachments: []AttachmentMeta{
					{ID: "att-pdf", Name: "report.pdf", ContentType: "application/pdf", SizeBytes: 18},
					{ID: "att-csv", Name: "data.csv", ContentType: "text/csv", SizeBytes: 10},
				},
			},
		},
		events:      []CalendarEvent{{ID: "c1", Start: "2026-12-29T11:00:00", End: "2026-12-29T11:30:00", Subject: "Sync", Organizer: "Alice", Location: "Room 1", MyResponseType: "Accept"}},
		attachments: map[string][]byte{"att-pdf": []byte("%PDF-1.4 fake data"), "att-csv": []byte("a,b\n1,2\n")},
	}
}

func TestManifestValidAndToolsCatalogDeterministic(t *testing.T) {
	t.Parallel()
	m, err := LoadManifest()
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	if m.ID != "vrn-plugin-mail" || len(m.Permissions.Secrets) != 1 || m.Permissions.Secrets[0] != "password" {
		t.Fatalf("unexpected manifest identity/secrets: %+v", m)
	}
	specs := ToolSpecs()
	if len(specs) != 7 {
		t.Fatalf("expected 7 tools, got %d", len(specs))
	}
	if _, err := pluginapi.CanonicalToolSpecsSHA256(specs); err != nil {
		t.Fatalf("CanonicalToolSpecsSHA256: %v", err)
	}
	readOnlyCount := 0
	for i, s := range specs {
		if err := pluginapi.ValidateToolName(s.Name); err != nil {
			t.Fatalf("invalid tool name %s: %v", s.Name, err)
		}
		if i > 0 && specs[i-1].Name >= s.Name {
			t.Fatalf("tools not sorted: %s >= %s", specs[i-1].Name, s.Name)
		}
		if s.ReadOnly {
			readOnlyCount++
		} else if s.Name != "mail.save_attachment" {
			t.Fatalf("unexpected write tool: %s", s.Name)
		}
	}
	if readOnlyCount != 6 {
		t.Fatalf("expected 6 read-only tools, got %d", readOnlyCount)
	}
}

func TestPluginToolsSourcesAndSensorPollEndToEnd(t *testing.T) {
	t.Parallel()
	scratchDir := t.TempDir()
	stub := newTestStubMailClient("")
	p, err := newPluginWithFactory(map[string]string{"password": "super-secret-password"}, func(Config) (MailClient, error) {
		return stub, nil
	})
	if err != nil {
		t.Fatalf("newPluginWithFactory: %v", err)
	}
	initRaw, _ := json.Marshal(pluginapi.InitializeParams{
		ProtocolVersion: 1,
		TempDir:         scratchDir,
		Config: map[string]any{
			"base_url":              "https://owa.example.test",
			"username":              `CORP\alice`,
			"poll_enabled":          true,
			"poll_subject_filter":   "Vernier",
			"poll_sender_allowlist": []string{"@example.test"},
		},
	})
	resp := invokeRPC(t, p.Server(), "plugin/initialize", initRaw)
	if resp.Error != nil {
		t.Fatalf("initialize failed: %+v", resp.Error)
	}

	// Tools: get_message, fetch_attachment, list_calendar, save_attachment (fail-closed).
	callRaw, _ := json.Marshal(pluginapi.ToolCallParams{Name: "mail.get_message", Arguments: map[string]any{"item_id": "m1"}})
	msgResp := invokeRPC(t, p.Server(), pluginapi.MethodToolsCall, callRaw)
	if msgResp.Error != nil || !strings.Contains(string(msgResp.Result), "Vernier Release Plan") || strings.Contains(string(msgResp.Result), "super-secret-password") {
		t.Fatalf("unexpected mail.get_message response: %+v %s", msgResp.Error, msgResp.Result)
	}

	attRaw, _ := json.Marshal(pluginapi.ToolCallParams{Name: "mail.fetch_attachment", Arguments: map[string]any{"item_id": "m1", "attachment_id": "att-pdf"}})
	attResp := invokeRPC(t, p.Server(), pluginapi.MethodToolsCall, attRaw)
	if attResp.Error != nil || !strings.Contains(string(attResp.Result), "vernier.office") {
		t.Fatalf("unexpected mail.fetch_attachment response: %+v %s", attResp.Error, attResp.Result)
	}

	saveRaw, _ := json.Marshal(pluginapi.ToolCallParams{Name: "mail.save_attachment", Arguments: map[string]any{"item_id": "m1", "attachment_id": "att-pdf"}})
	saveResp := invokeRPC(t, p.Server(), pluginapi.MethodToolsCall, saveRaw)
	if saveResp.Error == nil || saveResp.Error.Code != pluginapi.ErrCodeCapabilityDenied {
		t.Fatalf("expected fail-closed capability denied for mail.save_attachment without export dir, got %+v", saveResp.Error)
	}

	// Sources: source/list + source/fetch (message Markdown + attachment FileRef).
	listResp := invokeRPC(t, p.Server(), pluginapi.MethodSourceList, json.RawMessage(`{"limit":10}`))
	if listResp.Error != nil || !strings.Contains(string(listResp.Result), FormatMessageSourceURI("m1")) {
		t.Fatalf("unexpected source/list response: %+v %s", listResp.Error, listResp.Result)
	}
	fetchAttParams, _ := json.Marshal(pluginapi.SourceFetchParams{URI: FormatAttachmentSourceURI("m1", "att-csv")})
	fetchAttResp := invokeRPC(t, p.Server(), pluginapi.MethodSourceFetch, fetchAttParams)
	if fetchAttResp.Error != nil || !strings.Contains(string(fetchAttResp.Result), "a,b") {
		t.Fatalf("unexpected source/fetch attachment response: %+v %s", fetchAttResp.Error, fetchAttResp.Result)
	}

	// Sensor poll: filters out Spam and groups m1 under ConversationId thread.
	pollResp := invokeRPC(t, p.Server(), MethodSensorPoll, json.RawMessage(`{"limit":10}`))
	if pollResp.Error != nil {
		t.Fatalf("sensor/poll failed: %+v", pollResp.Error)
	}
	var pollRes SensorPollResult
	if err := json.Unmarshal(pollResp.Result, &pollRes); err != nil {
		t.Fatalf("unmarshal pollRes: %v", err)
	}
	if len(pollRes.Signals) != 1 || pollRes.Signals[0].Schema != SignalV1Schema || !strings.HasPrefix(pollRes.Signals[0].Thread, "mail:conv:") {
		t.Fatalf("unexpected sensor/poll signals: %+v", pollRes)
	}
}

func TestSecretScrubberRedactsPasswordCanaryAndAuthHeaders(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	scrubber := NewSecretScrubber(&buf, "MyTopSecretPwd123!")
	_, _ = scrubber.Write([]byte("err pwd=MyTopSecretPwd123! X-OWA-CANARY=abc123XYZ\nAuthorization: NTLM TlRMTVNTUAADAAA\nCookie: X-OWA-CANARY=abc123XYZ; session=xyz\n"))
	got := buf.String()
	for _, secret := range []string{"MyTopSecretPwd123!", "abc123XYZ", "TlRMTVNTUAADAAA", "session=xyz"} {
		if strings.Contains(got, secret) {
			t.Fatalf("secret %q leaked through SecretScrubber: %q", secret, got)
		}
	}
	if !strings.Contains(got, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] markers in scrubbed output: %q", got)
	}
}

func invokeRPC(t *testing.T, srv *pluginapi.Server, method string, params json.RawMessage) pluginapi.Response {
	t.Helper()
	reqLine, err := json.Marshal(pluginapi.Request{
		JSONRPC: pluginapi.JSONRPCVersion,
		ID:      json.RawMessage(`1`),
		Method:  method,
		Params:  params,
	})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := srv.Serve(t.Context(), bytes.NewReader(append(reqLine, '\n')), &out); err != nil {
		t.Fatalf("srv.Serve(%s): %v", method, err)
	}
	var resp pluginapi.Response
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &resp); err != nil {
		t.Fatalf("unmarshal response for %s: %v (raw=%s)", method, err, out.String())
	}
	return resp
}
