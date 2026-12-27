package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.uber.org/goleak"

	"vernier/pkg/pluginapi"
)

func TestTrustPinConfigAndToolSchemaSeparation(t *testing.T) {
	binSum := strings.Repeat("a", 64)
	cfgSum := strings.Repeat("b", 64)
	toolSum := strings.Repeat("c", 64)
	permSum := strings.Repeat("d", 64)

	store := NewPinStore(filepath.Join(t.TempDir(), "pins.json"))
	err := store.SavePins(map[string]TrustPin{
		"vernier.tools.demo": {
			PluginID:           "vernier.tools.demo",
			Version:            "1.2.3",
			BinarySHA256:       strings.ToUpper(binSum),
			ConfigSchemaSHA256: strings.ToUpper(cfgSum),
			ToolSchemaSHA256:   strings.ToUpper(toolSum),
			PermissionsDigest:  strings.ToUpper(permSum),
		},
	})
	if err != nil {
		t.Fatalf("SavePins: %v", err)
	}

	loaded, err := store.LoadPins()
	if err != nil {
		t.Fatalf("LoadPins: %v", err)
	}
	pin := loaded["vernier.tools.demo"]
	if pin.BinarySHA256 != binSum || pin.ConfigSchemaSHA256 != cfgSum || pin.ToolSchemaSHA256 != toolSum || pin.PermissionsDigest != permSum {
		t.Fatalf("loaded pin mismatch: %+v", pin)
	}

	if err := (TrustPin{PluginID: "vernier.tools.demo", BinarySHA256: binSum, ConfigSchemaSHA256: "not-hex"}).Validate(); !errors.Is(err, ErrSchemaDrift) {
		t.Fatalf("Validate invalid config_schema_sha256 = %v, want ErrSchemaDrift", err)
	}
	if err := VerifyConfigSchemaPin(cfgSum, cfgSum); err != nil {
		t.Fatalf("VerifyConfigSchemaPin matching: %v", err)
	}
	if err := VerifyConfigSchemaPin(cfgSum, ""); !errors.Is(err, ErrUntrustedPlugin) {
		t.Fatalf("VerifyConfigSchemaPin empty = %v, want ErrUntrustedPlugin", err)
	}
	if err := VerifyConfigSchemaPin(toolSum, cfgSum); !errors.Is(err, ErrSchemaDrift) {
		t.Fatalf("VerifyConfigSchemaPin drift = %v, want ErrSchemaDrift", err)
	}

	m := testToolsBridgeManifest()
	h1, err := ComputeConfigSchemaSHA256(m)
	if err != nil {
		t.Fatalf("ComputeConfigSchemaSHA256(1): %v", err)
	}
	h2, err := ComputeConfigSchemaSHA256(m)
	if err != nil || h1 != h2 || !isValidSHA256Hex(h1) {
		t.Fatalf("ComputeConfigSchemaSHA256 determinism = (%q, %q, %v)", h1, h2, err)
	}
}

func TestRegistryBundledToolsProvidePreservesToolSchemaPin(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	for _, tc := range []struct {
		name            string
		initialToolHash string
		wantToolHash    string
	}{
		{
			name:            "preserves_existing_tool_schema_sha256",
			initialToolHash: strings.Repeat("e", 64),
			wantToolHash:    strings.Repeat("e", 64),
		},
		{
			name:            "does_not_pollute_empty_tool_schema_sha256",
			initialToolHash: "",
			wantToolHash:    "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			exeDir := filepath.Join(root, "Vernier.app", "Contents", "MacOS")
			helpersDir := filepath.Join(root, "Vernier.app", "Contents", "Helpers", "plugins", "tools-demo")
			resDir := filepath.Join(root, "Vernier.app", "Contents", "Resources", "plugins", "tools-demo")
			for _, d := range []string{exeDir, helpersDir, resDir} {
				if err := os.MkdirAll(d, 0o700); err != nil {
					t.Fatalf("mkdir %s: %v", d, err)
				}
			}

			manifest := testToolsBridgeManifest()
			mRaw, err := json.Marshal(manifest)
			if err != nil {
				t.Fatalf("marshal manifest: %v", err)
			}
			if err := os.WriteFile(filepath.Join(resDir, "manifest.json"), mRaw, 0o644); err != nil {
				t.Fatalf("write manifest: %v", err)
			}
			binPath := filepath.Join(helpersDir, "vrn-plugin-tools-demo")
			copyTestBinary(t, os.Args[0], binPath)
			actualSHA, err := ComputeFileSHA256(binPath)
			if err != nil {
				t.Fatalf("ComputeFileSHA256: %v", err)
			}
			sumsPath := filepath.Join(root, "Vernier.app", "Contents", "Resources", "plugins", "SHA256SUMS")
			if err := os.WriteFile(sumsPath, []byte(actualSHA+"  Helpers/plugins/tools-demo/vrn-plugin-tools-demo\n"), 0o644); err != nil {
				t.Fatalf("write SHA256SUMS: %v", err)
			}

			pinStorePath := filepath.Join(root, "pins.json")
			if err := NewPinStore(pinStorePath).SavePins(map[string]TrustPin{
				manifest.ID: {
					PluginID:         manifest.ID,
					Version:          "0.9.0",
					BinarySHA256:     strings.Repeat("a", 64),
					ToolSchemaSHA256: tc.initialToolHash,
				},
			}); err != nil {
				t.Fatalf("SavePins: %v", err)
			}

			reg, err := NewRegistry(RegistryOptions{
				Discover: DiscoverOptions{
					ExecutablePath:   filepath.Join(exeDir, "vernier"),
					DisableSystemDir: true,
					DisableUserDir:   true,
				},
				PinStore: NewPinStore(pinStorePath),
			})
			if err != nil {
				t.Fatalf("NewRegistry: %v", err)
			}
			defer func() { _ = reg.Shutdown(ctx) }()

			wantCfgSHA, err := ComputeConfigSchemaSHA256(manifest)
			if err != nil {
				t.Fatalf("ComputeConfigSchemaSHA256: %v", err)
			}
			st, ok := reg.Get(manifest.ID)
			if !ok {
				t.Fatalf("plugin %q not found", manifest.ID)
			}
			if st.BinarySHA256 != actualSHA || st.ConfigSchemaSHA256 != wantCfgSHA || st.ToolSchemaSHA256 != tc.wantToolHash {
				t.Fatalf("status = %+v, want binary=%s config=%s tool=%s", st, actualSHA, wantCfgSHA, tc.wantToolHash)
			}
			if st.ConfigSchemaSHA256 == st.ToolSchemaSHA256 {
				t.Fatalf("config_schema_sha256 and tool_schema_sha256 unexpectedly collided: %s", st.ConfigSchemaSHA256)
			}

			persisted, err := NewPinStore(pinStorePath).LoadPins()
			if err != nil {
				t.Fatalf("LoadPins: %v", err)
			}
			gotPin := persisted[manifest.ID]
			if gotPin.BinarySHA256 != actualSHA || gotPin.ConfigSchemaSHA256 != wantCfgSHA || gotPin.ToolSchemaSHA256 != tc.wantToolHash {
				t.Fatalf("persisted pin = %+v, want binary=%s config=%s tool=%s", gotPin, actualSHA, wantCfgSHA, tc.wantToolHash)
			}

			// Verify Registry.Trust preserves distinct ConfigSchemaSHA256 and ToolSchemaSHA256.
			newToolSHA, err := pluginapi.CanonicalToolSpecsSHA256(testBaselineToolSpecs())
			if err != nil {
				t.Fatalf("CanonicalToolSpecsSHA256: %v", err)
			}
			if err := reg.Trust(manifest.ID, TrustPin{
				PluginID:           manifest.ID,
				Version:            manifest.Version,
				BinarySHA256:       actualSHA,
				ConfigSchemaSHA256: wantCfgSHA,
				ToolSchemaSHA256:   newToolSHA,
			}); err != nil {
				t.Fatalf("Trust: %v", err)
			}
			if st2, _ := reg.Get(manifest.ID); st2.ConfigSchemaSHA256 != wantCfgSHA || st2.ToolSchemaSHA256 != newToolSHA {
				t.Fatalf("status after Trust = %+v", st2)
			}
		})
	}
}
