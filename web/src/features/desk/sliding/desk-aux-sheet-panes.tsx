import * as React from "react";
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
          docs={props.docs}
          {...handlers}
        />
      </React.Suspense>
    );
  },
  (prev, next) =>
    prev.sheet.id === next.sheet.id &&
    prev.sheet.nodeId === next.sheet.nodeId &&
    prev.props.realityGraph === next.props.realityGraph &&
    prev.props.docs === next.props.docs,
);
