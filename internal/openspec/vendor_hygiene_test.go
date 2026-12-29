package openspec

import (
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestCheckDeskVendorHygienePathFiltering(t *testing.T) {
	cases := []struct {
		path    string
		checked bool
		strict  bool
	}{
		{"internal/desk/api.go", true, false},
		{"internal/desk/runtime/chat_decide.go", true, false},
		{"internal/desk/plugindesk/api.go", true, true},
		{"internal/desk/plugindesk/chat_bridge.go", true, true},
		{"internal/desk/plugindesk/telegram_bridge_test.go", false, false},
		{"internal/desk/api_test.go", false, false},
		{"internal/desk/dbgen/models.go", false, false},
		{"internal/desk/desktest/helpers.go", false, false},
		{"internal/desk/testdata/sample.go", false, false},
		{"internal/desk/ui/embed.go", false, false},
		{"plugins/telegram/inbound.go", false, false},
		{"plugins/github/client.go", false, false},
		{"internal/jira/client.go", false, false},
	}
	for _, tc := range cases {
		if got := IsDeskVendorHygieneCheckedPath(tc.path); got != tc.checked {
			t.Errorf("IsDeskVendorHygieneCheckedPath(%q) = %v, want %v", tc.path, got, tc.checked)
		}
		if got := IsDeskVendorStrictPath(tc.path); got != tc.strict {
			t.Errorf("IsDeskVendorStrictPath(%q) = %v, want %v", tc.path, got, tc.strict)
		}
	}
}

func TestCheckDeskVendorHygieneStrictPlugindeskAndImports(t *testing.T) {
	cleanFS := fstest.MapFS{
		"internal/desk/plugindesk/clean.go": {Data: []byte(`package plugindesk
import "github.com/google/uuid"
func NewID() string { return uuid.NewString() }
`)},
		"internal/desk/plugindesk/telegram_test.go": {Data: []byte(`package plugindesk
const testTelegramID = "vrn-plugin-telegram"
`)},
		"plugins/telegram/main.go": {Data: []byte(`package main
const telegramToken = "bot"
`)},
		"internal/desk/dbgen/telegram.go": {Data: []byte(`package dbgen
type TelegramBridgeState struct{}
`)},
		"internal/desk/desktest/jira.go": {Data: []byte(`package desktest
type JiraStub struct{}
`)},
	}
	report, err := CheckDeskVendorHygieneFS(cleanFS)
	if err != nil {
		t.Fatalf("CheckDeskVendorHygieneFS(clean): %v", err)
	}
	if !report.OK || len(report.Violations) != 0 || report.FilesChecked != 1 {
		t.Fatalf("clean report = %+v, want OK=true, FilesChecked=1, 0 violations", report)
	}

	dirtyFS := fstest.MapFS{
		"internal/desk/plugindesk/bad.go": {Data: []byte(`package plugindesk
import "github.com/google/uuid"
func NewSlackClient() string { return uuid.NewString() + "discord" }
`)},
	}
	dirty, err := CheckDeskVendorHygieneFS(dirtyFS)
	if err != nil {
		t.Fatalf("CheckDeskVendorHygieneFS(dirty): %v", err)
	}
	if dirty.OK || len(dirty.Violations) != 2 {
		t.Fatalf("dirty report = %+v, want OK=false with 2 violations (slack ident + discord string)", dirty)
	}
	if dirty.Remediation == nil || dirty.Remediation.RuleID != RuleDeskVendorHygiene {
		t.Fatalf("expected remediation with rule %s, got %+v", RuleDeskVendorHygiene, dirty.Remediation)
	}
	for _, v := range dirty.Violations {
		if !v.Strict {
			t.Fatalf("expected strict=true for plugindesk violation: %+v", v)
		}
		if v.Vendor == "github" {
			t.Fatalf("Go import path github.com/... must not trigger violation: %+v", v)
		}
	}
}

func TestCheckDeskVendorHygieneBrownfieldRatchet(t *testing.T) {
	baseFS := fstest.MapFS{
		"internal/desk/auth/oauth.go": {Data: []byte(`package auth
const providerGitHub = "github"
`)},
		"internal/desk/plugindesk/bad.go": {Data: []byte(`package plugindesk
const legacyTelegram = "telegram"
`)},
	}
	// 1. Existing internal/desk/ mention passes brownfield ratchet, while plugindesk/ strict mention ALWAYS fails even if present in base.
	headWithStrict := fstest.MapFS{
		"internal/desk/auth/oauth.go":     baseFS["internal/desk/auth/oauth.go"],
		"internal/desk/plugindesk/bad.go": baseFS["internal/desk/plugindesk/bad.go"],
	}
	resStrict, err := CompareDeskVendorHygieneFS(baseFS, headWithStrict)
	if err != nil {
		t.Fatalf("CompareDeskVendorHygieneFS(strict): %v", err)
	}
	if resStrict.OK || len(resStrict.Violations) != 2 || len(resStrict.BaselineViolations) != 2 {
		t.Fatalf("strict compare = %+v, want OK=false, 2 strict violations, 2 baseline mentions", resStrict)
	}
	for _, v := range resStrict.Violations {
		if v.Status != "strict" || !v.Strict {
			t.Fatalf("expected strict status for plugindesk violation: %+v", v)
		}
	}

	// 2. Removing plugindesk violation makes ratchet pass when internal/desk/ has only pre-existing mentions.
	headClean := fstest.MapFS{
		"internal/desk/auth/oauth.go": {Data: []byte(`package auth
// shifted line comment
const providerGitHub = "github"
`)},
		"internal/desk/plugindesk/clean.go": {Data: []byte(`package plugindesk
const bridgeKind = "chat"
`)},
	}
	resClean, err := CompareDeskVendorHygieneFS(baseFS, headClean)
	if err != nil {
		t.Fatalf("CompareDeskVendorHygieneFS(clean): %v", err)
	}
	if !resClean.OK || len(resClean.Violations) != 0 || resClean.BaselineCount != 2 {
		t.Fatalf("clean ratchet = %+v, want OK=true, 0 violations, 2 baseline", resClean)
	}

	// 3. Introducing a new vendor mention (confluence/jira) in internal/desk/ fails brownfield ratchet.
	headNewVendor := fstest.MapFS{
		"internal/desk/auth/oauth.go": baseFS["internal/desk/auth/oauth.go"],
		"internal/desk/new.go": {Data: []byte(`package desk
func syncConfluence() string { return "jira" }
`)},
	}
	resNew, err := CompareDeskVendorHygieneFS(baseFS, headNewVendor)
	if err != nil {
		t.Fatalf("CompareDeskVendorHygieneFS(new): %v", err)
	}
	if resNew.OK || resNew.NewCount != 2 || resNew.BaselineCount != 2 {
		t.Fatalf("new vendor ratchet = %+v, want OK=false, NewCount=2, BaselineCount=2", resNew)
	}
	formatted := strings.Join(FormatDeskVendorViolations(resNew.Violations), "\n")
	if !strings.Contains(formatted, "confluence") || !strings.Contains(formatted, "jira") {
		t.Fatalf("unexpected formatted violations:\n%s", formatted)
	}
}

func TestCheckDeskVendorHygieneRealPlugindeskZeroViolations(t *testing.T) {
	repoRoot := filepath.Join("..", "..")
	report, err := CheckDeskVendorHygiene(repoRoot)
	if err != nil {
		t.Fatalf("CheckDeskVendorHygiene(%s): %v", repoRoot, err)
	}
	if report.FilesChecked == 0 {
		t.Fatal("expected FilesChecked > 0 on repository internal/desk/")
	}
	var strictViolations []DeskVendorViolation
	for _, v := range report.Violations {
		if v.Strict || IsDeskVendorStrictPath(v.File) {
			strictViolations = append(strictViolations, v)
		}
	}
	if len(strictViolations) > 0 {
		t.Fatalf("internal/desk/plugindesk/ must have 0 vendor mentions, found %d:\n%s",
			len(strictViolations), strings.Join(FormatDeskVendorViolations(strictViolations), "\n"))
	}
}
