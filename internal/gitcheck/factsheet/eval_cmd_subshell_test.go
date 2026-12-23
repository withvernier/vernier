package factsheet

import (
	"slices"
	"testing"
)

func TestParseCommandPackages_SubshellAndCmdSubstIsolateCwd(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		cmd  string
		want []string
	}{
		{
			name: "subshell cd does not leak to following go test",
			cmd:  "(cd web && bun test) && go test ./...",
			want: []string{"web/...", "..."},
		},
		{
			name: "go test before subshell produces matching patterns",
			cmd:  "go test ./... && (cd web && bun test)",
			want: []string{"...", "web/..."},
		},
		{
			name: "nested subshells restore parent cwd at each level",
			cmd:  "cd pkg && (cd sub && (cd deep && bun test) && go test ./...) && go test ./...",
			want: []string{"pkg/sub/deep/...", "pkg/sub/...", "pkg/..."},
		},
		{
			name: "command substitution in assignment isolates cd",
			cmd:  "OUT=$(cd web && pwd) && go test ./...",
			want: []string{"..."},
		},
		{
			name: "command substitution running tests isolates cd",
			cmd:  "OUT=$(cd web && bun test) && go test ./...",
			want: []string{"web/...", "..."},
		},
		{
			name: "command substitution inside call args isolates cd",
			cmd:  "echo $(cd web && bun test) && go test ./...",
			want: []string{"web/...", "..."},
		},
		{
			name: "nested cmdsubst inside subshell restores both scopes",
			cmd:  "(cd pkg && RES=$(cd inner && pwd) && go test ./...) && go test ./...",
			want: []string{"pkg/...", "..."},
		},
		{
			name: "process substitution isolates cd",
			cmd:  "cat <(cd web && pwd) && go test ./...",
			want: []string{"..."},
		},
		{
			name: "brace group keeps cd in current shell",
			cmd:  "{ cd web && bun test; } && go test ./...",
			want: []string{"web/...", "web/..."},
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

func TestBuild_SubshellBeforeGoTestNoFalsePositiveClaim(t *testing.T) {
	t.Parallel()

	r := newTestRepo(t)
	r.write("go.mod", "module example.com/demo\n\ngo 1.24\n")
	r.write("internal/auth/auth.go", "package auth\n\nfunc Check(token string) bool { return token != \"\" }\n")
	r.write("web/src/app.ts", "export function renderApp(): string { return 'v1'; }\n")
	base := r.commit("base")

	r.write("internal/auth/auth.go", "package auth\n\nfunc Check(token string) bool { return len(token) > 3 }\n")
	r.write("web/src/app.ts", "export function renderApp(): string { return 'v2'; }\n")
	head := r.commit("update auth and web")

	sheet, err := Build(t.Context(), Input{
		RepoDir: r.dir,
		BaseSHA: base,
		HeadSHA: head,
		Body:    "Updated internal/auth/auth.go and web/src/app.ts. All tests passed.",
		EvalOutcomes: []EvalOutcomeInput{
			{
				Command: "(cd web && bun test) && go test ./...",
				Passed:  true,
			},
		},
	})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	if !slices.Contains(sheet.ImpactEval.EvaluatedPackages, "...") {
		t.Errorf("EvaluatedPackages = %v, want root wildcard \"...\"", sheet.ImpactEval.EvaluatedPackages)
	}
	if !slices.Contains(sheet.ImpactEval.EvaluatedPackages, "web/...") {
		t.Errorf("EvaluatedPackages = %v, want \"web/...\"", sheet.ImpactEval.EvaluatedPackages)
	}
	if len(sheet.ImpactEval.UnevaluatedChangedPackages) != 0 {
		t.Errorf("UnevaluatedChangedPackages = %v, want empty", sheet.ImpactEval.UnevaluatedChangedPackages)
	}
	if sheet.Summary.UnevaluatedPkgs != 0 {
		t.Errorf("Summary.UnevaluatedPkgs = %d, want 0", sheet.Summary.UnevaluatedPkgs)
	}
	if len(sheet.Claims) != 0 {
		t.Errorf("Claims = %+v, want empty", sheet.Claims)
	}
}
