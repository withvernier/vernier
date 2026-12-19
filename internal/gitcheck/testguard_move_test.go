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
