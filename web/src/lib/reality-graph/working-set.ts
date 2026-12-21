import type { Locale } from "@/lib/i18n";
import type { GraphEdge, GraphNode, RealityGraph } from "./types";

export interface WorkingSetOptions {
  hops?: number;
  includeActiveWork?: boolean;
}

export type WorkingSetEmptyReason = "no_seeds" | null;

export interface WorkingSetProjection {
  visibleNodeIds: Set<string>;
  hiddenNodeCount: number;
  totalNodeCount: number;
  seedCount: number;
  countsByKind: Record<string, number>;
  hasSeeds: boolean;
  emptyReason: WorkingSetEmptyReason;
}

export interface WorkingSetLocaleStrings {
  buttonLabel: string;
  tooltip: string;
  hiddenBadgeTemplate: string;
  showAllLabel: string;
  noHiddenLabel: string;
}

export interface WorkingSetCopy extends WorkingSetLocaleStrings {
  formatHiddenBadge: (count: number) => string;
}

export const WORKING_SET_LOCALES: readonly Locale[] = [
  "en", "ru", "de", "es", "fr", "ja", "ko", "pt-BR", "zh-CN",
];

export const WORKING_SET_DICTIONARY: Readonly<
  Record<Locale, WorkingSetLocaleStrings>
> = {
  en: {
    buttonLabel: "Working Set",
    tooltip:
      "Focus on the active task, affected C4 components, ADRs, specs, and 1-hop neighbors",
    hiddenBadgeTemplate: "{count} background hidden",
    showAllLabel: "Show full graph",
    noHiddenLabel: "All nodes in working set",
  },
  ru: {
    buttonLabel: "Рабочий набор",
    tooltip:
      "Фокус на активной задаче, затронутых C4-компонентах, ADR, спеках и соседях в 1 шаге",
    hiddenBadgeTemplate: "Скрыто {count} фоновых узлов",
    showAllLabel: "Показать весь граф",
    noHiddenLabel: "Все узлы в рабочем наборе",
  },
  de: {
    buttonLabel: "Arbeitsbereich",
    tooltip:
      "Fokus auf aktive Aufgabe, betroffene C4-Komponenten, ADRs, Spezifikationen und direkte Nachbarn",
    hiddenBadgeTemplate: "{count} Hintergrundknoten ausgeblendet",
    showAllLabel: "Gesamten Graphen zeigen",
    noHiddenLabel: "Alle Knoten im Arbeitsbereich",
  },
  es: {
    buttonLabel: "Conjunto activo",
    tooltip:
      "Enfoca la tarea activa, sus componentes C4, ADRs, especificaciones y vecinos directos",
    hiddenBadgeTemplate: "{count} nodos de fondo ocultos",
    showAllLabel: "Mostrar grafo completo",
    noHiddenLabel: "Todos los nodos en el conjunto activo",
  },
  fr: {
    buttonLabel: "Jeu de travail",
    tooltip:
      "Concentre la vue sur la tâche active, ses composants C4, ADR, specs et voisins directs",
    hiddenBadgeTemplate: "{count} nœuds d'arrière-plan masqués",
    showAllLabel: "Afficher tout le graphe",
    noHiddenLabel: "Tous les nœuds dans le jeu de travail",
  },
  ja: {
    buttonLabel: "作業セット",
    tooltip:
      "アクティブなタスク、関連するC4コンポーネント、ADR、仕様、1ホップ近傍に集中します",
    hiddenBadgeTemplate: "背景ノード {count} 件を非表示",
    showAllLabel: "グラフ全体を表示",
    noHiddenLabel: "全ノードが作業セット内",
  },
  ko: {
    buttonLabel: "작업 세트",
    tooltip:
      "활성 작업, 관련 C4 컴포넌트, ADR, 명세 및 1홉 인접 노드에 집중합니다",
    hiddenBadgeTemplate: "배경 노드 {count}개 숨김",
    showAllLabel: "전체 그래프 보기",
    noHiddenLabel: "모든 노드가 작업 세트에 포함됨",
  },
  "pt-BR": {
    buttonLabel: "Conjunto ativo",
    tooltip:
      "Foca na tarefa ativa, componentes C4 afetados, ADRs, especificações e vizinhos diretos",
    hiddenBadgeTemplate: "{count} nós de fundo ocultos",
    showAllLabel: "Mostrar grafo completo",
    noHiddenLabel: "Todos os nós no conjunto ativo",
  },
  "zh-CN": {
    buttonLabel: "工作集",
    tooltip: "聚焦于当前任务、关联 C4 组件、ADR、规范及一跳邻居",
    hiddenBadgeTemplate: "已隐藏 {count} 个背景节点",
    showAllLabel: "显示完整图谱",
    noHiddenLabel: "所有节点均在工作集中",
  },
};

export function getWorkingSetCopy(locale: Locale): WorkingSetCopy {
  const entry = WORKING_SET_DICTIONARY[locale] ?? WORKING_SET_DICTIONARY.en;
  return {
    ...entry,
    formatHiddenBadge(count: number): string {
      const safe = Math.max(0, Math.floor(count));
      return entry.hiddenBadgeTemplate.replace("{count}", String(safe));
    },
  };
}

const CLOSED_WORK_STATUSES = new Set([
  "archived", "canceled", "cancelled", "closed", "completed", "deprecated",
  "dismissed", "done", "evidence_complete", "merged", "rejected", "resolved",
  "superseded", "wont_fix", "wontfix",
]);

function isActiveWorkNode(node: GraphNode): boolean {
  const kind = node.kind as string;
  if (kind !== "task" && kind !== "work") return false;
  if (node.isArchived) return false;
  if (node.isPending) return true;
  const normalizedStatus = (node.status ?? "").trim().toLowerCase();
  return !CLOSED_WORK_STATUSES.has(normalizedStatus);
}

function resolveSeedIds(
  graph: RealityGraph,
  seedNodeIds: string[],
  includeActiveWork: boolean,
): string[] {
  if (seedNodeIds.length > 0) {
    const valid = new Set<string>();
    for (const id of seedNodeIds) {
      if (graph.nodesById.has(id)) {
        valid.add(id);
      }
    }
    return Array.from(valid).sort();
  }

  if (!includeActiveWork) {
    return [];
  }

  const active: string[] = [];
  for (const node of graph.nodesById.values()) {
    if (isActiveWorkNode(node)) {
      active.push(node.id);
    }
  }
  return active.sort();
}

function buildSortedUndirectedAdjacency(
  graph: RealityGraph,
): Map<string, string[]> {
  const neighborSets = new Map<string, Set<string>>();
  for (const edge of graph.edgesById.values()) {
    if (!graph.nodesById.has(edge.from) || !graph.nodesById.has(edge.to)) {
      continue;
    }
    let fromSet = neighborSets.get(edge.from);
    if (!fromSet) {
      fromSet = new Set<string>();
      neighborSets.set(edge.from, fromSet);
    }
    fromSet.add(edge.to);

    let toSet = neighborSets.get(edge.to);
    if (!toSet) {
      toSet = new Set<string>();
      neighborSets.set(edge.to, toSet);
    }
    toSet.add(edge.from);
  }

  const adj = new Map<string, string[]>();
  for (const [nodeId, set] of neighborSets) {
    adj.set(nodeId, Array.from(set).sort());
  }
  return adj;
}

export function computeWorkingSetProjection(
  graph: RealityGraph,
  seedNodeIds: string[],
  opts?: WorkingSetOptions,
): WorkingSetProjection {
  const hops = Math.max(0, Math.floor(opts?.hops ?? 1));
  const includeActiveWork = opts?.includeActiveWork ?? true;
  const totalNodeCount = graph.nodesById.size;
  const seeds = resolveSeedIds(graph, seedNodeIds, includeActiveWork);

  if (seeds.length === 0) {
    return {
      visibleNodeIds: new Set<string>(),
      hiddenNodeCount: totalNodeCount,
      totalNodeCount,
      seedCount: 0,
      countsByKind: {},
      hasSeeds: false,
      emptyReason: "no_seeds",
    };
  }

  const adj = buildSortedUndirectedAdjacency(graph);
  const distances = new Map<string, number>();
  const visibleNodeIds = new Set<string>();
  const queue: string[] = [];

  for (const seed of seeds) {
    distances.set(seed, 0);
    visibleNodeIds.add(seed);
    queue.push(seed);
  }

  let head = 0;
  while (head < queue.length) {
    const current = queue[head++];
    const depth = distances.get(current) ?? 0;
    if (depth >= hops) continue;

    for (const nextId of adj.get(current) ?? []) {
      if (distances.has(nextId)) continue;
      distances.set(nextId, depth + 1);
      visibleNodeIds.add(nextId);
      queue.push(nextId);
    }
  }

  if (hops >= 1) {
    const touchedC4Ids = Array.from(visibleNodeIds)
      .filter((id) => graph.nodesById.get(id)?.kind === "c4_component")
      .sort();
    for (const c4Id of touchedC4Ids) {
      for (const neighborId of adj.get(c4Id) ?? []) {
        const neighborKind = graph.nodesById.get(neighborId)?.kind;
        if (neighborKind === "adr" || neighborKind === "openspec") {
          visibleNodeIds.add(neighborId);
        }
      }
    }
  }

  const countsByKind: Record<string, number> = {};
  for (const id of visibleNodeIds) {
    const node = graph.nodesById.get(id);
    if (!node) continue;
    countsByKind[node.kind] = (countsByKind[node.kind] ?? 0) + 1;
  }

  return {
    visibleNodeIds,
    hiddenNodeCount: Math.max(0, totalNodeCount - visibleNodeIds.size),
    totalNodeCount,
    seedCount: seeds.length,
    countsByKind,
    hasSeeds: true,
    emptyReason: null,
  };
}

export function filterGraphToWorkingSet(
  graph: RealityGraph,
  projection: WorkingSetProjection,
): RealityGraph {
  const nodesById = new Map<string, GraphNode>();
  for (const node of graph.nodesById.values()) {
    if (projection.visibleNodeIds.has(node.id)) {
      nodesById.set(node.id, node);
    }
  }

  const edgesById = new Map<string, GraphEdge>();
  const adjByNodeId = new Map<string, GraphEdge[]>();
  const outDegreeByNodeId = new Map<string, number>();
  const activeDegreeByNodeId = new Map<string, number>();

  for (const edge of graph.edgesById.values()) {
    if (!nodesById.has(edge.from) || !nodesById.has(edge.to)) continue;
    edgesById.set(edge.id, edge);

    const fromAdj = adjByNodeId.get(edge.from) ?? [];
    fromAdj.push(edge);
    adjByNodeId.set(edge.from, fromAdj);

    const toAdj = adjByNodeId.get(edge.to) ?? [];
    toAdj.push(edge);
    adjByNodeId.set(edge.to, toAdj);

    outDegreeByNodeId.set(
      edge.from,
      (outDegreeByNodeId.get(edge.from) ?? 0) + 1,
    );

    const fromNode = nodesById.get(edge.from);
    const toNode = nodesById.get(edge.to);
    if (fromNode && toNode && !fromNode.isArchived && !toNode.isArchived) {
      activeDegreeByNodeId.set(
        edge.from,
        (activeDegreeByNodeId.get(edge.from) ?? 0) + 1,
      );
      activeDegreeByNodeId.set(
        edge.to,
        (activeDegreeByNodeId.get(edge.to) ?? 0) + 1,
      );
    }
  }

  const c4Nodes = graph.c4Nodes.filter((c4) => nodesById.has(`c4:${c4.id}`));

  return {
    nodesById,
    edgesById,
    adjByNodeId,
    outDegreeByNodeId,
    activeDegreeByNodeId,
    c4Nodes,
    adrMediation: graph.adrMediation,
  };
}
