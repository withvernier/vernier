import { useQueryClient } from "@tanstack/react-query";
import {
  AlertTriangle,
  CheckCircle2,
  Download,
  Loader2,
  RotateCcw,
  Upload,
} from "lucide-react";
import * as React from "react";
import {
  type BackupExportResult,
  type BackupManifestDTO,
  type BackupRestoreResponse,
  type BackupVerifyResponse,
  canTriggerBackupRestore,
  exportBackupArchive,
  formatBackupSize,
  parseBackupFilename,
  restoreBackupArchive,
  verifyBackupArchive,
} from "@/api/desk/backup";
import { useServerCapabilitiesSnapshot } from "@/api/desk/capabilities";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/cn";
import {
  formatDateTime,
  getLocale,
  INTL_LOCALE_BY_CODE,
  type Locale,
  useT,
} from "@/lib/i18n";

export type { BackupManifestDTO, BackupRestoreResponse, BackupVerifyResponse };
export { canTriggerBackupRestore, formatBackupSize, parseBackupFilename };

export interface SettingsBackupSectionProps {
  enabled?: boolean;
  canBackup?: boolean;
  isRemote?: boolean;
  onRestored?: (result: BackupRestoreResponse) => void;
}

type BackupPhase = "idle" | "exporting" | "verifying" | "restoring";

export function formatBackupTimestamp(iso: string, locale: Locale): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return iso;
  try {
    return new Intl.DateTimeFormat(INTL_LOCALE_BY_CODE[locale] ?? "en", {
      year: "numeric",
      month: "short",
      day: "numeric",
      hour: "2-digit",
      minute: "2-digit",
    }).format(date);
  } catch {
    return formatDateTime(date, locale) || iso;
  }
}

function toErrorMessage(err: unknown, fallback: string): string {
  return err instanceof Error && err.message ? err.message : fallback;
}

function BackupVerifyMeta(props: {
  fileName: string; fileSize: number; verify: BackupVerifyResponse; locale: Locale;
}) {
  const { fileName, fileSize, verify, locale } = props;
  const tr = useT();
  const shortSha = (verify.manifest.sha256 || "").slice(0, 12);
  const displaySize = formatBackupSize(verify.archive_size_bytes || fileSize);
  const createdLabel = formatBackupTimestamp(verify.manifest.created_at, locale);

  return (
    <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-[11px]">
      <dt className="text-muted-foreground">{tr("coordinator.backup.fieldFile")}</dt>
      <dd className="truncate font-medium text-foreground" title={fileName}>{fileName}</dd>
      <dt className="text-muted-foreground">{tr("coordinator.backup.fieldCreated")}</dt>
      <dd data-backup-verify-created="true" className="text-foreground-secondary">{createdLabel}</dd>
      <dt className="text-muted-foreground">{tr("coordinator.backup.fieldSize")}</dt>
      <dd data-backup-verify-size="true" className="font-mono text-foreground-secondary">{displaySize}</dd>
      <dt className="text-muted-foreground">{tr("coordinator.backup.fieldSha256")}</dt>
      <dd data-backup-verify-sha256="true" className="font-mono text-foreground-secondary">{shortSha}</dd>
      <dt className="text-muted-foreground">{tr("coordinator.backup.fieldProject")}</dt>
      <dd
        data-backup-project-status={verify.project_matches ? "match" : "mismatch"}
        className={cn(
          "inline-flex items-center gap-1 font-medium",
          verify.project_matches ? "text-success-fg" : "text-warning-fg",
        )}
      >
        {verify.project_matches ? (
          <CheckCircle2 className="size-3 shrink-0" />
        ) : (
          <AlertTriangle className="size-3 shrink-0" />
        )}
        <span>
          {verify.project_matches
            ? tr("coordinator.backup.projectMatches")
            : tr("coordinator.backup.projectMismatch")}
        </span>
      </dd>
    </dl>
  );
}

function BackupVerifyAlerts({
  verify,
  allowProjectMismatch,
  isBusy,
  onToggleAllowMismatch,
}: {
  verify: BackupVerifyResponse;
  allowProjectMismatch: boolean;
  isBusy: boolean;
  onToggleAllowMismatch: (checked: boolean) => void;
}) {
  const tr = useT();
  const backupProject = verify.manifest.project?.trim();
  const currentProject = verify.current_project?.trim();

  return (
    <>
      {!verify.valid && (
        <div
          role="alert"
          data-backup-invalid-warning="true"
          className="flex items-start gap-1.5 rounded-md border border-danger-border/80 bg-danger-bg/50 px-2.5 py-1.5 text-[11px] text-danger-fg"
        >
          <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
          <span>{tr("coordinator.backup.invalidArchive")}</span>
        </div>
      )}

      {verify.active_runs > 0 && (
        <div
          role="alert"
          data-backup-active-runs-warning="true"
          className="flex items-start gap-1.5 rounded-md border border-warning-border/80 bg-warning-bg/45 px-2.5 py-1.5 text-[11px] text-warning-fg"
        >
          <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
          <span>
            {tr("coordinator.backup.activeRunsWarning", { count: verify.active_runs })}
          </span>
        </div>
      )}

      {!verify.project_matches && (
        <div
          data-backup-project-mismatch-warning="true"
          className="space-y-2 rounded-md border border-warning-border/80 bg-warning-bg/40 px-2.5 py-2 text-[11px] text-warning-fg"
        >
          <div className="space-y-0.5">
            <p>{tr("coordinator.backup.projectMismatchWarning")}</p>
            {backupProject && currentProject && (
              <p className="font-mono text-[10.5px] opacity-90">
                {tr("coordinator.backup.projectMismatchDetails", {
                  backupProject,
                  currentProject,
                })}
              </p>
            )}
          </div>
          <label className="flex cursor-pointer items-center gap-2 text-[11px] font-medium text-foreground select-none">
            <input
              type="checkbox"
              data-backup-allow-mismatch="true"
              checked={allowProjectMismatch}
              disabled={isBusy}
              onChange={(event) => onToggleAllowMismatch(event.target.checked)}
              className="size-3.5 cursor-pointer rounded border-border accent-primary"
            />
            <span>{tr("coordinator.backup.allowProjectMismatch")}</span>
          </label>
        </div>
      )}
    </>
  );
}

function BackupVerifyCard(props: {
  fileName: string; fileSize: number; verify: BackupVerifyResponse; locale: Locale;
  allowProjectMismatch: boolean; canRestore: boolean; isRestoring: boolean; isBusy: boolean;
  onToggleAllowMismatch: (checked: boolean) => void; onRestore: () => void; onCancel: () => void;
}) {
  const {
    fileName, fileSize, verify, locale, allowProjectMismatch, canRestore,
    isRestoring, isBusy, onToggleAllowMismatch, onRestore, onCancel,
  } = props;
  const tr = useT();
  return (
    <div
      data-backup-verify-card="true"
      className="space-y-2.5 rounded-lg border border-border-subtle bg-surface-subtle/60 p-3"
    >
      <BackupVerifyMeta fileName={fileName} fileSize={fileSize} verify={verify} locale={locale} />
      <BackupVerifyAlerts
        verify={verify}
        allowProjectMismatch={allowProjectMismatch}
        isBusy={isBusy}
        onToggleAllowMismatch={onToggleAllowMismatch}
      />
      <div className="flex flex-wrap items-center gap-2 pt-0.5">
        <Button
          type="button"
          variant={verify.project_matches ? "primary" : "destructive-outline"}
          size="xs"
          data-backup-restore="true"
          disabled={!canRestore}
          onClick={onRestore}
        >
          {isRestoring ? <Loader2 className="size-3 animate-spin" /> : <RotateCcw className="size-3" />}
          <span>
            {isRestoring ? tr("coordinator.backup.restoring") : tr("coordinator.backup.restoreButton")}
          </span>
        </Button>
        <Button type="button" variant="ghost" size="xs" data-backup-cancel="true" disabled={isBusy} onClick={onCancel}>
          {tr("coordinator.backup.cancelButton")}
        </Button>
      </div>
    </div>
  );
}

function BackupStatusNotices({
  exportNotice,
  error,
  restoreNotice,
  isRemote = false,
}: {
  exportNotice: BackupExportResult | null;
  error: string | null;
  restoreNotice: BackupRestoreResponse | null;
  isRemote?: boolean;
}) {
  const tr = useT();
  return (
    <>
      {exportNotice && (
        <div
          data-backup-export-status="success"
          className="flex items-start gap-1.5 rounded-lg border border-success-border/75 bg-success-bg/40 px-2.5 py-1.5 text-[11px] text-success-fg"
        >
          <CheckCircle2 className="mt-0.5 size-3.5 shrink-0" />
          <div className="min-w-0 space-y-0.5">
            <div className="truncate">
              {tr("coordinator.backup.exportSuccess", { filename: exportNotice.filename })}
            </div>
            {exportNotice.sha256 && (
              <div className="font-mono text-[10px] opacity-85">
                {tr("coordinator.backup.fieldSha256")}: {exportNotice.sha256.slice(0, 12)}
              </div>
            )}
          </div>
        </div>
      )}

      {error && (
        <div
          role="alert"
          data-backup-error="true"
          className="flex items-start gap-1.5 rounded-lg border border-danger-border/75 bg-danger-bg/50 px-2.5 py-1.5 text-[11px] text-danger-fg"
        >
          <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
          <span className="break-words">{error}</span>
        </div>
      )}

      {restoreNotice && (
        <div
          data-backup-restore-status="success"
          className="flex items-start gap-1.5 rounded-lg border border-success-border/75 bg-success-bg/40 px-2.5 py-2 text-[11px] text-success-fg"
        >
          <CheckCircle2 className="mt-0.5 size-3.5 shrink-0" />
          <div className="min-w-0 space-y-0.5">
            <div>{tr("coordinator.backup.restoreSuccess")}</div>
            {!isRemote && restoreNotice.safety_backup_path && (
              <div
                data-backup-safety-path="true"
                className="font-mono text-[10.5px] break-all opacity-90"
              >
                {tr("coordinator.backup.safetyBackupLabel", {
                  path: restoreNotice.safety_backup_path,
                })}
              </div>
            )}
          </div>
        </div>
      )}
    </>
  );
}

function BackupActionBar({
  enabled,
  phase,
  fileInputRef,
  onExport,
  onFileChange,
}: {
  enabled: boolean;
  phase: BackupPhase;
  fileInputRef: React.RefObject<HTMLInputElement | null>;
  onExport: () => void;
  onFileChange: (event: React.ChangeEvent<HTMLInputElement>) => void;
}) {
  const tr = useT();
  const isBusy = phase !== "idle";

  return (
    <div className="flex flex-wrap items-center gap-2">
      <Button
        type="button"
        variant="outline"
        size="xs"
        data-backup-export="true"
        disabled={!enabled || isBusy}
        onClick={onExport}
      >
        {phase === "exporting" ? (
          <Loader2 className="size-3 animate-spin" />
        ) : (
          <Download className="size-3" />
        )}
        <span>
          {phase === "exporting"
            ? tr("coordinator.backup.exporting")
            : tr("coordinator.backup.exportButton")}
        </span>
      </Button>

      <input
        ref={fileInputRef}
        type="file"
        accept=".vrnbak,.tar.gz,.tgz"
        data-backup-file-input="true"
        tabIndex={-1}
        aria-hidden="true"
        className="hidden"
        onChange={onFileChange}
      />

      <Button
        type="button"
        variant="outline"
        size="xs"
        data-backup-upload="true"
        disabled={!enabled || isBusy}
        onClick={() => {
          if (!fileInputRef.current) return;
          fileInputRef.current.value = "";
          fileInputRef.current.click();
        }}
      >
        {phase === "verifying" ? (
          <Loader2 className="size-3 animate-spin" />
        ) : (
          <Upload className="size-3" />
        )}
        <span>
          {phase === "verifying"
            ? tr("coordinator.backup.verifying")
            : tr("coordinator.backup.uploadButton")}
        </span>
      </Button>
    </div>
  );
}

function useBackupSectionState(onRestored?: (result: BackupRestoreResponse) => void) {
  const tr = useT();
  const queryClient = useQueryClient();
  const fileInputRef = React.useRef<HTMLInputElement | null>(null);
  const [phase, setPhase] = React.useState<BackupPhase>("idle");
  const [selectedFile, setSelectedFile] = React.useState<File | null>(null);
  const [verifyResult, setVerifyResult] = React.useState<BackupVerifyResponse | null>(null);
  const [allowProjectMismatch, setAllowProjectMismatch] = React.useState(false);
  const [exportNotice, setExportNotice] = React.useState<BackupExportResult | null>(null);
  const [restoreNotice, setRestoreNotice] = React.useState<BackupRestoreResponse | null>(
    null,
  );
  const [error, setError] = React.useState<string | null>(null);

  const clearSelection = React.useCallback(() => {
    setSelectedFile(null);
    setVerifyResult(null);
    setAllowProjectMismatch(false);
    if (fileInputRef.current) fileInputRef.current.value = "";
  }, []);

  const handleExport = React.useCallback(async () => {
    setPhase("exporting");
    setError(null);
    setExportNotice(null);
    try {
      setExportNotice(await exportBackupArchive(tr("coordinator.backup.errorExport")));
    } catch (err) {
      setError(toErrorMessage(err, tr("coordinator.backup.errorExport")));
    } finally {
      setPhase("idle");
    }
  }, [tr]);

  const handleFileChange = React.useCallback(
    async (event: React.ChangeEvent<HTMLInputElement>) => {
      const file = event.target.files?.[0] ?? null;
      if (!file) return;
      setPhase("verifying");
      setError(null);
      setRestoreNotice(null);
      setSelectedFile(file);
      setVerifyResult(null);
      setAllowProjectMismatch(false);
      try {
        setVerifyResult(
          await verifyBackupArchive(file, tr("coordinator.backup.errorVerify")),
        );
      } catch (err) {
        clearSelection();
        setError(toErrorMessage(err, tr("coordinator.backup.errorVerify")));
      } finally {
        setPhase("idle");
      }
    },
    [clearSelection, tr],
  );

  const handleRestore = React.useCallback(async () => {
    if (!selectedFile || !verifyResult) return;
    setPhase("restoring");
    setError(null);
    setRestoreNotice(null);
    try {
      const allowMismatch = !verifyResult.project_matches && allowProjectMismatch;
      const payload = await restoreBackupArchive(
        selectedFile,
        allowMismatch,
        tr("coordinator.backup.errorRestore"),
      );
      setRestoreNotice(payload);
      clearSelection();
      await queryClient.invalidateQueries().catch(() => undefined);
      onRestored?.(payload);
    } catch (err) {
      setError(toErrorMessage(err, tr("coordinator.backup.errorRestore")));
    } finally {
      setPhase("idle");
    }
  }, [
    allowProjectMismatch,
    clearSelection,
    onRestored,
    queryClient,
    selectedFile,
    tr,
    verifyResult,
  ]);

  return {
    fileInputRef,
    phase,
    selectedFile,
    verifyResult,
    allowProjectMismatch,
    setAllowProjectMismatch,
    exportNotice,
    restoreNotice,
    error,
    handleExport,
    handleFileChange,
    handleRestore,
    handleCancel: () => {
      clearSelection();
      setError(null);
    },
  };
}

export function SettingsBackupSection({
  enabled = true,
  canBackup,
  isRemote,
  onRestored,
}: SettingsBackupSectionProps) {
  const tr = useT();
  const locale = getLocale();
  const capabilities = useServerCapabilitiesSnapshot();
  const effectiveCanBackup =
    canBackup ?? (capabilities.can_admin && capabilities.can_backup);
  const effectiveIsRemote = isRemote ?? capabilities.mode === "remote";
  const state = useBackupSectionState(onRestored);
  const isBusy = state.phase !== "idle";
  const canRestore =
    enabled &&
    effectiveCanBackup &&
    !isBusy &&
    canTriggerBackupRestore(state.verifyResult, state.allowProjectMismatch);

  return (
    <div data-settings-backup-section="true" className="space-y-3 px-5 py-4">
      <div className="space-y-0.5">
        <div className="text-[11.5px] font-semibold text-foreground">
          {tr("coordinator.backup.title")}
        </div>
        <p className="text-[11px] text-muted-foreground">
          {tr("coordinator.backup.subtitle")}
        </p>
      </div>

      {!effectiveCanBackup ? (
        <p
          data-backup-admin-only="true"
          className="rounded-lg border border-border-subtle bg-surface-subtle/50 px-3 py-2 text-[11px] text-muted-foreground"
        >
          Резервное копирование и восстановление доступны только администраторам сервера.
        </p>
      ) : (
        <>
          <BackupActionBar
            enabled={enabled}
            phase={state.phase}
            fileInputRef={state.fileInputRef}
            onExport={() => void state.handleExport()}
            onFileChange={(event) => void state.handleFileChange(event)}
          />

          <BackupStatusNotices
            exportNotice={state.exportNotice}
            error={state.error}
            restoreNotice={state.restoreNotice}
            isRemote={effectiveIsRemote}
          />

          {state.selectedFile && state.verifyResult && (
            <BackupVerifyCard
              fileName={state.selectedFile.name}
              fileSize={state.selectedFile.size}
              verify={state.verifyResult}
              locale={locale}
              allowProjectMismatch={state.allowProjectMismatch}
              canRestore={canRestore}
              isRestoring={state.phase === "restoring"}
              isBusy={isBusy}
              onToggleAllowMismatch={state.setAllowProjectMismatch}
              onRestore={() => void state.handleRestore()}
              onCancel={state.handleCancel}
            />
          )}
        </>
      )}
    </div>
  );
}
