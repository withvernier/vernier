package pgops

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type testTarEntry struct {
	name     string
	typeflag byte
	linkname string
	body     []byte
}

func writeCustomTarGz(t *testing.T, path string, entries []testTarEntry) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	now := time.Now().UTC()
	for _, e := range entries {
		tf := e.typeflag
		if tf == 0 {
			tf = tar.TypeReg
		}
		hdr := &tar.Header{
			Name:     e.name,
			Mode:     0600,
			Size:     int64(len(e.body)),
			ModTime:  now,
			Typeflag: tf,
			Linkname: e.linkname,
		}
		if tf != tar.TypeReg {
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("WriteHeader(%q): %v", e.name, err)
		}
		if tf == tar.TypeReg && len(e.body) > 0 {
			if _, err := tw.Write(e.body); err != nil {
				t.Fatalf("Write(%q): %v", e.name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
		t.Fatalf("write archive: %v", err)
	}
}

func makeValidArchiveFixture(t *testing.T, path string, createdAt time.Time, project string, dumpBody []byte) BackupManifest {
	t.Helper()
	sum := sha256.Sum256(dumpBody)
	m := BackupManifest{
		Version:       BackupManifestVersion,
		CreatedAt:     createdAt.UTC().Format(time.RFC3339Nano),
		SchemaVersion: SupportedSchemaVersion,
		DumpFile:      BackupDumpFile,
		SHA256:        hex.EncodeToString(sum[:]),
		SizeBytes:     int64(len(dumpBody)),
		SanitizedDSN:  "host=/tmp/pg user=ctx_local dbname=postgres",
		Project:       project,
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	writeCustomTarGz(t, path, []testTarEntry{
		{name: BackupManifestFile, body: raw},
		{name: BackupDumpFile, body: dumpBody},
	})
	return m
}

func makeValidDirFixture(t *testing.T, dir string, createdAt time.Time, dumpBody []byte) BackupManifest {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, BackupDumpFile), dumpBody, 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(dumpBody)
	m := BackupManifest{
		Version:       BackupManifestVersion,
		CreatedAt:     createdAt.UTC().Format(time.RFC3339Nano),
		SchemaVersion: SupportedSchemaVersion,
		DumpFile:      BackupDumpFile,
		SHA256:        hex.EncodeToString(sum[:]),
		SizeBytes:     int64(len(dumpBody)),
		SanitizedDSN:  "host=/tmp/pg user=ctx_local dbname=postgres",
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, BackupManifestFile), raw, 0600); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestBackupArchiveRoundTripAndExtract(t *testing.T) {
	dir := t.TempDir()
	dumpSQL := []byte("-- Vernier dump\nCREATE SCHEMA ctx_next;\nSELECT 1;\n")
	dumpPath := filepath.Join(dir, "raw.sql")
	if err := os.WriteFile(dumpPath, dumpSQL, 0600); err != nil {
		t.Fatal(err)
	}
	digest, size, err := hashFileSHA256(dumpPath)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	manifest := buildBackupManifest("/tmp/vrn", "postgres://u:secret@localhost/db", SupportedSchemaVersion, "proj-alpha", digest, size, now)
	manifestRaw, err := marshalBackupManifest(manifest)
	if err != nil {
		t.Fatal(err)
	}

	archivePath := filepath.Join(dir, "snapshot.vrnbak")
	if err := writeBackupArchiveAtomic(archivePath, manifestRaw, dumpPath, size, now); err != nil {
		t.Fatalf("writeBackupArchiveAtomic: %v", err)
	}
	info, err := os.Stat(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("archive perm = %o, want 0600", info.Mode().Perm())
	}

	gotManifest, err := BackupVerify(t.Context(), archivePath)
	if err != nil {
		t.Fatalf("BackupVerify archive: %v", err)
	}
	if gotManifest.SHA256 != digest || gotManifest.Project != "proj-alpha" || gotManifest.SizeBytes != size {
		t.Fatalf("unexpected verified manifest: %+v", gotManifest)
	}
	if strings.Contains(gotManifest.SanitizedDSN, "secret") {
		t.Fatalf("manifest leaked secret: %s", gotManifest.SanitizedDSN)
	}

	extractedManifest, extractedDump, err := ExtractVerifiedArchiveDump(t.Context(), archivePath)
	if err != nil {
		t.Fatalf("ExtractVerifiedArchiveDump: %v", err)
	}
	if extractedManifest.SHA256 != digest || !bytes.Equal(extractedDump, dumpSQL) {
		t.Fatalf("extracted dump mismatch")
	}

	// Verify reverse entry order (dump.sql before manifest.json) and .tgz extension are accepted.
	revPath := filepath.Join(dir, "reverse.tgz")
	writeCustomTarGz(t, revPath, []testTarEntry{
		{name: BackupDumpFile, body: dumpSQL},
		{name: BackupManifestFile, body: manifestRaw},
	})
	if _, err := BackupVerifyArchive(t.Context(), revPath); err != nil {
		t.Fatalf("reverse order .tgz rejected: %v", err)
	}
}

func TestBackupArchiveSecurityRejections(t *testing.T) {
	dir := t.TempDir()
	dumpSQL := []byte("CREATE SCHEMA ctx_next;\n")
	sum := sha256.Sum256(dumpSQL)
	validSHA := hex.EncodeToString(sum[:])
	baseManifest := BackupManifest{
		Version:       BackupManifestVersion,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339Nano),
		SchemaVersion: SupportedSchemaVersion,
		DumpFile:      BackupDumpFile,
		SHA256:        validSHA,
		SizeBytes:     int64(len(dumpSQL)),
		SanitizedDSN:  "host=/tmp/pg user=ctx_local",
	}
	validManifestRaw, _ := json.Marshal(baseManifest)

	t.Run("broken_sha256", func(t *testing.T) {
		p := filepath.Join(dir, "bad-sha.vrnbak")
		badDump := []byte("CREATE SCHEMA ctx_next; -- tampered\n")
		m := baseManifest
		m.SizeBytes = int64(len(badDump))
		mRaw, _ := json.Marshal(m)
		writeCustomTarGz(t, p, []testTarEntry{
			{name: BackupManifestFile, body: mRaw},
			{name: BackupDumpFile, body: badDump},
		})
		if _, err := BackupVerifyArchive(t.Context(), p); err == nil || !strings.Contains(err.Error(), "SHA-256") {
			t.Fatalf("expected SHA-256 error, got %v", err)
		}
	})

	t.Run("tar_slip_traversal", func(t *testing.T) {
		for _, badName := range []string{"../evil", "/etc/passwd", "sub/dump.sql", `sub\dump.sql`} {
			p := filepath.Join(dir, "slip.vrnbak")
			writeCustomTarGz(t, p, []testTarEntry{
				{name: BackupManifestFile, body: validManifestRaw},
				{name: badName, body: dumpSQL},
			})
			if _, err := BackupVerifyArchive(t.Context(), p); err == nil {
				t.Fatalf("expected tar-slip %q to be rejected", badName)
			}
		}
	})

	t.Run("symlink_hardlink_dir_rejected", func(t *testing.T) {
		cases := []testTarEntry{
			{name: BackupDumpFile, typeflag: tar.TypeSymlink, linkname: "/etc/passwd"},
			{name: BackupDumpFile, typeflag: tar.TypeLink, linkname: BackupManifestFile},
			{name: "subdir", typeflag: tar.TypeDir},
		}
		for _, badEntry := range cases {
			p := filepath.Join(dir, "nonreg.vrnbak")
			writeCustomTarGz(t, p, []testTarEntry{
				{name: BackupManifestFile, body: validManifestRaw},
				badEntry,
			})
			if _, err := BackupVerifyArchive(t.Context(), p); err == nil {
				t.Fatalf("expected non-regular entry %+v to be rejected", badEntry)
			}
		}
	})

	t.Run("extra_file_and_duplicate_rejected", func(t *testing.T) {
		pExtra := filepath.Join(dir, "extra.vrnbak")
		writeCustomTarGz(t, pExtra, []testTarEntry{
			{name: BackupManifestFile, body: validManifestRaw},
			{name: BackupDumpFile, body: dumpSQL},
			{name: "extra.txt", body: []byte("sneaky")},
		})
		if _, err := BackupVerifyArchive(t.Context(), pExtra); err == nil {
			t.Fatal("expected extra file in archive to be rejected")
		}

		pDup := filepath.Join(dir, "dup.vrnbak")
		writeCustomTarGz(t, pDup, []testTarEntry{
			{name: BackupManifestFile, body: validManifestRaw},
			{name: BackupManifestFile, body: validManifestRaw},
		})
		if _, err := BackupVerifyArchive(t.Context(), pDup); err == nil {
			t.Fatal("expected duplicate manifest entry to be rejected")
		}
	})

	t.Run("unsanitized_dsn_rejected", func(t *testing.T) {
		p := filepath.Join(dir, "unsanitized.vrnbak")
		m := baseManifest
		m.SanitizedDSN = "postgres://ctx:TopSecret@127.0.0.1:5432/postgres"
		mRaw, _ := json.Marshal(m)
		writeCustomTarGz(t, p, []testTarEntry{
			{name: BackupManifestFile, body: mRaw},
			{name: BackupDumpFile, body: dumpSQL},
		})
		if _, err := BackupVerifyArchive(t.Context(), p); err == nil || !strings.Contains(err.Error(), "DSN") {
			t.Fatalf("expected unsanitized DSN error, got %v", err)
		}
	})

	t.Run("bad_schema_version_rejected", func(t *testing.T) {
		p := filepath.Join(dir, "bad-schema.vrnbak")
		m := baseManifest
		m.SchemaVersion = SupportedSchemaVersion + 42
		mRaw, _ := json.Marshal(m)
		writeCustomTarGz(t, p, []testTarEntry{
			{name: BackupManifestFile, body: mRaw},
			{name: BackupDumpFile, body: dumpSQL},
		})
		if _, err := BackupVerifyArchive(t.Context(), p); err == nil || !strings.Contains(err.Error(), "schema_version") {
			t.Fatalf("expected schema_version error, got %v", err)
		}
	})
}

func TestBackupPruneMixedDirsAndArchives(t *testing.T) {
	root := t.TempDir()
	baseTime := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	dump := []byte("CREATE SCHEMA ctx_next;\n")

	makeValidDirFixture(t, filepath.Join(root, "backup-1-oldest-dir"), baseTime, dump)
	makeValidArchiveFixture(t, filepath.Join(root, "backup-2-old.tar.gz"), baseTime.Add(1*time.Minute), "p", dump)
	makeValidDirFixture(t, filepath.Join(root, "backup-3-mid-dir"), baseTime.Add(2*time.Minute), dump)
	makeValidArchiveFixture(t, filepath.Join(root, "backup-4-newest.vrnbak"), baseTime.Add(3*time.Minute), "p", dump)

	// Unrelated and invalid files must not be deleted by prune.
	notesPath := filepath.Join(root, "notes.txt")
	corruptPath := filepath.Join(root, "corrupt.vrnbak")
	if err := os.WriteFile(notesPath, []byte("keep me"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(corruptPath, []byte("not-a-gzip"), 0600); err != nil {
		t.Fatal(err)
	}

	res, err := BackupPrune(t.Context(), root, 2)
	if err != nil {
		t.Fatalf("BackupPrune: %v", err)
	}
	if len(res.Kept) != 2 || res.Kept[0] != "backup-4-newest.vrnbak" || res.Kept[1] != "backup-3-mid-dir" {
		t.Fatalf("unexpected kept list: %+v", res.Kept)
	}
	if len(res.Removed) != 2 || res.Removed[0] != "backup-2-old.tar.gz" || res.Removed[1] != "backup-1-oldest-dir" {
		t.Fatalf("unexpected removed list: %+v", res.Removed)
	}
	if _, err := os.Stat(notesPath); err != nil {
		t.Fatalf("prune deleted unrelated file: %v", err)
	}
	if _, err := os.Stat(corruptPath); err != nil {
		t.Fatalf("prune deleted unrecognized corrupt file: %v", err)
	}
}
