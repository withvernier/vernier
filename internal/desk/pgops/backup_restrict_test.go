package pgops

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidateBackupDumpSQL_AllowsLegitimateDumps(t *testing.T) {
	cases := []struct {
		name string
		dump string
	}{
		{
			name: "matched_restrict_with_copy_and_quotes",
			dump: strings.Join([]string{
				"-- PostgreSQL database dump",
				`\restrict AbCdEf0123456789_-`,
				"SET standard_conforming_strings = on;",
				"CREATE SCHEMA ctx_next;",
				"CREATE FUNCTION ctx_next.f() RETURNS text LANGUAGE sql AS $$ SELECT '\\! not a cmd'; $$;",
				"CREATE FUNCTION ctx_next.g() RETURNS text LANGUAGE sql AS $body$",
				`\unrestrict fake_inside_dollar`,
				"SELECT E'escaped \\' quote \\! inside';",
				"$body$;",
				"/* outer /* \\! nested comment */ still comment */",
				"COPY ctx_next.task (id, program, to_col, body) FROM stdin;",
				"1\t\\N\t\\\\! touch /tmp/x\t\\unrestrict fake",
				`\! literal copy data`,
				`\.`,
				`\unrestrict AbCdEf0123456789_-`,
				"-- trailing comment",
			}, "\n") + "\n",
		},
		{
			name: "legacy_dump_without_restrict",
			dump: "CREATE SCHEMA ctx_next;\nCOPY ctx_next.task FROM stdin;\nctx_next.gin_trgm_ops\n\\.\n",
		},
		{
			name: "sql_after_unrestrict_without_metacommands",
			dump: "\\restrict key123\nCREATE SCHEMA ctx_next;\n\\unrestrict key123\nSELECT 1/0;\n",
		},
		{
			name: "crlf_line_endings",
			dump: "\\restrict key123\r\nCOPY ctx_next.task FROM stdin;\r\n1\tval\r\n\\.\r\n\\unrestrict key123\r\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateBackupDumpSQL([]byte(tc.dump)); err != nil {
				t.Fatalf("ValidateBackupDumpSQL rejected valid dump: %v", err)
			}
			for _, chunkSize := range []int{1, 3, 17} {
				s := newDumpSafetyScanner(nil)
				data := []byte(tc.dump)
				for off := 0; off < len(data); off += chunkSize {
					end := min(off+chunkSize, len(data))
					if _, err := s.Write(data[off:end]); err != nil {
						t.Fatalf("chunked Write(%d): %v", chunkSize, err)
					}
				}
				if err := s.Finish(); err != nil {
					t.Fatalf("chunked Finish(%d) rejected valid dump: %v", chunkSize, err)
				}
			}
		})
	}
}

func TestValidateBackupDumpSQL_RejectsUnsafeMetaCommandsAndCopy(t *testing.T) {
	cases := []struct {
		name string
		dump string
	}{
		{name: "shell_bang", dump: "-- dump\n\\! touch /tmp/pwn\nSELECT 1;\n"},
		{name: "indented_shell_bang", dump: "   \\! touch /tmp/pwn\n"},
		{name: "shell_bang_inside_client_restrict", dump: "\\restrict abc\n\\! touch /tmp/pwn\n\\unrestrict abc\n"},
		{name: "midline_after_semicolon", dump: "SELECT 1; \\! touch /tmp/pwn\n"},
		{name: "midline_g_pipe", dump: "SELECT 1 \\g | sh\n"},
		{name: "copy_meta_program", dump: "\\copy ctx_next.task FROM PROGRAM 'id'\n"},
		{name: "include_i", dump: "\\i /etc/passwd\n"},
		{name: "include_ir", dump: "\\ir /etc/passwd\n"},
		{name: "output_pipe", dump: "\\o | sh\n"},
		{name: "write_w", dump: "\\w /tmp/out\n"},
		{name: "history_s", dump: "\\s /tmp/hist\n"},
		{name: "setenv", dump: "\\setenv PGOPTIONS foo\n"},
		{name: "connect_meta", dump: "\\connect postgres\n"},
		{name: "unmanaged_unrestrict", dump: "\\unrestrict somekey\nSELECT 1;\n"},
		{name: "mismatched_unrestrict", dump: "\\restrict keyA\nSELECT 1;\n\\unrestrict keyB\n"},
		{name: "unclosed_restrict", dump: "\\restrict keyA\nSELECT 1;\n"},
		{name: "duplicate_restrict", dump: "\\restrict keyA\n\\unrestrict keyA\n\\restrict keyB\n\\unrestrict keyB\n"},
		{name: "smuggled_command_on_restrict_line", dump: "\\restrict keyA \\! id\n\\unrestrict keyA\n"},
		{name: "smuggled_backslash_in_restrict_key", dump: "\\restrict keyA\\\\!id\n"},
		{name: "fake_copy_in_string_then_bang", dump: "SELECT '\nCOPY ctx_next.task FROM stdin;\n';\n\\! touch /tmp/pwn\n\\.\n"},
		{name: "sql_copy_from_program", dump: "COPY ctx_next.task FROM PROGRAM 'touch /tmp/pwn';\n"},
		{name: "sql_copy_to_program", dump: "COPY (SELECT 1) TO PROGRAM 'id';\n"},
		{name: "sql_copy_from_file", dump: "COPY ctx_next.task FROM '/etc/passwd';\n"},
		{name: "copy_stdin_trailing_bang", dump: "COPY ctx_next.task FROM stdin; \\! id\n\\.\n"},
		{name: "disable_standard_conforming_strings", dump: "SET standard_conforming_strings = off;\nSELECT 1;\n"},
		{name: "nul_byte", dump: "SELECT 1;\x00\n"},
		{name: "unclosed_copy", dump: "COPY ctx_next.task FROM stdin;\n1\trow\n"},
		{name: "unclosed_quote", dump: "SELECT 'unterminated\n"},
		{name: "unclosed_block_comment", dump: "/* unterminated\n"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateBackupDumpSQL([]byte(tc.dump)); err == nil {
				t.Fatalf("ValidateBackupDumpSQL accepted unsafe dump %q", tc.name)
			}
		})
	}
}

func TestBuildRestrictedRestoreScript_WrapsWithRandomServerRestrict(t *testing.T) {
	input := strings.Join([]string{
		"-- dump",
		`\restrict ClientKey123`,
		"CREATE SCHEMA ctx_next;",
		"",
		"CREATE INDEX idx_search_chunks_trgm ON ctx_next.search_chunks USING gin (body);",
		"COPY ctx_next.task FROM stdin;",
		"1\trow",
		`\.`,
		`\unrestrict ClientKey123`,
		"",
	}, "\n")

	s1, err := buildRestrictedRestoreScript([]byte(input), "CREATE EXTENSION IF NOT EXISTS pg_trgm")
	if err != nil {
		t.Fatalf("buildRestrictedRestoreScript(1): %v", err)
	}
	s2, err := buildRestrictedRestoreScript([]byte(input), "CREATE EXTENSION IF NOT EXISTS pg_trgm")
	if err != nil {
		t.Fatalf("buildRestrictedRestoreScript(2): %v", err)
	}

	text1 := s1.String()
	lines := strings.Split(strings.TrimSuffix(text1, "\n"), "\n")
	if len(lines) < 4 {
		t.Fatalf("unexpected script: %q", text1)
	}
	if !strings.HasPrefix(lines[0], `\restrict `) {
		t.Fatalf("script must start with server \\restrict, got %q", lines[0])
	}
	key1 := strings.TrimPrefix(lines[0], `\restrict `)
	if len(key1) != 64 || !isValidRestrictKey(key1) {
		t.Fatalf("unexpected server restrict key %q", key1)
	}
	if lines[len(lines)-1] != `\unrestrict `+key1 {
		t.Fatalf("script must end with matching server \\unrestrict, got %q", lines[len(lines)-1])
	}
	if strings.Contains(text1, "ClientKey123") {
		t.Fatalf("client restrict key was not stripped from script")
	}
	if !strings.Contains(text1, "CREATE EXTENSION IF NOT EXISTS pg_trgm;") {
		t.Fatalf("extension SQL not injected into script")
	}
	key2 := strings.TrimPrefix(strings.SplitN(s2.String(), "\n", 2)[0], `\restrict `)
	if key1 == key2 {
		t.Fatalf("expected distinct random server restrict keys per restore")
	}
}

func TestResolveRestrictedPGRestoreClient_RequiresRestrictSupport(t *testing.T) {
	primary := makeFakePGBinDir(t, t.TempDir(), "17.12")
	makeFakePGTool(t, primary, "psql", "17.5")
	modern := t.TempDir()
	makeFakePGTool(t, modern, "psql", "17.6")
	t.Setenv("PATH", modern)

	got, err := resolveRestrictedPGRestoreClient(t.Context(), primary)
	if err != nil || got != modern {
		t.Fatalf("resolveRestrictedPGRestoreClient = (%q, %v), want %q (must skip psql 17.5 without \\restrict)", got, err, modern)
	}

	// Server version with no compatible local psql must fail closed with \restrict requirement.
	isolated := makeFakePGBinDir(t, t.TempDir(), "99.0")
	makeFakePGTool(t, isolated, "psql", "17.5")
	t.Setenv("PATH", "")
	if _, err := resolveRestrictedPGRestoreClient(t.Context(), isolated); err == nil || !strings.Contains(err.Error(), `\restrict`) {
		t.Fatalf("expected error requiring psql \\restrict support, got %v", err)
	}
}

func TestVerifyArchiveAndDirRejectUnsafeDumpAndPrioritizeSHA256(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	unsafeDump := []byte("-- malicious\n\\! touch /tmp/should-not-run\nCREATE SCHEMA ctx_next;\n")

	archivePath := filepath.Join(dir, "unsafe.vrnbak")
	makeValidArchiveFixture(t, archivePath, now, "proj", unsafeDump)
	if _, err := BackupVerifyArchive(t.Context(), archivePath); err == nil || !strings.Contains(err.Error(), "мета-команду") {
		t.Fatalf("expected unsafe meta-command rejection for archive, got %v", err)
	}

	dirBackup := filepath.Join(dir, "unsafe-dir")
	makeValidDirFixture(t, dirBackup, now, unsafeDump)
	if _, err := BackupVerify(t.Context(), dirBackup); err == nil || !strings.Contains(err.Error(), "мета-команду") {
		t.Fatalf("expected unsafe meta-command rejection for dir backup, got %v", err)
	}

	// Corrupt SHA-256 on an archive must still report SHA-256 mismatch first.
	corruptArchive := filepath.Join(dir, "corrupt-sha.vrnbak")
	m := makeValidArchiveFixture(t, corruptArchive, now, "proj", unsafeDump)
	m.SHA256 = strings.Repeat("0", 64)
	rawManifest, err := marshalBackupManifest(m)
	if err != nil {
		t.Fatal(err)
	}
	writeCustomTarGz(t, corruptArchive, []testTarEntry{
		{name: BackupManifestFile, body: rawManifest},
		{name: BackupDumpFile, body: unsafeDump},
	})
	if _, err := BackupVerifyArchive(t.Context(), corruptArchive); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected SHA-256 error before SQL safety error, got %v", err)
	}

	if err := os.WriteFile(filepath.Join(dirBackup, BackupDumpFile), append(bytes.Clone(unsafeDump), 'x'), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := BackupVerify(t.Context(), dirBackup); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected dir SHA-256 error before SQL safety error, got %v", err)
	}
}
