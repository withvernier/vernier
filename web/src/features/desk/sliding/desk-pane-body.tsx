import * as React from "react";
import { DeskFileSheet } from "./desk-file-sheet";
import { EntitySheet } from "@/features/desk/sheets/entity-sheet";
import { StreamSheet } from "@/features/desk/stream-sheet";
import type { DiffFocusTarget, UnifiedRemark } from "@/features/stream/stream-diff-pane";
import { saveReplyDrafts } from "@/lib/ergonomics";
import { useT } from "@/lib/i18n";
import type { DeskNavigator } from "@/lib/nav-graph";
import type { RealityGraph } from "@/lib/reality-graph";
import type { StreamEntity } from "@/lib/stream-items";
import { C4SheetPane, DocSheetPane, TodaySheetPane } from "./desk-aux-sheet-panes";
import type { SlidingDeskProps } from "./desk-props";
import type { SlidingDeskState } from "./use-sliding-desk";
import type { DeskPaneProps } from "./pane-props";
import { MissingEntitySheet } from "../sheets/missing-entity-sheet";

const EMPTY_REMARKS: UnifiedRemark[] = [];

const LazyDiffSheet = React.lazy(() =>
  import("@/features/desk/sheets/diff-sheet").then((m) => ({
    default: m.DiffSheet,
  })),
);

const LazySpecSheet = React.lazy(() =>
  import("@/features/desk/sheets/plan-sheet").then((m) => ({
    default: m.SpecSheet,
  })),
);

const LazyKnowledgeNavigatorSheet = React.lazy(() =>
  import("@/features/desk/knowledge-sheet").then((m) => ({
    default: m.KnowledgeNavigatorSheet,
  })),
);

function PaneLoadingFallback({ label }: { label?: string }) {
  const tr = useT();
  return (
    <div className="flex h-full w-full items-center justify-center text-[12px] text-muted-foreground">
      {label ?? tr("common.loading")}
    </div>
  );
}

type PaneBodyProps = { props: SlidingDeskProps; state: SlidingDeskState; pane: DeskPaneProps };
type PaneEntityProps = PaneBodyProps & { sheetEntity: NonNullable<DeskPaneProps["sheetEntity"]> };

function openDiffForEntity(input: PaneEntityProps, focus?: DiffFocusTarget) {
  const { props, state, pane, sheetEntity } = input;
  if (focus) {
    state.setDiffFocusByCode((prev) => ({
      ...prev,
      [sheetEntity.code]: { ...focus, seq: (prev[sheetEntity.code]?.seq ?? 0) + 1 },
    }));
  }
  props.onStackDiffSheet(sheetEntity.code, pane.sheet.id);
}

function quoteInReplyForEntity(input: PaneEntityProps, quote: string, letterId: number | null) {
  const { props, state, pane, sheetEntity } = input;
  props.onFocusSheet(pane.sheet.id);
  state.setReplyDrafts((prev) => {
    const cur = prev[sheetEntity.code] ?? "";
    const nextVal = cur.trim() ? `${cur.trimEnd()}\n\n${quote}` : quote;
    const updated = { ...prev, [sheetEntity.code]: nextVal };
    saveReplyDrafts(`desk-${props.projectKey}`, updated);
    return updated;
  });
  state.openComposerFor(pane.sheet.id, letterId);
}

function hasSheetWithId(sheets: SlidingDeskProps["sheets"], id: string): boolean {
  return sheets.some((s) => s.id === id);
}

function sameTaskGraphContext(
  prevGraph: RealityGraph | undefined,
  nextGraph: RealityGraph | undefined,
  code: string,
): boolean {
  if (prevGraph === nextGraph) return true;
  if (!prevGraph || !nextGraph) return false;
  const nodeId = `task:${code}`;
  const prevEdges = prevGraph.adjByNodeId.get(nodeId) ?? [];
  const nextEdges = nextGraph.adjByNodeId.get(nodeId) ?? [];
  if (prevEdges.length !== nextEdges.length) return false;
  for (let i = 0; i < prevEdges.length; i += 1) {
    const a = prevEdges[i];
    const b = nextEdges[i];
    if (a.from !== b.from || a.to !== b.to || a.kind !== b.kind) return false;
    const otherId = a.from === nodeId ? a.to : a.from;
    const prevOther = prevGraph.nodesById.get(otherId);
    const nextOther = nextGraph.nodesById.get(otherId);
    if (
      prevOther?.kind !== nextOther?.kind ||
      prevOther?.meta?.claim?.claim_state !== nextOther?.meta?.claim?.claim_state ||
      prevOther?.meta?.claim?.evidence?.length !== nextOther?.meta?.claim?.evidence?.length
    ) {
      return false;
    }
  }
  return true;
}

function sameEntityRelationalContext(
  entity: StreamEntity,
  prevEntities: StreamEntity[],
  nextEntities: StreamEntity[],
  prevGraph: RealityGraph | undefined,
  nextGraph: RealityGraph | undefined,
): boolean {
  if (prevEntities === nextEntities && prevGraph === nextGraph) return true;
  if (entity.kind === "group" || entity.quarantined || entity.unblocks.length > 0) {
    return false;
  }
  if (entity.parentTaskId) {
    const prevParent = prevEntities.find((e) => e.taskItem?.id === entity.parentTaskId);
    const nextParent = nextEntities.find((e) => e.taskItem?.id === entity.parentTaskId);
    if (prevParent !== nextParent) return false;
  }
  return sameTaskGraphContext(prevGraph, nextGraph, entity.code);
}

const StreamPane = React.memo(
  function StreamPane({ props, state, pane }: PaneBodyProps) {
    const sheetId = pane.sheet.id;
    const latestRef = React.useRef({ props, state });
    latestRef.current = { props, state };

    const handlers = React.useMemo(
      () => ({
        onScopeChange: (s: SlidingDeskProps["scope"]) => latestRef.current.props.onScopeChange(s),
        onQueryChange: (q: string) => latestRef.current.props.onQueryChange(q),
        onLevelsChange: (next: SlidingDeskProps["levels"]) => latestRef.current.props.onLevelsChange(next),
        onRisksChange: (next: SlidingDeskProps["risks"]) => latestRef.current.props.onRisksChange(next),
        onOpenEntity: (code: string) => latestRef.current.props.onOpenEntitySheet(code, sheetId),
        onStackEntity: (code: string) => latestRef.current.props.onStackEntitySheet(code, sheetId),
        onFoldSheet: () => latestRef.current.state.toggleCollapseSheet(sheetId),
        onCloseSheet: () => latestRef.current.props.onCloseSheet(sheetId),
        onHoverSheetId: (id: string | null) => latestRef.current.props.onHoverLinkSheet?.(id),
        onRefresh: () => latestRef.current.props.onRefresh(),
      }),
      [sheetId],
    );

    return (
      <StreamSheet
        entities={props.entities}
        sheets={props.sheets}
        focusedSheetId={props.focusedSheetId}
        activeTrailRoot={props.activeTrailRoot}
        savedTrailCounts={props.savedTrailCounts}
        remarkCounts={state.remarkCounts}
        scope={props.scope}
        query={props.query}
        levels={props.levels}
        risks={props.risks}
        canClose={props.sheets.length > 1}
        isLive={props.isLive}
        overlayOpen={state.overlayOpen}
        searchInputRef={props.searchInputRef}
        {...handlers}
      />
    );
  },
  (prev, next) =>
    prev.pane.sheet.id === next.pane.sheet.id &&
    prev.props.entities === next.props.entities &&
    prev.props.sheets === next.props.sheets &&
    prev.props.focusedSheetId === next.props.focusedSheetId &&
    prev.props.activeTrailRoot === next.props.activeTrailRoot &&
    prev.props.savedTrailCounts === next.props.savedTrailCounts &&
    prev.state.remarkCounts === next.state.remarkCounts &&
    prev.props.scope === next.props.scope &&
    prev.props.query === next.props.query &&
    prev.props.levels === next.props.levels &&
    prev.props.risks === next.props.risks &&
    prev.props.isLive === next.props.isLive &&
    prev.state.overlayOpen === next.state.overlayOpen &&
    prev.props.searchInputRef === next.props.searchInputRef,
);

function useTaskEntityHandlers(
  sheetId: string,
  entityCode: string,
  latestRef: React.RefObject<PaneEntityProps>,
) {
  return React.useMemo(() => {
    const stableNav: DeskNavigator = {
      openTask: (taskCode) => latestRef.current.pane.sheetNav.openTask(taskCode),
      openTaskThread: (taskCode) => latestRef.current.pane.sheetNav.openTaskThread(taskCode),
      openReview: (opts) => latestRef.current.pane.sheetNav.openReview(opts),
      openKnowledge: (opts) => latestRef.current.pane.sheetNav.openKnowledge(opts),
    };
    const callbacks = {
      onOpenDiffSheet: (focus?: DiffFocusTarget) => openDiffForEntity(latestRef.current, focus),
      onOpenSpecSheet: () => latestRef.current.props.onStackSpecSheet(entityCode, sheetId),
      onFoldSheet: () => latestRef.current.state.toggleCollapseSheet(sheetId),
      onCloseSheet: () => latestRef.current.props.onCloseSheet(sheetId),
      onOpenRelatedTask: (code: string) => latestRef.current.props.onStackEntitySheet(code, sheetId),
      onSelectReplyTarget: (id: number | null) => {
        const cur = latestRef.current;
        cur.props.onFocusSheet(sheetId);
        cur.state.setReplyTargetId(id);
        if (id !== null) cur.state.openComposerFor(sheetId, id);
      },
      onQuoteToReply: (quote: string, letterId?: number) =>
        quoteInReplyForEntity(latestRef.current, quote, letterId ?? null),
      onAddTextRemark: (q: string, n: string) => latestRef.current.state.addTextRemark(entityCode, q, n),
      onUpdateRemark: (id: string, n: string) => latestRef.current.state.updateRemark(entityCode, id, n),
      onDeleteRemark: (id: string) => latestRef.current.state.removeRemark(entityCode, id),
      onPromoteRemarkToSpec: (rm: UnifiedRemark) =>
        latestRef.current.state.handlePromoteRemarkToSpec(latestRef.current.sheetEntity, rm),
      onOpenDiscrepancy: (d: Parameters<SlidingDeskState["handleOpenDiscrepancy"]>[0]) =>
        latestRef.current.state.handleOpenDiscrepancy(d, sheetId),
      onVerifyQuote: (q: string, msgId?: number) =>
        void latestRef.current.state.handleVerifyQuote(latestRef.current.sheetEntity, q, sheetId, msgId),
      onUseInPlan: (q: string, dest: "plan" | "openspec" | "adr", msgId?: number) =>
        void latestRef.current.state.handleUseInPlan(latestRef.current.sheetEntity, q, dest, msgId),
      onDisputeQuote: (q: string, r: string, msgId?: number) =>
        void latestRef.current.state.handleDisputeQuote(latestRef.current.sheetEntity, q, r, msgId),
      onAttestClaim: (claimId: string, relation: "supports" | "contradicts" | "dismiss") =>
        latestRef.current.state.handleAttestClaim(claimId, relation),
      onQuarantineAction: (action: "link" | "take" | "dismiss", targetId?: string) =>
        latestRef.current.state.handleQuarantineAction(latestRef.current.sheetEntity, action, targetId),
      onLinkToTask: (letterId: number, taskCode: string) =>
        latestRef.current.state.handleLinkToTask(letterId, taskCode),
      onRefresh: () => latestRef.current.props.onRefresh(),
      onOpenC4Node: (nodeId: string) => latestRef.current.props.onStackC4Sheet(nodeId, sheetId),
      onOpenDoc: (docQuery: string) => latestRef.current.props.onStackDocSheet(docQuery, sheetId),
      onAnswerQuestion: (item: Parameters<SlidingDeskProps["onAnswerQuestion"]>[0], opt: string) =>
        latestRef.current.props.onAnswerQuestion(item, opt),
      onDecideCritical: (
        item: Parameters<SlidingDeskProps["onDecideCritical"]>[0],
        verdict: "approve" | "return",
      ) => latestRef.current.props.onDecideCritical(item, verdict),
      onOpenReturnDialog: (prefillReason?: string) => {
        latestRef.current.props.onFocusSheet(sheetId);
        latestRef.current.state.setReturnTargetCode(entityCode, prefillReason);
      },
      onOpenCloseDialog: () => {
        latestRef.current.props.onFocusSheet(sheetId);
        latestRef.current.state.setCloseTargetCode(entityCode);
      },
      onHoverLinkSheet: (id: string | null) => latestRef.current.props.onHoverLinkSheet?.(id),
      onCleanupWorktreeChange: (checked: boolean) =>
        latestRef.current.state.setCleanupWorktreeByCode(entityCode, checked),
      onRetryMerge: () => {
        const cur = latestRef.current;
        if (!cur.sheetEntity.inboxItem) return;
        cur.props.onDecide([cur.sheetEntity.inboxItem], "approved", undefined, {
          cleanupWorktree: cur.state.isCleanupWorktree(entityCode),
        });
      },
      onDismissMergeError: () => latestRef.current.props.onClearMergeError?.(entityCode),
      onOpenPeerDiff: (peerCode: string, filePath: string) => {
        latestRef.current.state.setDiffFocusByCode((prev) => ({
          ...prev,
          [peerCode]: { filePath, seq: (prev[peerCode]?.seq ?? 0) + 1 },
        }));
        latestRef.current.props.onStackDiffSheet(peerCode, sheetId);
      },
    };
    return { stableNav, callbacks };
  }, [sheetId, entityCode, latestRef]);
}

export function areTaskEntityPanePropsEqual(prev: PaneEntityProps, next: PaneEntityProps): boolean {
  const code = next.sheetEntity.code;
  const sheetId = next.pane.sheet.id;
  if (
    prev.pane.sheet.id !== sheetId ||
    prev.sheetEntity !== next.sheetEntity ||
    prev.props.docs !== next.props.docs ||
    prev.props.isMutating !== next.props.isMutating ||
    (prev.props.sheets.length > 1) !== (next.props.sheets.length > 1) ||
    hasSheetWithId(prev.props.sheets, `diff:${code}`) !== hasSheetWithId(next.props.sheets, `diff:${code}`) ||
    hasSheetWithId(prev.props.sheets, `spec:${code}`) !== hasSheetWithId(next.props.sheets, `spec:${code}`) ||
    (prev.state.remarksByCode[code] ?? EMPTY_REMARKS) !== (next.state.remarksByCode[code] ?? EMPTY_REMARKS) ||
    prev.state.previousByCode[code] !== next.state.previousByCode[code] ||
    (prev.state.composerSheetId === sheetId ? prev.state.replyTargetId : null) !==
      (next.state.composerSheetId === sheetId ? next.state.replyTargetId : null) ||
    prev.state.isCleanupWorktree(code) !== next.state.isCleanupWorktree(code) ||
    prev.props.mergeErrorsByCode?.[code] !== next.props.mergeErrorsByCode?.[code] ||
    Boolean(prev.props.onClearMergeError) !== Boolean(next.props.onClearMergeError)
  ) {
    return false;
  }
  return sameEntityRelationalContext(
    next.sheetEntity,
    prev.props.entities,
    next.props.entities,
    prev.props.realityGraph,
    next.props.realityGraph,
  );
}

const TaskEntityPane = React.memo(function TaskEntityPane(input: PaneEntityProps) {
  const { props, state, pane, sheetEntity } = input;
  const latestRef = React.useRef(input);
  latestRef.current = input;
  const { stableNav, callbacks } = useTaskEntityHandlers(pane.sheet.id, sheetEntity.code, latestRef);
  const { onRetryMerge, onDismissMergeError, ...coreHandlers } = callbacks;

  return (
    <EntitySheet
      entity={sheetEntity}
      previousRemarks={state.previousByCode[sheetEntity.code]}
      allEntities={props.entities}
      docs={props.docs}
      graph={props.realityGraph}
      isMutating={props.isMutating}
      remarks={state.remarksByCode[sheetEntity.code] ?? EMPTY_REMARKS}
      replyTargetId={state.composerSheetId === pane.sheet.id ? state.replyTargetId : null}
      diffOpen={hasSheetWithId(props.sheets, `diff:${sheetEntity.code}`)}
      specOpen={hasSheetWithId(props.sheets, `spec:${sheetEntity.code}`)}
      nav={stableNav}
      canClose={props.sheets.length > 1}
      cleanupWorktree={state.isCleanupWorktree(sheetEntity.code)}
      mergeError={props.mergeErrorsByCode?.[sheetEntity.code]}
      {...coreHandlers}
      onRetryMerge={sheetEntity.inboxItem ? onRetryMerge : undefined}
      onDismissMergeError={props.onClearMergeError ? onDismissMergeError : undefined}
    />
  );
}, areTaskEntityPanePropsEqual);

const TaskDiffPane = React.memo(
  function TaskDiffPane(input: PaneEntityProps) {
    const { props, state, pane, sheetEntity } = input;
    const sheetId = pane.sheet.id;
    const code = sheetEntity.code;
    const latestRef = React.useRef(input);
    latestRef.current = input;

    const handlers = React.useMemo(
      () => ({
        onAddCodeRemark: (fp: string, lk: string, ln: number, n: string, sha?: string) =>
          latestRef.current.state.addCodeRemark(code, fp, lk, ln, n, sha),
        onDeleteRemark: (id: string) => latestRef.current.state.removeRemark(code, id),
        onOpenSpecSheet: () => latestRef.current.props.onStackSpecSheet(code, sheetId),
        onOpenC4Node: (nodeId: string) => latestRef.current.props.onStackC4Sheet(nodeId, sheetId),
        onFoldSheet: () => latestRef.current.state.toggleCollapseSheet(sheetId),
        onCloseSheet: () => latestRef.current.props.onCloseSheet(sheetId),
      }),
      [sheetId, code],
    );

    return (
      <React.Suspense fallback={<PaneLoadingFallback />}>
        <LazyDiffSheet
          entity={sheetEntity}
          docs={props.docs}
          isLive={props.isLive}
          remarks={state.remarksByCode[code] ?? EMPTY_REMARKS}
          focusTarget={state.diffFocusByCode[code]}
          {...handlers}
        />
      </React.Suspense>
    );
  },
  (prev, next) => {
    const code = next.sheetEntity.code;
    return (
      prev.pane.sheet.id === next.pane.sheet.id &&
      prev.sheetEntity === next.sheetEntity &&
      prev.props.docs === next.props.docs &&
      prev.props.isLive === next.props.isLive &&
      (prev.state.remarksByCode[code] ?? EMPTY_REMARKS) ===
        (next.state.remarksByCode[code] ?? EMPTY_REMARKS) &&
      prev.state.diffFocusByCode[code] === next.state.diffFocusByCode[code]
    );
  },
);

const TaskPlanPane = React.memo(
  function TaskPlanPane(input: PaneEntityProps) {
    const { props, pane, sheetEntity } = input;
    const sheetId = pane.sheet.id;
    const code = sheetEntity.code;
    const latestRef = React.useRef(input);
    latestRef.current = input;

    const handlers = React.useMemo(
      () => ({
        onAddTextRemark: (q: string, n: string) => latestRef.current.state.addTextRemark(code, q, n),
        onQuoteToReply: (quote: string) => quoteInReplyForEntity(latestRef.current, quote, null),
        onOpenDiffSheet: (focus?: DiffFocusTarget) => openDiffForEntity(latestRef.current, focus),
        onOpenDoc: (q: string) => latestRef.current.props.onStackDocSheet(q, sheetId),
        onOpenC4Node: (nodeId: string) => latestRef.current.props.onStackC4Sheet(nodeId, sheetId),
        onFoldSheet: () => latestRef.current.state.toggleCollapseSheet(sheetId),
        onCloseSheet: () => latestRef.current.props.onCloseSheet(sheetId),
      }),
      [sheetId, code],
    );

    return (
      <React.Suspense fallback={<PaneLoadingFallback />}>
        <LazySpecSheet
          entity={sheetEntity}
          allEntities={props.entities}
          graph={props.realityGraph}
          {...handlers}
        />
      </React.Suspense>
    );
  },
  (prev, next) =>
    prev.pane.sheet.id === next.pane.sheet.id &&
    prev.sheetEntity === next.sheetEntity &&
    sameEntityRelationalContext(
      next.sheetEntity,
      prev.props.entities,
      next.props.entities,
      prev.props.realityGraph,
      next.props.realityGraph,
    ),
);

const KnowledgePane = React.memo(
  function KnowledgePane({
    props,
    state,
    sheet,
  }: Pick<PaneBodyProps, "props" | "state"> & {
    sheet: Extract<DeskPaneProps["sheet"], { kind: "knowledge" }>;
  }) {
    const latestRef = React.useRef({ props, state });
    latestRef.current = { props, state };

    const handlers = React.useMemo(
      () => ({
        onOpenDoc: (q: string) => latestRef.current.props.onStackDocSheet(q, sheet.id),
        onFoldSheet: () => latestRef.current.state.toggleCollapseSheet(sheet.id),
        onCloseSheet: () => latestRef.current.props.onCloseSheet(sheet.id),
      }),
      [sheet.id],
    );

    return (
      <React.Suspense fallback={<PaneLoadingFallback label="Загрузка базы знаний…" />}>
        <LazyKnowledgeNavigatorSheet
          docs={props.docs}
          isLive={props.isLive}
          initialMode={sheet.mode}
          openDocIds={state.openDocIds}
          {...handlers}
        />
      </React.Suspense>
    );
  },
  (prev, next) =>
    prev.sheet.id === next.sheet.id &&
    prev.sheet.mode === next.sheet.mode &&
    prev.props.docs === next.props.docs &&
    prev.props.isLive === next.props.isLive &&
    prev.state.openDocIds === next.state.openDocIds,
);

function renderPaneContent(input: PaneBodyProps) {
  const { props, state, pane } = input;
  const { sheet, matchedDoc, sheetEntity } = pane;
  switch (sheet.kind) {
    case "stream":
      return <StreamPane {...input} />;
    case "entity":
    case "diff":
    case "spec":
      if (!sheetEntity) {
        return (
          <MissingEntitySheet
            kind={sheet.kind}
            code={sheet.code}
            isLoading={props.entities.length === 0}
            onFoldSheet={() => state.toggleCollapseSheet(sheet.id)}
            onCloseSheet={() => props.onCloseSheet(sheet.id)}
            onRefresh={props.onRefresh}
          />
        );
      }
      if (sheet.kind === "diff") return <TaskDiffPane {...input} sheetEntity={sheetEntity} />;
      if (sheet.kind === "spec") return <TaskPlanPane {...input} sheetEntity={sheetEntity} />;
      return <TaskEntityPane {...input} sheetEntity={sheetEntity} />;
    case "file":
      return <DeskFileSheet project={props.projectKey ?? ""} source={sheet.source}
        onFold={() => state.toggleCollapseSheet(sheet.id)} onClose={() => props.onCloseSheet(sheet.id)} />;
    case "doc":
      return <DocSheetPane sheet={sheet} matchedDoc={matchedDoc} props={props} state={state} />;
    case "c4":
      return <C4SheetPane sheet={sheet} props={props} state={state} />;
    case "knowledge":
      return <KnowledgePane props={props} state={state} sheet={sheet} />;
    case "today":
      return (
        <TodaySheetPane
          sheetId={sheet.id}
          canClose={props.sheets.length > 1}
          daySummary={props.daySummary}
          entities={props.entities}
          isInboxZero={props.isInboxZero}
          isLive={props.isLive}
          onRefresh={props.onRefresh}
          onStackEntitySheet={props.onStackEntitySheet}
          onSwitchToActive={props.onSwitchToActive}
          onOpenZones={props.onOpenZones}
          onFold={() => state.toggleCollapseSheet(sheet.id)}
          onClose={() => props.onCloseSheet(sheet.id)}
        />
      );
  }
}

export function DeskPaneBody(input: PaneBodyProps) {
  return (
    <div className="@container min-h-0 flex-1 overflow-hidden flex flex-col">
      {renderPaneContent(input)}
    </div>
  );
}
