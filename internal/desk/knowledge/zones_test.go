package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"vernier/internal/desk/deskkit"
)

func TestZonePolicyBeforeStorage(t *testing.T) {
	denied := errors.New("secret detected")
	zones := Zones{CheckSecrets: func(context.Context, ...string) error { return denied }}
	if _, err := zones.UpsertContextZoneForPrincipal(t.Context(), ContextZoneUpsertRequest{Zone: ZoneConfirmed, EntityType: "doc", EntityKey: "one"}, deskkit.Principal{Role: deskkit.RoleOperator}); !errors.Is(err, denied) {
		t.Fatalf("confirmed zone bypassed secret check: %v", err)
	}
	if _, err := zones.ListContextZones(t.Context(), ZonePrivate, true); err == nil {
		t.Fatal("private zone exposed")
	}
	if _, code, err := zones.GetBlobForPrincipal(t.Context(), strings.Repeat("a", 64), deskkit.Principal{}); code != http.StatusForbidden || err == nil {
		t.Fatalf("anonymous read returned %d %v", code, err)
	}
}

func TestRecordTelemetryValidation(t *testing.T) {
	var z Zones
	badCases := []struct {
		name string
		req  TelemetryCreateRequest
	}{
		{"missing_id", TelemetryCreateRequest{TokensIn: 10}},
		{"negative_thinking", TelemetryCreateRequest{TaskID: "VRN-1", ThinkingTokens: -1}},
		{"bad_actor_kind", TelemetryCreateRequest{TaskID: "VRN-1", ActorKind: "bot"}},
		{"bad_telemetry_status", TelemetryCreateRequest{TaskID: "VRN-1", TelemetryStatus: "bogus"}},
		{"ledger_not_object", TelemetryCreateRequest{TaskID: "VRN-1", Ledger: json.RawMessage(`[]`)}},
		{"ledger_invalid_json", TelemetryCreateRequest{TaskID: "VRN-1", Ledger: json.RawMessage(`{bad}`)}},
		{"ledger_too_large", TelemetryCreateRequest{TaskID: "VRN-1", Ledger: json.RawMessage(`{"x":"` + strings.Repeat("a", MaxTelemetryBytes) + `"}`)}},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := z.RecordTelemetry(t.Context(), tc.req); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
	if kind, err := normalizeTelemetryActorKind("", 42); err != nil || kind != "worker" {
		t.Fatalf("default worker actor_kind = (%q, %v)", kind, err)
	}
	if kind, err := normalizeTelemetryActorKind("", 0); err != nil || kind != "manual" {
		t.Fatalf("default manual actor_kind = (%q, %v)", kind, err)
	}
	if st, err := normalizeTelemetryStatus(""); err != nil || st != "unknown" {
		t.Fatalf("default telemetry_status = (%q, %v)", st, err)
	}
	if raw, err := normalizeTelemetryLedger(nil); err != nil || string(raw) != "{}" {
		t.Fatalf("default ledger = (%q, %v)", string(raw), err)
	}
}
