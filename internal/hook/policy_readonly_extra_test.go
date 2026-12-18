package hook

import (
	"strings"
	"testing"
)

func TestEvaluatePreToolPolicyExtraReadOnlyAllowed(t *testing.T) {
	allowed := []struct {
		name    string
		command string
	}{
		{"nl plain file", `nl README.md`},
		{"nl with flags and pipe", `nl -ba internal/hook/policy.go | head -n 20`},
		{"cd and bun test", `cd web && bun test`},
		{"cd and bun test filtered", `cd web && bun test src/app.test.ts -t "renders" --bail`},
		{"cd and bun run lint", `cd web && bun run lint`},
		{"cd and bun run typecheck", `cd web && bun run typecheck`},
		{"cd and bun run check", `cd web && bun run check`},
		{"cd and bun run lint read-only flag", `cd web && bun run lint -- --diagnostic-level=error`},
		{"cd physical flag and git status", `cd -P web && git status`},
		{"cd previous dir and pwd", `cd - && pwd`},
		{"cd no args and pwd", `cd && pwd`},
		{"bun version", `bun --version`},
		{"golangci-lint run packages", `golangci-lint run ./...`},
		{"golangci-lint run timeout", `golangci-lint run --timeout=5m ./internal/...`},
		{"golangci-lint run stdout format", `golangci-lint run --out-format=colored-line-number ./...`},
		{"golangci-lint run explicit stdout", `golangci-lint run --out-format=json:stdout ./...`},
		{"golangci-lint run v2 stdout path", `golangci-lint run --output.json.path=stdout ./...`},
		{"golangci-lint version", `golangci-lint version`},
		{"javap read-only", `javap -c Foo.class`},
	}

	for _, phase := range []Phase{PhaseSpec, PhaseReview} {
		for _, tc := range allowed {
			t.Run(string(phase)+"/"+tc.name, func(t *testing.T) {
				dec := EvaluatePreToolPolicy(PolicyInput{
					Phase:   phase,
					Command: tc.command,
				})
				if !dec.Allowed || dec.Rule != RuleAllow {
					t.Fatalf("EvaluatePreToolPolicy(%s, %q) = %+v, want Allowed=true Rule=%q",
						phase, tc.command, dec, RuleAllow)
				}
			})
		}
	}
}

func TestEvaluatePreToolPolicyExtraReadOnlyDenied(t *testing.T) {
	denied := []struct {
		name           string
		command        string
		wantRule       string
		wantReasonPart string
	}{
		{"bun run lint --write", `bun run lint --write`, RulePhaseReadOnly, `--write`},
		{"bun run lint -- --write", `bun run lint -- --write`, RulePhaseReadOnly, `--write`},
		{"bun run lint --fix", `bun run lint --fix`, RulePhaseReadOnly, `--fix`},
		{"bun run check --unsafe", `bun run check --unsafe`, RulePhaseReadOnly, `--unsafe`},
		{"bun run check -w", `bun run check -w`, RulePhaseReadOnly, `-w`},
		{"bun run check --apply", `bun run check --apply`, RulePhaseReadOnly, `--apply`},
		{"bun run typecheck --outDir", `bun run typecheck --outDir dist`, RulePhaseReadOnly, `--outDir`},
		{"bun test -u", `bun test -u`, RulePhaseReadOnly, `-u`},
		{"bun test clustered -bu", `bun test -bu`, RulePhaseReadOnly, `-bu`},
		{"bun test --update-snapshots", `bun test --update-snapshots`, RulePhaseReadOnly, `--update-snapshots`},
		{"bun test --coverage-dir=", `bun test --coverage-dir=cov`, RulePhaseReadOnly, `--coverage-dir`},
		{"bun test --coverage-dir arg", `bun test --coverage-dir cov`, RulePhaseReadOnly, `--coverage-dir`},
		{"bun test --coverage-reporter", `bun test --coverage-reporter=lcov`, RulePhaseReadOnly, `--coverage-reporter`},
		{"bun test --reporter-outfile", `bun test --reporter-outfile=junit.xml`, RulePhaseReadOnly, `--reporter-outfile`},
		{"bun test --preload", `bun test --preload ./evil.ts`, RulePhaseReadOnly, `--preload`},
		{"bun test -r", `bun test -r ./evil.ts`, RulePhaseReadOnly, `-r`},
		{"bun install", `bun install`, RulePhaseReadOnly, `install`},
		{"bun add", `bun add left-pad`, RulePhaseReadOnly, `add`},
		{"bun remove", `bun remove left-pad`, RulePhaseReadOnly, `remove`},
		{"bun -e", `bun -e "1+1"`, RulePhaseReadOnly, `-e`},
		{"bun -p", `bun -p "process.env"`, RulePhaseReadOnly, `-p`},
		{"bun x", `bun x cowsay hi`, RulePhaseReadOnly, `"x"`},
		{"bun direct script", `bun ./script.ts`, RulePhaseReadOnly, `./script.ts`},
		{"bun run build", `bun run build`, RulePhaseReadOnly, `build`},
		{"bun run dev", `bun run dev`, RulePhaseReadOnly, `dev`},
		{"bun run flag before script", `bun run --preload evil.ts lint`, RulePhaseReadOnly, `--preload`},
		{"golangci-lint run --fix", `golangci-lint run --fix`, RulePhaseReadOnly, `--fix`},
		{"golangci-lint run --fix pkgs", `golangci-lint run --fix ./...`, RulePhaseReadOnly, `--fix`},
		{"golangci-lint out-format file", `golangci-lint run --out-format=json:report.json ./...`, RulePhaseReadOnly, `report.json`},
		{"golangci-lint out-format arg file", `golangci-lint run --out-format json:report.json ./...`, RulePhaseReadOnly, `report.json`},
		{"golangci-lint v2 output path", `golangci-lint run --output.json.path=report.json ./...`, RulePhaseReadOnly, `report.json`},
		{"golangci-lint v2 output path arg", `golangci-lint run --output.text.path report.txt ./...`, RulePhaseReadOnly, `report.txt`},
		{"golangci-lint cpu profile", `golangci-lint run --cpu-profile-path=cpu.prof ./...`, RulePhaseReadOnly, `--cpu-profile-path`},
		{"golangci-lint fmt", `golangci-lint fmt ./...`, RulePhaseReadOnly, `fmt`},
		{"golangci-lint cache clean", `golangci-lint cache clean`, RulePhaseReadOnly, `cache`},
		{"cd then rm", `cd web && rm -f a.ts`, RulePhaseReadOnly, `"rm"`},
		{"cd then bun test redirect", `cd web && bun test > /tmp/out.txt`, RulePhaseReadOnly, `output redirection`},
		{"cd then bun run lint append", `cd web && bun run lint >> /tmp/out.txt`, RulePhaseReadOnly, `output redirection`},
		{"cd two args", `cd foo bar && ls`, RulePhaseReadOnly, `at most one target`},
		{"cd unsupported flag", `cd -x web && ls`, RulePhaseReadOnly, `-x`},
		{"cd dynamic var", `cd "$DIR" && ls`, RulePhaseReadOnly, `dynamic shell expansion`},
		{"nl output redirect", `nl file.go > /tmp/out.txt`, RulePhaseReadOnly, `output redirection`},
		{"python3 interpreter denied", `python3 -c "print(1)"`, RulePhaseReadOnly, `python3`},
		{"node interpreter denied", `node -e "console.log(1)"`, RulePhaseReadOnly, `node`},
		{"awk interpreter denied", `awk '{print $1}' file.go`, RulePhaseReadOnly, `awk`},
		{"javap JVM option denied", `javap -J-Xmx1g Foo.class`, RulePhaseReadOnly, `-J-Xmx1g`},
		{"nl sensitive file denied", `nl .env`, RuleSecretReadDenied, `.env`},
		{"cd sensitive path denied", `cd .env && ls`, RuleSecretReadDenied, `.env`},
	}

	for _, phase := range []Phase{PhaseSpec, PhaseReview} {
		for _, tc := range denied {
			t.Run(string(phase)+"/"+tc.name, func(t *testing.T) {
				dec := EvaluatePreToolPolicy(PolicyInput{
					Phase:   phase,
					Command: tc.command,
				})
				if dec.Allowed || dec.Rule != tc.wantRule {
					t.Fatalf("EvaluatePreToolPolicy(%s, %q) = %+v, want Allowed=false Rule=%q",
						phase, tc.command, dec, tc.wantRule)
				}
				if tc.wantReasonPart != "" && !strings.Contains(dec.Reason, tc.wantReasonPart) {
					t.Fatalf("EvaluatePreToolPolicy(%s, %q) reason=%q, want substring %q",
						phase, tc.command, dec.Reason, tc.wantReasonPart)
				}
			})
		}
	}
}
