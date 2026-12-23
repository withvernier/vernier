import {
  AlertTriangle,
  ArrowRight,
  CheckCircle2,
  FileCode2,
  GitBranch,
  GitCommitHorizontal,
  GitMerge,
} from "lucide-react";
import { DisclosureSection } from "@/components/ui/disclosure-section";
import { MarkdownProse } from "@/components/ui/markdown";
import type { DiffFocusTarget } from "@/features/stream/stream-diff-pane";
import { formatReadableProse } from "@/features/task-timeline/task-timeline-prose";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import {
  formatMergeModeLabel,
  type LatestResultMeta,
} from "./result-summary-helpers";

function ResultSummarySubtitle({
  partKey,
  commitSha,
  branch,
}: {
  partKey?: string;
  commitSha: string;
  branch: string;
}) {
  return (
    <>
      {partKey && (
        <>
          <span aria-hidden="true" className="opacity-45">
            ·
          </span>
          <span className="font-mono font-medium text-foreground-secondary">
            {partKey}
          </span>
        </>
      )}
      {commitSha && (
        <>
          <span aria-hidden="true" className="opacity-45">
            ·
          </span>
          <span className="inline-flex items-center gap-1 font-mono text-foreground-secondary">
            <GitCommitHorizontal className="size-3 shrink-0 opacity-70" />
            <span>{commitSha.slice(0, 7)}</span>
          </span>
        </>
      )}
      {branch && (
        <>
          <span aria-hidden="true" className="opacity-45">
            ·
          </span>
          <span className="inline-flex min-w-0 max-w-[165px] items-center gap-1 font-mono">
            <GitBranch className="size-3 shrink-0 opacity-70" />
            <span className="truncate">{branch}</span>
          </span>
        </>
      )}
    </>
  );
}

function BlockedPathPills({
  paths,
  dataAttr,
}: {
  paths: string[];
  dataAttr: "dirty" | "conflict";
}) {
  if (paths.length === 0) return null;
  const attr =
    dataAttr === "conflict"
      ? { "data-conflict-paths": paths.length }
      : { "data-dirty-paths": paths.length };
  return (
    <div {...attr} className="flex flex-wrap gap-1 pl-5">
      {paths.map((path) => (
        <span
          key={path}
          title={path}
          className="inline-flex h-5 max-w-full items-center truncate rounded-md border border-danger-border/50 bg-surface px-1.5 font-mono text-[10.5px] text-foreground-secondary"
        >
          {path}
        </span>
      ))}
    </div>
  );
}

function MergeBlockedNotice({
  reason,
  dirtyPaths,
  conflictPaths,
}: {
  reason: string;
  dirtyPaths: string[];
  conflictPaths: string[];
}) {
  return (
    <div
      data-merge-blocked="true"
      className="space-y-1.5 pt-1 text-[11.5px] text-danger-fg"
    >
      <div className="flex items-start gap-1.5 font-medium">
        <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
        <span>{reason}</span>
      </div>
      <BlockedPathPills paths={conflictPaths} dataAttr="conflict" />
      <BlockedPathPills paths={dirtyPaths} dataAttr="dirty" />
    </div>
  );
}

function ResultOverviewIcon({
  hasMerge,
  hasDanger,
  isAccepted,
}: {
  hasMerge: boolean;
  hasDanger: boolean;
  isAccepted: boolean;
}) {
  if (hasMerge) {
    return (
      <GitMerge
        className={cn("size-3.5", hasDanger ? "text-danger-fg" : "text-l4-fg")}
      />
    );
  }
  if (isAccepted) {
    return <CheckCircle2 className="size-3.5 text-success-fg" />;
  }
  return <FileCode2 className="size-3.5 text-l1-fg" />;
}

function ResultPartSwitcher({
  parts,
  activePartKey,
  onSelectPartKey,
}: {
  parts: LatestResultMeta["submittedParts"];
  activePartKey?: string;
  onSelectPartKey?: (partKey: string) => void;
}) {
  if (parts.length <= 1 || !onSelectPartKey) return null;
  const activeNorm = (activePartKey ?? "").trim().toLowerCase();
  return (
    <div
      data-result-part-switcher="true"
      className="inline-flex items-center gap-0.5 rounded-md border border-border/70 bg-surface-subtle/60 p-0.5"
    >
      {parts.map((part) => {
        const active = part.key.trim().toLowerCase() === activeNorm;
        return (
          <button
            key={part.key}
            type="button"
            data-result-part-tab={part.key}
            aria-pressed={active}
            onClick={(e) => {
              e.stopPropagation();
              onSelectPartKey(part.key);
            }}
            className={cn(
              "inline-flex h-5 items-center rounded px-1.5 font-mono text-[10.5px] font-medium transition-colors cursor-pointer",
              active
                ? "bg-surface text-foreground shadow-2xs ring-1 ring-border/70"
                : "text-muted-foreground hover:text-foreground",
            )}
          >
            {part.key}
          </button>
        );
      })}
    </div>
  );
}

function ResultOverviewDiffButton({
  entityCode,
  diffFilesCount,
  label,
  onOpenDiffSheet,
  onHoverLinkSheet,
}: {
  entityCode: string;
  diffFilesCount: number;
  label: string;
  onOpenDiffSheet: (focusTarget?: DiffFocusTarget) => void;
  onHoverLinkSheet?: (sheetId: string | null) => void;
}) {
  return (
    <button
      type="button"
      data-flow-launcher={`diff:${entityCode}`}
      data-open-work-result={entityCode}
      onClick={(e) => {
        e.stopPropagation();
        onOpenDiffSheet({ section: "diff" });
      }}
      onMouseEnter={() => onHoverLinkSheet?.(`diff:${entityCode}`)}
      onMouseLeave={() => onHoverLinkSheet?.(null)}
      className="inline-flex h-6 items-center gap-1 rounded-md border border-border/70 bg-surface/80 px-2 font-mono text-[11px] font-medium text-foreground-secondary transition-colors hover:border-border hover:bg-surface-hover hover:text-foreground cursor-pointer"
    >
      <span>{diffFilesCount > 0 ? `${label} (${diffFilesCount})` : label}</span>
      <ArrowRight className="size-3 shrink-0" />
    </button>
  );
}

function resolveMergeOverviewState(
  merge: NonNullable<StreamEntity["liveRef"]>["merge"],
  activeCollisionsCount: number,
  tr: ReturnType<typeof useT>,
) {
  const blockedReason = merge?.mergeBlocked?.trim() || "";
  const conflictPaths = (merge?.conflicts ?? []).filter((p): p is string =>
    Boolean(p?.trim()),
  );
  const dirtyPaths = (merge?.dirtyPaths ?? []).filter((p): p is string =>
    Boolean(p?.trim()),
  );
  const mergeBlocked = Boolean(
    blockedReason || merge?.canMerge === false || merge?.conflicts?.length,
  );
  const mergeMetaSegment =
    merge && !mergeBlocked
      ? activeCollisionsCount === 0
        ? tr("sheet.resultMergeCompactLine", {
            mode: formatMergeModeLabel(merge.mergeMode),
            target: merge.target || "main",
          })
        : `${formatMergeModeLabel(merge.mergeMode)} -> ${merge.target || "main"}`
      : null;
  return {
    blockedReason,
    conflictPaths,
    dirtyPaths,
    mergeBlocked,
    mergeMetaSegment,
  };
}

export function ResultOverviewCard({
  entity,
  meta,
  diffFilesCount,
  hasA4Failure,
  activeCollisionsCount,
  onSelectPartKey,
  onOpenDiffSheet,
  onHoverLinkSheet,
}: {
  entity: StreamEntity;
  meta: LatestResultMeta;
  diffFilesCount: number;
  hasA4Failure: boolean;
  activeCollisionsCount: number;
  onSelectPartKey?: (partKey: string) => void;
  onOpenDiffSheet: (focusTarget?: DiffFocusTarget) => void;
  onHoverLinkSheet?: (sheetId: string | null) => void;
}) {
  const tr = useT();
  const merge = meta.isMergeDue ? entity.liveRef?.merge : undefined;
  if (
    !meta.rawSummary &&
    !merge &&
    !meta.commitSha &&
    !meta.branch &&
    meta.submittedParts.length <= 1
  ) {
    return null;
  }

  const {
    blockedReason,
    conflictPaths,
    dirtyPaths,
    mergeBlocked,
    mergeMetaSegment,
  } = resolveMergeOverviewState(merge, activeCollisionsCount, tr);

  return (
    <DisclosureSection
      data-result-summary-card={entity.code}
      variant="hairline"
      defaultOpen
      divided={false}
      icon={
        <ResultOverviewIcon
          hasMerge={Boolean(merge)}
          hasDanger={mergeBlocked || hasA4Failure}
          isAccepted={meta.isAccepted}
        />
      }
      title={tr("nav.result")}
      subtitle={
        <ResultSummarySubtitle
          partKey={meta.latestPart?.key}
          commitSha={meta.commitSha}
          branch={meta.branch}
        />
      }
      headerActions={
        <>
          <ResultPartSwitcher
            parts={meta.submittedParts}
            activePartKey={meta.latestPart?.key}
            onSelectPartKey={onSelectPartKey}
          />
          <ResultOverviewDiffButton
            entityCode={entity.code}
            diffFilesCount={diffFilesCount}
            label={tr("nav.diff")}
            onOpenDiffSheet={onOpenDiffSheet}
            onHoverLinkSheet={onHoverLinkSheet}
          />
        </>
      }
    >
      <div className="space-y-2.5">
        {meta.rawSummary ? (
          <MarkdownProse
            content={formatReadableProse(meta.rawSummary)}
            className="text-[13px] leading-[1.6] text-foreground/90"
          />
        ) : (
          <p className="text-xs text-muted-foreground">
            {tr("sheet.resultNoSummary")}
          </p>
        )}

        {mergeMetaSegment && (
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted-foreground">
            <span className="inline-flex items-center gap-1.5">
              <GitMerge className="size-3.5 shrink-0 text-l4-fg" />
              <span>{mergeMetaSegment}</span>
            </span>
          </div>
        )}

        {merge && mergeBlocked && (
          <MergeBlockedNotice
            reason={blockedReason || tr("stream.statusMergeBlocked")}
            dirtyPaths={dirtyPaths}
            conflictPaths={conflictPaths}
          />
        )}
      </div>
    </DisclosureSection>
  );
}
