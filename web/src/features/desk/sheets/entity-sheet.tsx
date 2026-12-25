import { Box, GitBranch, MessageSquareQuote } from "lucide-react";
import * as React from "react";
import { useHydratedSheetEntity } from "@/api/desk/detail";
import { SelectionToolbar } from "@/components/dice/selection-toolbar";
import { DisclosureSection } from "@/components/ui/disclosure-section";
import { PlanMergeWarnings } from "@/features/desk/components/plan-merge-warnings";
import { isProposal } from "@/features/task-timeline/timeline";
import { useT } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { ScrollFade } from "@/lib/use-scroll-fade";
import {
  computeEntityBlastRadius,
  computeEntityCalibration,
} from "@/lib/vernier-insights";
import { AgentEscalationCard, hasActiveAgentEscalation } from "./agent-escalation-card";
import { EntityClaims } from "./entity-claims";
import { ConversationThread, EntityConversation } from "./entity-conversation";
import { EntityGitImpact } from "./entity-git-impact";
import { EntityOverview } from "./entity-overview";
import { EntityProvenanceFooter } from "./entity-provenance-footer";
import { hasWorkResultContent, WorkResultSummaryCard } from "./entity-result-card";
import { ScreenshotReview } from "./screenshot-remark";
import { EntityQuarantine } from "./entity-quarantine";
import { EntitySheetHeader } from "./entity-sheet-header";
import { type EntitySheetProps, useEntitySheet } from "./use-entity-sheet";
import { VernierCaliperBar } from "./vernier-caliper-bar";

function isAwaitingPlanApproval(entity: StreamEntity): boolean {
  if (entity.closedStatus) return false;
  const state = entity.state.trim().toLowerCase();
  if (
    state === "plan_review" ||
    state === "plan_pending" ||
    state === "awaiting_plan" ||
    state === "proposal"
  ) {
    return true;
  }
  if (isProposal(entity)) return true;
  return Boolean(
    entity.isPending &&
      entity.liveRef?.requestId &&
      !entity.liveRef?.partKey &&
      !entity.liveRef?.merge &&
      !entity.liveRef?.critical &&
      !entity.liveRef?.options?.length,
  );
}

function EntityActiveRunBanner({
  entity,
  c4Nodes,
  onOpenC4Node,
  onHoverLinkSheet,
}: {
  entity: StreamEntity;
  c4Nodes: ReturnType<typeof computeEntityBlastRadius>["c4Nodes"];
  onOpenC4Node?: (nodeId: string) => void;
  onHoverLinkSheet?: (sheetId: string | null) => void;
}) {
  const t = useT();
  const run = entity.runs[0];
  if (!run) return null;
  return (
    <div
      data-entity-live-worker="true"
      className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-info-border/75 bg-info-bg/35 px-3.5 py-2 text-xs"
    >
      <div className="flex min-w-0 items-center gap-2">
        <span
          className="relative flex size-2 shrink-0 items-center justify-center"
          aria-hidden="true"
        >
          <span className="absolute inline-flex size-full animate-ping rounded-full bg-info-fg/65 opacity-75" />
          <span className="relative inline-flex size-1.5 rounded-full bg-info-fg" />
        </span>
        <span className="shrink-0 font-medium text-info-fg">
          {t("sheet.agentWorking")}
        </span>
        {run.part && (
          <span className="inline-flex h-5 shrink-0 items-center rounded-md border border-info-border/70 bg-surface/85 px-1.5 font-mono text-[11px] font-medium leading-none text-info-fg">
            {run.part}
          </span>
        )}
        {run.branch && (
          <span className="inline-flex min-w-0 items-center gap-1 truncate font-mono text-[11px] text-foreground-secondary">
            <GitBranch className="size-3 shrink-0 opacity-70" />
            <span className="truncate">{run.branch}</span>
          </span>
        )}
        {entity.runs.length > 1 && (
          <span className="shrink-0 font-mono text-[10.5px] text-muted-foreground">
            +{entity.runs.length - 1}
          </span>
        )}
      </div>
      {c4Nodes.length > 0 && (
        <div className="flex shrink-0 flex-wrap items-center gap-1">
          {c4Nodes.slice(0, 2).map((node) => (
            <button
              key={node.id}
              type="button"
              data-passport-link={`c4:${node.id}`}
              onClick={() => onOpenC4Node?.(node.id)}
              onMouseEnter={() => onHoverLinkSheet?.(`c4:${node.id}`)}
              onMouseLeave={() => onHoverLinkSheet?.(null)}
              className="inline-flex h-5 items-center gap-1 rounded-md border border-border-subtle bg-surface/85 px-1.5 font-mono text-[11px] font-medium leading-none text-foreground-secondary transition-colors hover:border-border hover:text-foreground cursor-pointer"
            >
              <Box className="size-2.5 shrink-0 text-muted-foreground" />
              <span>C4 · {node.id}</span>
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

function EntityBlockerNotice({
  entity,
  c4Nodes,
  onOpenC4Node,
  onHoverLinkSheet,
}: {
  entity: StreamEntity;
  c4Nodes: ReturnType<typeof computeEntityBlastRadius>["c4Nodes"];
  onOpenC4Node?: (nodeId: string) => void;
  onHoverLinkSheet?: (sheetId: string | null) => void;
}) {
  if (entity.runs.length > 0 && !entity.closedStatus) {
    return (
      <EntityActiveRunBanner
        entity={entity}
        c4Nodes={c4Nodes}
        onOpenC4Node={onOpenC4Node}
        onHoverLinkSheet={onHoverLinkSheet}
      />
    );
  }
  return null;
}

function EntityPreviousRemarks({
  previousRemarks,
}: {
  previousRemarks: EntitySheetProps["previousRemarks"];
}) {
  const t = useT();
  if (!previousRemarks?.length) return null;
  return (
    <DisclosureSection
      data-previous-remarks="true"
      variant="hairline"
      defaultOpen={false}
      icon={<MessageSquareQuote className="size-3.5" />}
      title={t("sheet.previousRemarksSummary", { count: previousRemarks.length })}
    >
      <p className="py-1.5 text-[11.5px] text-muted-foreground">
        {t("sheet.previousRemarksHint")}
      </p>
      {previousRemarks.map((note) => (
        <div
          key={note.id}
          className="py-2 space-y-0.5 text-[12px] [overflow-wrap:anywhere]"
        >
          <code className="text-[11px] text-muted-foreground">{note.anchor}</code>
          <p className="whitespace-pre-wrap text-foreground-secondary">{note.note}</p>
        </div>
      ))}
    </DisclosureSection>
  );
}

function EntityConversationAndEvidence({
  props,
  sheet,
}: {
  props: EntitySheetProps;
  sheet: ReturnType<typeof useEntitySheet>;
}) {
  const { entity } = props;
  const isExternalOrigin =
    entity.origin === "external_human" || entity.origin === "external_ai";
  return (
    <>
      <EntityConversation
        hideThread={!isExternalOrigin}
        hideEscalation
        entity={entity}
        isMutating={props.isMutating}
        remarks={props.remarks}
        replyTargetId={props.replyTargetId}
        onOpenRelatedTask={props.onOpenRelatedTask}
        onSelectReplyTarget={props.onSelectReplyTarget}
        onQuoteToReply={props.onQuoteToReply}
        onUpdateRemark={props.onUpdateRemark}
        onDeleteRemark={props.onDeleteRemark}
        onPromoteRemarkToSpec={props.onPromoteRemarkToSpec}
        onOpenDiscrepancy={props.onOpenDiscrepancy}
        onVerifyQuote={props.onVerifyQuote}
        onUseInPlan={props.onUseInPlan}
        onDisputeQuote={props.onDisputeQuote}
        onAnswerQuestion={props.onAnswerQuestion}
        onDecideCritical={props.onDecideCritical}
        onOpenReturnDialog={props.onOpenReturnDialog}
        cleanupWorktree={props.cleanupWorktree}
        onCleanupWorktreeChange={props.onCleanupWorktreeChange}
        progress={sheet.progress}
        handleVerifyMessage={sheet.handleVerifyMessage}
        handleUseMessageInPlan={sheet.handleUseMessageInPlan}
        handleDisputeMessage={sheet.handleDisputeMessage}
        parentEntity={sheet.parentEntity}
        childEntities={entity.kind === "group" ? [] : sheet.childEntities}
      />
      <EntityClaims
        onAttestClaim={props.onAttestClaim}
        attestingClaimId={sheet.attestingClaimId}
        taskClaims={sheet.taskClaims}
        handleClaimAttest={sheet.handleClaimAttest}
        restoreHiddenClaims={sheet.restoreHiddenClaims}
        visibleClaims={sheet.visibleClaims}
        hiddenClaimsCount={sheet.hiddenClaimsCount}
      />
      {entity.kind !== "group" && (
        <ScreenshotReview.Provider value={props}>
          <EntityProvenanceFooter
            entity={entity}
            hideTopLevelArtifacts={hasWorkResultContent(entity)}
          />
        </ScreenshotReview.Provider>
      )}
      {!isExternalOrigin && (
        <div className="pt-2">
          <ConversationThread
            entity={entity}
            replyTargetId={props.replyTargetId}
            onSelectReplyTarget={props.onSelectReplyTarget}
            onQuoteToReply={props.onQuoteToReply}
            onOpenDiscrepancy={props.onOpenDiscrepancy}
            onVerifyQuote={props.onVerifyQuote}
            onUseInPlan={props.onUseInPlan}
            onDisputeQuote={props.onDisputeQuote}
            handleVerifyMessage={sheet.handleVerifyMessage}
            handleUseMessageInPlan={sheet.handleUseMessageInPlan}
            handleDisputeMessage={sheet.handleDisputeMessage}
          />
        </div>
      )}
    </>
  );
}

export const EntitySheet = React.memo(function EntitySheet(
  rawProps: EntitySheetProps,
) {
  const entity = useHydratedSheetEntity(rawProps.entity);
  const props = React.useMemo(
    () => (entity === rawProps.entity ? rawProps : { ...rawProps, entity }),
    [rawProps, entity],
  );
  const { allEntities, docs, graph } = props;
  const calibration = React.useMemo(
    () => computeEntityCalibration({ entity, allEntities, graph }),
    [entity, allEntities, graph],
  );
  const blastRadius = React.useMemo(
    () => computeEntityBlastRadius(entity, docs ?? []),
    [entity, docs],
  );
  const sheet = useEntitySheet(props);
  const mergeCheckWarnings = entity.taskItem?.mergeCheckWarnings;
  const showPlanMergeWarnings =
    Boolean(mergeCheckWarnings?.length) && isAwaitingPlanApproval(entity);
  return (
    <div className="flex h-full min-h-0 flex-col overflow-hidden">
      <EntitySheetHeader
        entity={entity}
        allEntities={allEntities}
        diffOpen={props.diffOpen}
        specOpen={props.specOpen}
        canClose={props.canClose}
        onOpenDiffSheet={props.onOpenDiffSheet}
        onOpenSpecSheet={props.onOpenSpecSheet}
        onOpenRelatedTask={props.onOpenRelatedTask}
        onFoldSheet={props.onFoldSheet}
        onCloseSheet={props.onCloseSheet}
        onOpenCloseDialog={props.onOpenCloseDialog}
        lc={sheet.lc}
        meta={sheet.meta}
        hasSpecOrPlan={sheet.hasSpecOrPlan}
      />
      <div
        ref={sheet.bodyScrollRef}
        className="@container min-h-0 flex-1 overflow-y-auto px-4 py-4 pb-6 sm:px-5"
      >
        <div ref={sheet.readerRef} className="mx-auto max-w-[760px] space-y-3">
          <EntityOverviewWithPassport
            props={props}
            sheet={sheet}
            calibration={calibration}
            blastRadius={blastRadius}
          />
          <EntityIntakePanels props={props} sheet={sheet} />
          <EntityPreviousRemarks previousRemarks={props.previousRemarks} />
          <EntityConversationAndEvidence props={props} sheet={sheet} />
        </div>

        <SelectionToolbar
          containerRef={sheet.readerRef}
          sourceLabel={entity.code}
          onAnnotate={props.onAddTextRemark}
          onVerifyQuote={props.onVerifyQuote}
          onUseInPlan={props.onUseInPlan}
          onDisputeQuote={props.onDisputeQuote}
          onQuoteReply={(quote) => props.onQuoteToReply(`> ${quote}\n\n`)}
        />
      </div>
      {showPlanMergeWarnings && (
        <ScrollFade
          fadeSize={16}
          data-entity-plan-merge-warnings="true"
          className="shrink-0 max-h-48 overflow-y-auto border-t border-border-subtle px-3.5 py-2.5 sm:px-5"
        >
          <div className="mx-auto max-w-[760px]">
            <PlanMergeWarnings warnings={mergeCheckWarnings} />
          </div>
        </ScrollFade>
      )}
    </div>
  );
});

function EntityOverviewWithPassport({
  props,
  sheet,
  calibration,
  blastRadius,
}: {
  props: EntitySheetProps;
  sheet: ReturnType<typeof useEntitySheet>;
  calibration: ReturnType<typeof computeEntityCalibration>;
  blastRadius: ReturnType<typeof computeEntityBlastRadius>;
}) {
  const { entity, allEntities } = props;
  const hasEscalation = hasActiveAgentEscalation(entity);
  return (
    <EntityOverview
      entity={entity}
      allEntities={allEntities}
      onOpenRelatedTask={props.onOpenRelatedTask}
      blockerNotice={
        <EntityBlockerNotice
          entity={entity}
          c4Nodes={blastRadius.c4Nodes}
          onOpenC4Node={props.onOpenC4Node}
          onHoverLinkSheet={props.onHoverLinkSheet}
        />
      }
      escalationSlot={
        hasEscalation ? (
          <AgentEscalationCard
            entity={entity}
            isMutating={props.isMutating}
            onAnswerQuestion={props.onAnswerQuestion}
            onDecideCritical={props.onDecideCritical}
            onOpenReturnDialog={props.onOpenReturnDialog}
          />
        ) : undefined
      }
      hideProvenance
      heroSlot={
        entity.kind !== "group" ? (
          <WorkResultSummaryCard
            entity={entity}
            diffOpen={props.diffOpen}
            activeCollisionsCount={calibration.activeCollisions.length}
            isMutating={props.isMutating}
            cleanupWorktree={props.cleanupWorktree}
            onCleanupWorktreeChange={props.onCleanupWorktreeChange}
            onOpenDiffSheet={props.onOpenDiffSheet}
            onHoverLinkSheet={props.onHoverLinkSheet}
          />
        ) : undefined
      }
      caliperSlot={
        entity.kind !== "group" ? (
          <VernierCaliperBar
            entity={entity}
            calibration={calibration}
            blastRadius={blastRadius}
            progress={sheet.progress}
            hasSpecOrPlan={sheet.hasSpecOrPlan}
            diffOpen={props.diffOpen}
            specOpen={props.specOpen}
            isMutating={props.isMutating}
            cleanupWorktree={props.cleanupWorktree}
            onCleanupWorktreeChange={props.onCleanupWorktreeChange}
            onOpenDiffSheet={props.onOpenDiffSheet}
            onOpenSpecSheet={props.onOpenSpecSheet}
            onOpenC4Node={props.onOpenC4Node}
            onOpenRelatedTask={props.onOpenRelatedTask}
            onOpenPeerDiff={props.onOpenPeerDiff}
            onHoverLinkSheet={props.onHoverLinkSheet}
            mergeError={props.mergeError}
            onRetryMerge={props.onRetryMerge}
            onReturnWithError={(errText) => props.onOpenReturnDialog(errText)}
            onDismissMergeError={props.onDismissMergeError}
          />
        ) : undefined
      }
    />
  );
}

function EntityIntakePanels({
  props,
  sheet,
}: {
  props: EntitySheetProps;
  sheet: ReturnType<typeof useEntitySheet>;
}) {
  const { entity } = props;
  return (
    <>
      <EntityQuarantine
        entity={entity}
        isMutating={props.isMutating}
        onOpenRelatedTask={props.onOpenRelatedTask}
        quarantinePending={sheet.quarantinePending}
        selectedLinkTask={sheet.selectedLinkTask}
        setSelectedLinkTask={sheet.setSelectedLinkTask}
        supersededTarget={sheet.supersededTarget}
        isQuarantined={sheet.isQuarantined}
        suggestedTaskTarget={sheet.suggestedTaskTarget}
        activeOpenTasks={sheet.activeOpenTasks}
        handleLinkSelectedTask={sheet.handleLinkSelectedTask}
        auditFindings={sheet.auditFindings}
        handleQuarantineClick={sheet.handleQuarantineClick}
      />
      <EntityGitImpact
        entity={entity}
        onOpenRelatedTask={props.onOpenRelatedTask}
        onHoverLinkSheet={props.onHoverLinkSheet}
        oobFilesExpanded={sheet.oobFilesExpanded}
        setOobFilesExpanded={sheet.setOobFilesExpanded}
        driftChecking={sheet.driftChecking}
        driftResult={sheet.driftResult}
        driftError={sheet.driftError}
        handleCheckOobDrift={sheet.handleCheckOobDrift}
        openDocLink={sheet.openDocLink}
        openC4Link={sheet.openC4Link}
      />
    </>
  );
}
