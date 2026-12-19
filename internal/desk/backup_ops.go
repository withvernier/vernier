package desk

import (
	"bytes"
	"context"

	"vernier/internal/desk/pgops"
)

// BackupCreate dumps the local schema and atomically writes its manifest.
func BackupCreate(ctx context.Context, opts BackupCreateOptions) (BackupCreateResult, error) {
	return pgops.BackupCreate(ctx, opts)
}

// BackupVerify validates a manifest and its dump.
func BackupVerify(ctx context.Context, backupDir string) (BackupManifest, error) {
	return pgops.BackupVerify(ctx, backupDir)
}

// BackupRestore applies a verified dump using the same extension SQL as Desk migrations.
func BackupRestore(ctx context.Context, opts BackupRestoreOptions) (BackupRestoreResult, error) {
	return pgops.BackupRestore(ctx, opts, writeSchemaDump)
}

// BackupPrune retains the newest valid backup directories.
func BackupPrune(ctx context.Context, backupsRoot string, keep int) (BackupPruneResult, error) {
	return pgops.BackupPrune(ctx, backupsRoot, keep)
}

// A schema-only selection includes the trigram index but omits its extension.
func writeSchemaDump(script *bytes.Buffer, dump []byte) {
	const schema = "\nCREATE SCHEMA ctx_next;\n"
	const index = "\nCREATE INDEX idx_search_chunks_trgm ON ctx_next.search_chunks USING gin "
	before, after, found := bytes.Cut(dump, []byte(schema))
	if found && bytes.Contains(after, []byte(index)) {
		script.Write(before)
		script.WriteString(schema)
		script.WriteString(createTrgmExtensionSQL + ";\n")
		dump = after
	}
	script.Write(dump)
}
