import { CodeXml, Lock, LockOpen, ShieldCheck } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { useServerCapabilitiesSnapshot } from "@/api/desk/capabilities";
import {
  HoldEditorLaunchError,
  openInEditorWithHold,
  releaseRunHold,
  type RunHoldState,
  useRunHoldState,
} from "@/api/desk/hold";
import type { DeskTaskRun } from "@/api/desk/types";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import type { MockDiffFile } from "@/data/mock-desk-types";
import type { DiffFocusTarget, EntityDiffTarget } from "@/features/stream/stream-diff-pane";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";

export function resolveActiveHoldRun(
  entity: Pick<StreamEntity, "runs" | "part" | "closedStatus">,
  activeTarget?: EntityDiffTarget | null,
): DeskTaskRun | null {
  if (entity.closedStatus || !entity.runs?.length) return null;
  const preferredPart = activeTarget?.partKey?.trim() || entity.part?.trim();
  if (preferredPart) {
    const exact = entity.runs.find((r) => r.part === preferredPart);
    if (exact) return exact;
  }
  return entity.runs[0] ?? null;
}

export interface DiffHoldReleaseSummary {
  changedCount: number;
  treeSha?: string;
  a0Invalidated: boolean;
}

export interface DiffSheetHoldController {
  activeRun: DeskTaskRun | null;
  holdState: RunHoldState | null;
  allowLocalTools: boolean;
  canOpenInEditor: boolean;
  busy: "enter" | "release" | null;
  error: string;
  lastRelease: DiffHoldReleaseSummary | null;
  defaultFile?: string;
  defaultLine?: number;
  openFileInEditor: (filePath?: string, line?: number) => Promise<void>;
  releaseHold: () => Promise<void>;
}

function resolveTargetCoordinates(
  filePath: string | undefined,
  line: number | undefined,
  defaultFile: string | undefined,
  defaultLine: number | undefined,
): { targetFile?: string; targetLine?: number } {
  const targetFile = filePath?.trim() || defaultFile;
  const targetLine =
    targetFile && typeof line === "number" && line > 0
      ? line
      : targetFile && targetFile === defaultFile
        ? defaultLine
        : undefined;
  return { targetFile, targetLine };
}

export function useDiffSheetHold(
  entity: StreamEntity,
  activeTarget: EntityDiffTarget | null,
  isLive: boolean,
  focusTarget: DiffFocusTarget | undefined,
  diffFiles: readonly MockDiffFile[],
): DiffSheetHoldController {
  const t = useT();
  const capabilities = useServerCapabilitiesSnapshot();
  const allowLocalTools = capabilities.mode !== "remote" && capabilities.local_workspace_tools;
  const activeRun = React.useMemo(() => resolveActiveHoldRun(entity, activeTarget), [entity, activeTarget]);
  const holdState = useRunHoldState(activeRun?.id, activeRun?.hold_active, activeRun?.lease_fingerprint);
  const [busy, setBusy] = React.useState<"enter" | "release" | null>(null);
  const [error, setError] = React.useState("");
  const [lastRelease, setLastRelease] = React.useState<DiffHoldReleaseSummary | null>(null);

  React.useEffect(() => { setError(""); setLastRelease(null); }, [entity.code, activeRun?.id]);

  const defaultFile = focusTarget?.filePath?.trim() || diffFiles[0]?.filePath || undefined;
  const defaultLine =
    focusTarget?.filePath && focusTarget.lineNum && focusTarget.lineNum > 0 ? focusTarget.lineNum : undefined;
  const canOpenInEditor = isLive && Boolean(activeRun) && allowLocalTools;

  const openFileInEditor = React.useCallback(async (filePath?: string, line?: number) => {
    if (!activeRun || !isLive || !allowLocalTools) return;
    const { targetFile, targetLine } = resolveTargetCoordinates(filePath, line, defaultFile, defaultLine);
    setBusy("enter"); setError(""); setLastRelease(null);
    try {
      const res = await openInEditorWithHold({
        taskNumber: entity.number, taskCode: entity.code, part: activeRun.part,
        runId: activeRun.id, branch: activeRun.branch, file: targetFile, line: targetLine,
        alreadyHeld: Boolean(holdState?.holdActive),
      });
      toast.success(
        res.file
          ? t("diff.hold.openedFileToast", { file: res.line ? `${res.file}:${res.line}` : res.file, editor: res.editorName })
          : t("diff.hold.openedToast", { editor: res.editorName }),
      );
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      if (err instanceof HoldEditorLaunchError) {
        const text = t("diff.hold.editorFailedHeld", { error: msg });
        setError(text); toast.warning(text);
      } else {
        setError(msg); toast.error(msg);
      }
    } finally {
      setBusy(null);
    }
  }, [activeRun, allowLocalTools, defaultFile, defaultLine, entity.code, entity.number, holdState?.holdActive, isLive, t]);

  const releaseHold = React.useCallback(async () => {
    if (!activeRun || !isLive) return;
    setBusy("release"); setError("");
    try {
      const res = await releaseRunHold({ taskCode: entity.code, part: activeRun.part, runId: activeRun.id });
      setLastRelease({ changedCount: res.changedFiles.length, treeSha: res.checkpointTreeSha, a0Invalidated: res.a0Invalidated });
      toast.success(t("diff.hold.releasedToast"));
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setError(msg); toast.error(msg);
    } finally {
      setBusy(null);
    }
  }, [activeRun, entity.code, isLive, t]);

  return { activeRun, holdState, allowLocalTools, canOpenInEditor, busy, error, lastRelease, defaultFile, defaultLine, openFileInEditor, releaseHold };
}

export interface DiffHoldBannerViewProps {
  runId: number;
  part: string;
  branch: string;
  holdActive: boolean;
  leaseFingerprint?: string;
  allowLocalTools: boolean;
  busy: "enter" | "release" | null;
  error?: string;
  lastRelease?: DiffHoldReleaseSummary | null;
  targetFile?: string;
  targetLine?: number;
  onOpenInEditor: () => void;
  onReleaseHold: () => void;
}

function DiffHoldBannerActions({
  holdActive, allowLocalTools, busy, shortTarget, onOpenInEditor, onReleaseHold,
}: {
  holdActive: boolean; allowLocalTools: boolean; busy: "enter" | "release" | null;
  shortTarget?: string; onOpenInEditor: () => void; onReleaseHold: () => void;
}) {
  const t = useT();
  return (
    <div className="flex shrink-0 items-center gap-1.5">
      {holdActive ? (
        <>
          {allowLocalTools && (
            <Button type="button" variant="outline" size="xs" data-diff-hold-open-editor="true" disabled={busy !== null} onClick={onOpenInEditor} title={shortTarget}>
              <CodeXml className="size-3" aria-hidden="true" />
              <span>{t("diff.hold.reopenInEditor")}</span>
            </Button>
          )}
          <Button type="button" variant="primary" size="xs" data-diff-hold-release="true" disabled={busy !== null} onClick={onReleaseHold}>
            <LockOpen className="size-3" aria-hidden="true" />
            <span>{busy === "release" ? t("diff.hold.releasing") : t("diff.hold.releaseButton")}</span>
          </Button>
        </>
      ) : (
        allowLocalTools && (
          <Button type="button" variant="outline" size="xs" data-diff-hold-open-editor="true" disabled={busy !== null} onClick={onOpenInEditor} title={shortTarget}>
            <CodeXml className="size-3" aria-hidden="true" />
            <span>{busy === "enter" ? t("diff.hold.entering") : t("diff.hold.openInEditor")}</span>
          </Button>
        )
      )}
    </div>
  );
}

export function DiffHoldBannerView(props: DiffHoldBannerViewProps) {
  const { runId, part, branch, holdActive, leaseFingerprint, allowLocalTools, busy, error, lastRelease, targetFile, targetLine, onOpenInEditor, onReleaseHold } = props;
  const t = useT();
  const shortFp = leaseFingerprint?.trim().slice(0, 8);
  const shortTarget = targetFile ? (targetLine && targetLine > 0 ? `${targetFile}:${targetLine}` : targetFile) : undefined;

  return (
    <div
      data-diff-hold-banner="true"
      data-hold-active={holdActive ? "true" : "false"}
      data-hold-run={runId}
      className={cn(
        "shrink-0 border-b px-4 py-2 text-[11.5px] sm:px-5",
        holdActive ? "border-warning-border bg-warning-bg/45 text-foreground" : "border-border-subtle bg-surface-subtle/35 text-foreground",
      )}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 flex-wrap items-center gap-1.5">
          <Badge variant={holdActive ? "warning" : "outline"} mono data-diff-hold-status="true">
            {holdActive ? <Lock className="mr-1 size-2.5 shrink-0" aria-hidden="true" /> : <ShieldCheck className="mr-1 size-2.5 shrink-0" aria-hidden="true" />}
            {holdActive ? t("diff.hold.activeBadge") : t("diff.hold.leaseReadyBadge")}
          </Badge>
          <span className="font-mono text-[11px] font-semibold text-foreground">{part}</span>
          <span className="max-w-[200px] truncate font-mono text-[11px] text-muted-foreground" title={branch}>{branch}</span>
          {shortFp && (
            <span data-diff-lease-fingerprint={shortFp} className="hidden sm:inline rounded bg-surface-subtle px-1.5 py-0 font-mono text-[10px] text-muted-foreground">
              lease:{shortFp}
            </span>
          )}
          {holdActive && <span className="text-[11.5px] text-foreground-secondary">{t("diff.hold.activeBanner")}</span>}
          {!holdActive && lastRelease && (
            <span data-diff-hold-released-notice="true" className="text-[11px] text-muted-foreground">
              {lastRelease.changedCount > 0 ? t("diff.hold.releasedNotice", { count: lastRelease.changedCount }) : t("diff.hold.releasedNoChanges")}
              {lastRelease.treeSha ? ` · ${lastRelease.treeSha.slice(0, 7)}` : ""}
            </span>
          )}
          {!holdActive && !allowLocalTools && <span className="text-[11px] text-muted-foreground">{t("diff.hold.remoteHint")}</span>}
        </div>
        <DiffHoldBannerActions
          holdActive={holdActive} allowLocalTools={allowLocalTools} busy={busy}
          shortTarget={shortTarget} onOpenInEditor={onOpenInEditor} onReleaseHold={onReleaseHold}
        />
      </div>
      {error && <p role="alert" className="mt-1.5 text-[11px] text-danger-fg">{error}</p>}
    </div>
  );
}

export function DiffHoldBanner({ controller }: { controller: DiffSheetHoldController }) {
  if (!controller.activeRun) return null;
  const holdActive = Boolean(controller.holdState?.holdActive);
  if (!holdActive && !controller.canOpenInEditor && !controller.lastRelease) {
    return null;
  }
  return (
    <DiffHoldBannerView
      runId={controller.activeRun.id}
      part={controller.activeRun.part}
      branch={controller.activeRun.branch}
      holdActive={holdActive}
      leaseFingerprint={controller.holdState?.leaseFingerprint}
      allowLocalTools={controller.allowLocalTools}
      busy={controller.busy}
      error={controller.error}
      lastRelease={controller.lastRelease}
      targetFile={controller.defaultFile}
      targetLine={controller.defaultLine}
      onOpenInEditor={() => void controller.openFileInEditor()}
      onReleaseHold={() => void controller.releaseHold()}
    />
  );
}
