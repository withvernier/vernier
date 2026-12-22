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
const DESK_HEADERS: Readonly<Record<string, string>> = { "X-VRN-Desk": "1" };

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

function extractErrorField(parsed: Record<string, unknown>): string | null {
  for (const key of ["detail", "error", "title"] as const) {
    const val = parsed[key];
    if (typeof val === "string" && val.trim()) return val.trim();
  }
  return null;
}

async function readBackupErrorMessage(
  res: Response,
  fallback: string,
): Promise<string> {
  try {
    const trimmed = (await res.text()).trim();
    if (!trimmed) return res.statusText || `${fallback} (HTTP ${res.status})`;
    try {
      const parsed = JSON.parse(trimmed) as Record<string, unknown>;
      const extracted = extractErrorField(parsed);
      if (extracted) return extracted;
    } catch {
      return trimmed;
    }
  } catch {
    // Fall back to status text when response body cannot be read.
  }
  return res.statusText || `${fallback} (HTTP ${res.status})`;
}

const BLOB_REVOKE_DELAY_MS = 60_000;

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
  const res = await fetch("/api/backup/export", {
    method: "GET",
    credentials: "same-origin",
    headers: DESK_HEADERS,
  });
  if (!res.ok) {
    throw new Error(await readBackupErrorMessage(res, fallbackError));
  }
  const blob = await res.blob();
  const filename = parseBackupFilename(res.headers.get("Content-Disposition"));
  const sha256 = res.headers.get("X-Vernier-Backup-SHA256")?.trim() || undefined;
  triggerBlobDownload(blob, filename);
  return { filename, sha256 };
}

export async function verifyBackupArchive(
  file: File,
  fallbackError: string,
): Promise<BackupVerifyResponse> {
  const formData = new FormData();
  formData.set("file", file);
  const res = await fetch("/api/backup/verify", {
    method: "POST",
    credentials: "same-origin",
    headers: DESK_HEADERS,
    body: formData,
  });
  if (!res.ok) {
    throw new Error(await readBackupErrorMessage(res, fallbackError));
  }
  return (await res.json()) as BackupVerifyResponse;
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
  const res = await fetch(url, {
    method: "POST",
    credentials: "same-origin",
    headers: DESK_HEADERS,
    body: formData,
  });
  if (!res.ok) {
    throw new Error(await readBackupErrorMessage(res, fallbackError));
  }
  return (await res.json()) as BackupRestoreResponse;
}
