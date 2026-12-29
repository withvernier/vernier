package traceimport

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vernier/plugins/trace-import/internal/gitcmd"
	"vernier/plugins/trace-import/internal/projectid"
)

func traceImportGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	if _, err := gitcmd.DirRaw(t.Context(), dir, args...); err != nil {
		t.Fatalf("fixture git %s: %v", args[0], err)
	}
}

func traceImportFixtureScope(t *testing.T) (traceImportScope, string, string) {
	t.Helper()
	base := t.TempDir()
	checkout := filepath.Join(base, "checkout")
	traceImportGit(t, base, "init", "--template=", checkout)
	scope, err := newTraceImportScope(t.Context(), checkout)
	if err != nil {
		t.Fatal(err)
	}
	return scope, checkout, base
}

func traceImportFixtureFile(t *testing.T, dir, name string, owners []string, payload string) string {
	t.Helper()
	metadata, err := json.Marshal(owners)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, append(metadata, ("\n"+payload)...), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func readTraceImportFixtureOwners(r io.Reader) ([]string, error) {
	line, err := bufio.NewReader(r).ReadBytes('\n')
	if err != nil {
		return nil, err
	}
	var owners []string
	err = json.Unmarshal(line, &owners)
	return owners, err
}

func TestTraceImportScopeGatesFilePayload(t *testing.T) {
	scope, checkout, base := traceImportFixtureScope(t)
	traceImportGit(t, checkout, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
		"commit", "--allow-empty", "-m", "fixture")
	linked := filepath.Join(base, "linked")
	traceImportGit(t, checkout, "worktree", "add", "--detach", linked)
	sibling := filepath.Join(base, "checkout-sibling")
	nested := filepath.Join(checkout, "nested")
	for _, repo := range []string{sibling, nested} {
		traceImportGit(t, base, "init", "--template=", repo)
	}
	clone := filepath.Join(base, "clone")
	const origin = "https://example.invalid/team/project.git"
	traceImportGit(t, checkout, "remote", "add", "origin", origin)
	git := gitcmd.Repo{Path: base}
	cmd := git.IsolatedCommand(t.Context(), "clone", "--local", "--quiet", checkout, clone)
	cmd.Env = append(cmd.Env, "GIT_ALLOW_PROTOCOL=file")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture git clone: %v: %s", err, out)
	}
	traceImportGit(t, clone, "remote", "set-url", "origin", origin)
	logs := filepath.Join(base, "logs")
	outside := filepath.Join(base, "logs-extra")
	for _, dir := range []string{logs, outside} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	const payload = "fixture payload"
	traceImportFixtureFile(t, outside, "outside.jsonl", []string{checkout}, payload)
	for name, target := range map[string]string{
		"escape":    "../logs-extra/outside.jsonl",
		"directory": "../logs-extra",
		"alias":     "checkout.jsonl",
	} {
		if err := os.Symlink(filepath.FromSlash(target), filepath.Join(logs, name)); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		name, file string
		owners     []string
		want       error
	}{
		{"checkout", "checkout.jsonl", []string{checkout}, nil},
		{"linked", "linked.jsonl", []string{linked}, nil},
		{"checkout and linked claims", "both.jsonl", []string{checkout, linked}, nil},
		{"confined alias", "alias", nil, nil},
		{"sibling", "sibling.jsonl", []string{sibling}, traceImportRepositoryMismatch},
		{"nested", "nested.jsonl", []string{nested}, traceImportRepositoryMismatch},
		{"same-origin clone", "clone.jsonl", []string{clone}, traceImportRepositoryMismatch},
		{"symlink escape", "escape", nil, traceImportSourceUnavailable},
		{"parent symlink escape", "directory/outside.jsonl", nil, traceImportSourceUnavailable},
		{"relative escape", "../logs-extra/outside.jsonl", nil, traceImportSourceUnavailable},
		{"absolute source path", filepath.Join(outside, "outside.jsonl"), nil, traceImportSourceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.owners != nil {
				traceImportFixtureFile(t, logs, tc.file, tc.owners, payload)
			}
			metadataReads, payloadReads := 0, 0
			err := scope.withFilePayload(t.Context(), logs, tc.file, func(r io.Reader) ([]string, error) {
				metadataReads++
				return readTraceImportFixtureOwners(r)
			}, func(f *os.File) error {
				payloadReads++
				raw, err := io.ReadAll(f)
				if err != nil || !strings.HasSuffix(string(raw), "\n"+payload) {
					t.Fatal("admitted file did not contain the fixture payload")
				}
				return nil
			})
			if err != tc.want {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if (tc.want == traceImportSourceUnavailable && metadataReads != 0) ||
				(tc.want != traceImportSourceUnavailable && metadataReads != 1) ||
				(tc.want == nil && payloadReads != 1) || (tc.want != nil && payloadReads != 0) {
				t.Fatalf("metadata reads = %d, payload reads = %d", metadataReads, payloadReads)
			}
		})
	}
}

func TestTraceImportScopeRejectsInvalidOwnershipWithRedactedDiagnostics(t *testing.T) {
	scope, checkout, base := traceImportFixtureScope(t)
	const secret = "fixture-secret-credential"
	foreign := filepath.Join(checkout, secret)
	traceImportGit(t, checkout, "init", "--template=", foreign)
	for _, tc := range []struct {
		name   string
		owners []string
		raw    string
		want   traceImportSkip
	}{
		{name: "missing", want: traceImportOwnershipMissing},
		{name: "conflicting", owners: []string{checkout, foreign}, want: traceImportOwnershipConflict},
		{name: "conflicting reversed", owners: []string{foreign, checkout}, want: traceImportOwnershipConflict},
		{name: "malformed JSON", raw: "[\"" + secret + "\n", want: traceImportOwnershipMalformed},
		{name: "relative path", owners: []string{secret}, want: traceImportOwnershipMalformed},
		{name: "remote URI", owners: []string{"ssh://host/" + secret}, want: traceImportOwnershipMalformed},
		{name: "unresolved", owners: []string{filepath.Join(base, secret)}, want: traceImportOwnershipMalformed},
		{name: "oversized path", owners: []string{"/" + secret + strings.Repeat("x", maxTraceImportOwnerPath)}, want: traceImportOwnershipOversized},
		{name: "oversized claim count", owners: make([]string, maxTraceImportOwnerPaths+1), want: traceImportOwnershipOversized},
		{name: "oversized record", raw: strings.Repeat(" ", maxTraceImportMetadataBytes) + secret, want: traceImportOwnershipOversized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const name = "session.jsonl"
			if tc.raw != "" {
				if err := os.WriteFile(filepath.Join(base, name), []byte(tc.raw), 0600); err != nil {
					t.Fatal(err)
				}
			} else {
				traceImportFixtureFile(t, base, name, tc.owners, secret)
			}
			err := scope.withFilePayload(t.Context(), base, name, readTraceImportFixtureOwners, func(*os.File) error {
				t.Fatal("invalid ownership reached the payload opener")
				return nil
			})
			if err != tc.want {
				t.Fatalf("got %v, want redacted diagnostic %v", err, tc.want)
			}
		})
	}

	err := scope.withFilePayload(t.Context(), base, "session.jsonl", func(io.Reader) ([]string, error) {
		return nil, fmt.Errorf("%s: %w", secret, traceImportOwnershipConflict)
	}, func(*os.File) error {
		t.Fatal("metadata error reached the payload opener")
		return nil
	})
	if err != traceImportOwnershipConflict {
		t.Fatalf("got %v, want redacted conflict diagnostic", err)
	}
}

func TestTraceImportScopeRequiresExactCommonDirectory(t *testing.T) {
	scope, checkout, base := traceImportFixtureScope(t)
	other := filepath.Join(base, "separate")
	traceImportGit(t, base, "init", "--template=", "--separate-git-dir", checkout, other)
	if root, ok := projectid.Resolve(other); !ok || root != scope.repo.projectRoot {
		t.Fatal("fixture must share the projectid lookup root")
	}
	err := scope.readPayload(t.Context(), []string{other}, func() error {
		t.Fatal("a different common directory reached the payload query")
		return nil
	})
	if err != traceImportRepositoryMismatch {
		t.Fatalf("got %v, want %v", err, traceImportRepositoryMismatch)
	}
}

func TestTraceImportScopePinsAdmittedFile(t *testing.T) {
	scope, checkout, base := traceImportFixtureScope(t)
	const name = "session.jsonl"
	path := traceImportFixtureFile(t, base, name, []string{checkout}, "admitted payload")
	err := scope.withFilePayload(t.Context(), base, name, func(r io.Reader) ([]string, error) {
		owners, err := readTraceImportFixtureOwners(r)
		if err != nil {
			return nil, err
		}
		if err := os.Rename(path, path+".old"); err != nil {
			t.Fatal(err)
		}
		traceImportFixtureFile(t, base, name, nil, "replacement payload")
		return owners, nil
	}, func(f *os.File) error {
		raw, err := io.ReadAll(f)
		if err != nil || !strings.HasSuffix(string(raw), "\nadmitted payload") {
			t.Fatal("payload reader did not receive the file used for ownership metadata")
		}
		return errors.New("fixture-sensitive-payload-error")
	})
	if err != traceImportPayloadUnavailable {
		t.Fatalf("got %v, want redacted payload diagnostic", err)
	}
}
