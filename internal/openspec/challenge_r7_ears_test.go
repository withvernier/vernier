package openspec

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

const (
	earsTestPath     = "openspec/specs/demo/spec.md"
	earsBaseSentence = "System SHALL export data."
	earsBaseThen     = "export is written"
	earsBaseDoc      = "# Capability: demo\n" +
		"## Requirements\n" +
		"### Requirement: Export\n" +
		earsBaseSentence + "\n" +
		"#### Scenario: Example\n" +
		"- **WHEN** client requests export\n" +
		"- **THEN** " + earsBaseThen + "\n" +
		"- Test: `internal/openspec/merge_test.go#TestValidateSpecMarkdown`\n"
)

func replaceOnce(src, old, replacement string) string {
	return strings.Replace(src, old, replacement, 1)
}

func assertHasEARSError(t *testing.T, rep EARSReport, wantRule, wantTerm string) EARSIssue {
	t.Helper()
	if rep.OK || rep.Errors == 0 {
		t.Fatalf("expected EARS error rule=%s term=%q, got clean report %+v", wantRule, wantTerm, rep)
	}
	for _, issue := range rep.Issues {
		if issue.Severity == EARSSeverityError && issue.RuleID == wantRule {
			if wantTerm == "" || strings.EqualFold(issue.Term, wantTerm) {
				return issue
			}
		}
	}
	t.Fatalf("expected EARS error rule=%s term=%q, got issues %+v", wantRule, wantTerm, rep.Issues)
	return EARSIssue{}
}

func TestClassifyEARSPatternUsesWholeWordBoundaries(t *testing.T) {
	cases := []struct {
		name string
		text string
		want EARSPattern
	}{
		{name: "notify does not trigger negation", text: "Desk SHALL notify reviewers", want: EARSPatternUbiquitous},
		{name: "notify subscribers stays ubiquitous", text: "Desk SHALL notify subscribers", want: EARSPatternUbiquitous},
		{name: "GIF does not trigger conditional", text: "Decoder SHALL read GIF files", want: EARSPatternUbiquitous},
		{name: "control unconditional statement", text: "Desk SHALL contact reviewers", want: EARSPatternUbiquitous},
		{name: "explicit SHALL NOT triggers unwanted", text: "Desk SHALL NOT contact reviewers", want: EARSPatternUnwanted},
		{name: "explicit IF triggers unwanted", text: "IF validation fails, desk SHALL return 400", want: EARSPatternUnwanted},
		{name: "russian prefix inside word stays ubiquitous", text: "Система SHALL проверить профиль", want: EARSPatternUbiquitous},
		{name: "keyword inside inline code stays ubiquitous", text: "Desk SHALL accept `IF` tokens", want: EARSPatternUbiquitous},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyEARSPattern(tc.text); got != tc.want {
				t.Fatalf("ClassifyEARSPattern(%q) = %s, want %s", tc.text, got, tc.want)
			}
		})
	}
}

func TestLintFileEARSRequiresWholeUnitForMeasurableBound(t *testing.T) {
	rejectCases := []struct {
		name     string
		sentence string
		wantTerm string
	}{
		{
			name:     "numeric count before separate is not seconds",
			sentence: "The system SHALL respond quickly to 2 separate requests.",
			wantTerm: "quickly",
		},
		{
			name:     "spelled out count control",
			sentence: "The system SHALL respond quickly to two separate requests.",
			wantTerm: "quickly",
		},
		{
			name:     "numeric request count is not time bound",
			sentence: "The system SHALL respond quickly to 2 requests.",
			wantTerm: "quickly",
		},
		{
			name:     "spelled out request count control",
			sentence: "The system SHALL respond quickly to two requests.",
			wantTerm: "quickly",
		},
		{
			name:     "russian noun starting with c is not seconds",
			sentence: "Сервер SHALL работать быстро для 2 сервисов.",
			wantTerm: "работать быстро",
		},
	}
	for _, tc := range rejectCases {
		t.Run(tc.name, func(t *testing.T) {
			body := replaceOnce(earsBaseDoc, earsBaseSentence, tc.sentence)
			rep := LintFileEARS(File{Path: earsTestPath, Body: body})
			assertHasEARSError(t, rep, "spec.ears-vague-term", tc.wantTerm)
			if issues := ValidateSpecMarkdown(earsTestPath, body, false); len(issues) == 0 {
				t.Fatalf("ValidateSpecMarkdown unexpectedly accepted %q", tc.sentence)
			}
		})
	}

	acceptCases := []string{
		"The system SHALL respond quickly within 2 seconds.",
		"The system SHALL respond quickly within 2 s.",
		"Сервер SHALL работать быстро за 500 мс.",
	}
	for _, sentence := range acceptCases {
		body := replaceOnce(earsBaseDoc, earsBaseSentence, sentence)
		rep := LintFileEARS(File{Path: earsTestPath, Body: body})
		if !rep.OK || rep.Errors != 0 {
			t.Fatalf("expected measurable bound %q to pass, got %+v", sentence, rep)
		}
		if issues := ValidateSpecMarkdown(earsTestPath, body, false); len(issues) != 0 {
			t.Fatalf("ValidateSpecMarkdown rejected valid bound %q: %+v", sentence, issues)
		}
	}
}

func TestLintFileEARSSoftLineWrapMatchesSingleLineVerdict(t *testing.T) {
	vagueVariants := []struct {
		name     string
		sentence string
	}{
		{name: "single line vague", sentence: "The system SHALL respond fast."},
		{name: "soft wrapped between verb and adverb", sentence: "The system SHALL respond\nfast."},
		{name: "crlf soft wrapped between verb and adverb", sentence: "The system SHALL respond\r\nfast."},
	}
	for _, tc := range vagueVariants {
		t.Run(tc.name, func(t *testing.T) {
			body := replaceOnce(earsBaseDoc, earsBaseSentence, tc.sentence)
			rep := LintFileEARS(File{Path: earsTestPath, Body: body})
			assertHasEARSError(t, rep, "spec.ears-vague-term", "respond fast")
			if issues := ValidateSpecMarkdown(earsTestPath, body, false); len(issues) == 0 {
				t.Fatalf("ValidateSpecMarkdown unexpectedly accepted %q", tc.sentence)
			}
		})
	}

	boundedVariants := []struct {
		name     string
		sentence string
	}{
		{name: "single line bounded", sentence: "The system SHALL respond fast within 200ms."},
		{name: "soft wrapped before bound", sentence: "The system SHALL respond fast\nwithin 200ms."},
		{name: "crlf soft wrapped before bound", sentence: "The system SHALL respond fast\r\nwithin 200ms."},
	}
	for _, tc := range boundedVariants {
		t.Run(tc.name, func(t *testing.T) {
			body := replaceOnce(earsBaseDoc, earsBaseSentence, tc.sentence)
			rep := LintFileEARS(File{Path: earsTestPath, Body: body})
			if !rep.OK || rep.Errors != 0 {
				t.Fatalf("expected bounded formulation %q to pass, got %+v", tc.sentence, rep)
			}
			if issues := ValidateSpecMarkdown(earsTestPath, body, false); len(issues) != 0 {
				t.Fatalf("ValidateSpecMarkdown rejected %q: %+v", tc.sentence, issues)
			}
		})
	}
}

func TestLintFileEARSMultiBacktickCodeSpansProtectLiterals(t *testing.T) {
	passCases := []struct {
		name     string
		sentence string
	}{
		{name: "double backticks", sentence: "System SHALL display ``TODO`` literally."},
		{name: "single backticks control", sentence: "System SHALL display `TODO` literally."},
		{name: "double backticks wrapping inner backticks", sentence: "System SHALL display `` `TODO` `` literally."},
		{name: "triple backticks inline code", sentence: "System SHALL display ```TODO``` literally."},
	}
	for _, tc := range passCases {
		t.Run(tc.name, func(t *testing.T) {
			body := replaceOnce(earsBaseDoc, earsBaseSentence, tc.sentence)
			rep := LintFileEARS(File{Path: earsTestPath, Body: body})
			if !rep.OK || rep.Errors != 0 {
				t.Fatalf("expected inline code literal %q to pass, got %+v", tc.sentence, rep)
			}
			if issues := ValidateSpecMarkdown(earsTestPath, body, false); len(issues) != 0 {
				t.Fatalf("ValidateSpecMarkdown rejected %q: %+v", tc.sentence, issues)
			}
		})
	}

	failCases := []struct {
		name     string
		sentence string
	}{
		{name: "plain TODO without code span", sentence: "System SHALL display TODO literally."},
		{name: "unclosed double backticks", sentence: "System SHALL display ``TODO literally."},
	}
	for _, tc := range failCases {
		t.Run(tc.name, func(t *testing.T) {
			body := replaceOnce(earsBaseDoc, earsBaseSentence, tc.sentence)
			rep := LintFileEARS(File{Path: earsTestPath, Body: body})
			assertHasEARSError(t, rep, "spec.ears-vague-term", "TODO")
		})
	}
}

func TestLintFileEARSRespectsClosingFenceLengthInExamples(t *testing.T) {
	passFences := []struct {
		name  string
		block string
	}{
		{name: "four tildes enclosing three tildes", block: "~~~~markdown\n~~~\nTODO\n~~~\n~~~~\n"},
		{name: "four tildes simple example", block: "~~~~markdown\nTODO\n~~~~\n"},
		{name: "four backticks enclosing three backticks", block: "````md\n```\nTODO\n```\n````\n"},
	}
	for _, tc := range passFences {
		t.Run(tc.name, func(t *testing.T) {
			body := replaceOnce(earsBaseDoc, "#### Scenario:", tc.block+"#### Scenario:")
			rep := LintFileEARS(File{Path: earsTestPath, Body: body})
			if !rep.OK || rep.Errors != 0 {
				t.Fatalf("expected fenced example %q to be ignored, got %+v", tc.block, rep)
			}
			if issues := ValidateSpecMarkdown(earsTestPath, body, false); len(issues) != 0 {
				t.Fatalf("ValidateSpecMarkdown rejected fenced example %q: %+v", tc.block, issues)
			}
		})
	}

	unprotected := replaceOnce(earsBaseDoc, "#### Scenario:", "TODO\n#### Scenario:")
	rep := LintFileEARS(File{Path: earsTestPath, Body: unprotected})
	assertHasEARSError(t, rep, "spec.ears-vague-term", "TODO")
}

func TestLintFileEARSRejectsTruncatedRequirementWithArticle(t *testing.T) {
	truncated := []struct {
		name     string
		sentence string
	}{
		{name: "definite article without predicate", sentence: "The system SHALL"},
		{name: "bare subject without predicate", sentence: "System SHALL"},
		{name: "indefinite article a without predicate", sentence: "A system SHALL"},
		{name: "indefinite article an without predicate", sentence: "An exporter SHALL"},
		{name: "multi-word subject without predicate", sentence: "The export service SHALL"},
	}
	for _, tc := range truncated {
		t.Run(tc.name, func(t *testing.T) {
			body := replaceOnce(earsBaseDoc, earsBaseSentence, tc.sentence)
			rep := LintFileEARS(File{Path: earsTestPath, Body: body})
			assertHasEARSError(t, rep, "spec.ears-trivial-requirement", "")
			if issues := ValidateSpecMarkdown(earsTestPath, body, false); len(issues) == 0 {
				t.Fatalf("ValidateSpecMarkdown unexpectedly accepted %q", tc.sentence)
			}
		})
	}

	complete := replaceOnce(earsBaseDoc, earsBaseSentence, "The system SHALL export data.")
	rep := LintFileEARS(File{Path: earsTestPath, Body: complete})
	if !rep.OK || rep.Errors != 0 || rep.Warnings != 0 {
		t.Fatalf("expected complete requirement with article to pass cleanly, got %+v", rep)
	}
}

func TestLintFileEARSAllowsSingleCharEqualityAndRejectsPunctuationClauses(t *testing.T) {
	for _, clause := range []string{"x = 0", "index = 0"} {
		body := replaceOnce(earsBaseDoc, earsBaseThen, clause)
		rep := LintFileEARS(File{Path: earsTestPath, Body: body})
		if !rep.OK || rep.Errors != 0 {
			t.Fatalf("expected verifiable equality %q to pass, got %+v", clause, rep)
		}
		if issues := ValidateSpecMarkdown(earsTestPath, body, false); len(issues) != 0 {
			t.Fatalf("ValidateSpecMarkdown rejected %q: %+v", clause, issues)
		}
	}

	for _, emptyClause := range []string{"...", "---", "___", "n/a", "TBD"} {
		body := replaceOnce(earsBaseDoc, earsBaseThen, emptyClause)
		rep := LintFileEARS(File{Path: earsTestPath, Body: body})
		assertHasEARSError(t, rep, "spec.ears-empty-clause", "THEN")
	}
}

func TestLintFileEARSLintsMultilineScenarioClauseContinuations(t *testing.T) {
	t.Run("wrapped THEN with open-ended etc preserves line number", func(t *testing.T) {
		body := replaceOnce(earsBaseDoc, earsBaseThen, "the export includes fields id,\n  name, etc.")
		rep := LintFileEARS(File{Path: earsTestPath, Body: body})
		issue := assertHasEARSError(t, rep, "spec.ears-vague-term", "etc.")
		if issue.Line != 8 {
			t.Fatalf("expected vague term on continuation line 8, got line %d (%+v)", issue.Line, issue)
		}
		if issues := ValidateSpecMarkdown(earsTestPath, body, false); len(issues) == 0 {
			t.Fatal("ValidateSpecMarkdown unexpectedly accepted wrapped open-ended THEN")
		}
	})

	t.Run("single line THEN with open-ended etc", func(t *testing.T) {
		body := replaceOnce(earsBaseDoc, earsBaseThen, "the export includes fields id, name, etc.")
		rep := LintFileEARS(File{Path: earsTestPath, Body: body})
		assertHasEARSError(t, rep, "spec.ears-vague-term", "etc.")
	})

	t.Run("wrapped THEN with closed list passes", func(t *testing.T) {
		body := replaceOnce(earsBaseDoc, earsBaseThen, "the export includes fields id,\n  name and date.")
		rep := LintFileEARS(File{Path: earsTestPath, Body: body})
		if !rep.OK || rep.Errors != 0 {
			t.Fatalf("expected closed wrapped THEN list to pass, got %+v", rep)
		}
		if issues := ValidateSpecMarkdown(earsTestPath, body, false); len(issues) != 0 {
			t.Fatalf("ValidateSpecMarkdown rejected closed wrapped THEN: %+v", issues)
		}
	})

	t.Run("wrapped WHEN with vague condition reports continuation line", func(t *testing.T) {
		body := replaceOnce(earsBaseDoc, "client requests export", "client requests export\n  as needed")
		rep := LintFileEARS(File{Path: earsTestPath, Body: body})
		issue := assertHasEARSError(t, rep, "spec.ears-vague-term", "as needed")
		if issue.Line != 7 {
			t.Fatalf("expected vague term on WHEN continuation line 7, got line %d (%+v)", issue.Line, issue)
		}
	})

	t.Run("wrapped THEN with weak modal reports continuation line", func(t *testing.T) {
		body := replaceOnce(earsBaseDoc, earsBaseThen, "the export file\n  might be written")
		rep := LintFileEARS(File{Path: earsTestPath, Body: body})
		if !rep.OK || rep.Warnings == 0 {
			t.Fatalf("expected advisory weak-modal warning on wrapped THEN, got %+v", rep)
		}
		found := false
		for _, issue := range rep.Issues {
			if issue.RuleID == "spec.ears-weak-modal" && issue.Line == 8 {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected weak-modal warning at line 8, got %+v", rep.Issues)
		}
	})
}

func TestLintFileEARSRecognizesMeasurableThresholdInsideInlineCode(t *testing.T) {
	passSentences := []string{
		"System SHALL respond fast within 200ms.",
		"System SHALL respond fast within `200ms`.",
		"System SHALL respond fast within ``200ms``.",
		"System SHALL respond fast\nwithin `200ms`.",
	}
	for _, sentence := range passSentences {
		body := replaceOnce(earsBaseDoc, earsBaseSentence, sentence)
		rep := LintFileEARS(File{Path: earsTestPath, Body: body})
		if !rep.OK || rep.Errors != 0 {
			t.Fatalf("expected measurable threshold in %q to pass, got %+v", sentence, rep)
		}
		if issues := ValidateSpecMarkdown(earsTestPath, body, false); len(issues) != 0 {
			t.Fatalf("ValidateSpecMarkdown rejected %q: %+v", sentence, issues)
		}
	}

	failSentences := []string{
		"System SHALL respond fast.",
		"System SHALL respond fast for `2 separate requests`.",
	}
	for _, sentence := range failSentences {
		body := replaceOnce(earsBaseDoc, earsBaseSentence, sentence)
		rep := LintFileEARS(File{Path: earsTestPath, Body: body})
		assertHasEARSError(t, rep, "spec.ears-vague-term", "respond fast")
	}
}

func FuzzLintEARS(f *testing.F) {
	seeds := []string{
		earsBaseDoc,
		strings.ReplaceAll(earsBaseDoc, "\n", "\r\n"),
		replaceOnce(earsBaseDoc, earsBaseSentence, "System SHALL display ``TODO`` and `200ms` literally."),
		replaceOnce(earsBaseDoc, "#### Scenario:", "~~~~markdown\n~~~\nTODO\n~~~\n~~~~\n#### Scenario:"),
		replaceOnce(earsBaseDoc, earsBaseThen, "x = 0\n  and y = 1"),
		replaceOnce(earsBaseDoc, earsBaseSentence, "Система SHALL работать быстро за <= `200ms`."),
		"## Requirements\n### Requirement: R\n" + strings.Repeat("`", 64) + "TODO" + strings.Repeat("`", 63),
		"## ADDED Requirements\r\n### Requirement: Edge\r\nThe system SHALL\r\n#### Scenario: S\r\n- **WHEN** `a``b`\r\n- **THEN** ---",
		string([]byte{0xff, 0xfe, '`', '`', '\r', '\n', 'T', 'O', 'D', 'O', '`'}),
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, body string) {
		file := File{Path: earsTestPath, Body: body}
		r1 := LintFileEARS(file)
		r2 := LintFileEARS(file)
		if !reflect.DeepEqual(r1, r2) {
			t.Fatalf("non-deterministic LintFileEARS output:\n1: %+v\n2: %+v", r1, r2)
		}
		if r1.OK != (r1.Errors == 0) {
			t.Fatalf("invariant OK==(Errors==0) violated: %+v", r1)
		}
		if r1.Errors+r1.Warnings != len(r1.Issues) {
			t.Fatalf("invariant Errors+Warnings==len(Issues) violated: %+v", r1)
		}
		p1 := ClassifyEARSPattern(body)
		p2 := ClassifyEARSPattern(body)
		if p1 != p2 {
			t.Fatalf("non-deterministic ClassifyEARSPattern output: %s vs %s", p1, p2)
		}
	})
}

type issueSignature struct {
	ruleID   string
	severity EARSSeverity
	term     string
}

func issueSignatures(rep EARSReport) []issueSignature {
	out := make([]issueSignature, 0, len(rep.Issues))
	for _, is := range rep.Issues {
		out = append(out, issueSignature{ruleID: is.RuleID, severity: is.Severity, term: is.Term})
	}
	return out
}

func TestPropertyEARSSoftWrapInvariance(t *testing.T) {
	checked := 0
	rapid.Check(t, func(rt *rapid.T) {
		checked++
		tokens := rapid.SampledFrom([][]string{
			{"The", "system", "SHALL", "respond", "fast", "within", "200ms."},
			{"The", "system", "SHALL", "respond", "fast", "for", "every", "export."},
			{"The", "system", "SHALL", "export", "records", "as", "CSV."},
			{"The", "system", "SHALL", "respond", "quickly", "within", "`200ms`."},
			{"The", "system", "SHALL", "respond", "quickly", "to", "2", "separate", "requests."},
		}).Draw(rt, "tokens")
		useCRLF := rapid.Bool().Draw(rt, "crlf")
		nl := "\n"
		if useCRLF {
			nl = "\r\n"
		}

		var wrapped strings.Builder
		for i, tok := range tokens {
			if i > 0 {
				if rapid.Bool().Draw(rt, fmt.Sprintf("break_%d", i)) {
					wrapped.WriteString(nl)
				} else {
					wrapped.WriteByte(' ')
				}
			}
			wrapped.WriteString(tok)
		}

		singleLine := strings.Join(tokens, " ")
		singleRep := LintFileEARS(File{Path: earsTestPath, Body: replaceOnce(earsBaseDoc, earsBaseSentence, singleLine)})
		wrappedRep := LintFileEARS(File{Path: earsTestPath, Body: replaceOnce(earsBaseDoc, earsBaseSentence, wrapped.String())})

		if singleRep.OK != wrappedRep.OK || singleRep.Errors != wrappedRep.Errors || singleRep.Warnings != wrappedRep.Warnings {
			rt.Fatalf("soft wrap changed verdict:\nsingle=%q -> %+v\nwrapped=%q -> %+v", singleLine, singleRep, wrapped.String(), wrappedRep)
		}
		if !reflect.DeepEqual(issueSignatures(singleRep), issueSignatures(wrappedRep)) {
			rt.Fatalf("soft wrap changed findings:\nsingle=%+v\nwrapped=%+v", issueSignatures(singleRep), issueSignatures(wrappedRep))
		}
	})
	if checked == 0 {
		t.Fatal("expected rapid property check to execute at least one iteration")
	}
}

func TestPropertyEARSCodeSpansProtectVagueLiterals(t *testing.T) {
	checked := 0
	rapid.Check(t, func(rt *rapid.T) {
		checked++
		backticks := rapid.IntRange(1, 5).Draw(rt, "backticks")
		literal := rapid.SampledFrom([]string{"TODO", "TBD", "FIXME", "user-friendly", "etc."}).Draw(rt, "literal")
		pad := rapid.Bool().Draw(rt, "pad")
		delim := strings.Repeat("`", backticks)
		inner := literal
		if pad {
			inner = " " + literal + " "
		}

		protected := fmt.Sprintf("System SHALL render %s%s%s verbatim.", delim, inner, delim)
		unprotected := fmt.Sprintf("System SHALL render %s verbatim.", literal)

		protRep := LintFileEARS(File{Path: earsTestPath, Body: replaceOnce(earsBaseDoc, earsBaseSentence, protected)})
		if !protRep.OK || protRep.Errors != 0 {
			rt.Fatalf("code span %q should protect literal, got %+v", protected, protRep)
		}

		bareRep := LintFileEARS(File{Path: earsTestPath, Body: replaceOnce(earsBaseDoc, earsBaseSentence, unprotected)})
		if bareRep.OK || bareRep.Errors == 0 {
			rt.Fatalf("unprotected literal %q should fail EARS lint, got %+v", unprotected, bareRep)
		}
	})
	if checked == 0 {
		t.Fatal("expected rapid property check to execute at least one iteration")
	}
}

func TestPropertyEARSMeasurableBoundInInlineCodeVisible(t *testing.T) {
	checked := 0
	rapid.Check(t, func(rt *rapid.T) {
		checked++
		val := rapid.IntRange(1, 5000).Draw(rt, "val")
		unit := rapid.SampledFrom([]string{"ms", "s", "seconds", "мс", "MB", "rps", "%"}).Draw(rt, "unit")
		withCmp := rapid.Bool().Draw(rt, "withCmp")
		backticks := rapid.IntRange(1, 4).Draw(rt, "backticks")
		vague := rapid.SampledFrom([]string{"respond fast", "respond quickly"}).Draw(rt, "vague")

		bound := fmt.Sprintf("%d%s", val, unit)
		if unit == "seconds" || unit == "мс" || unit == "MB" || unit == "rps" {
			bound = fmt.Sprintf("%d %s", val, unit)
		}
		if withCmp {
			bound = "<= " + bound
		}

		delim := strings.Repeat("`", backticks)
		bareSentence := fmt.Sprintf("System SHALL %s within %s.", vague, bound)
		codeSentence := fmt.Sprintf("System SHALL %s within %s%s%s.", vague, delim, bound, delim)
		unboundedSentence := fmt.Sprintf("System SHALL %s.", vague)

		bareRep := LintFileEARS(File{Path: earsTestPath, Body: replaceOnce(earsBaseDoc, earsBaseSentence, bareSentence)})
		codeRep := LintFileEARS(File{Path: earsTestPath, Body: replaceOnce(earsBaseDoc, earsBaseSentence, codeSentence)})
		unboundedRep := LintFileEARS(File{Path: earsTestPath, Body: replaceOnce(earsBaseDoc, earsBaseSentence, unboundedSentence)})

		if !bareRep.OK || bareRep.Errors != 0 {
			rt.Fatalf("bare bound %q failed: %+v", bareSentence, bareRep)
		}
		if !codeRep.OK || codeRep.Errors != 0 {
			rt.Fatalf("code-span bound %q failed: %+v", codeSentence, codeRep)
		}
		if unboundedRep.OK || unboundedRep.Errors == 0 {
			rt.Fatalf("unbounded formulation %q unexpectedly passed: %+v", unboundedSentence, unboundedRep)
		}
	})
	if checked == 0 {
		t.Fatal("expected rapid property check to execute at least one iteration")
	}
}
