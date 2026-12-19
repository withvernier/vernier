package knowledge

import (
	"context"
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
