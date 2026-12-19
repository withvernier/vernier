package deskkit

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestParseHolder(t *testing.T) {
	for _, tc := range []struct {
		raw      string
		optional bool
		want     string
	}{
		{"  ", true, "agent"},
		{"  Ada ", false, "Ada"},
		{strings.Repeat("ж", 64), false, strings.Repeat("ж", 64)},
		{"", false, ""},
		{"a\nb", true, ""},
		{strings.Repeat("ж", 65), true, ""},
	} {
		got, err := ParseHolder(tc.raw, tc.optional)
		var problem Problem
		if got != tc.want || (tc.want == "" && !errors.As(err, &problem)) || (tc.want != "" && err != nil) {
			t.Errorf("parse %q: got %q, err=%v", tc.raw, got, err)
		}
	}
}

func TestRunPathsAndNumber(t *testing.T) {
	for _, raw := range []string{"", "null"} {
		got, err := DecodeRunPaths([]byte(raw))
		if err != nil || got != nil {
			t.Fatalf("absent paths %q: %v, %v", raw, got, err)
		}
	}
	paths, err := DecodeRunPaths([]byte(`["a","b","c","d","e","f","g"]`))
	if err != nil || !slices.Equal(paths, []string{"a", "b", "c", "d", "e", "f", "g"}) {
		t.Fatalf("paths: %v, %v", paths, err)
	}
	if FormatOverlapPaths(paths[:5]) != "a, b, c, d, e" || FormatOverlapPaths(paths) != "a, b, c, d, e и ещё 2" {
		t.Fatal("incorrect conflict message limit")
	}
	if _, err := DecodeRunPaths([]byte(`{"a":1}`)); err == nil {
		t.Fatal("malformed paths accepted")
	}
	n := int32(12)
	if RunTaskNumber(nil) != 0 || RunTaskNumber(&n) != 12 {
		t.Fatal("unexpected task number")
	}
}
