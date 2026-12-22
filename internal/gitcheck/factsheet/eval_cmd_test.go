package factsheet

import (
	"slices"
	"testing"
)

func TestParseCommandPackages_GoTestValueFlagsAndNormalization(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		cmd  string
		want []string
	}{
		{
			name: "build and test value flags do not leak tokens",
			cmd:  "go test -p 4 -mod vendor -modfile go.alt.mod -overlay ov.json -buildvcs false -compiler gc -pkgdir /tmp/pkg -asmflags all=-trimpath -gccgoflags -O2 -benchtime 2s -cpuprofile cpu.out -memprofile mem.out -blockprofile blk.out -mutexprofile mtx.out -trace tr.out -shuffle on -list Test.* -vet off -tags integration -ldflags -s -gcflags all=-N -coverpkg ./... -covermode atomic -coverprofile cov.out -outputdir /tmp/out -exec true -run TestFoo -skip TestBar -bench BenchFoo -fuzz FuzzFoo -fuzztime 1s -fuzzminimizetime 1s -timeout 30s -count 1 -parallel 2 -cpu 1,2 -o test.bin ./internal/openspec/preflight",
			want: []string{"internal/openspec/preflight"},
		},
		{
			name: "double dash and -test.* flags are normalized and skipped",
			cmd:  "go test --timeout 15s --run TestA -test.v -test.run TestB --test.count 2 -test.coverprofile cov.out ./pkg/alpha",
			want: []string{"pkg/alpha"},
		},
		{
			name: "unexpanded shell variable in go test does not claim dot",
			cmd:  `go test "$TARGET_PKG" ${OTHER_PKG}`,
			want: nil,
		},
		{
			name: "bun reporter-outfile and unexpanded shell vars are filtered",
			cmd:  `bun test "./$VRN_TEST_FILE" -t "$VRN_TEST_PATTERN" --reporter=junit --reporter-outfile "$VRN_JUNIT_XML"`,
			want: nil,
		},
		{
			name: "bun resolved file path is extracted cleanly",
			cmd:  `bun test './web/src/value.test.ts' -t '^group$' --reporter=junit --reporter-outfile /tmp/result.xml`,
			want: []string{"web/src/value.test.ts"},
		},
		{
			name: "bun without args still targets wildcard",
			cmd:  `cd web && bun test --reporter junit --reporter-outfile /tmp/out.xml`,
			want: []string{"web/..."},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseCommandPackages(tc.cmd, "example.com/mod")
			if !slices.Equal(got, tc.want) {
				t.Fatalf("parseCommandPackages(%q) = %v, want %v", tc.cmd, got, tc.want)
			}
		})
	}
}
