import { useStreamActionability } from "../use-stream-actionability";
import type { SlidingDeskProps } from "./desk-props";
import { useDeskDrafts } from "./use-desk-drafts";
import { useDeskPointer } from "./use-desk-pointer";
import { useDeskTrack } from "./use-desk-track";
import { useDeskThread } from "./use-desk-thread";
import { useDeskClaims } from "./use-desk-claims";
import { useDeskQuarantine } from "./use-desk-quarantine";
import { useDeskControls } from "./use-desk-controls";
import { useDeskConnections } from "./use-desk-connections";
import { useDeskTrackMetrics } from "./use-desk-track-metrics";

function useDeskLayout(props: SlidingDeskProps) {
  const deskPointer = useDeskPointer({
    sheets: props.sheets,
    onReorderSheet: props.onReorderSheet,
  });

  const deskTrack = useDeskTrack({
    sheets: props.sheets,
    focusedSheetId: props.focusedSheetId,
    focusSeq: props.focusSeq,
    customWidths: deskPointer.customWidths,
    draggingSheet: deskPointer.draggingSheet,
    collapsedIds: deskPointer.collapsedIds,
    setCollapsedIds: deskPointer.setCollapsedIds,
    collapsedIdsRef: deskPointer.collapsedIdsRef,
    customWidthsRef: deskPointer.customWidthsRef,
    trackWidth: deskPointer.trackWidth,
    setTrackWidth: deskPointer.setTrackWidth,
    fadeShellRef: deskPointer.fadeShellRef,
    trackRef: deskPointer.trackRef,
    sheetRefs: deskPointer.sheetRefs,
  });
  return { deskPointer, deskTrack };
}

function useDeskContent(
  props: SlidingDeskProps,
  deskDrafts: ReturnType<typeof useDeskDrafts>,
  deskPointer: ReturnType<typeof useDeskPointer>,
) {
  const deskThread = useDeskThread({
    isMutating: props.isMutating,
    isTaskMerging: props.isTaskMerging,
    mergingTaskKeys: props.mergingTaskKeys,
    remarksByCode: deskDrafts.remarksByCode,
    projectKey: props.projectKey,
    entities: props.entities,
    sheets: props.sheets,
    focusedSheetId: props.focusedSheetId,
    onStackEntitySheet: props.onStackEntitySheet,
    onStackDiffSheet: props.onStackDiffSheet,
    onStackSpecSheet: props.onStackSpecSheet,
    onStackDocSheet: props.onStackDocSheet,
    onDecide: props.onDecide,
    queryClient: deskDrafts.queryClient,
    setComposerSheetId: deskDrafts.setComposerSheetId,
    setRemarksSheetId: deskDrafts.setRemarksSheetId,
    setApproveConfirmTarget: deskDrafts.setApproveConfirmTarget,
    setReplyTargetId: deskDrafts.setReplyTargetId,
    setReplyDrafts: deskDrafts.setReplyDrafts,
    setRemarksByCode: deskDrafts.setRemarksByCode,
    isCleanupWorktree: deskDrafts.isCleanupWorktree,
    composerRef: deskPointer.composerRef,
  });

  const deskClaims = useDeskClaims({
    realityGraph: props.realityGraph,
    isLive: props.isLive,
    onStackDiffSheet: props.onStackDiffSheet,
    onRefresh: props.onRefresh,
    addTextRemark: deskThread.addTextRemark,
    handleOpenDiscrepancy: deskThread.handleOpenDiscrepancy,
    invalidateClaimsCache: deskThread.invalidateClaimsCache,
  });

  const deskQuarantine = useDeskQuarantine({
    entities: props.entities,
    isLive: props.isLive,
    onRefresh: props.onRefresh,
    queryClient: deskDrafts.queryClient,
  });

  const streamActionability = useStreamActionability({ isLive: props.isLive });

  const deskControls = useDeskControls({
    entities: props.entities,
    actionabilityByKey: streamActionability.byKey,
    sheets: props.sheets,
    overlayMode: props.overlayMode ?? null,
    onFocusSheet: props.onFocusSheet,
    onExposeChange: props.onExposeChange,
    onOpenEntitySheet: props.onOpenEntitySheet,
    onStackDiffSheet: props.onStackDiffSheet,
    onStackSpecSheet: props.onStackSpecSheet,
    onCloseSheet: props.onCloseSheet,
    onDecide: props.onDecide,
    onReplyInbox: props.onReplyInbox,
    onReplyTask: props.onReplyTask,
    onCloseTask: props.onCloseTask,
    onBulkCloseTasks: props.onBulkCloseTasks,
    setComposerSheetId: deskDrafts.setComposerSheetId,
    remarksByCode: deskDrafts.remarksByCode,
    setRemarksByCode: deskDrafts.setRemarksByCode,
    returnTargetCode: deskDrafts.returnTargetCode,
    setReturnTargetCode: deskDrafts.setReturnTargetCode,
    returnReason: deskDrafts.returnReason,
    setReturnReason: deskDrafts.setReturnReason,
    closeTargetCode: deskDrafts.closeTargetCode,
    setCloseTargetCode: deskDrafts.setCloseTargetCode,
    closeReason: deskDrafts.closeReason,
    setCloseReason: deskDrafts.setCloseReason,
    setDiffFocusByCode: deskDrafts.setDiffFocusByCode,
    unfoldSheet: deskPointer.unfoldSheet,
    focusedSheet: deskThread.focusedSheet,
    focusedEntity: deskThread.focusedEntity,
    openComposerFor: deskThread.openComposerFor,
    requestApprove: deskThread.requestApprove,
  });
  return { deskThread, deskClaims, deskQuarantine, deskControls };
}

function assembleDeskState(
  deskDrafts: ReturnType<typeof useDeskDrafts>,
  deskPointer: ReturnType<typeof useDeskPointer>,
  deskTrack: ReturnType<typeof useDeskTrack>,
  { deskThread, deskClaims, deskQuarantine, deskControls }: ReturnType<typeof useDeskContent>,
  deskConnections: ReturnType<typeof useDeskConnections>,
  deskTrackMetrics: ReturnType<typeof useDeskTrackMetrics>,
) {
  return {
    composerSheetId: deskDrafts.composerSheetId,
    setComposerSheetId: deskDrafts.setComposerSheetId,
    remarksSheetId: deskDrafts.remarksSheetId,
    setRemarksSheetId: deskDrafts.setRemarksSheetId,
    approveConfirmTarget: deskDrafts.approveConfirmTarget,
    setApproveConfirmTarget: deskDrafts.setApproveConfirmTarget,
    replyTargetId: deskDrafts.replyTargetId,
    setReplyTargetId: deskDrafts.setReplyTargetId,
    replyDrafts: deskDrafts.replyDrafts,
    setReplyDrafts: deskDrafts.setReplyDrafts,
    remarksByCode: deskDrafts.remarksByCode,
    previousByCode: deskDrafts.previousByCode,
    remarkCounts: deskDrafts.remarkCounts,
    returnTargetCode: deskDrafts.returnTargetCode,
    setReturnTargetCode: deskDrafts.setReturnTargetCode,
    returnReason: deskDrafts.returnReason,
    setReturnReason: deskDrafts.setReturnReason,
    closeTargetCode: deskDrafts.closeTargetCode,
    setCloseTargetCode: deskDrafts.setCloseTargetCode,
    closeReason: deskDrafts.closeReason,
    setCloseReason: deskDrafts.setCloseReason,
    diffFocusByCode: deskDrafts.diffFocusByCode,
    setDiffFocusByCode: deskDrafts.setDiffFocusByCode,
    setCleanupWorktreeByCode: deskDrafts.setCleanupWorktreeByCode,
    isCleanupWorktree: deskDrafts.isCleanupWorktree,
    customWidths: deskPointer.customWidths,
    resizingSheetId: deskPointer.resizingSheetId,
    draggingSheet: deskPointer.draggingSheet,
    settlingSheetId: deskPointer.settlingSheetId,
    didDragSpineRef: deskPointer.didDragSpineRef,
    collapsedIds: deskPointer.collapsedIds,
    showAllConnections: deskPointer.showAllConnections,
    setShowAllConnections: deskPointer.setShowAllConnections,
    showArchivedConnections: deskPointer.showArchivedConnections,
    setShowArchivedConnections: deskPointer.setShowArchivedConnections,
    trackWidth: deskPointer.trackWidth,
    peekSpine: deskPointer.peekSpine,
    toggleCollapseSheet: deskPointer.toggleCollapseSheet,
    unfoldSheet: deskPointer.unfoldSheet,
    startResize: deskPointer.startResize,
    toggleWideSheet: deskPointer.toggleWideSheet,
    schedulePeek: deskPointer.schedulePeek,
    clearPeek: deskPointer.clearPeek,
    startSpineDrag: deskPointer.startSpineDrag,
    containerRef: deskPointer.containerRef,
    fadeShellRef: deskPointer.fadeShellRef,
    trackRef: deskPointer.trackRef,
    ghostColRef: deskPointer.ghostColRef,
    sheetRefs: deskPointer.sheetRefs,
    flowSyncRef: deskPointer.flowSyncRef,
    composerRef: deskPointer.composerRef,
    stickyLefts: deskTrack.stickyLefts,
    focusedSheet: deskThread.focusedSheet,
    setReplyTextFor: deskThread.setReplyTextFor,
    openComposerFor: deskThread.openComposerFor,
    addTextRemark: deskThread.addTextRemark,
    addCodeRemark: deskThread.addCodeRemark,
    updateRemark: deskThread.updateRemark,
    removeRemark: deskThread.removeRemark,
    handleOpenDiscrepancy: deskThread.handleOpenDiscrepancy,
    requestApprove: deskThread.requestApprove,
    handleVerifyQuote: deskClaims.handleVerifyQuote,
    handleUseInPlan: deskClaims.handleUseInPlan,
    handleDisputeQuote: deskClaims.handleDisputeQuote,
    handleAttestClaim: deskClaims.handleAttestClaim,
    handlePromoteRemarkToSpec: deskClaims.handlePromoteRemarkToSpec,
    handleScopedDrift: deskClaims.handleScopedDrift,
    handleScopedUseInPlan: deskClaims.handleScopedUseInPlan,
    handleLinkToTask: deskQuarantine.handleLinkToTask,
    handleQuarantineAction: deskQuarantine.handleQuarantineAction,
    overlayOpen: deskControls.overlayOpen,
    returnEntity: deskControls.returnEntity,
    returnRemarks: deskControls.returnRemarks,
    closeEntity: deskControls.closeEntity,
    streamStats: deskControls.streamStats,
    handleReturnSubmit: deskControls.handleReturnSubmit,
    handleCloseSubmit: deskControls.handleCloseSubmit,
    handleSendReplyFor: deskControls.handleSendReplyFor,
    openDocIds: deskConnections.openDocIds,
    peekSheet: deskConnections.peekSheet,
    peekMeta: deskConnections.peekMeta,
    ghostContext: deskConnections.ghostContext,
    showGhostColumn: deskTrackMetrics.showGhostColumn,
    rightRunwayW: deskTrackMetrics.rightRunwayW,
  };
}

export function useSlidingDesk(props: SlidingDeskProps) {
  const deskDrafts = useDeskDrafts({
    entities: props.entities,
    projectKey: props.projectKey,
  });

  const { deskPointer, deskTrack } = useDeskLayout(props);
  const content = useDeskContent(props, deskDrafts, deskPointer);

  const deskConnections = useDeskConnections({
    entities: props.entities,
    docs: props.docs,
    realityGraph: props.realityGraph,
    sheets: props.sheets,
    onFocusSheet: props.onFocusSheet,
    onStackEntitySheet: props.onStackEntitySheet,
    onStackDiffSheet: props.onStackDiffSheet,
    onStackSpecSheet: props.onStackSpecSheet,
    onStackDocSheet: props.onStackDocSheet,
    onStackC4Sheet: props.onStackC4Sheet,
    collapsedIds: deskPointer.collapsedIds,
    peekSpine: deskPointer.peekSpine,
    unfoldSheet: deskPointer.unfoldSheet,
    focusedSheet: content.deskThread.focusedSheet,
  });

  const deskTrackMetrics = useDeskTrackMetrics({
    sheets: props.sheets,
    customWidths: deskPointer.customWidths,
    collapsedIds: deskPointer.collapsedIds,
    setShowAllConnections: deskPointer.setShowAllConnections,
    setShowArchivedConnections: deskPointer.setShowArchivedConnections,
    trackWidth: deskPointer.trackWidth,
    stickyLefts: deskTrack.stickyLefts,
    ghostContext: deskConnections.ghostContext,
  });

  return assembleDeskState(deskDrafts, deskPointer, deskTrack, content, deskConnections, deskTrackMetrics);
}

export type SlidingDeskState = ReturnType<typeof useSlidingDesk>;
