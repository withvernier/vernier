package deskclient

import (
	"reflect"
	"testing"
)

func TestNormalizeLegacySubFlagsPreservesFlagValuesAndTerminator(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{name: "flag value starting with double dash", in: []string{"--q", "--lang"}, want: []string{"-q", "--lang"}},
		{name: "short flag value starting with double dash", in: []string{"-q", "--lang"}, want: []string{"-q", "--lang"}},
		{name: "equals syntax preserved", in: []string{"--q=--lang"}, want: []string{"-q=--lang"}},
		{name: "bool flag does not consume next flag", in: []string{"--pinned", "--q", "--lang"}, want: []string{"-pinned", "-q", "--lang"}},
		{name: "terminator stops normalization", in: []string{"--", "--lang", "--q"}, want: []string{"--", "--lang", "--q"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := NormalizeLegacySubFlags(tc.in)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("NormalizeLegacySubFlags(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
