import * as React from "react";
import type {
  DecideBatchRequest,
  DecideBatchResponse,
  MergeBatchRequest,
  MergeBatchResponse,
  StateSnapshot,
} from "@/api/generated/model";
import type { RiskLevel } from "@/data/mock-desk-types";
import type { DeskSheet } from "@/features/desk/sliding-desk";
import { useScrollFadeCallback } from "@/lib/use-scroll-fade";
import { usePreserveSheetScroll } from "@/lib/use-sheet-scroll";
import type { DecisionLevel } from "@/lib/color-coding";
import type { StreamEntity } from "@/lib/stream-items";
import {
  countStreamBatchActions,
  StreamBatchApproveBar,
  StreamBatchControls,
  type StreamBatchState,
  useStreamBatchState,
} from "./stream-batch-panel";
import { StreamEntityRow, type StreamRowVariant } from "./stream-entity-row";
import { StreamQuickLookModal } from "./stream-quick-look";
import {
  StreamSheetFilterBars,
  type StreamOriginFilter,
  type StreamScope,
  useStreamQuickLook,
  useStreamSheetFilters,
} from "./stream-sheet-filters";
import { StreamSectionsBody } from "./stream-sheet-sections";

export type { StreamOriginFilter, StreamScope };

type BunImportMeta = ImportMeta & {
  require?: (specifier: string) => Record<string, unknown>;
};

const bunRequire =
  typeof window === "undefined"
    ? (import.meta as BunImportMeta).require
    : undefined;
const isBunSsr = typeof bunRequire === "function";

const LazyBatchMergeDialog = (
  typeof bunRequire === "function"
    ? bunRequire("./batch-merge-dialog").BatchMergeDialog
    : React.lazy(() =>
        import("./batch-merge-dialog").then((m) => ({
          default: m.BatchMergeDialog,
        })),
      )
) as typeof import("./batch-merge-dialog").BatchMergeDialog;

export interface DeskStreamRuntime {
  targetBranch?: string;
  loadError?: boolean;
}

export const DeskStreamRuntimeContext =
  React.createContext<DeskStreamRuntime>({});

export interface StreamSheetProps {
  entities: StreamEntity[];
  sheets: DeskSheet[];
  focusedSheetId: string;
  activeTrailRoot?: string | null;
  savedTrailCounts?: Record<string, number>;
  remarkCounts?: Record<string, number>;
  scope: StreamScope;
  query: string;
  levels: DecisionLevel[];
  risks: RiskLevel[];
  canClose: boolean;
  isLive?: boolean;
  loadError?: boolean;
  targetBranch?: string;
  overlayOpen?: boolean;
  searchInputRef?: React.RefObject<HTMLInputElement | null>;
  onScopeChange: (s: StreamScope) => void;
  onQueryChange: (q: string) => void;
  onLevelsChange: (next: DecisionLevel[]) => void;
  onRisksChange: (next: RiskLevel[]) => void;
  onOpenEntity: (code: string) => void;
  onStackEntity: (code: string) => void;
  onFoldSheet?: () => void;
  onCloseSheet: () => void;
  onHoverSheetId?: (sheetId: string | null) => void;
  onRefresh?: () => void;
  snapshotOverride?: StateSnapshot;
  submitMergeBatch?: (payload: MergeBatchRequest) => Promise<MergeBatchResponse>;
  submitDecisionsBatch?: (payload: DecideBatchRequest) => Promise<DecideBatchResponse>;
}

function resolveStreamBatchSlots({
  batchState,
  hasWaiting,
  onOpenMergeDialog,
}: {
  batchState: StreamBatchState;
  hasWaiting: boolean;
  onOpenMergeDialog: () => void;
}) {
  const actionCount = countStreamBatchActions(batchState);
  if (actionCount === 0) {
    return {
      waitingHeaderAction: null,
      waitingSubbarControls: null,
      fallbackBatchControls: null,
    };
  }
  if (!hasWaiting) {
    return {
      waitingHeaderAction: null,
      waitingSubbarControls: null,
      fallbackBatchControls: (
        <StreamBatchControls
          batchState={batchState}
          placement="subbar"
          onOpenMergeDialog={onOpenMergeDialog}
        />
      ),
    };
  }
  if (actionCount === 1) {
    return {
      waitingHeaderAction: (
        <StreamBatchControls
          batchState={batchState}
          placement="inline"
          onOpenMergeDialog={onOpenMergeDialog}
        />
      ),
      waitingSubbarControls: null,
      fallbackBatchControls: null,
    };
  }
  return {
    waitingHeaderAction: null,
    waitingSubbarControls: (
      <StreamBatchControls
        batchState={batchState}
        placement="subbar"
        onOpenMergeDialog={onOpenMergeDialog}
      />
    ),
    fallbackBatchControls: null,
  };
}

/**
 * Reality-grounded StreamSheet with waiting queue, external signals,
 * active agent work, warm recent tail, and collapsed archive.
 */
export const StreamSheet = React.memo(function StreamSheet(props: StreamSheetProps) {
  const { entities, sheets, focusedSheetId, isLive = false, overlayOpen = false } = props;
  const runtime = React.useContext(DeskStreamRuntimeContext);
  const targetBranch = props.targetBranch ?? runtime.targetBranch;
  const loadError = props.loadError ?? runtime.loadError ?? false;
  const [mergeDialogOpen, setMergeDialogOpen] = React.useState(false);
  const handleOpenMergeDialog = React.useCallback(() => setMergeDialogOpen(true), []);
  const streamScrollElRef = React.useRef<HTMLDivElement | null>(null);
  const streamListRef = useScrollFadeCallback<HTMLDivElement>("y", { fadeSize: 32 }, streamScrollElRef);
  usePreserveSheetScroll("stream:root", streamScrollElRef);
  const batchState = useStreamBatchState(isLive, entities, props.snapshotOverride);
  const { hoveredCodeRef, quickLookEntity, closeQuickLook } = useStreamQuickLook(entities, overlayOpen, props.onOpenEntity);
  const deferredQuery = React.useDeferredValue(props.query);
  const filters = useStreamSheetFilters({
    entities,
    scope: props.scope,
    query: deferredQuery,
    levels: props.levels,
    risks: props.risks,
    loadError,
    onScopeChange: props.onScopeChange,
    onQueryChange: props.onQueryChange,
    onLevelsChange: props.onLevelsChange,
    onRisksChange: props.onRisksChange,
  });
  const focusedSheet = sheets.find((s) => s.id === focusedSheetId) ?? sheets[sheets.length - 1];
  const batchSlots = resolveStreamBatchSlots({ batchState, hasWaiting: filters.groups.waiting.length > 0, onOpenMergeDialog: handleOpenMergeDialog });

  const renderRow = (item: StreamEntity, variant: StreamRowVariant) => (
    <StreamEntityRow
      key={item.code}
      item={item}
      variant={variant}
      entities={entities}
      sheets={sheets}
      focusedSheet={focusedSheet}
      activeTrailRoot={props.activeTrailRoot}
      savedTrailCounts={props.savedTrailCounts}
      remarkCounts={props.remarkCounts}
      activeCollisionsByCode={filters.activeCollisionsByCode}
      batchState={batchState}
      query={deferredQuery}
      hoveredCodeRef={hoveredCodeRef}
      onOpenEntity={props.onOpenEntity}
      onStackEntity={props.onStackEntity}
      onHoverSheetId={props.onHoverSheetId}
    />
  );

  return (
    <div className="flex h-full min-h-0 flex-col overflow-hidden">
      <StreamSheetFilterBars
        filters={filters}
        query={props.query}
        levels={props.levels}
        risks={props.risks}
        canClose={props.canClose}
        searchInputRef={props.searchInputRef}
        onScopeChange={props.onScopeChange}
        onQueryChange={props.onQueryChange}
        onLevelsChange={props.onLevelsChange}
        onRisksChange={props.onRisksChange}
        onFoldSheet={props.onFoldSheet}
        onCloseSheet={props.onCloseSheet}
      />

      <div ref={streamListRef} data-stream-scroll="true" className="min-h-0 flex-1 overflow-y-auto px-3 py-3 pb-8 space-y-3">
        <StreamSectionsBody
          isQuietDay={filters.isQuietDay}
          isLive={isLive}
          loadError={loadError}
          targetBranch={targetBranch}
          totalEntities={entities.length}
          waitingHeaderAction={batchSlots.waitingHeaderAction}
          waitingSubbarControls={batchSlots.waitingSubbarControls}
          batchControls={batchSlots.fallbackBatchControls}
          groups={filters.groups}
          isArchiveExpanded={filters.isArchiveExpanded}
          totalMatched={filters.totalMatched}
          pendingOnly={filters.pendingOnly}
          hasSearch={filters.hasSearch}
          hasActiveFilters={filters.hasActiveFilters}
          activeFilterCount={filters.activeFilterCount}
          scrollRef={streamScrollElRef}
          renderRow={renderRow}
          onOpenEntity={props.onOpenEntity}
          onToggleArchive={filters.toggleArchive}
          onResetFiltersAndQuery={filters.resetFiltersAndQuery}
          onRefresh={props.onRefresh}
        />
      </div>

      <StreamBatchApproveBar
        batchState={batchState}
        onRefresh={props.onRefresh}
        submitDecisionsBatch={props.submitDecisionsBatch}
      />
      {(mergeDialogOpen || isBunSsr) && (
        <React.Suspense fallback={null}>
          <LazyBatchMergeDialog
            open={mergeDialogOpen}
            onOpenChange={setMergeDialogOpen}
            batch={batchState.compatibleMergeBatch}
            rev={batchState.rev}
            onRefresh={props.onRefresh}
            submitMergeBatch={props.submitMergeBatch}
          />
        </React.Suspense>
      )}
      <StreamQuickLookModal
        entity={quickLookEntity}
        onClose={closeQuickLook}
        onOpenEntity={props.onOpenEntity}
        onStackEntity={props.onStackEntity}
      />
    </div>
  );
});
