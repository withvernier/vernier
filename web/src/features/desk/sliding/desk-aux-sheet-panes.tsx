import * as React from "react";
import { Activity, PanelLeftClose, RefreshCw, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { useT } from "@/lib/i18n";
import { normalizeSpecSlug } from "@/lib/nav-graph";
import { normalizeKnowledgeDocQuery, type DeskSheet } from "./desk-sheets";
import type { SlidingDeskProps } from "./desk-props";
import type { SlidingDeskState } from "./use-sliding-desk";
import type { DeskPaneProps } from "./pane-props";

const LazyC4NodeSheet = React.lazy(() =>
  import("@/features/desk/c4-node-sheet").then((m) => ({
    default: m.C4NodeSheet,
  })),
);

const LazyDocSheet = React.lazy(() =>
  import("@/features/desk/sheets/doc-sheet").then((m) => ({
    default: m.DocSheet,
  })),
);

const LazyStreamToday = React.lazy(() =>
  import("@/features/stream/stream-today").then((m) => ({
    default: m.StreamToday,
  })),
);

function AuxSheetFallback() {
  const tr = useT();
  return (
    <div className="flex h-full w-full items-center justify-center text-[12px] text-muted-foreground">
      {tr("common.loading")}
    </div>
  );
}

function resolveDocMeta(matchedDoc: DeskPaneProps["matchedDoc"], docQuery: string) {
  const normalized = normalizeKnowledgeDocQuery(docQuery) || docQuery;
  const docScope: Record<string, string[]> =
    matchedDoc?.category === "adr"
      ? { adrs: [matchedDoc.code.toUpperCase()] }
      : matchedDoc?.category === "spec"
        ? { capabilities: [normalizeSpecSlug(matchedDoc.code)] }
        : matchedDoc?.affectsC4?.length
          ? { c4_components: matchedDoc.affectsC4 }
          : {};
  const docTopic = matchedDoc
    ? matchedDoc.category === "spec"
      ? normalizeSpecSlug(matchedDoc.code)
      : matchedDoc.code.toLowerCase()
    : normalized.toLowerCase();
  return { docScope, docTopic, docLabel: matchedDoc?.code ?? normalized };
}

type DocSheetPaneProps = {
  sheet: Extract<DeskSheet, { kind: "doc" }>;
  matchedDoc: DeskPaneProps["matchedDoc"];
  props: SlidingDeskProps;
  state: SlidingDeskState;
};

export const DocSheetPane = React.memo(
  function DocSheetPane({ sheet, matchedDoc, props, state }: DocSheetPaneProps) {
    const latestRef = React.useRef({ sheet, matchedDoc, props, state });
    latestRef.current = { sheet, matchedDoc, props, state };

    const handlers = React.useMemo(
      () => ({
        onFoldSheet: () => latestRef.current.state.toggleCollapseSheet(sheet.id),
        onCloseSheet: () => latestRef.current.props.onCloseSheet(sheet.id),
        onOpenC4Node: (nodeId: string) =>
          latestRef.current.props.onStackC4Sheet(nodeId, sheet.id),
        onOpenDoc: (q: string) => latestRef.current.props.onStackDocSheet(q, sheet.id),
        onOpenKnowledge: () => latestRef.current.props.onOpenZones(sheet.id),
        onReportDrift: (statement: string, reason: string) => {
          const cur = latestRef.current;
          const { docScope, docTopic, docLabel } = resolveDocMeta(
            cur.matchedDoc,
            cur.sheet.docQuery,
          );
          return cur.state.handleScopedDrift({
            scope: docScope,
            topicKey: docTopic,
            statement,
            reason,
            label: docLabel,
          });
        },
        onUseInPlan: (quote: string, dest: "plan" | "openspec" | "adr") => {
          const cur = latestRef.current;
          const { docScope, docTopic, docLabel } = resolveDocMeta(
            cur.matchedDoc,
            cur.sheet.docQuery,
          );
          return cur.state.handleScopedUseInPlan({
            scope: docScope,
            topicKey: docTopic,
            quote,
            dest,
            label: docLabel,
          });
        },
        onDisputeQuote: (quote: string, reason: string) => {
          const cur = latestRef.current;
          const { docScope, docTopic, docLabel } = resolveDocMeta(
            cur.matchedDoc,
            cur.sheet.docQuery,
          );
          return cur.state.handleScopedDrift({
            scope: docScope,
            topicKey: docTopic,
            statement: quote,
            reason,
            label: docLabel,
          });
        },
      }),
      [sheet.id],
    );

    return (
      <React.Suspense fallback={<AuxSheetFallback />}>
        <LazyDocSheet
          doc={matchedDoc}
          missingDocQuery={sheet.docQuery}
          isLive={props.isLive}
          graph={props.realityGraph}
          {...handlers}
        />
      </React.Suspense>
    );
  },
  (prev, next) =>
    prev.sheet.id === next.sheet.id &&
    prev.sheet.docQuery === next.sheet.docQuery &&
    prev.matchedDoc === next.matchedDoc &&
    prev.props.isLive === next.props.isLive &&
    prev.props.realityGraph === next.props.realityGraph,
);

type C4SheetPaneProps = {
  sheet: Extract<DeskSheet, { kind: "c4" }>;
  props: SlidingDeskProps;
  state: SlidingDeskState;
};

export const C4SheetPane = React.memo(
  function C4SheetPane({ sheet, props, state }: C4SheetPaneProps) {
    const latestRef = React.useRef({ sheet, props, state });
    latestRef.current = { sheet, props, state };

    const handlers = React.useMemo(
      () => ({
        onOpenC4Node: (nodeId: string) =>
          latestRef.current.props.onStackC4Sheet(nodeId, sheet.id),
        onOpenDoc: (q: string) => latestRef.current.props.onStackDocSheet(q, sheet.id),
        onOpenTask: (code: string) =>
          latestRef.current.props.onStackEntitySheet(code, sheet.id),
        onOpenDiff: (code: string) =>
          latestRef.current.props.onStackDiffSheet(code, sheet.id),
        onOpenSpec: (code: string) =>
          latestRef.current.props.onStackSpecSheet(code, sheet.id),
        onReportDrift: (statement: string, reason: string) =>
          latestRef.current.state.handleScopedDrift({
            scope: { c4_components: [sheet.nodeId] },
            topicKey: `c4:${sheet.nodeId}`,
            statement,
            reason,
            label: `C4 · ${sheet.nodeId}`,
          }),
        onUseInPlan: (quote: string, dest: "plan" | "openspec" | "adr") =>
          latestRef.current.state.handleScopedUseInPlan({
            scope: { c4_components: [sheet.nodeId] },
            topicKey: `c4:${sheet.nodeId}`,
            quote,
            dest,
            label: `C4 · ${sheet.nodeId}`,
          }),
        onDisputeQuote: (quote: string, reason: string) =>
          latestRef.current.state.handleScopedDrift({
            scope: { c4_components: [sheet.nodeId] },
            topicKey: `c4:${sheet.nodeId}`,
            statement: quote,
            reason,
            label: `C4 · ${sheet.nodeId}`,
          }),
        onFoldSheet: () => latestRef.current.state.toggleCollapseSheet(sheet.id),
        onCloseSheet: () => latestRef.current.props.onCloseSheet(sheet.id),
      }),
      [sheet.id, sheet.nodeId],
    );

    return (
      <React.Suspense fallback={<AuxSheetFallback />}>
        <LazyC4NodeSheet
          nodeId={sheet.nodeId}
          graph={props.realityGraph}
          {...handlers}
        />
      </React.Suspense>
    );
  },
  (prev, next) =>
    prev.sheet.id === next.sheet.id &&
    prev.sheet.nodeId === next.sheet.nodeId &&
    prev.props.realityGraph === next.props.realityGraph,
);

type TodaySheetPaneProps = {
  sheetId: string;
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
};

export const TodaySheetPane = React.memo(
  function TodaySheetPane(paneProps: TodaySheetPaneProps) {
    const {
      sheetId,
      canClose,
      daySummary,
      entities,
      isInboxZero,
      isLive,
    } = paneProps;
    const latestRef = React.useRef(paneProps);
    latestRef.current = paneProps;

    const handlers = React.useMemo(
      () => ({
        onRefresh: () => latestRef.current.onRefresh(),
        onSelectEntity: (code: string) =>
          latestRef.current.onStackEntitySheet(code, sheetId),
        onSwitchToThreads: () => latestRef.current.onSwitchToActive(),
        onOpenZones: () => latestRef.current.onOpenZones(sheetId),
        onFold: () => latestRef.current.onFold(),
        onClose: () => latestRef.current.onClose(),
      }),
      [sheetId],
    );

    return (
      <div className="flex h-full min-h-0 flex-col overflow-hidden">
        <header className="shrink-0 flex h-[48px] items-center justify-between gap-2 border-b border-border-subtle px-4">
          <div className="flex items-center gap-2 min-w-0">
            <Activity className="size-4 text-success-fg shrink-0" />
            <span className="text-[14px] font-semibold text-foreground">Сегодня</span>
          </div>
          <div className="flex items-center gap-1 shrink-0">
            <Button
              variant="ghost"
              size="icon-sm"
              title="Обновить сводку"
              aria-label="Обновить сводку"
              onMouseDown={(e) => e.stopPropagation()}
              onClick={(e) => {
                e.stopPropagation();
                handlers.onRefresh();
              }}
            >
              <RefreshCw className="size-3.5" />
            </Button>
            <Button
              variant="ghost"
              size="icon-sm"
              data-fold-trigger="true"
              title="Свернуть в корешок"
              aria-label="Свернуть «Сегодня» в корешок"
              onMouseDown={(e) => e.stopPropagation()}
              onClick={(e) => {
                e.stopPropagation();
                handlers.onFold();
              }}
            >
              <PanelLeftClose className="size-3.5" />
            </Button>
            {canClose && (
              <Button
                variant="ghost"
                size="icon-sm"
                data-sheet-close="true"
                title="Закрыть лист (W)"
                aria-label="Закрыть лист"
                onMouseDown={(e) => e.stopPropagation()}
                onClick={(e) => {
                  e.stopPropagation();
                  handlers.onClose();
                }}
              >
                <X className="size-3.5" />
              </Button>
            )}
          </div>
        </header>
        <div className="min-h-0 flex-1 overflow-hidden">
          <React.Suspense fallback={<AuxSheetFallback />}>
            <LazyStreamToday
              summary={daySummary}
              entities={entities}
              isInboxZero={isInboxZero}
              isLive={isLive}
              frameless
              onRefresh={handlers.onRefresh}
              onSelectEntity={handlers.onSelectEntity}
              onSwitchToThreads={handlers.onSwitchToThreads}
              onOpenZones={handlers.onOpenZones}
            />
          </React.Suspense>
        </div>
      </div>
    );
  },
  (prev, next) =>
    prev.sheetId === next.sheetId &&
    prev.canClose === next.canClose &&
    prev.daySummary === next.daySummary &&
    prev.entities === next.entities &&
    prev.isInboxZero === next.isInboxZero &&
    prev.isLive === next.isLive,
);
