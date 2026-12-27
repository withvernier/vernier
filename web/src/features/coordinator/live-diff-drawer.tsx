import { type FileDiffMetadata, parsePatchFiles } from "@pierre/diffs";
import { FileDiff } from "@pierre/diffs/react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { CodeXml, FileDiff as FileDiffIcon, Lock, LockOpen, X } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { useServerCapabilitiesSnapshot } from "@/api/desk/capabilities";
import { openInEditorWithHold, releaseRunHold, useRunHoldState } from "@/api/desk/hold";
import { getDeskApiError } from "@/api/desk/http-helpers";
import { getLiveDiff, type LiveDiffSnapshot } from "@/api/desk/live-diff";
import { getGetCoordinatorDispatchLiveDiffQueryKey } from "@/api/generated/desk";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { type Locale, useLocale, useT } from "@/lib/i18n";

export const LIVE_DIFF_POLL_MS = 3_000;

export type LiveDiffTarget = {
  dispatchId: number;
  label: string;
  taskCode?: string;
  partKey?: string;
  runId?: number;
};

function parseTaskNumber(taskCode?: string): number {
  if (!taskCode) return 0;
  const idx = taskCode.lastIndexOf("-");
  const num = Number(idx >= 0 ? taskCode.slice(idx + 1) : taskCode);
  return Number.isSafeInteger(num) && num > 0 ? num : 0;
}

export function LiveDiffButton({
  onClick,
  compact = false,
}: {
  onClick: React.MouseEventHandler<HTMLButtonElement>;
  compact?: boolean;
}) {
  const t = useT();
  const label = t("liveDiff.buttonLabel");
  return (
    <Button
      type="button" variant="ghost" size={compact ? "icon-sm" : "xs"}
      aria-haspopup="dialog" aria-label={label} title={label}
      data-live-diff-trigger
      onClick={onClick}
    >
      <FileDiffIcon className="size-3.5" aria-hidden="true" />
      {!compact && label}
    </Button>
  );
}

function formatLiveDiffError(failure: unknown, t: ReturnType<typeof useT>): string {
  const status = getDeskApiError(failure)?.status;
  if (status === 401 || status === 403) {
    return t("liveDiff.errors.forbidden");
  }
  if (status === 404) {
    return t("liveDiff.errors.notFound");
  }
  return t("liveDiff.errors.refreshFailed");
}

function useLiveDiff(dispatchId: number) {
  const t = useT();
  const queryClient = useQueryClient();
  const queryKey = getGetCoordinatorDispatchLiveDiffQueryKey(dispatchId);

  const query = useQuery<LiveDiffSnapshot>({
    queryKey,
    queryFn: ({ signal }) => {
      const previous = queryClient.getQueryData<LiveDiffSnapshot>(queryKey);
      return getLiveDiff(dispatchId, { previous, signal });
    },
    retry: false,
    refetchOnWindowFocus: false,
    refetchInterval: (current) => {
      const status = getDeskApiError(current.state.error)?.status;
      if (status === 401 || status === 403 || status === 404) return false;
      return current.state.data?.running ? LIVE_DIFF_POLL_MS : false;
    },
  });

  const errorStatus = getDeskApiError(query.error)?.status;
  const snapshot =
    errorStatus === 401 || errorStatus === 403 ? undefined : query.data;
  const error = query.error ? formatLiveDiffError(query.error, t) : "";
  const retry = React.useCallback(() => {
    void query.refetch();
  }, [query.refetch]);

  return { snapshot, error, retry };
}

function parseLiveDiffFiles(patch: string): FileDiffMetadata[] {
  if (!patch.includes("@@")) return [];
  if (
    typeof window !== "undefined" &&
    (typeof SVGElement === "undefined" ||
      typeof HTMLElement === "undefined" ||
      !("attachShadow" in HTMLElement.prototype))
  ) {
    return [];
  }
  try {
    const parsed = parsePatchFiles(patch);
    const files = parsed.flatMap((entry) => entry.files).filter((file) => file.hunks.length > 0);
    return files;
  } catch {
    return [];
  }
}

function LiveDiffPatchView({ patch }: { patch: string }) {
  const parsedFiles = React.useMemo(() => parseLiveDiffFiles(patch), [patch]);
  const options = React.useMemo(
    () => ({
      diffStyle: "unified" as const,
      overflow: "wrap" as const,
      themeType:
        typeof document !== "undefined" && document.documentElement.classList.contains("dark")
          ? ("dark" as const)
          : ("light" as const),
      diffIndicators: "classic" as const,
      hunkSeparators: "line-info" as const,
    }),
    [],
  );

  if (parsedFiles.length === 0) {
    return (
      <pre className="whitespace-pre-wrap wrap-anywhere rounded-lg border border-border-subtle bg-canvas p-3 font-mono text-xs leading-relaxed">
        <code>{patch}</code>
      </pre>
    );
  }

  return (
    <div data-live-diff-pierre="true" className="space-y-3">
      {parsedFiles.map((fileDiff, index) => (
        <div
          key={`${index}:${fileDiff.name}`}
          className="overflow-hidden rounded-lg border border-border-subtle bg-surface font-mono text-xs"
        >
          <FileDiff fileDiff={fileDiff} options={options} disableWorkerPool />
        </div>
      ))}
    </div>
  );
}

function LiveDiffChanges({
  snapshot,
  locale,
  onOpenFile,
  openFileLabel,
}: {
  snapshot: LiveDiffSnapshot;
  locale: Locale;
  onOpenFile?: (filePath: string) => void;
  openFileLabel?: string;
}) {
  const t = useT();
  const time = new Intl.DateTimeFormat(locale, { hour: "numeric", minute: "numeric", second: "numeric" })
    .format(new Date(snapshot.updated_at));
  const checkedPrefix = t("liveDiff.checkedAt", { time: "\u0000" });
  const [beforeTime, afterTime] = checkedPrefix.split("\u0000");
  return (
    <>
      <p className="text-xs text-muted-foreground">
        <span className={snapshot.running ? "font-medium text-success-fg" : undefined}>
          {snapshot.running ? t("liveDiff.statusRunning") : t("liveDiff.statusEnded")}
        </span>
        {" · "}
        {beforeTime}
        <time dateTime={snapshot.updated_at}>{time}</time>
        {afterTime}
      </p>
      {snapshot.truncated && (
        <p role="status" className="rounded-lg bg-surface-subtle p-2 text-sm text-warning-fg">
          {t("liveDiff.truncatedNotice")}
        </p>
      )}
      {!snapshot.files.length && !snapshot.truncated && (
        <p role="status" className="text-sm text-muted-foreground">{t("liveDiff.emptyNotice")}</p>
      )}
      {!!snapshot.files.length && (
        <ul aria-label={t("liveDiff.changedFilesAria")} className="divide-y divide-border-subtle rounded-lg border border-border-subtle">
          {snapshot.files.map((file, index) => (
            <li
              key={`${index}:${file.path}`}
              className="flex flex-wrap items-baseline gap-x-3 gap-y-1 px-3 py-1.5 text-xs"
            >
              <code className="min-w-0 flex-1 wrap-anywhere">{file.path}</code>
              {onOpenFile && file.status !== "deleted" && (
                <button
                  type="button"
                  data-live-diff-open-file={file.path}
                  onClick={() => onOpenFile(file.path)}
                  title={openFileLabel}
                  aria-label={openFileLabel}
                  className="inline-flex size-5 shrink-0 cursor-pointer items-center justify-center rounded text-muted-foreground hover:bg-surface-subtle hover:text-foreground"
                >
                  <CodeXml className="size-3" aria-hidden="true" />
                </button>
              )}
              <span className="capitalize text-muted-foreground">{file.status}</span>
              {file.binary ? (
                <span className="text-muted-foreground">{t("liveDiff.binaryLabel")}</span>
              ) : (
                <span className="shrink-0 font-mono tabular-nums">
                  <span className="text-success-fg">+{file.added}</span>
                  {" "}
                  <span className="text-danger-fg">−{file.deleted}</span>
                </span>
              )}
            </li>
          ))}
        </ul>
      )}
      {snapshot.patch && <LiveDiffPatchView patch={snapshot.patch} />}
    </>
  );
}

export function LiveDiffBody({
  dispatchId,
  taskCode,
  partKey,
  runId,
}: {
  dispatchId: number;
  taskCode?: string;
  partKey?: string;
  runId?: number;
}) {
  const [locale] = useLocale();
  const t = useT();
  const { snapshot, error, retry } = useLiveDiff(dispatchId);
  const capabilities = useServerCapabilitiesSnapshot();
  const allowLocalTools = capabilities.mode !== "remote" && capabilities.local_workspace_tools;
  const holdState = useRunHoldState(runId);
  const [holdBusy, setHoldBusy] = React.useState(false);
  const taskNumber = parseTaskNumber(taskCode);
  const canOpenEditor = allowLocalTools && taskNumber > 0 && Boolean(taskCode) && Boolean(runId && runId > 0);
  const holdActive = Boolean(holdState?.holdActive);

  const handleOpenFile = React.useCallback(
    async (filePath?: string) => {
      if (!canOpenEditor || !taskCode || !runId) return;
      setHoldBusy(true);
      try {
        const res = await openInEditorWithHold({
          taskNumber, taskCode, part: partKey, runId, file: filePath, alreadyHeld: holdActive,
        });
        toast.success(
          res.file
            ? t("diff.hold.openedFileToast", { file: res.file, editor: res.editorName })
            : t("diff.hold.openedToast", { editor: res.editorName }),
        );
      } catch (err) {
        toast.error(err instanceof Error ? err.message : String(err));
      } finally {
        setHoldBusy(false);
      }
    },
    [canOpenEditor, holdActive, partKey, runId, t, taskCode, taskNumber],
  );

  const handleReleaseHold = React.useCallback(async () => {
    if (!taskCode || !partKey || !runId) return;
    setHoldBusy(true);
    try {
      await releaseRunHold({ taskCode, part: partKey, runId });
      toast.success(t("diff.hold.releasedToast"));
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setHoldBusy(false);
    }
  }, [partKey, runId, t, taskCode]);

  return (
    <div className="min-h-0 flex-1 space-y-3 overflow-y-auto overscroll-contain px-5 py-4">
      {(holdActive || canOpenEditor) && runId && (
        <div data-live-diff-hold-bar={runId} className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border-subtle bg-surface-subtle/40 px-3 py-2 text-xs">
          <Badge variant={holdActive ? "warning" : "outline"} mono>
            {holdActive && <Lock className="mr-1 size-2.5" aria-hidden="true" />}
            {holdActive ? t("diff.hold.activeBadge") : t("diff.hold.leaseReadyBadge")}
          </Badge>
          <div className="flex items-center gap-1.5">
            {canOpenEditor && (
              <Button type="button" variant="outline" size="xs" disabled={holdBusy} onClick={() => void handleOpenFile()}>
                <CodeXml className="size-3" aria-hidden="true" />
                {holdActive ? t("diff.hold.reopenInEditor") : t("diff.hold.openInEditor")}
              </Button>
            )}
            {holdActive && partKey && (
              <Button type="button" variant="primary" size="xs" data-live-diff-hold-release={runId} disabled={holdBusy} onClick={() => void handleReleaseHold()}>
                <LockOpen className="size-3" aria-hidden="true" />
                {t("diff.hold.releaseButton")}
              </Button>
            )}
          </div>
        </div>
      )}
      {!snapshot && !error && <p role="status" className="text-sm text-muted-foreground">{t("common.loading")}</p>}
      {error && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-surface-subtle p-2">
          <p role="alert" className="text-sm text-danger-fg">{error}</p>
          <Button type="button" variant="outline" size="xs" onClick={retry}>{t("common.retry")}</Button>
        </div>
      )}
      {snapshot && (
        <LiveDiffChanges
          snapshot={snapshot}
          locale={locale}
          onOpenFile={canOpenEditor ? (path) => void handleOpenFile(path) : undefined}
          openFileLabel={t("diff.hold.openFileInEditor")}
        />
      )}
    </div>
  );
}

export function LiveDiffDrawer({
  target,
  onClose,
  finalFocus,
}: {
  target: LiveDiffTarget | null;
  onClose: () => void;
  finalFocus?: React.RefObject<HTMLButtonElement | null>;
}) {
  const t = useT();
  return (
    <Dialog open={target !== null} onOpenChange={(open) => { if (!open) onClose(); }}>
      <DialogContent
        hideClose
        finalFocus={finalFocus}
        data-live-diff-drawer={target?.dispatchId}
        className="inset-y-0 right-0 left-auto flex h-dvh w-[min(100vw,48rem)] flex-col rounded-none border-y-0 border-r-0
          translate-x-0 translate-y-0 data-[starting-style]:translate-x-full data-[ending-style]:translate-x-full
          data-[starting-style]:translate-y-0 data-[ending-style]:translate-y-0
          data-[starting-style]:scale-100 data-[ending-style]:scale-100"
      >
        <DialogHeader className="flex shrink-0 items-center justify-between gap-3 border-b border-border-subtle pr-5">
          <div className="min-w-0">
            <DialogTitle>{t("liveDiff.title")}</DialogTitle>
            <p className="mt-1 truncate font-mono text-xs text-muted-foreground" title={target?.label}>{target?.label}</p>
          </div>
          <Button type="button" variant="ghost" size="icon-sm" aria-label={t("liveDiff.closeAria")} onClick={onClose}>
            <X className="size-4" aria-hidden="true" />
          </Button>
        </DialogHeader>
        {target && (
          <LiveDiffBody
            key={target.dispatchId}
            dispatchId={target.dispatchId}
            taskCode={target.taskCode}
            partKey={target.partKey}
            runId={target.runId}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}
