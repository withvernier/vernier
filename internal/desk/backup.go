package desk

import "vernier/internal/desk/pgops"

const (
	SupportedSchemaVersion = pgops.SupportedSchemaVersion
	BackupManifestVersion  = pgops.BackupManifestVersion
	BackupManifestFile     = pgops.BackupManifestFile
	BackupDumpFile         = pgops.BackupDumpFile
)

// These aliases preserve the original manifest format and the CLI's public API.
type (
	BackupManifest       = pgops.BackupManifest
	BackupCreateOptions  = pgops.BackupCreateOptions
	BackupCreateResult   = pgops.BackupCreateResult
	BackupRestoreOptions = pgops.BackupRestoreOptions
	BackupRestoreResult  = pgops.BackupRestoreResult
	BackupPruneResult    = pgops.BackupPruneResult
)

// SanitizeDSN strips passwords and secret URI or libpq parameters.
func SanitizeDSN(raw string) string { return pgops.SanitizeDSN(raw) }
