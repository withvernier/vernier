import * as React from "react";
import { t } from "@/lib/i18n";
import {
  defaultLensForNode,
  selectForwardHorizon,
  sheetToGraphNodeId,
  type C4ContractStatus,
  type GraphLens,
  type GraphNode,
  type HorizonItem,
} from "@/lib/reality-graph";
import { entityStateMeta } from "@/lib/stream-items";
import { DeskStreamRuntimeContext } from "../stream-sheet";
import {
  type DeskSheet,
  findKnowledgeDoc,
  normalizeKnowledgeDocQuery,
  sheetShortLabel,
} from "./desk-sheets";
import type { SlidingDeskProps } from "./desk-props";
import type { DeskPointerState } from "./use-desk-pointer";
import type { DeskThreadState } from "./use-desk-thread";

function pluralRu(n: number, one: string, few: string, many: string): string {
  const abs = Math.abs(n) % 100;
  const mod10 = abs % 10;
  if (abs >= 11 && abs <= 19) return many;
  if (mod10 === 1) return one;
  if (mod10 >= 2 && mod10 <= 4) return few;
  return many;
}

export function describeDeskSheet(
  sheet: DeskSheet,
  entities: SlidingDeskProps["entities"],
  docs: SlidingDeskProps["docs"],
  realityGraph: SlidingDeskProps["realityGraph"],
  targetBranch?: string,
) {
  const branch = targetBranch?.trim();
  if (sheet.kind === "stream") {
    const pending = entities.filter((e) => e.isPending).length;
    const summary =
      entities.length === 0
        ? branch
          ? `Ветка ${branch} · пока пусто`
          : "Пока нет задач и предложений"
        : `${entities.length} ${pluralRu(entities.length, "элемент", "элемента", "элементов")} · ${pending > 0 ? `ждут решения: ${pending}` : "очередь чиста"}`;
    return {
      kindLabel: "Поток",
      title: "Задачи и треды проекта",
      summary,
      dotClass: "bg-foreground/75",
    };
  }
  if (sheet.kind === "entity" || sheet.kind === "diff" || sheet.kind === "spec") {
    const ent = entities.find((e) => e.code === sheet.code);
    const kindLabel =
      sheet.kind === "diff"
        ? `Дифф · ${sheet.code}`
        : sheet.kind === "spec"
          ? `План · ${sheet.code}`
          : sheet.code;
    const diffBranch = ent?.branch?.trim() || branch || "ветка не указана";
    const diffCount = ent?.openspecFiles.length ?? 0;
    const partsCount = ent?.parts.length ?? 0;
    const lettersCount = ent?.letters.length ?? 0;
    const summary =
      sheet.kind === "diff"
        ? `${diffCount} ${pluralRu(diffCount, "файл", "файла", "файлов")} · ${diffBranch}`
        : sheet.kind === "spec"
          ? `${partsCount} ${pluralRu(partsCount, "критерий", "критерия", "критериев")} · ${ent?.openspecChange || "OpenSpec"}`
          : `${lettersCount} ${pluralRu(lettersCount, "сообщение", "сообщения", "сообщений")} · ${ent ? entityStateMeta(ent).label : ""}`;
    const dotClass =
      sheet.kind === "diff"
        ? "bg-l1-bar"
        : sheet.kind === "spec"
          ? "bg-l2-bar"
          : "bg-foreground";
    return {
      kindLabel,
      title: ent?.title || sheet.code,
      summary,
      dotClass,
    };
  }
  if (sheet.kind === "c4") {
    const node = realityGraph.nodesById.get(`c4:${sheet.nodeId}`);
    const c4 = node?.meta?.c4Node;
    return {
      kindLabel: `C4 · ${sheet.nodeId}`,
      title: c4?.label ?? sheet.nodeId,
      summary: c4?.tech || "Компонент архитектуры C4",
      dotClass: "bg-c4-bar",
    };
  }
  if (sheet.kind === "file") {
    return {
      kindLabel: t("sheet.caliperFile"),
      title: sheetShortLabel(sheet),
      summary: sheet.source.kind === "repository" ? (sheet.source.head?.slice(0, 7) ?? branch ?? "") : "",
      dotClass: "bg-l2-bar",
    };
  }
  if (sheet.kind === "doc") {
    const doc = findKnowledgeDoc(docs, sheet.docQuery);
    return {
      kindLabel: doc?.code ?? sheetShortLabel(sheet),
      title: doc?.title ?? (normalizeKnowledgeDocQuery(sheet.docQuery) || sheet.docQuery),
      summary: doc?.summary || "Документ базы знаний",
      dotClass: "bg-l2-bar",
    };
  }
  return {
    kindLabel: "Знания",
    title: "Каталог OpenSpec, ADR и C4",
    summary: `${docs.length} ${pluralRu(docs.length, "документ", "документа", "документов")} · поиск и зоны контекста`,
    dotClass: "bg-l1-bar",
  };
}

function toGraphNodeId(
  sheet: DeskSheet | undefined,
  graph: SlidingDeskProps["realityGraph"],
): string | null {
  return sheet ? sheetToGraphNodeId(sheet, graph) : null;
}

type DeskConnectionOptions = Pick<
  SlidingDeskProps,
     | "entities" | "docs" | "realityGraph" | "graphLens" | "sheets"
     | "onFocusSheet" | "onStackEntitySheet" | "onStackDiffSheet" | "onStackSpecSheet"
     | "onStackDocSheet" | "onStackC4Sheet"
> & Pick<DeskPointerState, "collapsedIds" | "peekSpine" | "unfoldSheet"> & Pick<DeskThreadState, "focusedSheet">;

type GhostCard = {
  id: string;
  badge: string;
  title: string;
  subtitle: string;
  relationLabel?: string;
  viaLabel?: string;
  previewTail?: string[];
  inTrailIndex?: number;
  group: "conflict" | "artifact" | "architecture" | "work";
  tone: "c4" | "l1" | "l2" | "danger" | "warning" | "success" | "neutral";
  c4Status?: C4ContractStatus;
  nodeKind?: GraphNode["kind"];
  targetId?: string;
  onOpen: () => void;
};

function findHorizonAnchor({
  focusedSheet,
  sheets,
  collapsedIds,
  realityGraph,
}: Pick<DeskConnectionOptions, "focusedSheet" | "sheets" | "collapsedIds" | "realityGraph">) {
  const allCollapsed = sheets.length > 0 && sheets.every((s) => collapsedIds.has(s.id));
  const rightmostExpanded = [...sheets].reverse().find((s) => !collapsedIds.has(s.id));
  const preferredSheet =
    focusedSheet && (allCollapsed || !collapsedIds.has(focusedSheet.id))
      ? focusedSheet
      : rightmostExpanded ?? focusedSheet ?? sheets[sheets.length - 1];

  let anchorSheet: DeskSheet | undefined = preferredSheet;
  let anchorNodeId = toGraphNodeId(anchorSheet, realityGraph);
  if (!anchorNodeId) {
    const fallbackWithNode = [...sheets]
      .reverse()
      .find((s) => !collapsedIds.has(s.id) && toGraphNodeId(s, realityGraph) !== null);
    if (fallbackWithNode) {
      anchorSheet = fallbackWithNode;
      anchorNodeId = toGraphNodeId(fallbackWithNode, realityGraph);
    }
  }

  return { anchorSheet, anchorNodeId, preferredSheet };
}

function mapTone(t: GraphNode["tone"]): GhostCard["tone"] {
  if (t === "c4" || t === "l1" || t === "l2" || t === "danger" || t === "success") return t;
  if (t === "l3") return "danger";
  if (t === "l4") return "success";
  return "neutral";
}

function mapHorizonCard(item: HorizonItem, open: (node: GraphNode) => void): GhostCard {
  const n = item.node;
  const prefix =
    n.kind === "c4_component"
      ? "ghost-c4-"
      : n.kind === "diff"
        ? "ghost-diff-"
        : n.kind === "plan"
          ? "ghost-spec-"
          : n.kind === "adr" || n.kind === "openspec"
            ? "ghost-doc-"
            : item.tier === "conflict"
              ? "ghost-ev-"
              : "ghost-task-";
  return {
    id: `${prefix}${n.id}`,
    badge: n.badge,
    title: n.title,
    subtitle: n.subtitle,
    relationLabel: item.relationLabel,
    viaLabel: item.viaLabel,
    previewTail: item.previewTail,
    inTrailIndex: item.inTrailIndex,
    group: item.group,
    tone:
      item.tier === "conflict"
        ? "danger"
        : item.c4Status === "missing"
          ? "warning"
          : mapTone(n.tone),
    c4Status: item.c4Status,
    nodeKind: n.kind,
    targetId: n.sheetId,
    onOpen: () => open(n),
  };
}

function describeAnchoredHorizon(
  realityGraph: DeskConnectionOptions["realityGraph"],
  anchorNode: GraphNode,
  anchorSheet: DeskSheet,
  openTrailNodeIds: string[],
  effectiveLens: GraphLens,
  openGraphNode: (node: GraphNode, afterSheetId?: string) => void,
) {
  const mapHorizonItem = (item: HorizonItem) =>
    mapHorizonCard(item, (node) => openGraphNode(node, anchorSheet.id));
  const horizon = selectForwardHorizon(realityGraph, {
    anchorNodeId: anchorNode.id,
    openTrailNodeIds,
    lens: effectiveLens,
    cap: 9,
  });

  // When focused on an EntitySheet, its own Plan/Diff already live in the unified Task Passport Card —
  // filter out self-artifact duplicates so ConnectionsRail stays 100% focused on external consequences!
  const isSelfEntityArtifact = (item: HorizonItem) => {
    if (anchorSheet.kind !== "entity") return false;
    if (item.group !== "artifact") return false;
    const t = item.node.sheetTarget;
    return Boolean(
      t &&
        (t.kind === "diff" || t.kind === "spec") &&
        t.code === anchorSheet.code,
    );
  };

  const filteredAll = horizon.allItems.filter((i) => !isSelfEntityArtifact(i));
  const filteredItems = filteredAll.slice(0, 7);

  return {
    key: `${anchorNode.id}:${effectiveLens}`,
    anchorSheetId: anchorSheet.id,
    anchorNode,
    effectiveLens,
    hasGraphAnchor: true,
    heading: `Связано с ${anchorNode.badge}`,
    items: filteredItems.map(mapHorizonItem),
    allItems: filteredAll.map(mapHorizonItem),
    archived: {
      count: horizon.archivedTasks.count,
      items: horizon.archivedTasks.items.map(mapHorizonItem),
    },
  };
}

function describeQuickConnections(
  { sheets, entities, docs, realityGraph, onStackEntitySheet, onStackC4Sheet, onStackDocSheet }:
    Pick<DeskConnectionOptions, "sheets" | "entities" | "docs" | "realityGraph" |
      "onStackEntitySheet" | "onStackC4Sheet" | "onStackDocSheet">,
  preferredSheet: DeskSheet | undefined,
  effectiveLens: GraphLens,
) {
  const openIds = new Set(sheets.map((sheet) => sheet.id));
  // Utility sheet only (e.g. only Поток or Знания open): show quick entry points (no fake links to a doc!)
  const quickItems: GhostCard[] = [];
  const tailId = sheets[sheets.length - 1]?.id;
  for (const ent of entities) {
    if (openIds.has(`entity:${ent.code}`) || ent.kind === "group") continue;
    quickItems.push({
      id: `ghost-task-${ent.code}`,
      badge: ent.code,
      title: ent.title,
      subtitle: entityStateMeta(ent).label,
      relationLabel: ent.isPending ? "ждёт решения" : "активная задача",
      group: "work",
      tone: ent.isPending ? "l1" : "neutral",
      nodeKind: "task",
      targetId: `entity:${ent.code}`,
      onOpen: () => onStackEntitySheet(ent.code, tailId),
    });
    if (quickItems.length >= 3) break;
  }
  for (const c4 of realityGraph.c4Nodes.slice(0, 2)) {
    if (openIds.has(`c4:${c4.id}`)) continue;
    quickItems.push({
      id: `ghost-c4-${c4.id}`,
      badge: `C4 · ${c4.id}`,
      title: c4.label,
      subtitle: c4.tech,
      relationLabel: "компонент архитектуры",
      group: "architecture",
      tone: "c4",
      nodeKind: "c4_component",
      targetId: `c4:${c4.id}`,
      onOpen: () => onStackC4Sheet(c4.id, tailId),
    });
  }
  for (const d of docs.filter((x) => x.category === "adr").slice(0, 2)) {
    if (openIds.has(`doc:${d.code.toLowerCase()}`)) continue;
    quickItems.push({
      id: `ghost-doc-${d.code}`,
      badge: d.code,
      title: d.title,
      subtitle: d.summary || "Архитектурное решение",
      relationLabel: "ключевой ADR",
      group: "architecture",
      tone: "l2",
      nodeKind: "adr",
      targetId: `doc:${d.code.toLowerCase()}`,
      onOpen: () => onStackDocSheet(d.code, tailId),
    });
  }

  const totalGraphNodes = realityGraph.nodesById.size;
  const heading =
    totalGraphNodes > quickItems.length
      ? `Быстрый вход · в графе ${totalGraphNodes}`
      : "Быстрый вход";

  return {
    key: `desk-entry:${effectiveLens}`,
    anchorSheetId: preferredSheet?.id ?? sheets[sheets.length - 1]?.id ?? null,
    anchorNode: null,
    effectiveLens,
    hasGraphAnchor: false,
    heading,
    items: quickItems,
    allItems: quickItems,
    archived: { count: 0, items: [] as GhostCard[] },
  };
}

export function useDeskConnections({
  entities,
  docs,
  realityGraph,
  graphLens,
  sheets,
  onFocusSheet,
  onStackEntitySheet,
  onStackDiffSheet,
  onStackSpecSheet,
  onStackDocSheet,
  onStackC4Sheet,
  collapsedIds,
  peekSpine,
  unfoldSheet,
  focusedSheet,
}: DeskConnectionOptions) {
  const { targetBranch } = React.useContext(DeskStreamRuntimeContext);
  const openDocIds = React.useMemo(
    () => sheets.filter((s) => s.kind === "doc").map((s) => s.id),
    [sheets],
  );

  // Rich descriptor for Spine Hover Peek Previews & Exposé Overview cards
  const describeSheet = React.useCallback(
    (sheet: DeskSheet) =>
      describeDeskSheet(
        sheet,
        entities,
        docs,
        realityGraph,
        targetBranch,
      ),
    [entities, docs, realityGraph, targetBranch],
  );

  const peekSheet = peekSpine ? sheets.find((s) => s.id === peekSpine.sheetId) : undefined;
  const peekMeta = peekSheet ? describeSheet(peekSheet) : undefined;

  const openGraphNode = React.useCallback(
    (node: GraphNode, afterSheetId?: string) => {
      if (sheets.some((s) => s.id === node.sheetId)) {
        unfoldSheet(node.sheetId);
        onFocusSheet(node.sheetId);
        return;
      }
      const target = node.sheetTarget;
      if (!target) return;
      if (target.kind === "c4") onStackC4Sheet(target.nodeId, afterSheetId);
      else if (target.kind === "doc") onStackDocSheet(target.docQuery, afterSheetId);
      else if (target.kind === "entity") onStackEntitySheet(target.code, afterSheetId);
      else if (target.kind === "diff") onStackDiffSheet(target.code, afterSheetId);
      else if (target.kind === "spec") onStackSpecSheet(target.code, afterSheetId);
    },
    [
      sheets,
      unfoldSheet,
      onFocusSheet,
      onStackC4Sheet,
      onStackDocSheet,
      onStackEntitySheet,
      onStackDiffSheet,
      onStackSpecSheet,
    ],
  );

  // Prefer the active sheet as the horizon anchor and fall back to the rightmost expanded sheet.
  const ghostContext = React.useMemo(() => {
    const { anchorSheet, anchorNodeId, preferredSheet } = findHorizonAnchor({
      focusedSheet, sheets, collapsedIds, realityGraph,
    });
    const anchorNode = anchorNodeId ? realityGraph.nodesById.get(anchorNodeId) ?? null : null;
    const effectiveLens: GraphLens = graphLens ?? defaultLensForNode(anchorNode);
    const openTrailNodeIds = sheets
      .map((s) => toGraphNodeId(s, realityGraph))
      .filter((id): id is string => id !== null);

    if (anchorNode && anchorSheet) {
      return describeAnchoredHorizon(realityGraph, anchorNode, anchorSheet, openTrailNodeIds, effectiveLens, openGraphNode);
    }
    return describeQuickConnections(
      { sheets, entities, docs, realityGraph, onStackEntitySheet, onStackC4Sheet, onStackDocSheet },
      preferredSheet,
      effectiveLens,
    );
  }, [
    realityGraph,
    graphLens,
    focusedSheet,
    sheets,
    collapsedIds,
    entities,
    docs,
    openGraphNode,
    onStackEntitySheet,
    onStackC4Sheet,
    onStackDocSheet,
  ]);

  return {
    openDocIds,
    peekSheet,
    peekMeta,
    ghostContext,
  };
}

export type DeskConnectionsState = ReturnType<typeof useDeskConnections>;
