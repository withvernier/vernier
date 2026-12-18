import * as React from "react";
import { DiffSheet, EntitySheet, SpecSheet } from "@/features/desk/sheet-views";
import { StreamSheet } from "@/features/desk/stream-sheet";
import type { DiffFocusTarget } from "@/features/stream/stream-diff-pane";
import { saveReplyDrafts } from "@/lib/ergonomics";
import { C4SheetPane, DocSheetPane, TodaySheetPane } from "./desk-aux-sheet-panes";
import type { SlidingDeskProps } from "./desk-props";
import type { SlidingDeskState } from "./use-sliding-desk";
import type { DeskPaneProps } from "./pane-props";
import { MissingEntitySheet } from "../sheets/missing-entity-sheet";

const LazyKnowledgeNavigatorSheet = React.lazy(() =>
  import("@/features/desk/knowledge-sheet").then((m) => ({
    default: m.KnowledgeNavigatorSheet,
  })),
);

function AuxPaneBody({
  sheet,
  canClose,
  daySummary,
  entities,
  isInboxZero,
  isLive,
  onRefresh,
  onStackEntitySheet,
  onSwitchToActive,
  onOpenZones,
  onFold,
  onClose,
}: {
  sheet: DeskPaneProps["sheet"];
  canClose: boolean;
  daySummary: SlidingDeskProps["daySummary"];
  entities: SlidingDeskProps["entities"];
  isInboxZero: boolean;
  isLive: boolean;
  onRefresh: () => void;
  onStackEntitySheet: (code: string, afterSheetId: string) => void;
  onSwitchToActive: () => void;
  onOpenZones: (afterSheetId: string) => void;
  onFold: () => void;
  onClose: () => void;
}) {
  if (sheet.kind === "today") {
    return (
      <TodaySheetPane
        sheetId={sheet.id}
        canClose={canClose}
        daySummary={daySummary}
        entities={entities}
        isInboxZero={isInboxZero}
        isLive={isLive}
        onRefresh={onRefresh}
        onStackEntitySheet={onStackEntitySheet}
        onSwitchToActive={onSwitchToActive}
        onOpenZones={onOpenZones}
        onFold={onFold}
        onClose={onClose}
      />
    );
  }
  return null;
}

type PaneBodyProps = { props: SlidingDeskProps; state: SlidingDeskState; pane: DeskPaneProps };
type PaneEntityProps = PaneBodyProps & { sheetEntity: NonNullable<DeskPaneProps["sheetEntity"]> };

function paneThreadActions({ props, state, pane, sheetEntity }: PaneEntityProps) {
  const { sheet } = pane;
  return {
    openDiff(focus?: DiffFocusTarget) {
      if (focus) {
        state.setDiffFocusByCode((prev) => ({
          ...prev,
          [sheetEntity.code]: { ...focus, seq: (prev[sheetEntity.code]?.seq ?? 0) + 1 },
        }));
      }
      props.onStackDiffSheet(sheetEntity.code, sheet.id);
    },
    quoteInReply(quote: string, letterId: number | null) {
      props.onFocusSheet(sheet.id);
      state.setReplyDrafts((prev) => {
        const cur = prev[sheetEntity.code] ?? "";
        const nextVal = cur.trim() ? `${cur.trimEnd()}\n\n${quote}` : quote;
        const updated = { ...prev, [sheetEntity.code]: nextVal };
        saveReplyDrafts(`desk-${props.projectKey}`, updated);
        return updated;
      });
      state.openComposerFor(sheet.id, letterId);
    },
  };
}

function StreamPane({ props, state, pane }: PaneBodyProps) {
  const { sheet } = pane;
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
      onScopeChange={props.onScopeChange}
      onQueryChange={props.onQueryChange}
      onLevelsChange={props.onLevelsChange}
      onRisksChange={props.onRisksChange}
      onOpenEntity={(code) => props.onOpenEntitySheet(code, sheet.id)}
      onStackEntity={(code) => props.onStackEntitySheet(code, sheet.id)}
      onFoldSheet={() => state.toggleCollapseSheet(sheet.id)}
      onCloseSheet={() => props.onCloseSheet(sheet.id)}
      onHoverSheetId={props.onHoverLinkSheet}
      onRefresh={props.onRefresh}
    />
  );
}

function TaskEntityPane(input: PaneEntityProps) {
  const { props, state, pane, sheetEntity } = input;
  const { sheet, sheetNav } = pane;
  const { openDiff, quoteInReply } = paneThreadActions(input);
  return (
    <EntitySheet
      entity={sheetEntity}
      previousRemarks={state.previousByCode[sheetEntity.code]}
      allEntities={props.entities}
      docs={props.docs}
      graph={props.realityGraph}
      isMutating={props.isMutating}
      remarks={state.remarksByCode[sheetEntity.code] ?? []}
      replyTargetId={state.composerSheetId === sheet.id ? state.replyTargetId : null}
      diffOpen={props.sheets.some((s) => s.id === `diff:${sheetEntity.code}`)}
      specOpen={props.sheets.some((s) => s.id === `spec:${sheetEntity.code}`)}
      nav={sheetNav}
      canClose={props.sheets.length > 1}
      onOpenDiffSheet={openDiff}
      onOpenSpecSheet={() => props.onStackSpecSheet(sheetEntity.code, sheet.id)}
      onFoldSheet={() => state.toggleCollapseSheet(sheet.id)}
      onCloseSheet={() => props.onCloseSheet(sheet.id)}
      onOpenRelatedTask={(code) => props.onStackEntitySheet(code, sheet.id)}
      onSelectReplyTarget={(id) => {
        props.onFocusSheet(sheet.id);
        state.setReplyTargetId(id);
        if (id !== null) state.openComposerFor(sheet.id, id);
      }}
      onQuoteToReply={(quote, letterId) => quoteInReply(quote, letterId ?? null)}
      onAddTextRemark={(q, n) => state.addTextRemark(sheetEntity.code, q, n)}
      onUpdateRemark={(id, n) => state.updateRemark(sheetEntity.code, id, n)}
      onDeleteRemark={(id) => state.removeRemark(sheetEntity.code, id)}
      onPromoteRemarkToSpec={(rm) => state.handlePromoteRemarkToSpec(sheetEntity, rm)}
      onOpenDiscrepancy={(d) => state.handleOpenDiscrepancy(d, sheet.id)}
      onVerifyQuote={(q, msgId) => void state.handleVerifyQuote(sheetEntity, q, sheet.id, msgId)}
      onUseInPlan={(q, dest, msgId) => void state.handleUseInPlan(sheetEntity, q, dest, msgId)}
      onDisputeQuote={(q, r, msgId) => void state.handleDisputeQuote(sheetEntity, q, r, msgId)}
      onAttestClaim={state.handleAttestClaim}
      onQuarantineAction={(action, targetId) => state.handleQuarantineAction(sheetEntity, action, targetId)}
      onLinkToTask={state.handleLinkToTask}
      onRefresh={props.onRefresh}
      onOpenC4Node={(nodeId) => props.onStackC4Sheet(nodeId, sheet.id)}
      onOpenDoc={(docQuery) => props.onStackDocSheet(docQuery, sheet.id)}
      onAnswerQuestion={props.onAnswerQuestion}
      onDecideCritical={props.onDecideCritical}
      onOpenReturnDialog={(prefillReason) => {
        props.onFocusSheet(sheet.id);
        state.setReturnTargetCode(sheetEntity.code, prefillReason);
      }}
      onOpenCloseDialog={() => {
        props.onFocusSheet(sheet.id);
        state.setCloseTargetCode(sheetEntity.code);
      }}
      onHoverLinkSheet={props.onHoverLinkSheet}
      cleanupWorktree={state.isCleanupWorktree(sheetEntity.code)}
      onCleanupWorktreeChange={(checked) =>
        state.setCleanupWorktreeByCode((prev) => ({
          ...prev,
          [sheetEntity.code]: checked,
        }))
      }
      mergeError={props.mergeErrorsByCode?.[sheetEntity.code]}
      onRetryMerge={
        sheetEntity.inboxItem
          ? () =>
              props.onDecide(
                [sheetEntity.inboxItem!],
                "approved",
                undefined,
                { cleanupWorktree: state.isCleanupWorktree(sheetEntity.code) },
              )
          : undefined
      }
      onDismissMergeError={
        props.onClearMergeError
          ? () => props.onClearMergeError?.(sheetEntity.code)
          : undefined
      }
      onOpenPeerDiff={(peerCode, filePath) => {
        state.setDiffFocusByCode((prev) => ({
          ...prev,
          [peerCode]: {
            filePath,
            seq: (prev[peerCode]?.seq ?? 0) + 1,
          },
        }));
        props.onStackDiffSheet(peerCode, sheet.id);
      }}
    />
  );
}

function TaskDiffPane({ props, state, pane, sheetEntity }: PaneEntityProps) {
  const { sheet } = pane;
  return (
    <DiffSheet
      entity={sheetEntity}
      docs={props.docs}
      isLive={props.isLive}
      remarks={state.remarksByCode[sheetEntity.code] ?? []}
      focusTarget={state.diffFocusByCode[sheetEntity.code]}
      onAddCodeRemark={(fp, lk, ln, n, sha) =>
        state.addCodeRemark(sheetEntity.code, fp, lk, ln, n, sha)
      }
      onDeleteRemark={(id) => state.removeRemark(sheetEntity.code, id)}
      onOpenSpecSheet={() => props.onStackSpecSheet(sheetEntity.code, sheet.id)}
      onOpenC4Node={(nodeId) => props.onStackC4Sheet(nodeId, sheet.id)}
      onFoldSheet={() => state.toggleCollapseSheet(sheet.id)}
      onCloseSheet={() => props.onCloseSheet(sheet.id)}
    />
  );
}

function TaskPlanPane(input: PaneEntityProps) {
  const { props, state, pane, sheetEntity } = input;
  const { sheet } = pane;
  const { openDiff, quoteInReply } = paneThreadActions(input);
  return (
    <SpecSheet
      entity={sheetEntity}
      allEntities={props.entities}
      graph={props.realityGraph}
      onAddTextRemark={(q, n) => state.addTextRemark(sheetEntity.code, q, n)}
      onQuoteToReply={(quote) => quoteInReply(quote, null)}
      onOpenDiffSheet={openDiff}
      onOpenDoc={(q) => props.onStackDocSheet(q, sheet.id)}
      onOpenC4Node={(nodeId) => props.onStackC4Sheet(nodeId, sheet.id)}
      onFoldSheet={() => state.toggleCollapseSheet(sheet.id)}
      onCloseSheet={() => props.onCloseSheet(sheet.id)}
    />
  );
}

function KnowledgePane({ props, state, sheet }: Pick<PaneBodyProps, "props" | "state"> & {
  sheet: Extract<DeskPaneProps["sheet"], { kind: "knowledge" }>;
}) {
  return (
    <React.Suspense
      fallback={
        <div className="flex h-full w-full items-center justify-center text-[12px] text-muted-foreground">
          Загрузка базы знаний…
        </div>
      }
    >
      <LazyKnowledgeNavigatorSheet
        docs={props.docs}
        isLive={props.isLive}
        initialMode={sheet.mode}
        openDocIds={state.openDocIds}
        onOpenDoc={(q) => props.onStackDocSheet(q, sheet.id)}
        onFoldSheet={() => state.toggleCollapseSheet(sheet.id)}
        onCloseSheet={() => props.onCloseSheet(sheet.id)}
      />
    </React.Suspense>
  );
}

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
    case "doc":
      return <DocSheetPane sheet={sheet} matchedDoc={matchedDoc} props={props} state={state} />;
    case "c4":
      return <C4SheetPane sheet={sheet} props={props} state={state} />;
    case "knowledge":
      return <KnowledgePane props={props} state={state} sheet={sheet} />;
    case "today":
      return (
      <AuxPaneBody
        sheet={sheet}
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
