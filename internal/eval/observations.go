package eval

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// RunFacts describes the invocation. Inherited settings do not prove service use.
type RunFacts struct {
	Commands    []string `json:"commands"`
	Environment []string `json:"environment,omitempty"`
}

// CheckObservation preserves one check's exact command and structured TestRunFacts (including Packages).
type CheckObservation struct {
	Command string        `json:"command,omitempty"`
	FactsV1 *TestRunFacts `json:"facts_v1,omitempty"`
}

// ObserveCheck returns a lossless copy of a CheckResult's command and FactsV1.
func ObserveCheck(c CheckResult) CheckObservation {
	return CheckObservation{
		Command: strings.TrimSpace(c.Command),
		FactsV1: c.FactsV1.Clone(),
	}
}

// ObserveReportChecks extracts ordered CheckObservation entries for all checks in a Report.
func ObserveReportChecks(r Report) []CheckObservation {
	if len(r.Checks) == 0 {
		return nil
	}
	out := make([]CheckObservation, 0, len(r.Checks))
	for _, c := range r.Checks {
		out = append(out, ObserveCheck(c))
	}
	return out
}

var knownSettings = []string{"DATABASE_URL", "PGHOST", "PGPORT", "PGDATABASE", "REDIS_URL", "DOCKER_HOST", "MOCK_SERVER_URL", "MOCK_MODE"}
var knownCommands = []string{"go", "bun", "node", "npm", "pnpm", "yarn", "deno", "java", "gradle", "gradlew", "mvn", "mvnw", "python", "python3", "pytest", "cargo", "make", "sh", "bash"}

func observeRun(env []string, commands ...string) *RunFacts {
	f := &RunFacts{}
	for _, cmd := range commands {
		tool := "shell"
		if fields := strings.Fields(cmd); len(fields) > 0 {
			name := strings.TrimPrefix(fields[0], "./")
			if slices.Contains(knownCommands, name) {
				tool = name
			}
		}
		if !slices.Contains(f.Commands, tool) {
			f.Commands = append(f.Commands, tool)
		}
	}
	for _, key := range knownSettings {
		for _, entry := range env {
			if strings.HasPrefix(entry, key+"=") {
				f.Environment = append(f.Environment, key)
				break
			}
		}
	}
	return f
}

const factsMarker = " facts_v1="

func (f *RunFacts) token(payload string) string {
	if f == nil {
		return ""
	}
	return factsMarker + strings.Join(f.Commands, ",") + ":" + strings.Join(f.Environment, ",") + ":" + payload
}

func bindFacts(payload string, f *RunFacts) string {
	if f == nil {
		return payload
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(f.token(payload))))
}

// ObservedDigest returns an empty digest for legacy summaries.
func ObservedDigest(report string) (string, error) {
	_, token, found := strings.Cut(report, factsMarker)
	if !found {
		return "", nil
	}
	invalid := errors.New("eval: повреждены сведения об условиях запуска")
	parts := strings.Split(token, ":")
	if len(parts) != 3 || !sha256HexPattern.MatchString(parts[2]) {
		return "", invalid
	}
	f := RunFacts{Commands: strings.Split(parts[0], ",")}
	for _, cmd := range f.Commands {
		if cmd != "shell" && !slices.Contains(knownCommands, cmd) {
			return "", invalid
		}
	}
	if parts[1] != "" {
		f.Environment = strings.Split(parts[1], ",")
		for _, key := range f.Environment {
			if !slices.Contains(knownSettings, key) {
				return "", invalid
			}
		}
	}
	digest, err := extractSingleEvidenceSHA256(report)
	if err != nil || digest != bindFacts(parts[2], &f) {
		return "", invalid
	}
	return digest, nil
}

func (f *RunFacts) CommandSummary() string {
	if f == nil {
		return "eval"
	}
	return strings.Join(f.Commands, ", ")
}

// FormatEvalScenarioReport formats a concise, bounded summary string suitable for
// ScenarioEvidence.Report from an isolated eval.Evaluate run.
func FormatEvalScenarioReport(r Report) string {
	status := "failed"
	if r.Passed && !r.DirtyAfterEval {
		status = "passed"
	}
	out := fmt.Sprintf(
		"eval=%s commit=%s tree=%s dirty=%t checks=%d evidence_sha256=%s",
		status, r.CommitSHA, r.TreeSHA, r.DirtyAfterEval, len(r.Checks), r.EvidenceSHA256,
	)
	if r.Passed && r.Facts != nil {
		out += r.Facts.token(r.payloadDigest())
	}
	const maxRunes = 3900
	if utf8.RuneCountInString(out) > maxRunes {
		out = string([]rune(out)[:maxRunes])
	}
	return out
}
