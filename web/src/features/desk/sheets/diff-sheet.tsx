import { ArrowDownAZ, FileCode2, Layers } from "lucide-react";
import * as React from "react";
import { useHydratedSheetEntity } from "@/api/desk/detail";
import { Badge } from "@/components/ui/badge";
import { CodeDiffAnnotationsProvider } from "@/components/ui/code-diff";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import type { KnowledgeDoc, MockDiffFile } from "@/data/mock-desk-types";
import { resolveEntityPlannedPaths } from "@/features/stream/stream-diff-data";
import {
  collectEntityDiffTargets,
  computeStaleFileSet,
  type DiffFocusTarget,
  type EntityDiffTarget,
  matchFocusTarget,
  StreamDiffPane,
  type UnifiedRemark,
  useResolvedEntityDiffData,
} from "@/features/stream/stream-diff-pane";
import { useLocale, useT } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { DiffContextPocket } from "./diff-context-pocket";
import { DiffDriftBanner } from "./diff-drift-banner";
import {
  DiffFilterBar,
  type DiffQuickFilter,
  useDiffBracketFileNav,
  useDiffSheetQuickFilter,
} from "./diff-filter-bar";
import { type DiffFlowLabels, getDiffFlowLabels } from "./diff-flow-labels";
import {
  analyzeIntentDrift,
  type DiffOrderMode,
  normalizeDiffPath,
  orderDiffFiles,
} from "./diff-flow-order";
import { DiffFlowOutline } from "./diff-flow-outline";
import { DiffHoldBanner, useDiffSheetHold } from "./diff-hold-banner";
import { DiffHunkNotesPanel } from "./diff-hunk-notes-panel";
import { DiffProofSummaryBar } from "./diff-proof-summary-bar";
import { DiffProvenanceSummaryStrip } from "./diff-provenance-badges";
import { type DiffSheetProvenanceState, useDiffSheetProvenance } from "./diff-provenance-sheet-hook";
import { DiffReviewSubthreadPanel } from "./diff-review-subthread-panel";
import {
  type DiffSheetProofAndPocketState,
  useDiffSheetFactSheet,
  useDiffSheetMutationState,
  useDiffSheetProofAndPocket,
} from "./diff-sheet-proof";
import type { ProvenanceReport } from "@/api/desk/hunk-provenance";
import type { WorkerLiveStreamSnapshot } from "@/api/desk/live-stream";
import { WorkerLiveStreamPanel } from "@/features/coordinator/worker-live-stream";
import { DiffMutationBanner } from "./diff-mutation-banner";
import type { DiffMutationSummary } from "./diff-mutation-summary";
import type { CommitFactSheet } from "./run-passport-strip";
import { SheetActions } from "./sheet-actions";
import { RiskEvidenceChip } from "./sheet-labels";

export { DiffFlowOutline };

function externalFocusSignature(focus?: DiffFocusTarget): string {
  if (!focus) return "";
  return JSON.stringify([
    focus.seq ?? null,
    focus.requestId ?? null,
    focus.commitSha ?? null,
    focus.partKey ?? null,
    focus.filePath ?? null,
    focus.lineNum ?? null,
    focus.section ?? null,
  ]);
}

function useDiffSheetTargetAndFocus(
  entity: StreamEntity,
  focusTarget: DiffFocusTarget | undefined,
) {
  const diffTargets = React.useMemo(() => collectEntityDiffTargets(entity), [entity]);
  const externalSig = externalFocusSignature(focusTarget);

  const [selectedTargetId, setSelectedTargetId] = React.useState<string | null>(
    () => matchFocusTarget(diffTargets, focusTarget)?.id ?? diffTargets[0]?.id ?? null,
  );
  const [localFocusTarget, setLocalFocusTarget] = React.useState<DiffFocusTarget | undefined>(
    undefined,
  );
  const [externalFocusSuppressed, setExternalFocusSuppressed] = React.useState(false);

  const seqCounterRef = React.useRef(focusTarget ? 1 : 0);
  const [externalDispatchSeq, setExternalDispatchSeq] = React.useState<number | undefined>(() =>
    focusTarget ? 1 : undefined,
  );

  const prevEntityCodeRef = React.useRef(entity.code);
  const prevExternalSigRef = React.useRef(externalSig);
  const userPickedTargetRef = React.useRef(false);

  React.useEffect(() => {
    const entityChanged = prevEntityCodeRef.current !== entity.code;
    const externalChanged = prevExternalSigRef.current !== externalSig;

    if (entityChanged || externalChanged) {
      prevEntityCodeRef.current = entity.code;
      prevExternalSigRef.current = externalSig;
      userPickedTargetRef.current = false;
      setLocalFocusTarget(undefined);
      setExternalFocusSuppressed(false);
      const matched = matchFocusTarget(diffTargets, focusTarget);
      if (entityChanged) setSelectedTargetId(matched?.id ?? diffTargets[0]?.id ?? null);
      else if (matched) setSelectedTargetId(matched.id);
      if (focusTarget) {
        seqCounterRef.current += 1;
        setExternalDispatchSeq(seqCounterRef.current);
      } else {
        setExternalDispatchSeq(undefined);
      }
      return;
    }

    if (!userPickedTargetRef.current && focusTarget) {
      const matched = matchFocusTarget(diffTargets, focusTarget);
      if (matched && matched.id !== selectedTargetId) {
        setSelectedTargetId(matched.id);
      }
    }
  }, [entity.code, externalSig, focusTarget, diffTargets, selectedTargetId]);

  const activeTarget = React.useMemo(
    () =>
      (selectedTargetId ? diffTargets.find((t) => t.id === selectedTargetId) : undefined) ??
      diffTargets[0] ??
      null,
    [diffTargets, selectedTargetId],
  );

  const handleSelectTarget = React.useCallback((targetId: string) => {
    userPickedTargetRef.current = true;
    setSelectedTargetId(targetId);
    setLocalFocusTarget(undefined);
    setExternalFocusSuppressed(true);
  }, []);

  const handleSelectFile = React.useCallback(
    (filePath: string, lineNum?: number) => {
      const cleanPath = normalizeDiffPath(filePath);
      if (!cleanPath) return;
      seqCounterRef.current += 1;
      setLocalFocusTarget({
        partKey: activeTarget?.partKey,
        commitSha: activeTarget?.head,
        requestId: activeTarget?.requestId,
        filePath: cleanPath,
        lineNum: typeof lineNum === "number" && lineNum > 0 ? lineNum : undefined,
        section: "diff",
        seq: seqCounterRef.current,
      });
    },
    [activeTarget],
  );

  const effectiveFocusTarget = React.useMemo<DiffFocusTarget | undefined>(() => {
    if (localFocusTarget) return localFocusTarget;
    if (externalFocusSuppressed || !focusTarget) return undefined;
    return externalDispatchSeq !== undefined
      ? { ...focusTarget, seq: externalDispatchSeq }
      : focusTarget;
  }, [localFocusTarget, externalFocusSuppressed, focusTarget, externalDispatchSeq]);

  return { activeTarget, effectiveFocusTarget, handleSelectTarget, handleSelectFile };
}

function useDiffSheetData(
  entity: StreamEntity,
  activeTarget: EntityDiffTarget | null,
  isLive: boolean,
  docs?: KnowledgeDoc[],
  plannedPathsOverride?: readonly string[],
) {
  const preloadedData = useResolvedEntityDiffData(
    entity,
    activeTarget,
    activeTarget?.id ?? null,
    isLive,
    docs,
  );
  const diffFiles = preloadedData.rawDiffFiles;
  const plannedPaths = React.useMemo(
    () => resolveEntityPlannedPaths(entity, activeTarget, plannedPathsOverride),
    [entity, activeTarget, plannedPathsOverride],
  );
  const serverOutside = React.useMemo(
    () =>
      plannedPathsOverride || !preloadedData.serverPlanCheck
        ? undefined
        : (preloadedData.serverPlanCheck.outside ?? []),
    [plannedPathsOverride, preloadedData.serverPlanCheck],
  );
  const totalAdd = React.useMemo(
    () => diffFiles.reduce((sum, f) => sum + f.additions, 0),
    [diffFiles],
  );
  const totalDel = React.useMemo(
    () => diffFiles.reduce((sum, f) => sum + f.deletions, 0),
    [diffFiles],
  );
  const staleFileSet = React.useMemo(() => computeStaleFileSet(activeTarget), [activeTarget]);

  return {
    preloadedData,
    diffFiles,
    diffFilesCount: diffFiles.length,
    plannedPaths,
    serverOutside,
    totalAdd,
    totalDel,
    staleFileSet,
  };
}

function useDiffSheetFlowState(
  diffFiles: readonly MockDiffFile[],
  plannedPaths: readonly string[],
  serverOutside: readonly string[] | undefined,
  defaultOrderMode: DiffOrderMode,
  defaultHideGenerated: boolean,
) {
  const [orderMode, setOrderMode] = React.useState<DiffOrderMode>(defaultOrderMode);
  const [hideGenerated, setHideGenerated] = React.useState(defaultHideGenerated);
  const orderedFiles = React.useMemo(
    () => orderDiffFiles(diffFiles, orderMode),
    [diffFiles, orderMode],
  );
  const diffPaths = React.useMemo(() => diffFiles.map((file) => file.filePath), [diffFiles]);
  const driftReport = React.useMemo(
    () => analyzeIntentDrift(diffPaths, plannedPaths, serverOutside),
    [diffPaths, plannedPaths, serverOutside],
  );
  const outOfPlanSet = React.useMemo(() => new Set(driftReport.outOfPlan), [driftReport.outOfPlan]);
  const highRiskSet = React.useMemo(
    () => new Set(driftReport.highRiskOutOfPlan),
    [driftReport.highRiskOutOfPlan],
  );

  return {
    orderMode,
    setOrderMode,
    hideGenerated,
    toggleHideGenerated: () => setHideGenerated((prev) => !prev),
    orderedFiles,
    diffPaths,
    driftReport,
    outOfPlanSet,
    highRiskSet,
  };
}

export function DiffSheetHeader({
  entity, diffFilesCount, totalAdd, totalDel, codeRemarksCount, staleFilesCount = 0, isDecisionDelta = false,
  orderMode, onOrderModeChange, labels, onFoldSheet, onCloseSheet,
}: {
  entity: StreamEntity;
  diffFilesCount: number;
  totalAdd: number;
  totalDel: number;
  codeRemarksCount: number;
  staleFilesCount?: number;
  isDecisionDelta?: boolean;
  orderMode: DiffOrderMode;
  onOrderModeChange: (mode: DiffOrderMode) => void;
  labels: DiffFlowLabels;
  onFoldSheet?: () => void;
  onCloseSheet: () => void;
}) {
  const t = useT();
  return (
    <header className="shrink-0 flex h-11 flex-nowrap items-center justify-between gap-2 border-b border-border-subtle px-4 sm:px-5">
      <div className="flex min-w-0 items-center gap-2 overflow-hidden">
        <span className="inline-flex size-6 shrink-0 items-center justify-center rounded-md border border-l1-border bg-l1-bg text-l1-fg">
          <FileCode2 className="size-3.5" />
        </span>
        <span className="truncate font-mono text-[12.5px] font-semibold text-foreground">
          {t("nav.diffShort", { code: entity.code })}
        </span>
        {diffFilesCount > 0 && (
          <span className="inline-flex h-5 shrink-0 items-center rounded-md bg-surface-subtle px-1.5 font-mono text-[11px] font-medium leading-none tabular-nums text-muted-foreground">
            {diffFilesCount}
          </span>
        )}
        {(totalAdd > 0 || totalDel > 0) && (
          <span className="hidden sm:inline-flex shrink-0 items-center gap-1 font-mono text-[11.5px] font-medium tabular-nums">
            <span className="text-success-fg">+{totalAdd}</span>
            <span className="text-danger-fg">-{totalDel}</span>
          </span>
        )}
        <div className="hidden md:inline-flex shrink-0">
          <RiskEvidenceChip entity={entity} />
        </div>
        {isDecisionDelta && (
          <Badge variant="info" mono data-diff-decision-delta="true">
            {labels.decisionDeltaBadge}
          </Badge>
        )}
        {staleFilesCount > 0 && (
          <Badge variant="info" mono data-diff-stale-badge="true" title={labels.staleFileTitle}>
            {staleFilesCount} {labels.staleBadge}
          </Badge>
        )}
        {codeRemarksCount > 0 && (
          <Badge variant="info" mono>
            {t("sheet.diffCommentsCount", { count: codeRemarksCount })}
          </Badge>
        )}
      </div>

      <div className="ml-auto flex items-center gap-1.5 shrink-0">
        {diffFilesCount > 0 && (
          <SegmentedTrack
            data-diff-order-switcher="true"
            role="group"
            aria-label={labels.orderAriaLabel}
            className="shrink-0"
          >
            <SegmentedItem
              active={orderMode === "flow"}
              aria-label={labels.orderFlow}
              aria-pressed={orderMode === "flow"}
              data-diff-order-mode="flow"
              onClick={() => onOrderModeChange("flow")}
              className="px-2 text-[11px]"
            >
              <Layers className="size-3 shrink-0" aria-hidden="true" />
              <span className="hidden sm:inline">{labels.orderFlow}</span>
            </SegmentedItem>
            <SegmentedItem
              active={orderMode === "alpha"}
              aria-label={labels.orderAlpha}
              aria-pressed={orderMode === "alpha"}
              data-diff-order-mode="alpha"
              onClick={() => onOrderModeChange("alpha")}
              className="px-2 text-[11px]"
            >
              <ArrowDownAZ className="size-3 shrink-0" aria-hidden="true" />
              <span className="hidden sm:inline">{labels.orderAlpha}</span>
            </SegmentedItem>
          </SegmentedTrack>
        )}
        <SheetActions onFoldSheet={onFoldSheet} onCloseSheet={onCloseSheet} t={t} />
      </div>
    </header>
  );
}

function DiffSheetReviewBanners({
  diffFiles, flow, plannedPaths, serverOutside, mutationSummary, factSheet, quickFilter,
  displayedOrderedFiles, onChangeQuickFilter, staleFileSet, provenance, activeFocus, onSelectFile, locale,
}: {
  diffFiles: readonly MockDiffFile[];
  flow: ReturnType<typeof useDiffSheetFlowState>;
  plannedPaths: readonly string[];
  serverOutside: readonly string[] | undefined;
  mutationSummary: DiffMutationSummary | null;
  factSheet: CommitFactSheet | null;
  quickFilter: ReturnType<typeof useDiffSheetQuickFilter<MockDiffFile>>;
  displayedOrderedFiles: ReturnType<typeof useDiffSheetFlowState>["orderedFiles"];
  onChangeQuickFilter: (next: DiffQuickFilter) => void;
  staleFileSet: ReadonlySet<string>;
  provenance: DiffSheetProvenanceState;
  activeFocus?: DiffFocusTarget;
  onSelectFile: (filePath: string, lineNum?: number) => void;
  locale: ReturnType<typeof useLocale>[0];
}) {
  if (diffFiles.length === 0) return null;
  return (
    <>
      <DiffDriftBanner
        diffPaths={flow.diffPaths} plannedPaths={plannedPaths} serverOutside={serverOutside}
        driftReport={flow.driftReport} hideGenerated={flow.hideGenerated}
        onToggleHideGenerated={flow.toggleHideGenerated} onSelectFile={onSelectFile} locale={locale}
      />
      <DiffProvenanceSummaryStrip report={provenance.report} onSelectFile={onSelectFile} locale={locale} />
      <DiffMutationBanner
        summary={mutationSummary} activeFilePath={activeFocus?.filePath}
        activeLineNum={activeFocus?.lineNum} onSelectFinding={onSelectFile} locale={locale}
      />
      <DiffFilterBar
        activeFilter={quickFilter.effectiveFilter} counts={quickFilter.filterCounts}
        onChangeFilter={onChangeQuickFilter} factSheet={factSheet} locale={locale}
      />
      <DiffFlowOutline
        orderedFiles={displayedOrderedFiles} orderMode={flow.orderMode}
        hideGenerated={flow.hideGenerated} outOfPlanSet={flow.outOfPlanSet}
        highRiskSet={flow.highRiskSet} staleFileSet={staleFileSet}
        provenanceReport={provenance.report} provenanceByFile={provenance.byFile}
        activeFilePath={activeFocus?.filePath} defaultExpanded={false}
        onSelectFile={onSelectFile} locale={locale}
      />
    </>
  );
}

export interface DiffSheetProps {
  entity: StreamEntity;
  docs?: KnowledgeDoc[];
  isLive: boolean;
  remarks: UnifiedRemark[];
  focusTarget?: DiffFocusTarget;
  plannedPaths?: string[];
  defaultOrderMode?: DiffOrderMode;
  defaultHideGenerated?: boolean;
  defaultQuickFilter?: DiffQuickFilter;
  mutationOutput?: string | null;
  mutationSummary?: DiffMutationSummary | null;
  factSheet?: CommitFactSheet | null;
  provenanceReport?: ProvenanceReport | null;
  liveStreamSnapshot?: WorkerLiveStreamSnapshot | null;
  onAddCodeRemark: (
    filePath: string,
    lineKey: string,
    lineNum: number,
    note: string,
    commitSha?: string,
  ) => void;
  onDeleteRemark: (id: string) => void;
  onOpenSpecSheet: () => void;
  onOpenC4Node?: (nodeId: string) => void;
  onFoldSheet?: () => void;
  onCloseSheet: () => void;
}

function DiffSheetPocketHost({
  entity, activeTarget, diffFiles, isLive, activeFilePath, onSelectLocation, proof, locale,
}: {
  entity: StreamEntity;
  activeTarget: EntityDiffTarget | null;
  diffFiles: readonly MockDiffFile[];
  isLive: boolean;
  activeFilePath?: string;
  onSelectLocation: (filePath: string, lineNum?: number) => void;
  proof: DiffSheetProofAndPocketState<MockDiffFile>;
  locale: ReturnType<typeof useLocale>[0];
}) {
  return (
    <DiffContextPocket
      open={proof.pocketOpen} onOpenChange={proof.setPocketOpen}
      activeTab={proof.pocketTab} onTabChange={proof.setPocketTab}
      notesCount={proof.summary.notesCount} advisorCount={proof.summary.subthreadCount}
      locale={locale}
      notesContent={
        <DiffHunkNotesPanel
          entity={entity} activeTarget={activeTarget} diffFiles={diffFiles} isLive={isLive}
          activeFilePath={activeFilePath} onSelectLocation={onSelectLocation}
          variant="pocket" locale={locale}
        />
      }
      advisorContent={
        <DiffReviewSubthreadPanel
          entity={entity} activeTarget={activeTarget} diffFiles={diffFiles} isLive={isLive}
          activeFilePath={activeFilePath} onSelectLocation={onSelectLocation}
          variant="pocket" locale={locale}
        />
      }
    />
  );
}

export const DiffSheet = React.memo(function DiffSheet(props: DiffSheetProps) {
  const {
    entity: rawEntity, docs, isLive, remarks, focusTarget, plannedPaths: plannedPathsProp,
    defaultOrderMode = "flow", defaultHideGenerated = false, defaultQuickFilter = "all",
    mutationOutput, mutationSummary: mutationSummaryProp, factSheet: factSheetProp,
    onAddCodeRemark, onDeleteRemark, onOpenC4Node, onFoldSheet, onCloseSheet,
  } = props;
  const [locale] = useLocale();
  const labels = getDiffFlowLabels(locale);
  const sheetRef = React.useRef<HTMLDivElement | null>(null);
  const entity = useHydratedSheetEntity(rawEntity, { enabled: isLive });
  const nav = useDiffSheetTargetAndFocus(entity, focusTarget);
  const {
    preloadedData, diffFiles, diffFilesCount, plannedPaths, serverOutside, totalAdd, totalDel, staleFileSet,
  } = useDiffSheetData(entity, nav.activeTarget, isLive, docs, plannedPathsProp);
  const flow = useDiffSheetFlowState(
    diffFiles, plannedPaths, serverOutside, defaultOrderMode, defaultHideGenerated,
  );
  const { activeFactSheet, factFilterSets } = useDiffSheetFactSheet(
    rawEntity, entity, nav.activeTarget, isLive, flow.diffPaths, factSheetProp,
  );
  const { mutationSummary, mutantFileSet, mutationAnnotationsByFile } = useDiffSheetMutationState(
    entity, nav.activeTarget, isLive, locale, mutationSummaryProp, mutationOutput,
  );
  const quickFilter = useDiffSheetQuickFilter(
    flow.orderedFiles, flow.outOfPlanSet, flow.highRiskSet, mutantFileSet,
    flow.hideGenerated, defaultQuickFilter, factFilterSets,
  );
  const persistedCount = entity.history.reduce((sum, h) => sum + (h.diffComments?.length ?? 0), 0);
  const codeRemarksCount = remarks.filter((r) => r.source === "code").length + persistedCount;
  const hold = useDiffSheetHold(entity, nav.activeTarget, isLive, nav.effectiveFocusTarget, diffFiles);
  const provenance = useDiffSheetProvenance({
    rawEntity, entity, activeTarget: nav.activeTarget, isLive, locale,
    provenanceProp: props.provenanceReport, mutationAnnotations: mutationAnnotationsByFile,
  });
  const resetQuickFilter = React.useCallback(
    () => quickFilter.setActiveFilter("all"),
    [quickFilter.setActiveFilter],
  );
  const proof = useDiffSheetProofAndPocket({
    entity, activeTarget: nav.activeTarget, isLive,
    orderedFiles: flow.orderedFiles, filteredOrderedFiles: quickFilter.filteredOrderedFiles,
    visibleNavPaths: quickFilter.visibleNavPaths, hideGenerated: flow.hideGenerated,
    driftReport: flow.driftReport, outOfPlanSet: flow.outOfPlanSet, highRiskSet: flow.highRiskSet,
    mutantFileSet, mutationSummary, factSheet: activeFactSheet, factFilterSets,
    provenanceReport: provenance.report, staleFileSet, onResetQuickFilter: resetQuickFilter,
  });
  const handleChangeQuickFilter = React.useCallback(
    (next: DiffQuickFilter) => {
      proof.clearUncertaintyFilter();
      quickFilter.setActiveFilter(next);
    },
    [proof.clearUncertaintyFilter, quickFilter.setActiveFilter],
  );
  useDiffBracketFileNav({
    sheetRef, visiblePaths: proof.displayedVisibleNavPaths,
    activeFilePath: nav.effectiveFocusTarget?.filePath, onSelectFile: nav.handleSelectFile,
  });

  return (
    <div
      ref={sheetRef} data-diff-sheet={entity.code} data-diff-proof-mode={proof.summary.mode}
      className="flex h-full min-h-0 flex-col overflow-hidden"
    >
      <DiffSheetHeader
        entity={entity} diffFilesCount={diffFilesCount} totalAdd={totalAdd} totalDel={totalDel}
        codeRemarksCount={codeRemarksCount} staleFilesCount={staleFileSet.size}
        isDecisionDelta={nav.activeTarget?.kind === "decision_delta"}
        orderMode={flow.orderMode} onOrderModeChange={flow.setOrderMode}
        labels={labels} onFoldSheet={onFoldSheet} onCloseSheet={onCloseSheet}
      />
      <DiffHoldBanner controller={hold} />
      {(hold.activeRun || props.liveStreamSnapshot !== undefined) && (
        <WorkerLiveStreamPanel
          runId={hold.activeRun?.id}
          isLive={isLive}
          locale={locale}
          initialSnapshot={props.liveStreamSnapshot}
          onSelectFile={nav.handleSelectFile}
        />
      )}
      <DiffProofSummaryBar
        summary={proof.summary} uncertaintyFilterActive={proof.isUncertaintyFilterEffective}
        onToggleUncertaintyFilter={proof.toggleUncertaintyFilter} detailsOpen={proof.detailsExpanded}
        onToggleDetails={diffFilesCount > 0 ? proof.toggleDetails : undefined}
        pocketOpen={proof.pocketOpen} activePocketTab={proof.pocketTab}
        onOpenPocket={proof.handleOpenPocket} locale={locale}
      />
      <div className="flex flex-1 min-h-0 min-w-0 overflow-hidden">
        <div className="flex flex-1 min-h-0 min-w-0 flex-col overflow-hidden">
          {proof.detailsExpanded && (
            <DiffSheetReviewBanners
              diffFiles={diffFiles} flow={flow} plannedPaths={plannedPaths} serverOutside={serverOutside}
              mutationSummary={mutationSummary} factSheet={activeFactSheet} quickFilter={quickFilter}
              displayedOrderedFiles={proof.displayedOrderedFiles} onChangeQuickFilter={handleChangeQuickFilter}
              staleFileSet={staleFileSet} provenance={provenance} activeFocus={nav.effectiveFocusTarget}
              onSelectFile={nav.handleSelectFile} locale={locale}
            />
          )}
          <CodeDiffAnnotationsProvider value={provenance.mergedAnnotations}>
            <StreamDiffPane
              entity={entity} docs={docs} isLive={isLive} remarks={remarks}
              focusTarget={nav.effectiveFocusTarget} selectedTargetId={nav.activeTarget?.id ?? null}
              visibleOrderedPaths={diffFilesCount > 0 ? proof.displayedVisibleNavPaths : undefined}
              preloadedData={preloadedData} hideToolbarSummary onSelectTarget={nav.handleSelectTarget}
              onOpenInEditor={hold.canOpenInEditor ? hold.openFileInEditor : undefined}
              onAddCodeRemark={onAddCodeRemark} onDeleteRemark={onDeleteRemark} onOpenC4Node={onOpenC4Node}
            />
          </CodeDiffAnnotationsProvider>
        </div>
        <DiffSheetPocketHost
          entity={entity} activeTarget={nav.activeTarget} diffFiles={diffFiles} isLive={isLive}
          activeFilePath={nav.effectiveFocusTarget?.filePath} onSelectLocation={nav.handleSelectFile}
          proof={proof} locale={locale}
        />
      </div>
    </div>
  );
});
