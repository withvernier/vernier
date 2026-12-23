package deskkit

import (
	"math"
	"strings"
	"testing"
)

func TestPluralRu(t *testing.T) {
	const one, few, many = "задача", "задачи", "задач"
	for _, tc := range []struct {
		n    int
		want string
	}{
		{0, many},
		{1, one},
		{2, few},
		{3, few},
		{4, few},
		{5, many},
		{11, many},
		{12, many},
		{13, many},
		{14, many},
		{21, one},
		{104, few},
		{111, many},
		{-21, one},
		{-22, few},
		{-114, many},
		{math.MinInt, many},
	} {
		if got := PluralRu(tc.n, one, few, many); got != tc.want {
			t.Errorf("PluralRu(%d) = %q, want %q", tc.n, got, tc.want)
		}
	}
}

func TestIsCommitSHA(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{sha, true},
		{strings.Repeat("0", 40), true},
		{"", false},
		{sha[:39], false},
		{sha + "0", false},
		{strings.Repeat("a", 64), false},
		{strings.ToUpper(sha), false},
		{sha[:39] + "g", false},
		{sha[:38] + "é", false},
		{" " + sha[1:], false},
		{sha[:39] + "\n", false},
	} {
		if got := IsCommitSHA(tc.raw); got != tc.want {
			t.Errorf("IsCommitSHA(%q) = %t, want %t", tc.raw, got, tc.want)
		}
	}
}
