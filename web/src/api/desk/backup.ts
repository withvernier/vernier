import { deskFetchResponse } from "@/api/mutator";

export interface BackupManifestDTO {
  version: number;
  created_at: string;
  schema_version: number;
  dump_file: string;
  sha256: string;
  size_bytes: number;
  sanitized_dsn: string;
  project?: string;
}

export interface BackupVerifyResponse {
  valid: boolean;
  manifest: BackupManifestDTO;
  current_project?: string;
  project_matches: boolean;
  active_runs: number;
  can_restore: boolean;
  archive_size_bytes: number;
}

export interface BackupRestoreResponse {
  restored: boolean;
  verified: boolean;
  schema_version: number;
  manifest: BackupManifestDTO;
  safety_backup_path?: string;
  project?: string;
}

export interface BackupExportResult {
  filename: string;
  sha256?: string;
}

const DEFAULT_BACKUP_FILENAME = "vernier-backup.vrnbak";
const BLOB_REVOKE_DELAY_MS = 60_000;

function sanitizeFilename(raw: string): string {
  const trimmed = raw.trim().replace(/^["']|["']$/g, "");
  const base = trimmed.split(/[\\/]/).pop()?.trim() ?? "";
  return base || DEFAULT_BACKUP_FILENAME;
}

export function parseBackupFilename(contentDisposition: string | null): string {
  if (!contentDisposition) return DEFAULT_BACKUP_FILENAME;
  const starMatch = /filename\*\s*=\s*(?:UTF-8''|utf-8'')?([^;\r\n]+)/i.exec(
    contentDisposition,
  );
  if (starMatch?.[1]) {
    try {
      return sanitizeFilename(decodeURIComponent(starMatch[1].trim()));
    } catch {
      return sanitizeFilename(starMatch[1]);
    }
  }
  const plainMatch = /filename\s*=\s*(?:"([^"\r\n]+)"|([^;\r\n]+))/i.exec(
    contentDisposition,
  );
  const candidate = plainMatch?.[1] ?? plainMatch?.[2];
  return candidate ? sanitizeFilename(candidate) : DEFAULT_BACKUP_FILENAME;
}

function normalizeBackupError(err: unknown, fallback: string): Error {
  if (err instanceof Error && err.message.trim()) return err;
  return new Error(fallback);
}

function triggerBlobDownload(blob: Blob, filename: string): void {
  const objectUrl = URL.createObjectURL(blob);
  const anchor = document.createElement("a");
  anchor.href = objectUrl;
  anchor.download = filename;
  anchor.style.display = "none";
  document.body.appendChild(anchor);
  anchor.click();
  anchor.remove();
  // Defer revocation so WebKit/WKWebView finishes reading the blob URL asynchronously.
  globalThis.setTimeout(() => URL.revokeObjectURL(objectUrl), BLOB_REVOKE_DELAY_MS);
}

export async function exportBackupArchive(
  fallbackError: string,
): Promise<BackupExportResult> {
  try {
    const res = await deskFetchResponse("/api/backup/export", {
      method: "GET",
      credentials: "same-origin",
    });
    const blob = await res.blob();
    const filename = parseBackupFilename(res.headers.get("Content-Disposition"));
    const sha256 = res.headers.get("X-Vernier-Backup-SHA256")?.trim() || undefined;
    triggerBlobDownload(blob, filename);
    return { filename, sha256 };
  } catch (err) {
    throw normalizeBackupError(err, fallbackError);
  }
}

export async function verifyBackupArchive(
  file: File,
  fallbackError: string,
): Promise<BackupVerifyResponse> {
  const formData = new FormData();
  formData.set("file", file);
  try {
    const res = await deskFetchResponse("/api/backup/verify", {
      method: "POST",
      credentials: "same-origin",
      body: formData,
    });
    return (await res.json()) as BackupVerifyResponse;
  } catch (err) {
    throw normalizeBackupError(err, fallbackError);
  }
}

export function formatBackupSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) return "0 B";
  if (bytes < 1024) return `${Math.round(bytes)} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  if (bytes < 1024 * 1024 * 1024) {
    return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  }
  return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`;
}

export function canTriggerBackupRestore(
  verify: BackupVerifyResponse | null,
  allowProjectMismatch: boolean,
): boolean {
  if (!verify || !verify.valid) return false;
  if (verify.active_runs > 0) return false;
  if (!verify.project_matches) return allowProjectMismatch;
  return verify.can_restore;
}

export async function restoreBackupArchive(
  file: File,
  allowMismatch: boolean,
  fallbackError: string,
): Promise<BackupRestoreResponse> {
  const formData = new FormData();
  formData.set("file", file);
  if (allowMismatch) {
    formData.set("allow_project_mismatch", "true");
  }
  const url = allowMismatch
    ? "/api/backup/restore?allow_project_mismatch=true"
    : "/api/backup/restore";
  try {
    const res = await deskFetchResponse(url, {
      method: "POST",
      credentials: "same-origin",
      body: formData,
    });
    return (await res.json()) as BackupRestoreResponse;
  } catch (err) {
    throw normalizeBackupError(err, fallbackError);
  }
}
