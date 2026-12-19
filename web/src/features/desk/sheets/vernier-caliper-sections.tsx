import {
  AlertTriangle,
  ArrowUpRight,
  Box,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Clock,
  FileCode2,
  GitMerge,
  Layers,
} from "lucide-react";
import type { DiffFocusTarget } from "@/features/stream/stream-diff-pane";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import type {
  EntityBlastRadius,
  EntityCalibration,
  StreamCollision,
} from "@/lib/vernier-insights";

function shortFileName(path: string): string {
  const clean = path.replace(/\/+$/, "");
  const parts = clean.split("/");
  return parts.length >= 2 ? parts.slice(-2).join("/") : clean;
}

interface CaliperHeaderButtonProps {
  expanded: boolean;
  onToggle: () => void;
  summaryPhrase: string;
  calibration: EntityCalibration;
}

export function CaliperHeaderButton({
  expanded,
  onToggle,
  summaryPhrase,
  calibration,
}: CaliperHeaderButtonProps) {
  const tr = useT();
  const hasAlert =
    calibration.status === "drift" || calibration.activeCollisions.length > 0;
  const statusIcon = hasAlert ? (
    <AlertTriangle className="size-3.5 shrink-0 text-danger-fg" />
  ) : calibration.status === "calibrated" ? (
    <CheckCircle2 className="size-3.5 shrink-0 text-success-fg" />
  ) : (
    <Clock className="size-3.5 shrink-0 text-muted-foreground" />
  );

  return (
    <button
      type="button"
      onClick={onToggle}
      aria-expanded={expanded}
      className="flex w-full items-center justify-between gap-2 px-3.5 py-2.5 text-left transition-colors hover:bg-surface-subtle/45 cursor-pointer"
    >
      <div className="flex min-w-0 items-center gap-2">
        {statusIcon}
        <span
          className={cn(
            "min-w-0 truncate text-[12px]",
            hasAlert
              ? "font-medium text-danger-fg"
              : calibration.status === "calibrated"
                ? "font-medium text-foreground"
                : "text-foreground-secondary",
          )}
        >
          {summaryPhrase}
        </span>
      </div>

      <span className="inline-flex shrink-0 items-center gap-1 text-[11px] text-muted-foreground">
        {!expanded &&
          calibration.plannedOverlaps.length > 0 &&
          calibration.activeCollisions.length === 0 && (
            <span className="hidden @[400px]:inline font-mono text-[10px]">
              {tr("sheet.caliperQueueCount", {
                count: calibration.plannedOverlaps.length,
              })}
            </span>
          )}
        <span className="hidden @[360px]:inline text-[10.5px]">
          {expanded ? tr("common.hide") : tr("sheet.caliperCheck")}
        </span>
        {expanded ? (
          <ChevronDown className="size-3.5" />
        ) : (
          <ChevronRight className="size-3.5" />
        )}
      </span>
    </button>
  );
}

interface PrimaryCollisionStripProps {
  primaryCollision: StreamCollision;
  primaryPeer: string;
  activeCollisionCount: number;
  hasDiff: boolean;
  onOpenDiffSheet: (focusTarget?: DiffFocusTarget) => void;
  onOpenRelatedTask: (code: string) => void;
  onOpenPeerDiff?: (peerCode: string, filePath: string) => void;
  onHoverLinkSheet?: (sheetId: string | null) => void;
}

export function PrimaryCollisionStrip({
  primaryCollision,
  primaryPeer,
  activeCollisionCount,
  hasDiff,
  onOpenDiffSheet,
  onOpenRelatedTask,
  onOpenPeerDiff,
  onHoverLinkSheet,
}: PrimaryCollisionStripProps) {
  const tr = useT();
  const firstPath = primaryCollision.sharedPaths[0];
  const extraCount =
    activeCollisionCount > 1 ? ` (+${activeCollisionCount - 1})` : "";
  return (
    <div
      data-passport-link={`entity:${primaryPeer}`}
      onMouseEnter={() => onHoverLinkSheet?.(`entity:${primaryPeer}`)}
      onMouseLeave={() => onHoverLinkSheet?.(null)}
      className="flex items-center justify-between gap-2 bg-danger-bg/20 px-3.5 py-2 text-[11.5px] transition-colors"
    >
      <div className="flex min-w-0 items-center gap-1.5">
        <span className="shrink-0 font-mono font-bold text-danger-fg">≠</span>
        <span className="shrink-0 font-mono font-semibold text-foreground">
          {primaryPeer}
        </span>
        {firstPath &&
          (hasDiff ? (
            <button
              type="button"
              onClick={() => onOpenDiffSheet({ filePath: firstPath })}
              title={tr("sheet.caliperOpenInDiff", { path: firstPath })}
              className="min-w-0 truncate font-mono text-[10.5px] text-muted-foreground underline decoration-border-strong underline-offset-2 hover:text-foreground cursor-pointer"
            >
              · {shortFileName(firstPath)}
              {extraCount}
            </button>
          ) : (
            <span className="min-w-0 truncate font-mono text-[10.5px] text-muted-foreground">
              · {shortFileName(firstPath)}
              {extraCount}
            </span>
          ))}
      </div>
      <div className="flex shrink-0 items-center gap-1">
        {onOpenPeerDiff && firstPath && (
          <button
            type="button"
            onClick={() => onOpenPeerDiff(primaryPeer, firstPath)}
            title={tr("sheet.caliperOpenConflictFileInPeerDiff", {
              path: firstPath,
              peer: primaryPeer,
            })}
            className="inline-flex shrink-0 items-center gap-0.5 rounded-md border border-danger-border/60 bg-surface/80 px-1.5 py-0.5 text-[10.5px] font-medium text-danger-fg transition-colors hover:bg-surface cursor-pointer"
          >
            <FileCode2 className="size-2.5" />
            {tr("sheet.caliperFile")}
          </button>
        )}
        <button
          type="button"
          onClick={() => onOpenRelatedTask(primaryPeer)}
          className="inline-flex shrink-0 items-center gap-0.5 rounded-md px-1.5 py-0.5 text-[11px] font-medium text-foreground transition-colors hover:bg-surface-subtle cursor-pointer"
        >
          {tr("common.open")}
          <ArrowUpRight className="size-3" />
        </button>
      </div>
    </div>
  );
}

interface CaliperAxesListProps {
  axes: EntityCalibration["axes"];
  blastRadius: EntityBlastRadius;
  onOpenDiffSheet: (focusTarget?: DiffFocusTarget) => void;
  onOpenSpecSheet: () => void;
  onOpenC4Node?: (nodeId: string) => void;
}

export function CaliperAxesList({
  axes,
  blastRadius,
  onOpenDiffSheet,
  onOpenSpecSheet,
  onOpenC4Node,
}: CaliperAxesListProps) {
  return (
    <div className="divide-y divide-border-subtle/60">
      {axes.map((ax) => {
        const interactive = Boolean(
          ax.target && (ax.target !== "c4" || blastRadius.c4Nodes[0]),
        );
        const rowClass = cn(
          "flex w-full items-center justify-between gap-3 px-3.5 py-2 text-left text-[11.5px] transition-colors",
          interactive && "hover:bg-surface-subtle/50 cursor-pointer",
        );
        const content = (
          <>
            <div className="flex min-w-0 items-baseline gap-2.5">
              <span className="w-[84px] shrink-0 text-[11px] font-medium text-muted-foreground">
                {ax.label}
              </span>
              <span className="min-w-0 truncate text-[11.5px] text-foreground-secondary">
                {ax.intent}
              </span>
            </div>
            <span
              className={cn(
                "inline-flex shrink-0 items-center gap-1 font-mono text-[11px] font-medium tabular-nums",
                ax.status === "drift"
                  ? "font-semibold text-danger-fg"
                  : ax.status === "aligned"
                    ? "text-success-fg"
                    : "text-muted-foreground",
              )}
            >
              <span>{ax.reality}</span>
              {interactive && (
                <ArrowUpRight className="size-3 text-muted-foreground/60" />
              )}
            </span>
          </>
        );
        return interactive ? (
          <button
            key={ax.id}
            type="button"
            onClick={() => {
              if (ax.target === "diff") onOpenDiffSheet();
              else if (ax.target === "spec") onOpenSpecSheet();
              else if (ax.target === "c4" && blastRadius.c4Nodes[0]) {
                onOpenC4Node?.(blastRadius.c4Nodes[0].id);
              }
            }}
            className={rowClass}
          >
            {content}
          </button>
        ) : (
          <div key={ax.id} className={rowClass}>
            {content}
          </div>
        );
      })}
    </div>
  );
}

interface CaliperCollisionsListProps {
  entityCode: string;
  activeCollisions: StreamCollision[];
  plannedOverlaps: StreamCollision[];
  onOpenRelatedTask: (code: string) => void;
  onOpenPeerDiff?: (peerCode: string, filePath: string) => void;
  onHoverLinkSheet?: (sheetId: string | null) => void;
}

export function CaliperCollisionsList({
  entityCode,
  activeCollisions,
  plannedOverlaps,
  onOpenRelatedTask,
  onOpenPeerDiff,
  onHoverLinkSheet,
}: CaliperCollisionsListProps) {
  const tr = useT();
  if (activeCollisions.length === 0 && plannedOverlaps.length === 0)
    return null;
  return (
    <div className="space-y-1 border-t border-border-subtle/70 px-3.5 py-2">
      <div className="text-[10.5px] font-medium text-muted-foreground">
        {activeCollisions.length > 0
          ? tr("sheet.caliperPathOverlaps")
          : tr("sheet.caliperPlannedOverlaps")}
      </div>
      {[...activeCollisions, ...plannedOverlaps].slice(0, 6).map((c) => {
        const other = c.aCode === entityCode ? c.bCode : c.aCode;
        const isActive = c.kind !== "planned_overlap";
        return (
          <div
            key={c.id}
            onMouseEnter={() => onHoverLinkSheet?.(`entity:${other}`)}
            onMouseLeave={() => onHoverLinkSheet?.(null)}
            className="flex items-center justify-between gap-2 py-0.5 text-[11px]"
          >
            <span className="min-w-0 truncate text-muted-foreground">
              <span
                className={cn(
                  "mr-1.5 font-mono",
                  isActive
                    ? "font-semibold text-danger-fg"
                    : "text-muted-foreground",
                )}
              >
                {isActive ? "≠" : "◇"} {other}
              </span>
              <span className="font-mono text-[10.5px]">
                {c.sharedPaths.map(shortFileName).join(", ")}
              </span>
            </span>
            <div className="flex shrink-0 items-center gap-1.5">
              {onOpenPeerDiff && c.sharedPaths[0] && (
                <button
                  type="button"
                  onClick={() => onOpenPeerDiff(other, c.sharedPaths[0])}
                  title={tr("sheet.caliperOpenPeerDiffFile", {
                    peer: other,
                    path: c.sharedPaths[0],
                  })}
                  className="inline-flex shrink-0 items-center gap-0.5 text-[10.5px] font-medium text-muted-foreground hover:text-foreground cursor-pointer"
                >
                  <FileCode2 className="size-2.5" />
                  {tr("sheet.caliperFile")}
                </button>
              )}
              <button
                type="button"
                onClick={() => onOpenRelatedTask(other)}
                className="inline-flex shrink-0 items-center gap-0.5 text-[11px] font-medium text-foreground hover:underline cursor-pointer"
              >
                {tr("common.open")}
                <ArrowUpRight className="size-3" />
              </button>
            </div>
          </div>
        );
      })}
    </div>
  );
}

interface CaliperMergeBarProps {
  taskCode?: string;
  source?: string;
  target?: string;
  mergeMode?: string;
  cleanupWorktree?: boolean;
  isMutating?: boolean;
  onCleanupWorktreeChange?: (checked: boolean) => void;
}

export function CaliperMergeBar({
  mergeMode,
  cleanupWorktree,
  isMutating,
  onCleanupWorktreeChange,
}: CaliperMergeBarProps) {
  const tr = useT();
  return (
    <div className="bg-transparent">
      <div className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2 text-[11.5px]">
        <label className="flex min-w-0 items-center gap-2 text-foreground-secondary cursor-pointer select-none hover:text-foreground transition-colors">
          <input
            type="checkbox"
            data-merge-cleanup-worktree="true"
            checked={cleanupWorktree ?? false}
            disabled={isMutating}
            onChange={(e) => onCleanupWorktreeChange?.(e.target.checked)}
            className="size-3.5 shrink-0 rounded border-border accent-primary cursor-pointer"
          />
          <span className="truncate">{tr("sheet.caliperCleanupWorktree")}</span>
        </label>
        <span className="inline-flex shrink-0 items-center gap-1 rounded-md border border-border-subtle bg-surface-subtle/50 px-1.5 py-0.5 font-mono text-[10px] text-foreground-secondary">
          <GitMerge className="size-2.5 text-muted-foreground" />
          {mergeMode || "fast_forward"}
        </span>
      </div>
    </div>
  );
}

interface CaliperArtifactDockProps {
  entity: StreamEntity;
  blastRadius: EntityBlastRadius;
  progress?: { done: number; total: number; percent: number } | null;
  hasSpecOrPlan: boolean;
  diffOpen: boolean;
  specOpen: boolean;
  onOpenDiffSheet: (focusTarget?: DiffFocusTarget) => void;
  onOpenSpecSheet: () => void;
  onOpenC4Node?: (nodeId: string) => void;
  onHoverLinkSheet?: (sheetId: string | null) => void;
}

export function CaliperArtifactDock({
  entity,
  blastRadius,
  progress,
  hasSpecOrPlan,
  diffOpen,
  specOpen,
  onOpenDiffSheet,
  onOpenSpecSheet,
  onOpenC4Node,
  onHoverLinkSheet,
}: CaliperArtifactDockProps) {
  const tr = useT();
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 bg-transparent px-3.5 py-2">
      <div className="flex items-center gap-1">
        {hasSpecOrPlan && (
          <button
            type="button"
            data-flow-launcher={`spec:${entity.code}`}
            aria-label={
              progress
                ? tr("sheet.caliperPlanAndCriteriaProgress", {
                    done: progress.done,
                    total: progress.total,
                  })
                : tr("sheet.caliperPlanAndCriteria")
            }
            onClick={onOpenSpecSheet}
            onMouseEnter={() => onHoverLinkSheet?.(`spec:${entity.code}`)}
            onMouseLeave={() => onHoverLinkSheet?.(null)}
            className={cn(
              "inline-flex items-center gap-1.5 rounded-md border px-2 py-1 text-[11.5px] font-medium transition-colors cursor-pointer",
              specOpen
                ? "border-border bg-surface-subtle text-foreground"
                : "border-transparent bg-transparent text-muted-foreground hover:border-border-subtle hover:bg-surface-subtle/70 hover:text-foreground",
            )}
          >
            <Layers className="size-3 shrink-0" />
            <span>{tr("nav.plan")}</span>
            {progress && (
              <span className="font-mono text-[10.5px] tabular-nums text-muted-foreground">
                {progress.done}/{progress.total}
              </span>
            )}
          </button>
        )}
        {entity.hasDiff && (
          <button
            type="button"
            data-flow-launcher={`diff:${entity.code}`}
            onClick={() => onOpenDiffSheet()}
            onMouseEnter={() => onHoverLinkSheet?.(`diff:${entity.code}`)}
            onMouseLeave={() => onHoverLinkSheet?.(null)}
            className={cn(
              "inline-flex items-center gap-1.5 rounded-md border px-2 py-1 text-[11.5px] font-medium transition-colors cursor-pointer",
              diffOpen
                ? "border-border bg-surface-subtle text-foreground"
                : "border-transparent bg-transparent text-muted-foreground hover:border-border-subtle hover:bg-surface-subtle/70 hover:text-foreground",
            )}
          >
            <FileCode2 className="size-3 shrink-0" />
            <span>{tr("nav.diff")}</span>
            <span className="font-mono text-[10px] text-muted-foreground">
              D
            </span>
          </button>
        )}
      </div>

      {blastRadius.c4Nodes.length > 0 && (
        <div className="flex flex-wrap items-center gap-1">
          {blastRadius.c4Nodes.slice(0, 3).map((node) => (
            <button
              key={node.id}
              type="button"
              data-passport-link={`c4:${node.id}`}
              onClick={() => onOpenC4Node?.(node.id)}
              onMouseEnter={() => onHoverLinkSheet?.(`c4:${node.id}`)}
              onMouseLeave={() => onHoverLinkSheet?.(null)}
              title={tr("sheet.caliperOpenC4Sheet", {
                id: node.id,
                label: node.label,
              })}
              className="inline-flex items-center gap-1 rounded-md border border-border-subtle bg-surface-subtle/50 px-2 py-0.5 font-mono text-[10.5px] font-medium text-foreground-secondary transition-colors hover:border-border hover:bg-surface-subtle hover:text-foreground cursor-pointer"
            >
              <Box className="size-2.5 shrink-0 text-muted-foreground" />
              {node.id}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}
