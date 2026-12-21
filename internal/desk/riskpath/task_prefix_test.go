package riskpath

import (
	"math"
	"testing"
)

func TestValidateTaskPrefix(t *testing.T) {
	t.Parallel()

	valid := map[string]string{
		"VRN":        "VRN",
		"RINT":       "RINT",
		"PROJ2":      "PROJ2",
		"AB":         "AB",
		"A123456789": "A123456789",
		"vrn":        "VRN",
		"  rint  ":   "RINT",
		"\tproj2\n":  "PROJ2",
		"a1b2c3d4e5": "A1B2C3D4E5",
	}
	for raw, want := range valid {
		got, err := ValidateTaskPrefix(raw)
		if err != nil {
			t.Errorf("ValidateTaskPrefix(%q) returned unexpected error: %v", raw, err)
			continue
		}
		if got != want {
			t.Errorf("ValidateTaskPrefix(%q) = %q, want %q", raw, got, want)
		}
	}

	invalid := []string{
		"",
		"   ",
		"A",
		"1ABC",
		"0A",
		"A-B",
		"A_B",
		"A B",
		"ABCDEFGHIJK",
		"ПРЖ",
		"VRN;DROP",
		"VRN/1",
		"ſA",
		"VRN\x00",
	}
	for _, raw := range invalid {
		got, err := ValidateTaskPrefix(raw)
		if err == nil {
			t.Errorf("ValidateTaskPrefix(%q) = %q, want error", raw, got)
			continue
		}
		if err.Error() == "" {
			t.Errorf("ValidateTaskPrefix(%q) returned empty error message", raw)
		}
	}
}

func TestNormalizeTaskPrefix(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"":            DefaultTaskPrefix,
		"   ":         DefaultTaskPrefix,
		"bad-prefix":  DefaultTaskPrefix,
		"1ABC":        DefaultTaskPrefix,
		"ПРЖ":         DefaultTaskPrefix,
		"rint":        "RINT",
		"  PROJ2  ":   "PROJ2",
		"A123456789":  "A123456789",
		"ABCDEFGHIJK": DefaultTaskPrefix,
	}
	for raw, want := range cases {
		if got := NormalizeTaskPrefix(raw); got != want {
			t.Errorf("NormalizeTaskPrefix(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestFormatTaskKey(t *testing.T) {
	t.Parallel()

	cases := []struct {
		prefix string
		number int64
		want   string
	}{
		{prefix: "", number: 1, want: "VRN-1"},
		{prefix: "VRN", number: 910, want: "VRN-910"},
		{prefix: " rint ", number: 42, want: "RINT-42"},
		{prefix: "bad-prefix", number: 7, want: "VRN-7"},
		{prefix: "PROJ2", number: 0, want: "PROJ2-0"},
		{prefix: "AB", number: -5, want: "AB--5"},
		{prefix: "VRN", number: math.MaxInt64, want: "VRN-9223372036854775807"},
		{prefix: "VRN", number: math.MinInt64, want: "VRN--9223372036854775808"},
	}
	for _, tc := range cases {
		if got := FormatTaskKey(tc.prefix, tc.number); got != tc.want {
			t.Errorf("FormatTaskKey(%q, %d) = %q, want %q", tc.prefix, tc.number, got, tc.want)
		}
	}
}

func TestParseTaskKey(t *testing.T) {
	t.Parallel()

	valid := []struct {
		prefix string
		raw    string
		want   int64
	}{
		{prefix: "", raw: "VRN-1", want: 1},
		{prefix: "", raw: "vrn-910", want: 910},
		{prefix: "  ", raw: "  Vrn-42  ", want: 42},
		{prefix: "RINT", raw: "RINT-168", want: 168},
		{prefix: " rint ", raw: "rint-169", want: 169},
		{prefix: "PROJ2", raw: "proj2-100000", want: 100000},
		{prefix: "VRN", raw: "VRN-9223372036854775807", want: math.MaxInt64},
	}
	for _, tc := range valid {
		got, ok := ParseTaskKey(tc.prefix, tc.raw)
		if !ok || got != tc.want {
			t.Errorf("ParseTaskKey(%q, %q) = (%d, %v), want (%d, true)", tc.prefix, tc.raw, got, ok, tc.want)
		}
	}

	invalid := []struct {
		prefix string
		raw    string
	}{
		{prefix: "", raw: ""},
		{prefix: "", raw: "VRN"},
		{prefix: "", raw: "VRN-"},
		{prefix: "", raw: "VRN-0"},
		{prefix: "", raw: "VRN-01"},
		{prefix: "", raw: "VRN--1"},
		{prefix: "", raw: "VRN-+1"},
		{prefix: "", raw: "VRN-1a"},
		{prefix: "", raw: "VRN-1-2"},
		{prefix: "", raw: "VRN -1"},
		{prefix: "", raw: "VRN- 1"},
		{prefix: "", raw: "RINT-1"},
		{prefix: "RINT", raw: "VRN-1"},
		{prefix: "bad-prefix", raw: "VRN-1"},
		{prefix: "VRN", raw: "VRN-9223372036854775808"},
		{prefix: "VRN", raw: "VRN-99999999999999999999999"},
		{prefix: "SA", raw: "ſa-1"},
	}
	for _, tc := range invalid {
		if got, ok := ParseTaskKey(tc.prefix, tc.raw); ok || got != 0 {
			t.Errorf("ParseTaskKey(%q, %q) = (%d, %v), want (0, false)", tc.prefix, tc.raw, got, ok)
		}
	}
}
