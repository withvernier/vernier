import {
  ArrowDownAZ,
  ChevronDown,
  ChevronRight,
  FileCode2,
  Layers,
  ShieldAlert,
} from "lucide-react";
import * as React from "react";
import { useHydratedSheetEntity } from "@/api/desk/detail";
import { useGetGitDiff, useGetPlanDiff } from "@/api/generated/desk";
import { Badge } from "@/components/ui/badge";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import type { KnowledgeDoc, MockDiffFile } from "@/data/mock-desk-types";
import { buildRawDiffFiles } from "@/features/stream/stream-diff-data";
import {
  collectEntityDiffTargets,
  type DiffFocusTarget,
  StreamDiffPane,
  type UnifiedRemark,
} from "@/features/stream/stream-diff-pane";
import { cn } from "@/lib/cn";
import { type Locale, useLocale, useT } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { DiffDriftBanner } from "./diff-drift-banner";
import {
  analyzeIntentDrift,
  type DiffFlowLabels,
  type DiffLayer,
  type DiffLayerSection,
  type DiffOrderMode,
  getDiffFlowLabels,
  groupOrderedDiffFiles,
  type OrderedDiffFile,
  orderDiffFiles,
} from "./diff-flow-order";
import { SheetActions } from "./sheet-actions";
import { RiskEvidenceChip } from "./sheet-labels";

function resolveEntityPlannedPaths(
  entity: StreamEntity,
  primaryTarget: ReturnType<typeof collectEntityDiffTargets>[number] | null,
  plannedPathsOverride?: readonly string[],
): string[] {
  if (plannedPathsOverride) return [...plannedPathsOverride];
  if (primaryTarget?.kind === "merge") {
    const merged = new Set<string>();
    for (const part of entity.parts) {
      for (const p of part.paths ?? []) merged.add(p);
    }
    for (const p of entity.paths) merged.add(p);
    return [...merged];
  }
  const partKey = (primaryTarget?.partKey ?? entity.part ?? "").trim().toUpperCase();
  const activePart = partKey
    ? (entity.parts.find((p) => p.key.toUpperCase() === partKey) ?? entity.parts[0])
    : entity.parts[0];
  return activePart?.paths?.length ? activePart.paths : entity.paths;
}

function useDiffSheetData(
  entity: StreamEntity,
  isLive: boolean,
  plannedPathsOverride?: readonly string[],
) {
  // Share the exact same React Query cache key as StreamDiffPane for zero duplicate fetches.
  const diffTargets = React.useMemo(() => collectEntityDiffTargets(entity), [entity]);
  const primaryTarget = diffTargets[0] ?? null;
  const fallbackRequestId =
    primaryTarget?.requestId ??
    entity.reviewItem?.requestId ??
    entity.liveRef?.requestId ??
    entity.history[0]?.id ??
    0;

  const gitDiffQuery = useGetGitDiff(
    {
      repo: primaryTarget?.repo,
      base: primaryTarget?.base,
      head: primaryTarget?.head ?? "",
    },
    { query: { enabled: isLive && Boolean(primaryTarget?.head), retry: false, staleTime: 60_000 } },
  );
  const planDiffQuery = useGetPlanDiff(String(fallbackRequestId), {
    query: {
      enabled: isLive && fallbackRequestId > 0 && !primaryTarget?.head,
      retry: false,
      staleTime: 60_000,
    },
  });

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
    () => resolveEntityPlannedPaths(entity, primaryTarget, plannedPathsOverride),
    [entity, primaryTarget, plannedPathsOverride],
  );
  const { totalAdd, totalDel } = React.useMemo(() => {
    let add = 0;
    let del = 0;
    for (const f of diffFiles) {
      add += f.additions;
      del += f.deletions;
    }
    return { totalAdd: add, totalDel: del };
  }, [diffFiles]);

  return { diffFiles, diffFilesCount: diffFiles.length, plannedPaths, totalAdd, totalDel };
}

function useDiffSheetFlowState(
  diffFiles: readonly MockDiffFile[],
  plannedPaths: readonly string[],
  focusTarget: DiffFocusTarget | undefined,
  defaultOrderMode: DiffOrderMode,
  defaultHideGenerated: boolean,
) {
  const [orderMode, setOrderMode] = React.useState<DiffOrderMode>(defaultOrderMode);
  const [hideGenerated, setHideGenerated] = React.useState(defaultHideGenerated);
  const [localFocusTarget, setLocalFocusTarget] = React.useState<DiffFocusTarget | undefined>(
    undefined,
  );
  const focusSeqRef = React.useRef(1000);

  const orderedFiles = React.useMemo(
    () => orderDiffFiles(diffFiles, orderMode),
    [diffFiles, orderMode],
  );
  const diffPaths = React.useMemo(() => diffFiles.map((file) => file.filePath), [diffFiles]);
  const driftReport = React.useMemo(
    () => analyzeIntentDrift(diffPaths, plannedPaths),
    [diffPaths, plannedPaths],
  );
  const outOfPlanSet = React.useMemo(() => new Set(driftReport.outOfPlan), [driftReport.outOfPlan]);
  const highRiskSet = React.useMemo(
    () => new Set(driftReport.highRiskOutOfPlan),
    [driftReport.highRiskOutOfPlan],
  );

  const handleSelectFile = React.useCallback(
    (filePath: string) => {
      focusSeqRef.current += 1;
      setLocalFocusTarget({
        ...focusTarget,
        filePath,
        section: "diff",
        seq: focusSeqRef.current,
      });
    },
    [focusTarget],
  );

  const effectiveFocusTarget = React.useMemo(() => {
    if (!localFocusTarget) return focusTarget;
    if (
      focusTarget?.seq !== undefined &&
      localFocusTarget.seq !== undefined &&
      focusTarget.seq > localFocusTarget.seq
    ) {
      return focusTarget;
    }
    return localFocusTarget;
  }, [focusTarget, localFocusTarget]);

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
    handleSelectFile,
    effectiveFocusTarget,
  };
}

function fileBasename(path: string): string {
  const idx = path.lastIndexOf("/");
  return idx === -1 ? path : path.slice(idx + 1);
}

const LAYER_HEADER_TONE: Record<DiffLayer, string> = {
  contracts: "border-l1-border bg-l1-bg text-l1-fg",
  domain: "border-l2-border bg-l2-bg text-l2-fg",
  adapters: "border-c4-border bg-c4-bg text-c4-fg",
  tests: "border-success-border bg-success-bg text-success-fg",
  other: "border-border-subtle bg-surface-subtle text-muted-foreground",
};

function FlowFileButton({
  item,
  isOutOfPlan,
  isHighRisk,
  isActive,
  onSelectFile,
}: {
  item: OrderedDiffFile<MockDiffFile>;
  isOutOfPlan: boolean;
  isHighRisk: boolean;
  isActive: boolean;
  onSelectFile: (filePath: string) => void;
}) {
  return (
    <button
      type="button"
      data-flow-file={item.path}
      title={item.path}
      onClick={() => onSelectFile(item.file.filePath)}
      className={cn(
        "inline-flex max-w-full items-center gap-1.5 rounded-md border px-2 py-0.5 font-mono text-[11px] transition-colors cursor-pointer",
        isHighRisk
          ? "border-danger-border bg-danger-bg/60 text-danger-fg hover:bg-danger-bg"
          : isOutOfPlan
            ? "border-warning-border bg-warning-bg/60 text-warning-fg hover:bg-warning-bg"
            : isActive
              ? "border-border-strong bg-surface text-foreground"
              : item.isGenerated
                ? "border-border-subtle bg-surface-subtle/35 text-muted-foreground hover:text-foreground"
                : "border-border-subtle bg-surface text-foreground-secondary hover:border-border hover:bg-surface-hover hover:text-foreground",
      )}
    >
      {isHighRisk && <ShieldAlert className="size-3 shrink-0" aria-hidden="true" />}
      <span className="max-w-[190px] truncate">{fileBasename(item.path)}</span>
      <span className="text-[10px] tabular-nums text-success-fg">+{item.file.additions}</span>
      {item.file.deletions > 0 && (
        <span className="text-[10px] tabular-nums text-danger-fg">-{item.file.deletions}</span>
      )}
    </button>
  );
}

function FlowLayerSections({
  sections,
  labels,
  outOfPlanSet,
  highRiskSet,
  activeFilePath,
  onSelectFile,
}: {
  sections: readonly DiffLayerSection<MockDiffFile>[];
  labels: DiffFlowLabels;
  outOfPlanSet: ReadonlySet<string>;
  highRiskSet: ReadonlySet<string>;
  activeFilePath?: string;
  onSelectFile: (filePath: string) => void;
}) {
  return (
    <>
      {sections.map((section) => (
        <div key={section.layer} data-diff-layer={section.layer} className="space-y-1">
          <div className="flex items-center gap-1.5">
            <span
              className={cn(
                "inline-flex h-4 items-center rounded border px-1.5 text-[10px] font-semibold tracking-tight",
                LAYER_HEADER_TONE[section.layer],
              )}
            >
              {labels.layers[section.layer]}
            </span>
            <span className="font-mono text-[10px] tabular-nums text-muted-foreground">
              {section.totalFiles}
            </span>
          </div>
          <div className="space-y-1 pl-2">
            {section.groups.map((grp) => (
              <div
                key={`${section.layer}:${grp.group}`}
                data-diff-group={grp.group}
                className="flex flex-wrap items-center gap-1.5"
              >
                <span className="font-mono text-[10px] text-muted-foreground">{grp.group}</span>
                {grp.items.map((item) => (
                  <FlowFileButton
                    key={item.path}
                    item={item}
                    isOutOfPlan={outOfPlanSet.has(item.path)}
                    isHighRisk={highRiskSet.has(item.path)}
                    isActive={activeFilePath === item.file.filePath}
                    onSelectFile={onSelectFile}
                  />
                ))}
              </div>
            ))}
          </div>
        </div>
      ))}
    </>
  );
}

export function DiffFlowOutline({
  orderedFiles,
  orderMode,
  hideGenerated,
  outOfPlanSet,
  highRiskSet,
  activeFilePath,
  onSelectFile,
  locale: localeProp,
}: {
  orderedFiles: readonly OrderedDiffFile<MockDiffFile>[];
  orderMode: DiffOrderMode;
  hideGenerated: boolean;
  outOfPlanSet: ReadonlySet<string>;
  highRiskSet: ReadonlySet<string>;
  activeFilePath?: string;
  onSelectFile: (filePath: string) => void;
  locale?: Locale;
}) {
  const [activeLocale] = useLocale();
  const labels = getDiffFlowLabels(localeProp ?? activeLocale);
  const [expanded, setExpanded] = React.useState(true);

  const visibleItems = React.useMemo(
    () => (hideGenerated ? orderedFiles.filter((item) => !item.isGenerated) : [...orderedFiles]),
    [orderedFiles, hideGenerated],
  );
  const hiddenCount = orderedFiles.length - visibleItems.length;
  const sections = React.useMemo(
    () => (orderMode === "flow" ? groupOrderedDiffFiles(visibleItems) : []),
    [orderMode, visibleItems],
  );

  if (orderedFiles.length === 0) return null;

  return (
    <div
      data-diff-flow-outline={orderMode}
      className="shrink-0 border-b border-border-subtle bg-surface/85 px-3 sm:px-5 py-1.5"
    >
      <div className="flex items-center justify-between gap-2 text-[11px]">
        <button
          type="button"
          aria-expanded={expanded}
          onClick={() => setExpanded((v) => !v)}
          className="inline-flex items-center gap-1.5 font-medium text-foreground-secondary hover:text-foreground transition-colors cursor-pointer"
        >
          {expanded ? (
            <ChevronDown className="size-3 shrink-0" aria-hidden="true" />
          ) : (
            <ChevronRight className="size-3 shrink-0" aria-hidden="true" />
          )}
          <span>{labels.flowMapTitle}</span>
          <span className="rounded bg-surface-subtle px-1.5 py-0.5 font-mono text-[10px] tabular-nums text-muted-foreground">
            {visibleItems.length}
          </span>
        </button>

        {hiddenCount > 0 && (
          <span className="font-mono text-[10.5px] tabular-nums text-muted-foreground">
            {hiddenCount} {labels.generatedHiddenNote}
          </span>
        )}
      </div>

      {expanded && visibleItems.length > 0 && (
        <div className="mt-2 max-h-40 space-y-2 overflow-y-auto pr-1 pb-0.5">
          {orderMode === "flow" ? (
            <FlowLayerSections
              sections={sections}
              labels={labels}
              outOfPlanSet={outOfPlanSet}
              highRiskSet={highRiskSet}
              activeFilePath={activeFilePath}
              onSelectFile={onSelectFile}
            />
          ) : (
            <div className="flex flex-wrap gap-1.5">
              {visibleItems.map((item) => (
                <FlowFileButton
                  key={item.path}
                  item={item}
                  isOutOfPlan={outOfPlanSet.has(item.path)}
                  isHighRisk={highRiskSet.has(item.path)}
                  isActive={activeFilePath === item.file.filePath}
                  onSelectFile={onSelectFile}
                />
              ))}
            </div>
          )}
        </div>
      )}
    </div>
  );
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
  const { diffFiles, diffFilesCount, plannedPaths, totalAdd, totalDel } = useDiffSheetData(
    entity,
    isLive,
    plannedPathsProp,
  );
  const flow = useDiffSheetFlowState(
    diffFiles,
    plannedPaths,
    focusTarget,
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
            driftReport={flow.driftReport}
            hideGenerated={flow.hideGenerated}
            onToggleHideGenerated={flow.toggleHideGenerated}
            onSelectFile={flow.handleSelectFile}
            locale={locale}
          />
          <DiffFlowOutline
            orderedFiles={flow.orderedFiles}
            orderMode={flow.orderMode}
            hideGenerated={flow.hideGenerated}
            outOfPlanSet={flow.outOfPlanSet}
            highRiskSet={flow.highRiskSet}
            activeFilePath={flow.effectiveFocusTarget?.filePath}
            onSelectFile={flow.handleSelectFile}
            locale={locale}
          />
        </>
      )}

      <StreamDiffPane
        entity={entity}
        docs={docs}
        isLive={isLive}
        remarks={remarks}
        focusTarget={flow.effectiveFocusTarget}
        onAddCodeRemark={onAddCodeRemark}
        onDeleteRemark={onDeleteRemark}
        onOpenC4Node={onOpenC4Node}
      />
    </div>
  );
});
