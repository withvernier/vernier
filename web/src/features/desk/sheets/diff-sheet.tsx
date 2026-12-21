import { ArrowDownAZ, FileCode2, Layers } from "lucide-react";
import * as React from "react";
import { useHydratedSheetEntity } from "@/api/desk/detail";
import { Badge } from "@/components/ui/badge";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import type { KnowledgeDoc, MockDiffFile } from "@/data/mock-desk-types";
import {
  buildRawDiffFiles,
  resolveActiveDiffPart,
  resolveActivePartNumber,
  resolveEntityPlannedPaths,
} from "@/features/stream/stream-diff-data";
import {
  collectEntityDiffTargets,
  type DiffFocusTarget,
  type EntityDiffTarget,
  matchFocusTarget,
  StreamDiffPane,
  type UnifiedRemark,
  useEntityDiffQueries,
} from "@/features/stream/stream-diff-pane";
import { useLocale, useT } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { DiffDriftBanner } from "./diff-drift-banner";
import {
  analyzeIntentDrift,
  type DiffFlowLabels,
  type DiffOrderMode,
  getDiffFlowLabels,
  normalizeDiffPath,
  orderDiffFiles,
} from "./diff-flow-order";
import { DiffFlowOutline } from "./diff-flow-outline";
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
    (filePath: string) => {
      const cleanPath = normalizeDiffPath(filePath);
      if (!cleanPath) return;
      seqCounterRef.current += 1;
      setLocalFocusTarget({
        partKey: activeTarget?.partKey,
        commitSha: activeTarget?.head,
        requestId: activeTarget?.requestId,
        filePath: cleanPath,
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
  plannedPathsOverride?: readonly string[],
) {
  const activePart = React.useMemo(
    () => resolveActiveDiffPart(entity, activeTarget),
    [entity, activeTarget],
  );
  const activePartNumber = React.useMemo(() => resolveActivePartNumber(activePart), [activePart]);
  const { gitDiffQuery, planDiffQuery, planCheckQuery } = useEntityDiffQueries(
    entity,
    activeTarget,
    activeTarget?.id ?? null,
    activePartNumber,
    isLive,
  );

  const diffFiles = React.useMemo(
    () =>
      buildRawDiffFiles({
        gitDiff: gitDiffQuery.data,
        planDiff: planDiffQuery.data,
        openspecFiles: entity.openspecFiles,
        entityCode: entity.code,
        isLive,
        demoDiffFixtures: null,
      }),
    [gitDiffQuery.data, planDiffQuery.data, entity.openspecFiles, entity.code, isLive],
  );
  const plannedPaths = React.useMemo(
    () => resolveEntityPlannedPaths(entity, activeTarget, plannedPathsOverride),
    [entity, activeTarget, plannedPathsOverride],
  );
  const serverOutside = React.useMemo(
    () =>
      plannedPathsOverride || !planCheckQuery.data
        ? undefined
        : (planCheckQuery.data.outside ?? []),
    [plannedPathsOverride, planCheckQuery.data],
  );
  const totalAdd = React.useMemo(
    () => diffFiles.reduce((sum, f) => sum + f.additions, 0),
    [diffFiles],
  );
  const totalDel = React.useMemo(
    () => diffFiles.reduce((sum, f) => sum + f.deletions, 0),
    [diffFiles],
  );

  return { diffFiles, diffFilesCount: diffFiles.length, plannedPaths, serverOutside, totalAdd, totalDel };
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

function DiffSheetHeader({
  entity,
  diffFilesCount,
  totalAdd,
  totalDel,
  codeRemarksCount,
  orderMode,
  onOrderModeChange,
  labels,
  onFoldSheet,
  onCloseSheet,
}: {
  entity: StreamEntity;
  diffFilesCount: number;
  totalAdd: number;
  totalDel: number;
  codeRemarksCount: number;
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

export interface DiffSheetProps {
  entity: StreamEntity;
  docs?: KnowledgeDoc[];
  isLive: boolean;
  remarks: UnifiedRemark[];
  focusTarget?: DiffFocusTarget;
  plannedPaths?: string[];
  defaultOrderMode?: DiffOrderMode;
  defaultHideGenerated?: boolean;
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

export const DiffSheet = React.memo(function DiffSheet({
  entity: rawEntity,
  docs,
  isLive,
  remarks,
  focusTarget,
  plannedPaths: plannedPathsProp,
  defaultOrderMode = "flow",
  defaultHideGenerated = false,
  onAddCodeRemark,
  onDeleteRemark,
  onOpenC4Node,
  onFoldSheet,
  onCloseSheet,
}: DiffSheetProps) {
  const [locale] = useLocale();
  const labels = getDiffFlowLabels(locale);
  const entity = useHydratedSheetEntity(rawEntity, { enabled: isLive });
  const nav = useDiffSheetTargetAndFocus(entity, focusTarget);
  const { diffFiles, diffFilesCount, plannedPaths, serverOutside, totalAdd, totalDel } =
    useDiffSheetData(entity, nav.activeTarget, isLive, plannedPathsProp);
  const flow = useDiffSheetFlowState(
    diffFiles,
    plannedPaths,
    serverOutside,
    defaultOrderMode,
    defaultHideGenerated,
  );

  const persistedCount = entity.history.reduce((sum, h) => sum + (h.diffComments?.length ?? 0), 0);
  const codeRemarksCount = remarks.filter((r) => r.source === "code").length + persistedCount;

  return (
    <div data-diff-sheet={entity.code} className="flex h-full min-h-0 flex-col overflow-hidden">
      <DiffSheetHeader
        entity={entity}
        diffFilesCount={diffFilesCount}
        totalAdd={totalAdd}
        totalDel={totalDel}
        codeRemarksCount={codeRemarksCount}
        orderMode={flow.orderMode}
        onOrderModeChange={flow.setOrderMode}
        labels={labels}
        onFoldSheet={onFoldSheet}
        onCloseSheet={onCloseSheet}
      />

      {diffFilesCount > 0 && (
        <>
          <DiffDriftBanner
            diffPaths={flow.diffPaths}
            plannedPaths={plannedPaths}
            serverOutside={serverOutside}
            driftReport={flow.driftReport}
            hideGenerated={flow.hideGenerated}
            onToggleHideGenerated={flow.toggleHideGenerated}
            onSelectFile={nav.handleSelectFile}
            locale={locale}
          />
          <DiffFlowOutline
            orderedFiles={flow.orderedFiles}
            orderMode={flow.orderMode}
            hideGenerated={flow.hideGenerated}
            outOfPlanSet={flow.outOfPlanSet}
            highRiskSet={flow.highRiskSet}
            activeFilePath={nav.effectiveFocusTarget?.filePath}
            onSelectFile={nav.handleSelectFile}
            locale={locale}
          />
        </>
      )}

      <StreamDiffPane
        entity={entity}
        docs={docs}
        isLive={isLive}
        remarks={remarks}
        focusTarget={nav.effectiveFocusTarget}
        selectedTargetId={nav.activeTarget?.id ?? null}
        onSelectTarget={nav.handleSelectTarget}
        onAddCodeRemark={onAddCodeRemark}
        onDeleteRemark={onDeleteRemark}
        onOpenC4Node={onOpenC4Node}
      />
    </div>
  );
});
