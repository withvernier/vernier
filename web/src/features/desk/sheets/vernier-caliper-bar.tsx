import { Box, CheckCircle2, FileCode2 } from "lucide-react";
import * as React from "react";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import type { DiffFocusTarget } from "@/features/stream/stream-diff-pane";
import { isProposal, needsQuarantine } from "@/features/task-timeline/timeline";
import { cn } from "@/lib/cn";
import { t, useT } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import type {
  EntityBlastRadius,
  EntityCalibration,
} from "@/lib/vernier-insights";
import { hasWorkResultContent } from "./entity-result-card";
import { CaliperMergeErrorBanner } from "./vernier-caliper-error";
import {
  CaliperArtifactDock,
  CaliperAxesList,
  CaliperCollisionsList,
  CaliperHeaderButton,
  CaliperMergeBar,
  PrimaryCollisionStrip,
} from "./vernier-caliper-sections";

interface VernierCaliperBarProps {
  entity: StreamEntity;
  calibration: EntityCalibration;
  blastRadius: EntityBlastRadius;
  progress?: { done: number; total: number; percent: number } | null;
  hasSpecOrPlan: boolean;
  diffOpen: boolean;
  specOpen: boolean;
  isMutating?: boolean;
  cleanupWorktree?: boolean;
  onCleanupWorktreeChange?: (checked: boolean) => void;
  onOpenDiffSheet: (focusTarget?: DiffFocusTarget) => void;
  onOpenSpecSheet: () => void;
  onOpenC4Node?: (nodeId: string) => void;
  onOpenRelatedTask: (code: string) => void;
  onOpenPeerDiff?: (peerCode: string, filePath: string) => void;
  onHoverLinkSheet?: (sheetId: string | null) => void;
  mergeError?: string;
  onRetryMerge?: () => void;
  onReturnWithError?: (errorText: string) => void;
  onDismissMergeError?: () => void;
}

function CaliperCompletedRow({
  entity,
  blastRadius,
  diffOpen,
  onOpenDiffSheet,
  onOpenC4Node,
  onHoverLinkSheet,
}: Pick<
  VernierCaliperBarProps,
  | "entity"
  | "blastRadius"
  | "diffOpen"
  | "onOpenDiffSheet"
  | "onOpenC4Node"
  | "onHoverLinkSheet"
>) {
  const tr = useT();
  const hasResultCard = hasWorkResultContent(entity);
  if (hasResultCard) {
    if (blastRadius.c4Nodes.length === 0) return null;
    return (
      <div className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2 text-[11.5px]">
        <span className="text-[11px] font-medium text-muted-foreground">
          {tr("sheet.boundariesLabel")}
        </span>
        <div className="flex flex-wrap items-center gap-1">
          {blastRadius.c4Nodes.slice(0, 4).map((node) => (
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
      </div>
    );
  }
  const evidence = entity.reviewItem?.evidence?.length
    ? entity.reviewItem.evidence
    : entity.liveRef?.evidence?.length
      ? entity.liveRef.evidence
      : entity.history.flatMap((h) => h.evidence ?? []);
  const passed = evidence.filter((e) => e.status === "passed").length;
  const countSuffix =
    evidence.length > 0
      ? ` (${passed}/${evidence.length})`
      : entity.parts.length > 0
        ? ` (${entity.parts.length}/${entity.parts.length})`
        : "";
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5 text-[12px]">
      <span className="inline-flex min-w-0 items-center gap-2 font-medium text-foreground">
        <CheckCircle2 className="size-3.5 shrink-0 text-success-fg" />
        <span className="truncate">
          {tr("sheet.caliperChecksPassed", { suffix: countSuffix })}
        </span>
      </span>
      <div className="flex shrink-0 items-center gap-1">
        {entity.hasDiff && (
          <button
            type="button"
            data-flow-launcher={`diff:${entity.code}`}
            onClick={() => onOpenDiffSheet({ section: "summary" })}
            onMouseEnter={() => onHoverLinkSheet?.(`diff:${entity.code}`)}
            onMouseLeave={() => onHoverLinkSheet?.(null)}
            className={cn(
              "inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-[11px] font-medium transition-colors cursor-pointer",
              diffOpen
                ? "border-border bg-surface-subtle text-foreground"
                : "border-transparent text-muted-foreground hover:border-border-subtle hover:bg-surface-subtle/70 hover:text-foreground",
            )}
          >
            <FileCode2 className="size-3 shrink-0" />
            {tr("nav.result")}
          </button>
        )}
      </div>
    </div>
  );
}

function summarizeCalibration(calibration: EntityCalibration): string {
  if (calibration.activeCollisions.length > 0) {
    const n = calibration.activeCollisions.length;
    return n === 1
      ? t("sheet.caliperPathCollision")
      : t("sheet.caliperCollisionsCount", { count: n });
  }
  const firstDrift = calibration.axes.find((a) => a.status === "drift");
  if (firstDrift) return `${firstDrift.label}: ${firstDrift.reality}`;
  const firstPending = calibration.axes.find((a) => a.status === "pending");
  if (firstPending) return `${firstPending.label}: ${firstPending.reality}`;
  if (calibration.status !== "calibrated") {
    return t("sheet.caliperNoFreshChecks");
  }
  const passed = calibration.axes.filter((a) => a.status === "aligned").length;
  return t("sheet.caliperCalibrated", { passed, total: calibration.axes.length });
}

function resolveCaliperMode(
  entity: StreamEntity,
  calibration: EntityCalibration,
  mergeError: string | undefined,
  showMergeControls: boolean,
): "hidden" | "completed" | "full" {
  const hasCollisionsOrDiscrepancy =
    calibration.activeCollisions.length > 0 ||
    calibration.plannedOverlaps.length > 0 ||
    calibration.driftCount > 0 ||
    Boolean(entity.discrepancy) ||
    Boolean(entity.quarantined);
  const hasResultHero = hasWorkResultContent(entity);

  if (
    needsQuarantine(entity) &&
    calibration.activeCollisions.length === 0 &&
    !mergeError
  ) {
    return "hidden";
  }
  const isClosedNonDone =
    Boolean(entity.closedStatus) &&
    entity.closedStatus !== "done" &&
    entity.state !== "evidence_complete";
  if (
    isClosedNonDone &&
    calibration.activeCollisions.length === 0 &&
    !entity.discrepancy
  ) {
    return "hidden";
  }
  const isPreCodeStage =
    isProposal(entity) ||
    (entity.state === "needs_plan" && entity.parts.length === 0);
  if (
    isPreCodeStage &&
    !hasCollisionsOrDiscrepancy &&
    !mergeError &&
    !showMergeControls
  ) {
    return "hidden";
  }
  // When WorkResultSummaryCard hero is rendered (including merge_due / completed),
  // hide CaliperBar completely unless there is an actual collision, drift, or mergeError.
  if (hasResultHero && !hasCollisionsOrDiscrepancy && !mergeError) {
    return "hidden";
  }
  // Never render an empty "Не проверено" box when there are no collisions, no drift,
  // no mergeError, and no verified boundary calibration yet (e.g. results_due with 0 commits).
  if (
    !hasCollisionsOrDiscrepancy &&
    !mergeError &&
    !showMergeControls &&
    calibration.status !== "calibrated"
  ) {
    return "hidden";
  }
  const isCompletedTask =
    !entity.isPending &&
    (entity.state === "evidence_complete" ||
      entity.state === "merged" ||
      entity.state === "done" ||
      entity.closedStatus === "done");
  if (
    isCompletedTask &&
    calibration.activeCollisions.length === 0 &&
    !entity.discrepancy &&
    !entity.quarantined &&
    calibration.driftCount === 0 &&
    !mergeError
  ) {
    return "completed";
  }
  return "full";
}

function CaliperExpandedBody({
  props,
  expanded,
  showMergeControls,
  showArtifactRow,
}: {
  props: VernierCaliperBarProps;
  expanded: boolean;
  showMergeControls: boolean;
  showArtifactRow: boolean;
}) {
  const { entity, calibration, blastRadius, hasSpecOrPlan } = props;
  return (
    <>
      <SmoothCollapse
        open={expanded}
        className={!expanded ? "!border-t-0" : undefined}
      >
        <div>
          <CaliperAxesList
            axes={calibration.axes}
            blastRadius={blastRadius}
            onOpenDiffSheet={props.onOpenDiffSheet}
            onOpenSpecSheet={props.onOpenSpecSheet}
            onOpenC4Node={props.onOpenC4Node}
          />
          <CaliperCollisionsList
            entityCode={entity.code}
            activeCollisions={calibration.activeCollisions}
            plannedOverlaps={calibration.plannedOverlaps}
            onOpenRelatedTask={props.onOpenRelatedTask}
            onOpenPeerDiff={props.onOpenPeerDiff}
            onHoverLinkSheet={props.onHoverLinkSheet}
          />
        </div>
      </SmoothCollapse>

      {props.mergeError && (
        <CaliperMergeErrorBanner
          mergeError={props.mergeError}
          isMutating={props.isMutating}
          onRetryMerge={props.onRetryMerge}
          onReturnWithError={props.onReturnWithError}
          onDismissMergeError={props.onDismissMergeError}
        />
      )}

      {showMergeControls && entity.liveRef?.merge && (
        <CaliperMergeBar
          mergeMode={entity.liveRef.merge.mergeMode}
          cleanupWorktree={props.cleanupWorktree}
          isMutating={props.isMutating}
          onCleanupWorktreeChange={props.onCleanupWorktreeChange}
        />
      )}

      {showArtifactRow && (
        <CaliperArtifactDock
          entity={entity}
          blastRadius={blastRadius}
          progress={props.progress}
          hasSpecOrPlan={hasSpecOrPlan}
          diffOpen={props.diffOpen}
          specOpen={props.specOpen}
          onOpenDiffSheet={props.onOpenDiffSheet}
          onOpenSpecSheet={props.onOpenSpecSheet}
          onOpenC4Node={props.onOpenC4Node}
          onHoverLinkSheet={props.onHoverLinkSheet}
        />
      )}
    </>
  );
}

/**
 * Unified Swiss-precision Task Passport Card.
 * Consolidates Vernier calibration, active collisions, L4 merge options,
 * Plan/Diff sheet launchers, and C4 blast-radius links into ONE calm card
 * with hairline dividers — zero stacked mini-boxes, zero clipping at 360px.
 */
export function VernierCaliperBar(props: VernierCaliperBarProps) {
  const tr = useT();
  const { entity, calibration, blastRadius, hasSpecOrPlan } = props;
  const [expanded, setExpanded] = React.useState(false);

  React.useEffect(() => {
    setExpanded(false);
  }, [entity.code]);

  const summaryPhrase = React.useMemo(
    () => summarizeCalibration(calibration),
    [calibration, tr],
  );
  const showMergeControls = Boolean(
    entity.isPending && !entity.closedStatus && entity.liveRef?.merge,
  );
  const mode = resolveCaliperMode(
    entity,
    calibration,
    props.mergeError,
    showMergeControls,
  );
  if (mode === "hidden") return null;
  if (mode === "completed") {
    const completedRow = (
      <CaliperCompletedRow
        entity={entity}
        blastRadius={blastRadius}
        diffOpen={props.diffOpen}
        onOpenDiffSheet={props.onOpenDiffSheet}
        onOpenC4Node={props.onOpenC4Node}
        onHoverLinkSheet={props.onHoverLinkSheet}
      />
    );
    if (hasWorkResultContent(entity) && blastRadius.c4Nodes.length === 0) {
      return null;
    }
    return (
      <section
        data-task-passport={entity.code}
        data-calibration-status="calibrated"
        className="overflow-hidden rounded-xl border border-border-subtle bg-surface"
      >
        {completedRow}
      </section>
    );
  }

  const primaryCollision = calibration.activeCollisions[0];
  const primaryPeer = primaryCollision
    ? primaryCollision.aCode === entity.code
      ? primaryCollision.bCode
      : primaryCollision.aCode
    : null;
  const showArtifactRow =
    blastRadius.c4Nodes.length > 0 ||
    (entity.hasDiff && !hasWorkResultContent(entity));
  const hasAlert =
    calibration.status === "drift" ||
    calibration.activeCollisions.length > 0 ||
    Boolean(props.mergeError);
  const cardBorderClass = hasAlert
    ? "border-danger-border/75"
    : "border-border-subtle";

  return (
    <section
      data-task-passport={entity.code}
      data-calibration-status={calibration.status}
      className={cn(
        "overflow-hidden rounded-xl border bg-surface divide-y divide-border-subtle/70",
        cardBorderClass,
      )}
    >
      <CaliperHeaderButton
        expanded={expanded}
        onToggle={() => setExpanded((v) => !v)}
        summaryPhrase={summaryPhrase}
        calibration={calibration}
      />

      {!expanded && primaryCollision && primaryPeer && (
        <PrimaryCollisionStrip
          primaryCollision={primaryCollision}
          primaryPeer={primaryPeer}
          activeCollisionCount={calibration.activeCollisions.length}
          hasDiff={entity.hasDiff}
          onOpenDiffSheet={props.onOpenDiffSheet}
          onOpenRelatedTask={props.onOpenRelatedTask}
          onOpenPeerDiff={props.onOpenPeerDiff}
          onHoverLinkSheet={props.onHoverLinkSheet}
        />
      )}

      <CaliperExpandedBody
        props={props}
        expanded={expanded}
        showMergeControls={showMergeControls}
        showArtifactRow={showArtifactRow}
      />
    </section>
  );
}
