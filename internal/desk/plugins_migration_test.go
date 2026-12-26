package desk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
	"vernier/internal/security"
)

func TestPluginsMigration064SchemaAndConstraints(t *testing.T) {
	f := newProjectFixture(t)
	ctx := t.Context()

	var tableCount int
	if err := f.app.db.QueryRow(ctx, `
		SELECT count(*) FROM information_schema.tables
		WHERE table_schema = current_schema()
		  AND table_name IN ('plugin_trust_pin', 'plugin_config', 'plugin_encrypted_secret')`,
	).Scan(&tableCount); err != nil {
		t.Fatalf("query plugin tables: %v", err)
	}
	if tableCount != 3 {
		t.Fatalf("plugin tables count = %d, want 3", tableCount)
	}

	var indexCount int
	if err := f.app.db.QueryRow(ctx, `
		SELECT count(*) FROM pg_indexes
		WHERE schemaname = current_schema()
		  AND indexname IN (
			'idx_plugin_trust_pin_project_state',
			'idx_plugin_config_project_enabled',
			'idx_plugin_encrypted_secret_project_key_id'
		  )`,
	).Scan(&indexCount); err != nil {
		t.Fatalf("query plugin indexes: %v", err)
	}
	if indexCount != 3 {
		t.Fatalf("plugin indexes count = %d, want 3", indexCount)
	}

	// Re-executing 064_plugins.sql must be idempotent.
	rawSQL, err := extraMigrationFS.ReadFile(extraMigrationsDir + "/064_plugins.sql")
	if err != nil {
		t.Fatalf("read embedded 064_plugins.sql: %v", err)
	}
	if _, err := f.app.db.Exec(ctx, string(rawSQL)); err != nil {
		t.Fatalf("re-apply 064_plugins.sql idempotently: %v", err)
	}

	q := dbgen.New(f.app.db)
	assertPluginConstraintRejects(t, ctx, q)
}

func assertPluginConstraintRejects(t *testing.T, ctx context.Context, q *dbgen.Queries) {
	t.Helper()
	validSHA := strings.Repeat("a", 64)
	validNonce := bytes.Repeat([]byte{0x11}, security.SecretNonceSize)
	validCipher := bytes.Repeat([]byte{0x22}, 24)

	badPins := []struct {
		name   string
		params dbgen.PluginUpsertTrustPinParams
	}{
		{"blank project_id", dbgen.PluginUpsertTrustPinParams{ProjectID: "   ", PluginID: "vrn-office", BinarySha256: validSHA, State: "disabled", ApprovedBy: "local"}},
		{"traversal plugin_id", dbgen.PluginUpsertTrustPinParams{ProjectID: "proj-1", PluginID: "bad..id", BinarySha256: validSHA, State: "disabled", ApprovedBy: "local"}},
		{"uppercase plugin_id", dbgen.PluginUpsertTrustPinParams{ProjectID: "proj-1", PluginID: "BadID", BinarySha256: validSHA, State: "disabled", ApprovedBy: "local"}},
		{"short binary_sha256", dbgen.PluginUpsertTrustPinParams{ProjectID: "proj-1", PluginID: "vrn-office", BinarySha256: "deadbeef", State: "disabled", ApprovedBy: "local"}},
		{"uppercase binary_sha256", dbgen.PluginUpsertTrustPinParams{ProjectID: "proj-1", PluginID: "vrn-office", BinarySha256: strings.Repeat("A", 64), State: "disabled", ApprovedBy: "local"}},
		{"bad tool_schema_sha256", dbgen.PluginUpsertTrustPinParams{ProjectID: "proj-1", PluginID: "vrn-office", BinarySha256: validSHA, ToolSchemaSha256: "not-hex", State: "disabled", ApprovedBy: "local"}},
		{"bad permissions_digest", dbgen.PluginUpsertTrustPinParams{ProjectID: "proj-1", PluginID: "vrn-office", BinarySha256: validSHA, PermissionsDigest: "1234", State: "disabled", ApprovedBy: "local"}},
		{"unknown state", dbgen.PluginUpsertTrustPinParams{ProjectID: "proj-1", PluginID: "vrn-office", BinarySha256: validSHA, State: "compromised", ApprovedBy: "local"}},
		{"blank approved_by", dbgen.PluginUpsertTrustPinParams{ProjectID: "proj-1", PluginID: "vrn-office", BinarySha256: validSHA, State: "disabled", ApprovedBy: "  "}},
	}
	for _, tc := range badPins {
		if _, err := q.PluginUpsertTrustPin(ctx, tc.params); err == nil {
			t.Errorf("PluginUpsertTrustPin(%s): expected constraint violation, got nil", tc.name)
		}
	}

	badConfigs := []struct {
		name   string
		params dbgen.PluginUpsertConfigParams
	}{
		{"array config_json", dbgen.PluginUpsertConfigParams{ProjectID: "proj-1", PluginID: "vrn-office", ConfigJson: json.RawMessage(`[]`)}},
		{"scalar config_json", dbgen.PluginUpsertConfigParams{ProjectID: "proj-1", PluginID: "vrn-office", ConfigJson: json.RawMessage(`"bad"`)}},
		{"bad config_sha256", dbgen.PluginUpsertConfigParams{ProjectID: "proj-1", PluginID: "vrn-office", ConfigJson: json.RawMessage(`{}`), ConfigSha256: "short"}},
		{"bad plugin_id", dbgen.PluginUpsertConfigParams{ProjectID: "proj-1", PluginID: "../escape", ConfigJson: json.RawMessage(`{}`)}},
	}
	for _, tc := range badConfigs {
		if _, err := q.PluginUpsertConfig(ctx, tc.params); err == nil {
			t.Errorf("PluginUpsertConfig(%s): expected constraint violation, got nil", tc.name)
		}
	}

	badSecrets := []struct {
		name   string
		params dbgen.PluginUpsertEncryptedSecretParams
	}{
		{"bad field_name", dbgen.PluginUpsertEncryptedSecretParams{ProjectID: "proj-1", PluginID: "vrn-jira", FieldName: "API-TOKEN", KeyID: "k1", Nonce: validNonce, Ciphertext: validCipher}},
		{"blank key_id", dbgen.PluginUpsertEncryptedSecretParams{ProjectID: "proj-1", PluginID: "vrn-jira", FieldName: "api_token", KeyID: " ", Nonce: validNonce, Ciphertext: validCipher}},
		{"short nonce", dbgen.PluginUpsertEncryptedSecretParams{ProjectID: "proj-1", PluginID: "vrn-jira", FieldName: "api_token", KeyID: "k1", Nonce: make([]byte, 8), Ciphertext: validCipher}},
		{"long nonce", dbgen.PluginUpsertEncryptedSecretParams{ProjectID: "proj-1", PluginID: "vrn-jira", FieldName: "api_token", KeyID: "k1", Nonce: make([]byte, 16), Ciphertext: validCipher}},
		{"short ciphertext", dbgen.PluginUpsertEncryptedSecretParams{ProjectID: "proj-1", PluginID: "vrn-jira", FieldName: "api_token", KeyID: "k1", Nonce: validNonce, Ciphertext: make([]byte, 15)}},
	}
	for _, tc := range badSecrets {
		if _, err := q.PluginUpsertEncryptedSecret(ctx, tc.params); err == nil {
			t.Errorf("PluginUpsertEncryptedSecret(%s): expected constraint violation, got nil", tc.name)
		}
	}
}

func TestPluginsTrustPinAndConfigQueriesCRUD(t *testing.T) {
	f := newProjectFixture(t)
	ctx := t.Context()
	q := dbgen.New(f.app.db)

	shaA := strings.Repeat("a", 64)
	shaB := strings.Repeat("b", 64)
	shaSchema := strings.Repeat("c", 64)
	shaPerm := strings.Repeat("d", 64)

	pin1, err := q.PluginUpsertTrustPin(ctx, dbgen.PluginUpsertTrustPinParams{
		ProjectID:         "proj-a",
		PluginID:          "vrn-research",
		Version:           "1.0.0",
		BinarySha256:      shaA,
		ToolSchemaSha256:  shaSchema,
		PermissionsDigest: shaPerm,
		State:             "ready",
		ApprovedBy:        "operator-1",
	})
	if err != nil {
		t.Fatalf("upsert pin1: %v", err)
	}
	if pin1.State != "ready" || pin1.BinarySha256 != shaA {
		t.Fatalf("unexpected pin1: %+v", pin1)
	}

	if _, err := q.PluginUpsertTrustPin(ctx, dbgen.PluginUpsertTrustPinParams{
		ProjectID: "proj-a", PluginID: "vrn-jira", Version: "1.0.0", BinarySha256: shaB, State: "disabled", ApprovedBy: "operator-1",
	}); err != nil {
		t.Fatalf("upsert pin2: %v", err)
	}
	if _, err := q.PluginUpsertTrustPin(ctx, dbgen.PluginUpsertTrustPinParams{
		ProjectID: "proj-b", PluginID: "vrn-office", Version: "1.0.0", BinarySha256: shaA, State: "ready", ApprovedBy: "operator-2",
	}); err != nil {
		t.Fatalf("upsert pin in proj-b: %v", err)
	}

	pinsA, err := q.PluginListTrustPins(ctx, "proj-a")
	if err != nil {
		t.Fatalf("list pins proj-a: %v", err)
	}
	if len(pinsA) != 2 || pinsA[0].PluginID != "vrn-jira" || pinsA[1].PluginID != "vrn-research" {
		t.Fatalf("unexpected proj-a pins ordering/isolation: %+v", pinsA)
	}

	drifted, err := q.PluginUpdateTrustPinState(ctx, dbgen.PluginUpdateTrustPinStateParams{
		ProjectID: "proj-a", PluginID: "vrn-research", State: "paused_drift",
	})
	if err != nil {
		t.Fatalf("update pin state: %v", err)
	}
	if drifted.State != "paused_drift" || drifted.BinarySha256 != shaA || drifted.ToolSchemaSha256 != shaSchema {
		t.Fatalf("state update altered pin digests: %+v", drifted)
	}

	gotPin, err := q.PluginGetTrustPin(ctx, dbgen.PluginGetTrustPinParams{ProjectID: "proj-a", PluginID: "vrn-research"})
	if err != nil || gotPin.State != "paused_drift" {
		t.Fatalf("get pin = (%+v, %v), want paused_drift", gotPin, err)
	}

	deleted, err := q.PluginDeleteTrustPin(ctx, dbgen.PluginDeleteTrustPinParams{ProjectID: "proj-a", PluginID: "vrn-research"})
	if err != nil || deleted != 1 {
		t.Fatalf("delete pin = (%d, %v), want (1, nil)", deleted, err)
	}
	if _, err := q.PluginGetTrustPin(ctx, dbgen.PluginGetTrustPinParams{ProjectID: "proj-a", PluginID: "vrn-research"}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("get deleted pin err = %v, want pgx.ErrNoRows", err)
	}

	// plugin_config CRUD + enable toggle without clobbering config_json.
	cfg1, err := q.PluginUpsertConfig(ctx, dbgen.PluginUpsertConfigParams{
		ProjectID:    "proj-a",
		PluginID:     "vrn-jira",
		Enabled:      false,
		ConfigJson:   json.RawMessage(`{"base_url":"https://jira.example.test","timeout_sec":15}`),
		ConfigSha256: shaA,
		UpdatedBy:    "operator-1",
	})
	if err != nil {
		t.Fatalf("upsert config: %v", err)
	}
	if cfg1.Enabled || cfg1.ConfigSha256 != shaA {
		t.Fatalf("unexpected cfg1: %+v", cfg1)
	}

	enabledCfg, err := q.PluginSetEnabled(ctx, dbgen.PluginSetEnabledParams{
		ProjectID: "proj-a", PluginID: "vrn-jira", Enabled: true, UpdatedBy: "operator-2",
	})
	if err != nil {
		t.Fatalf("set enabled: %v", err)
	}
	if !enabledCfg.Enabled || enabledCfg.ConfigSha256 != shaA || !strings.Contains(string(enabledCfg.ConfigJson), "jira.example.test") {
		t.Fatalf("PluginSetEnabled altered config payload: %+v", enabledCfg)
	}

	cfgsA, err := q.PluginListConfigs(ctx, "proj-a")
	if err != nil || len(cfgsA) != 1 || cfgsA[0].PluginID != "vrn-jira" {
		t.Fatalf("list configs proj-a = (%+v, %v)", cfgsA, err)
	}
	gotCfg, err := q.PluginGetConfig(ctx, dbgen.PluginGetConfigParams{ProjectID: "proj-a", PluginID: "vrn-jira"})
	if err != nil || !gotCfg.Enabled {
		t.Fatalf("get config = (%+v, %v)", gotCfg, err)
	}
	delCfg, err := q.PluginDeleteConfig(ctx, dbgen.PluginDeleteConfigParams{ProjectID: "proj-a", PluginID: "vrn-jira"})
	if err != nil || delCfg != 1 {
		t.Fatalf("delete config = (%d, %v), want (1, nil)", delCfg, err)
	}
}

func TestPluginsEncryptedSecretQueriesAndStatusRedaction(t *testing.T) {
	f := newProjectFixture(t)
	ctx := t.Context()
	q := dbgen.New(f.app.db)

	assertStructHasNoSecretPayloadFields(t, reflect.TypeFor[dbgen.PluginListSecretStatusesRow]())
	assertStructHasNoSecretPayloadFields(t, reflect.TypeFor[dbgen.PluginUpsertEncryptedSecretRow]())

	key1 := security.SecretKey{ID: "k1", Key: bytes.Repeat([]byte{0x41}, security.SecretKeySize)}
	key2 := security.SecretKey{ID: "k2", Key: bytes.Repeat([]byte{0x42}, security.SecretKeySize)}
	cipherV1, err := security.NewSecretCipher(key1)
	if err != nil {
		t.Fatalf("new cipher v1: %v", err)
	}
	cipherV2, err := security.NewSecretCipher(key2, key1)
	if err != nil {
		t.Fatalf("new cipher v2: %v", err)
	}

	plainToken := "super-secret-jira-pat-98765"
	plainWebhook := "whsec-very-confidential-12345"
	encToken := sealPluginTestSecret(t, cipherV1, "proj-a", "vrn-jira", "api_token", plainToken)
	encWebhook := sealPluginTestSecret(t, cipherV1, "proj-a", "vrn-jira", "webhook_secret", plainWebhook)
	encOtherProj := sealPluginTestSecret(t, cipherV1, "proj-b", "vrn-jira", "api_token", "other-project-token")

	upserted, err := q.PluginUpsertEncryptedSecret(ctx, dbgen.PluginUpsertEncryptedSecretParams{
		ProjectID: "proj-a", PluginID: "vrn-jira", FieldName: "api_token",
		KeyID: encToken.KeyID, Nonce: encToken.Nonce, Ciphertext: encToken.Ciphertext, UpdatedBy: "operator-1",
	})
	if err != nil || upserted.KeyID != "k1" || upserted.FieldName != "api_token" {
		t.Fatalf("upsert api_token = (%+v, %v)", upserted, err)
	}
	if _, err := q.PluginUpsertEncryptedSecret(ctx, dbgen.PluginUpsertEncryptedSecretParams{
		ProjectID: "proj-a", PluginID: "vrn-jira", FieldName: "webhook_secret",
		KeyID: encWebhook.KeyID, Nonce: encWebhook.Nonce, Ciphertext: encWebhook.Ciphertext, UpdatedBy: "operator-1",
	}); err != nil {
		t.Fatalf("upsert webhook_secret: %v", err)
	}
	if _, err := q.PluginUpsertEncryptedSecret(ctx, dbgen.PluginUpsertEncryptedSecretParams{
		ProjectID: "proj-b", PluginID: "vrn-jira", FieldName: "api_token",
		KeyID: encOtherProj.KeyID, Nonce: encOtherProj.Nonce, Ciphertext: encOtherProj.Ciphertext, UpdatedBy: "operator-2",
	}); err != nil {
		t.Fatalf("upsert other project secret: %v", err)
	}

	// Status list MUST return configured metadata without exposing ciphertext, nonce, or plaintext.
	statuses, err := q.PluginListSecretStatuses(ctx, dbgen.PluginListSecretStatusesParams{
		ProjectID: "proj-a", PluginID: "vrn-jira",
	})
	if err != nil || len(statuses) != 2 || statuses[0].FieldName != "api_token" || statuses[1].FieldName != "webhook_secret" {
		t.Fatalf("list secret statuses = (%+v, %v)", statuses, err)
	}
	for _, st := range statuses {
		if !st.Configured || st.KeyID != "k1" || st.UpdatedAt.IsZero() {
			t.Fatalf("unexpected status entry: %+v", st)
		}
	}
	rawStatuses, err := json.Marshal(statuses)
	if err != nil {
		t.Fatalf("marshal statuses: %v", err)
	}
	for _, forbidden := range []string{"ciphertext", "nonce", plainToken, plainWebhook} {
		if strings.Contains(string(rawStatuses), forbidden) {
			t.Fatalf("status JSON leaked %q: %s", forbidden, rawStatuses)
		}
	}

	assertPluginSecretAADAndRotation(t, ctx, q, cipherV2, plainToken)
}

func assertPluginSecretAADAndRotation(t *testing.T, ctx context.Context, q *dbgen.Queries, cipherV2 *security.SecretCipher, plainToken string) {
	t.Helper()
	gotSec, err := q.PluginGetEncryptedSecret(ctx, dbgen.PluginGetEncryptedSecretParams{
		ProjectID: "proj-a", PluginID: "vrn-jira", FieldName: "api_token",
	})
	if err != nil {
		t.Fatalf("get encrypted secret: %v", err)
	}
	goodAAD := mustPluginTestAAD(t, "proj-a", "vrn-jira", "api_token")
	decrypted, err := cipherV2.Decrypt(security.EncryptedSecret{
		KeyID: gotSec.KeyID, Nonce: gotSec.Nonce, Ciphertext: gotSec.Ciphertext,
	}, goodAAD)
	if err != nil || string(decrypted) != plainToken {
		t.Fatalf("decrypt secret = (%q, %v), want %q", decrypted, err, plainToken)
	}
	wrongProjAAD := mustPluginTestAAD(t, "proj-b", "vrn-jira", "api_token")
	if _, err := cipherV2.Decrypt(security.EncryptedSecret{
		KeyID: gotSec.KeyID, Nonce: gotSec.Nonce, Ciphertext: gotSec.Ciphertext,
	}, wrongProjAAD); !errors.Is(err, security.ErrSecretDecryptFailed) {
		t.Fatalf("cross-project AAD decrypt err = %v, want ErrSecretDecryptFailed", err)
	}

	rotated := sealPluginTestSecret(t, cipherV2, "proj-a", "vrn-jira", "api_token", "rotated-token-v2")
	if _, err := q.PluginUpsertEncryptedSecret(ctx, dbgen.PluginUpsertEncryptedSecretParams{
		ProjectID: "proj-a", PluginID: "vrn-jira", FieldName: "api_token",
		KeyID: rotated.KeyID, Nonce: rotated.Nonce, Ciphertext: rotated.Ciphertext, UpdatedBy: "operator-2",
	}); err != nil {
		t.Fatalf("rotate secret: %v", err)
	}
	allA, err := q.PluginListEncryptedSecrets(ctx, dbgen.PluginListEncryptedSecretsParams{
		ProjectID: "proj-a", PluginID: "vrn-jira",
	})
	if err != nil || len(allA) != 2 || allA[0].KeyID != "k2" {
		t.Fatalf("list encrypted secrets after rotation = (%+v, %v)", allA, err)
	}
	delRows, err := q.PluginDeleteEncryptedSecret(ctx, dbgen.PluginDeleteEncryptedSecretParams{
		ProjectID: "proj-a", PluginID: "vrn-jira", FieldName: "api_token",
	})
	if err != nil || delRows != 1 {
		t.Fatalf("delete encrypted secret = (%d, %v), want (1, nil)", delRows, err)
	}
	statusesAfter, err := q.PluginListSecretStatuses(ctx, dbgen.PluginListSecretStatusesParams{
		ProjectID: "proj-a", PluginID: "vrn-jira",
	})
	if err != nil || len(statusesAfter) != 1 || statusesAfter[0].FieldName != "webhook_secret" {
		t.Fatalf("statuses after delete = (%+v, %v)", statusesAfter, err)
	}
}

func mustPluginTestAAD(t *testing.T, projectID, pluginID, field string) []byte {
	t.Helper()
	aad, err := security.EncodeCanonicalAAD("v1",
		security.AADField{Key: "scope", Value: "plugin"},
		security.AADField{Key: "project", Value: projectID},
		security.AADField{Key: "plugin", Value: pluginID},
		security.AADField{Key: "field", Value: field},
	)
	if err != nil {
		t.Fatalf("encode aad: %v", err)
	}
	return aad
}

func sealPluginTestSecret(t *testing.T, c *security.SecretCipher, projectID, pluginID, field, plain string) security.EncryptedSecret {
	t.Helper()
	enc, err := c.Encrypt([]byte(plain), mustPluginTestAAD(t, projectID, pluginID, field))
	if err != nil {
		t.Fatalf("encrypt secret: %v", err)
	}
	return enc
}

func assertStructHasNoSecretPayloadFields(t *testing.T, typ reflect.Type) {
	t.Helper()
	for i := range typ.NumField() {
		name := strings.ToLower(typ.Field(i).Name)
		if strings.Contains(name, "cipher") || strings.Contains(name, "nonce") || strings.Contains(name, "plain") {
			t.Fatalf("type %s exposes forbidden secret payload field %q", typ.Name(), typ.Field(i).Name)
		}
	}
}
