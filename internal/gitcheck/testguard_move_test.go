package gitcheck

import "testing"

func TestCrossPackageGoMoveRequiresOriginalChecks(t *testing.T) {
	const before = `package csv_test
import "testing"
func TestParse(t *testing.T) {
	if rows, err := csv.Parse(sample); err != nil || len(rows) != 2 {
		t.Fatal("CSV rows")
	}
}`
	for _, tc := range []struct {
		name, body string
	}{
		{"unrelated parser", `if date.Parse("19.12.2026").Day() != 19 { t.Fatal("wrong day") }`},
		{"different expectation", `if rows, err := date.Parse(sample); err != nil || len(rows) != 3 { t.Fatal("CSV rows") }`},
		{"different predicate", `if rows, err := date.Parse(sample); err != nil && len(rows) != 2 { t.Fatal("CSV rows") }`},
		{"different symbol", `if rows, err := date.Encode(sample); err != nil || len(rows) != 2 { t.Fatal("CSV rows") }`},
		{"different argument", `if rows, err := date.Parse(other); err != nil || len(rows) != 2 { t.Fatal("CSV rows") }`},
		{"extra unrelated checks", `if !date.OK() { t.Fatal("failed") }; if date.Now() == nil { t.Error("nil") }`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			after := "package date_test\nimport \"testing\"\nfunc TestParse(t *testing.T) { " + tc.body + " }"
			got := analyzeCrossFileGoMove(t, "csv/parse_test.go", []byte(before), "date/parse_test.go", []byte(after))
			if len(got) != 1 || got[0].Kind != TestDeleted || got[0].File != "csv/parse_test.go" || got[0].Function != "TestParse" {
				t.Fatalf("expected deleted CSV check, got %+v", got)
			}
		})
	}
}

func TestCrossPackageGoMoveConsistentSymbols(t *testing.T) {
	const before = `package old_test
import "testing"
func TestRead(t *testing.T) {
	if old.Read(1) != old.Read(2) { t.Error("different") }
}`
	const after = `package current_test
import "testing"
func TestRead(t *testing.T) {
	// Both calls move to one renamed function.
	if current.HTTPRead(1) != current.HTTPRead(2) { t.Error("different") }
	if current.HTTPRead(3) == nil { t.Fatal("empty") }
}`
	moves := func(src, dst string) []TestWeakeningFinding {
		return analyzeCrossFileGoMove(t, "old/read_test.go", []byte(src), "current/read_test.go", []byte(dst))
	}
	if got := moves(before, after); len(got) != 0 {
		t.Fatalf("stronger moved test rejected: %+v", got)
	}
	const inconsistent = `package current_test
import "testing"
func TestRead(t *testing.T) {
	if current.HTTPRead(1) != current.LocalRead(2) { t.Error("different") }
}`
	if got := moves(before, inconsistent); len(got) != 1 || got[0].Kind != TestDeleted {
		t.Fatalf("inconsistent rename accepted: %+v", got)
	}
}

func TestCrossPackageGoMoveExportAndQualifierChanges(t *testing.T) {
	cases := []struct {
		name, beforeDir, before, afterDir, after string
	}{
		{
			name:      "internal desk to internal plugindesk with symbol export",
			beforeDir: "internal/desk/plugin_test.go",
			before:    "package desk\nimport \"testing\"\nfunc TestPluginBridge(t *testing.T) {\n\tport := 8080\n\tcfg := pluginCfg{port: port}\n\tb := newBridge(cfg)\n\tif b == nil || cfg.port != port {\n\t\tt.Fatal(\"unexpected bridge\")\n\t}\n}",
			afterDir:  "internal/plugindesk/plugin_test.go",
			after:     "package plugindesk\nimport \"testing\"\nfunc TestPluginBridge(t *testing.T) {\n\tport := 8080\n\tcfg := PluginCfg{Port: port}\n\tb := NewBridge(cfg)\n\tif b == nil || cfg.Port != port {\n\t\tt.Fatal(\"unexpected bridge\")\n\t}\n}",
		},
		{
			name:      "internal desk to external plugindesk_test adds qualifier and exports",
			beforeDir: "internal/desk/plugin_test.go",
			before:    "package desk\nimport \"testing\"\nfunc TestPluginBridge(t *testing.T) {\n\tcfg := pluginCfg{Port: 8080}\n\tb := newBridge(cfg)\n\tif b.Status() != \"ok\" {\n\t\tt.Fatal(\"bad status\")\n\t}\n}",
			afterDir:  "internal/plugindesk/plugin_test.go",
			after:     "package plugindesk_test\nimport \"testing\"\nfunc TestPluginBridge(t *testing.T) {\n\tcfg := plugindesk.PluginCfg{Port: 8080}\n\tb := plugindesk.NewBridge(cfg)\n\tif b.Status() != \"ok\" {\n\t\tt.Fatal(\"bad status\")\n\t}\n}",
		},
		{
			name:      "external desk_test to internal plugindesk removes qualifier",
			beforeDir: "internal/desk/bridge_test.go",
			before:    "package desk_test\nimport \"testing\"\nfunc TestBridgeInit(t *testing.T) {\n\tb := desk.NewX()\n\tif b == nil { t.Fatal(\"nil bridge\") }\n}",
			afterDir:  "internal/plugindesk/bridge_test.go",
			after:     "package plugindesk\nimport \"testing\"\nfunc TestBridgeInit(t *testing.T) {\n\tb := NewX()\n\tif b == nil { t.Fatal(\"nil bridge\") }\n}",
		},
		{
			name:      "caller internal package into subpackage strips target qualifier and qualifies retained helper",
			beforeDir: "internal/desk/sub_test.go",
			before:    "package desk\nimport \"testing\"\nfunc TestSubBridge(t *testing.T) {\n\tsrv := newServer(t)\n\tb := plugindesk.NewX(srv)\n\tif b == nil { t.Fatal(\"nil\") }\n}",
			afterDir:  "internal/plugindesk/sub_test.go",
			after:     "package plugindesk\nimport \"testing\"\nfunc TestSubBridge(t *testing.T) {\n\tsrv := desk.NewServer(t)\n\tb := NewX(srv)\n\tif b == nil { t.Fatal(\"nil\") }\n}",
		},
		{
			name:      "internal desk to external plugindesk_test with compatible qualifier rename and extra check",
			beforeDir: "internal/desk/bridge_test.go",
			before:    "package desk\nimport \"testing\"\nfunc TestBridgeMove(t *testing.T) {\n\tb := newBridge()\n\tif b == nil { t.Fatal(\"nil\") }\n}",
			afterDir:  "internal/plugindesk/bridge_test.go",
			after:     "package plugindesk_test\nimport \"testing\"\nfunc TestBridgeMove(t *testing.T) {\n\tb := plugindesk.NewPluginBridge()\n\tif b == nil { t.Fatal(\"nil\") }\n\tif b.ID() == \"\" { t.Error(\"empty id\") }\n}",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := analyzeCrossFileGoMove(t, tc.beforeDir, []byte(tc.before), tc.afterDir, []byte(tc.after))
			if len(got) != 0 {
				t.Fatalf("expected clean cross-package move, got %+v", got)
			}
		})
	}
}

func assertBridgeMoveRejected(t *testing.T, after string, wantSkipped, wantReduced bool) {
	t.Helper()
	const before = `package desk
import "testing"
func TestPluginBridge(t *testing.T) {
	got := newBridge(pluginCfg{Port: 8080})
	if got == nil {
		t.Fatal("nil bridge")
	}
	if got.Port() != 8080 {
		t.Errorf("got port %d", got.Port())
	}
}`
	got := analyzeCrossFileGoMove(t, "internal/desk/plugin_test.go", []byte(before), "internal/plugindesk/plugin_test.go", []byte(after))
	kinds := map[TestWeakeningKind]bool{}
	for _, f := range got {
		if f.Function == "TestPluginBridge" {
			kinds[f.Kind] = true
		}
	}
	if !kinds[TestDeleted] {
		t.Fatalf("expected TestDeleted finding, got %+v", got)
	}
	if wantSkipped && !kinds[TestSkipped] {
		t.Fatalf("expected TestSkipped finding, got %+v", got)
	}
	if wantReduced && !kinds[AssertionsReduced] {
		t.Fatalf("expected AssertionsReduced finding, got %+v", got)
	}
}

func TestCrossPackageGoMoveAdversarialStubsAndWeakening(t *testing.T) {
	cases := []struct {
		name        string
		body        string
		wantSkipped bool
		wantReduced bool
	}{
		{name: "trivial empty stub", body: "", wantReduced: true},
		{name: "trivial always-true stub", body: `if true == false { t.Fatal("nil bridge") }; if 1 != 1 { t.Errorf("got port %d", 1) }`, wantReduced: true},
		{name: "dropped assertion", body: `got := NewBridge(PluginCfg{Port: 8080}); if got == nil { t.Fatal("nil bridge") }`},
		{name: "changed literal", body: `got := NewBridge(PluginCfg{Port: 8080}); if got == nil { t.Fatal("nil bridge") }; if got.Port() != 9090 { t.Errorf("got port %d", got.Port()) }`},
		{name: "changed operator", body: `got := NewBridge(PluginCfg{Port: 8080}); if got == nil { t.Fatal("nil bridge") }; if got.Port() == 8080 { t.Errorf("got port %d", got.Port()) }`},
		{name: "added t.Skip", body: `t.Skip("moved"); got := NewBridge(PluginCfg{Port: 8080}); if got == nil { t.Fatal("nil bridge") }; if got.Port() != 8080 { t.Errorf("got port %d", got.Port()) }`, wantSkipped: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			after := "package plugindesk\nimport \"testing\"\nfunc TestPluginBridge(t *testing.T) { " + tc.body + " }"
			assertBridgeMoveRejected(t, after, tc.wantSkipped, tc.wantReduced)
		})
	}
}

func TestCrossPackageGoMoveAdversarialSymbolSpoofing(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{name: "partial local variable hijack violates bijection", body: `got := NewBridge(PluginCfg{Port: 8080}); if got == nil { t.Fatal("nil bridge") }; if Got.Port() != 8080 { t.Errorf("got port %d", got.Port()) }`},
		{name: "predeclared nil spoofed as Nil", body: `got := NewBridge(PluginCfg{Port: 8080}); if got == Nil { t.Fatal("nil bridge") }; if got.Port() != 8080 { t.Errorf("got port %d", got.Port()) }`},
		{name: "inconsistent member rename across occurrences", body: `got := NewBridge(PluginCfg{Port: 8080}); if got == nil { t.Fatal("nil bridge") }; if got.Port() != 8080 { t.Errorf("got port %d", got.FakePort()) }`},
		{name: "unexported to different unexported symbol rejected", body: `got := mockNewBridge(pluginCfg{Port: 8080}); if got == nil { t.Fatal("nil bridge") }; if got.Port() != 8080 { t.Errorf("got port %d", got.Port()) }`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			after := "package plugindesk\nimport \"testing\"\nfunc TestPluginBridge(t *testing.T) { " + tc.body + " }"
			assertBridgeMoveRejected(t, after, false, false)
		})
	}
}

func TestCrossPackageGoMoveRejectsStdlibSelectorSwap(t *testing.T) {
	const before = `package desk
import (
	"io"
	"testing"
)
func TestEOF(t *testing.T) {
	if err := readOne(); err != io.EOF {
		t.Fatal("expected EOF")
	}
}`
	const after = `package plugindesk
import (
	"io"
	"testing"
)
func TestEOF(t *testing.T) {
	if err := ReadOne(); err != io.ErrUnexpectedEOF {
		t.Fatal("expected EOF")
	}
}`
	got := analyzeCrossFileGoMove(t, "internal/desk/eof_test.go", []byte(before), "internal/plugindesk/eof_test.go", []byte(after))
	if len(got) != 1 || got[0].Kind != TestDeleted || got[0].Function != "TestEOF" {
		t.Fatalf("expected TestDeleted for stdlib selector swap, got %+v", got)
	}
}
