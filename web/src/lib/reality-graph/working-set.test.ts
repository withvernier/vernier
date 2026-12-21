import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { C4Node } from "@/data/mock-desk-types";
import { GraphOverlay } from "@/features/desk/graph-overlay";
import { GraphArchifyToolbar } from "@/features/desk/graph-overlay-controls";
import { getLocale, setLocale } from "@/lib/i18n";
import { ALL_NODE_KINDS } from "./query";
import type { GraphEdge, GraphNode, NodeKind, RealityGraph } from "./types";
import {
  WORKING_SET_DICTIONARY,
  WORKING_SET_LOCALES,
  computeWorkingSetProjection,
  filterGraphToWorkingSet,
  getWorkingSetCopy,
} from "./working-set";

interface TestNodeSpec {
  id: string;
  kind: NodeKind | "work";
  status?: string;
  isArchived?: boolean;
  isPending?: boolean;
}

interface TestEdgeSpec {
  from: string;
  to: string;
  id?: string;
}

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

function makeNode(spec: TestNodeSpec): GraphNode {
  const kind = spec.kind as NodeKind;
  return {
    id: spec.id,
    kind,
    layer:
      kind === "c4_component"
        ? "boundary"
        : kind === "adr" || kind === "openspec"
          ? "intent"
          : kind === "diff"
            ? "proof"
            : "work",
    badge: spec.id,
    title: `Node ${spec.id}`,
    subtitle: spec.kind,
    tone: kind === "c4_component" ? "c4" : "l2",
    sheetId: spec.id,
    status: spec.status,
    isArchived: spec.isArchived,
    isPending: spec.isPending,
    integrity: "trusted",
    confidentiality: "public",
  };
}

function makeGraph(nodes: TestNodeSpec[], edges: TestEdgeSpec[]): RealityGraph {
  const nodesById = new Map<string, GraphNode>();
  const edgesById = new Map<string, GraphEdge>();
  const adjByNodeId = new Map<string, GraphEdge[]>();
  const outDegreeByNodeId = new Map<string, number>();
  const activeDegreeByNodeId = new Map<string, number>();
  const c4Nodes: C4Node[] = [];

  for (const spec of nodes) {
    nodesById.set(spec.id, makeNode(spec));
    if (spec.kind === "c4_component") {
      const shortId = spec.id.replace(/^c4:/, "");
      c4Nodes.push({
        id: shortId,
        label: `Component ${shortId}`,
        tech: "TypeScript",
        layer: "core",
      });
    }
  }

  edges.forEach((e, idx) => {
    const id = e.id ?? `e${idx}:${e.from}->${e.to}`;
    const edge: GraphEdge = {
      id,
      from: e.from,
      to: e.to,
      kind: "c4_depends_on",
      forwardLabel: "links",
      reverseLabel: "linked by",
      tier: "declared",
      weight: 1,
      provenance: { source: "architecture.yaml" },
      integrity: "trusted",
      confidentiality: "public",
    };
    edgesById.set(id, edge);
    adjByNodeId.set(e.from, [...(adjByNodeId.get(e.from) ?? []), edge]);
    adjByNodeId.set(e.to, [...(adjByNodeId.get(e.to) ?? []), edge]);
    outDegreeByNodeId.set(e.from, (outDegreeByNodeId.get(e.from) ?? 0) + 1);
    const fromNode = nodesById.get(e.from);
    const toNode = nodesById.get(e.to);
    if (fromNode && toNode && !fromNode.isArchived && !toNode.isArchived) {
      activeDegreeByNodeId.set(e.from, (activeDegreeByNodeId.get(e.from) ?? 0) + 1);
      activeDegreeByNodeId.set(e.to, (activeDegreeByNodeId.get(e.to) ?? 0) + 1);
    }
  });

  return {
    nodesById,
    edgesById,
    adjByNodeId,
    outDegreeByNodeId,
    activeDegreeByNodeId,
    c4Nodes,
  };
}

function buildScenarioGraph(): RealityGraph {
  return makeGraph(
    [
      { id: "task:VRN-821", kind: "task", status: "in_progress" },
      { id: "task:VRN-820", kind: "task", status: "done", isArchived: true },
      { id: "task:VRN-822", kind: "task", status: "open" },
      { id: "plan:VRN-821", kind: "plan" },
      { id: "diff:VRN-821", kind: "diff" },
      { id: "c4:desk-ui", kind: "c4_component" },
      { id: "c4:storage", kind: "c4_component" },
      { id: "c4:billing", kind: "c4_component" },
      { id: "adr:ADR-0010", kind: "adr" },
      { id: "adr:ADR-0099", kind: "adr" },
      { id: "spec:graph-view", kind: "openspec" },
      { id: "spec:billing", kind: "openspec" },
      { id: "task:VRN-900", kind: "task", status: "closed" },
    ],
    [
      // 1-hop around task:VRN-821 (upstream + downstream)
      { from: "task:VRN-820", to: "task:VRN-821" },
      { from: "task:VRN-821", to: "plan:VRN-821" },
      { from: "task:VRN-821", to: "diff:VRN-821" },
      { from: "task:VRN-821", to: "c4:desk-ui" },
      // 2-hop via c4:desk-ui: ADR and OpenSpec must be pulled in; c4:storage and task:VRN-822 must NOT
      { from: "adr:ADR-0010", to: "c4:desk-ui" },
      { from: "c4:desk-ui", to: "spec:graph-view" },
      { from: "c4:desk-ui", to: "c4:storage" },
      { from: "task:VRN-822", to: "c4:desk-ui" },
      // Disconnected background cluster
      { from: "adr:ADR-0099", to: "c4:billing" },
      { from: "c4:billing", to: "spec:billing" },
      { from: "task:VRN-900", to: "c4:billing" },
    ],
  );
}

describe("reality-graph/working-set: computeWorkingSetProjection", () => {
  it("focuses on selected task, its 1-hop neighbors, and 2nd-step ADR/OpenSpec of touched C4 components", () => {
    const graph = buildScenarioGraph();
    const projection = computeWorkingSetProjection(graph, ["task:VRN-821"]);

    expect(projection.hasSeeds).toBe(true);
    expect(projection.seedCount).toBe(1);
    expect(projection.totalNodeCount).toBe(13);
    expect([...projection.visibleNodeIds].sort()).toEqual([
      "adr:ADR-0010",
      "c4:desk-ui",
      "diff:VRN-821",
      "plan:VRN-821",
      "spec:graph-view",
      "task:VRN-820",
      "task:VRN-821",
    ]);
    expect(projection.hiddenNodeCount).toBe(6);
    expect(projection.countsByKind).toEqual({
      task: 2,
      c4_component: 1,
      plan: 1,
      diff: 1,
      adr: 1,
      openspec: 1,
    });
    // Non-ADR/non-Spec 2-hop nodes and disconnected background nodes are collapsed
    expect(projection.visibleNodeIds.has("c4:storage")).toBe(false);
    expect(projection.visibleNodeIds.has("task:VRN-822")).toBe(false);
    expect(projection.visibleNodeIds.has("c4:billing")).toBe(false);
    expect(projection.visibleNodeIds.has("adr:ADR-0099")).toBe(false);
    expect(projection.visibleNodeIds.has("spec:billing")).toBe(false);
    expect(projection.visibleNodeIds.has("task:VRN-900")).toBe(false);
  });

  it("auto-selects active non-archived non-closed tasks/work when seedNodeIds is empty", () => {
    const graph = makeGraph(
      [
        { id: "task:ACTIVE-1", kind: "task", status: "open" },
        { id: "work:ACTIVE-2", kind: "work", isPending: true },
        { id: "task:CLOSED-1", kind: "task", status: "closed" },
        { id: "task:ARCHIVED-1", kind: "task", isArchived: true },
        { id: "c4:core", kind: "c4_component" },
        { id: "adr:ADR-0001", kind: "adr" },
        { id: "c4:legacy", kind: "c4_component" },
        { id: "adr:ADR-0002", kind: "adr" },
      ],
      [
        { from: "task:ACTIVE-1", to: "c4:core" },
        { from: "adr:ADR-0001", to: "c4:core" },
        { from: "task:CLOSED-1", to: "c4:legacy" },
        { from: "adr:ADR-0002", to: "c4:legacy" },
      ],
    );

    const projection = computeWorkingSetProjection(graph, [], {
      includeActiveWork: true,
    });

    expect(projection.hasSeeds).toBe(true);
    expect(projection.seedCount).toBe(2);
    expect([...projection.visibleNodeIds].sort()).toEqual([
      "adr:ADR-0001",
      "c4:core",
      "task:ACTIVE-1",
      "work:ACTIVE-2",
    ]);
    expect(projection.hiddenNodeCount).toBe(4);
    expect(projection.visibleNodeIds.has("task:CLOSED-1")).toBe(false);
    expect(projection.visibleNodeIds.has("task:ARCHIVED-1")).toBe(false);
    expect(projection.visibleNodeIds.has("c4:legacy")).toBe(false);

    const disabled = computeWorkingSetProjection(graph, [], {
      includeActiveWork: false,
    });
    expect(disabled.hasSeeds).toBe(false);
    expect(disabled.seedCount).toBe(0);
    expect(disabled.visibleNodeIds.size).toBe(0);
    expect(disabled.hiddenNodeCount).toBe(8);
  });

  it("handles hops=0, cycles, duplicate seeds, and unknown seed IDs deterministically", () => {
    const graph = buildScenarioGraph();
    const zeroHop = computeWorkingSetProjection(
      graph,
      ["task:VRN-821", "task:VRN-821", "missing:node"],
      { hops: 0 },
    );
    expect(zeroHop.hasSeeds).toBe(true);
    expect(zeroHop.seedCount).toBe(1);
    expect([...zeroHop.visibleNodeIds]).toEqual(["task:VRN-821"]);
    expect(zeroHop.hiddenNodeCount).toBe(12);

    const unknownOnly = computeWorkingSetProjection(graph, ["missing:node"]);
    expect(unknownOnly.hasSeeds).toBe(false);
    expect(unknownOnly.visibleNodeIds.size).toBe(0);
    expect(unknownOnly.hiddenNodeCount).toBe(13);
  });
});

describe("reality-graph/working-set: filterGraphToWorkingSet", () => {
  it("preserves only internal working-set edges and does not mutate the original graph", () => {
    const graph = buildScenarioGraph();
    const origNodeIds = [...graph.nodesById.keys()];
    const origEdgeIds = [...graph.edgesById.keys()];
    const origC4Ids = graph.c4Nodes.map((c) => c.id);
    const origDeskAdjLen = graph.adjByNodeId.get("c4:desk-ui")?.length ?? 0;

    const projection = computeWorkingSetProjection(graph, ["task:VRN-821"]);
    const filtered = filterGraphToWorkingSet(graph, projection);

    expect(filtered.nodesById.size).toBe(7);
    expect(filtered.edgesById.size).toBe(6);
    for (const edge of filtered.edgesById.values()) {
      expect(projection.visibleNodeIds.has(edge.from)).toBe(true);
      expect(projection.visibleNodeIds.has(edge.to)).toBe(true);
    }
    expect(filtered.c4Nodes.map((c) => c.id)).toEqual(["desk-ui"]);
    expect(filtered.adjByNodeId.get("c4:desk-ui")?.length).toBe(3);

    // Original graph must remain completely untouched
    expect([...graph.nodesById.keys()]).toEqual(origNodeIds);
    expect([...graph.edgesById.keys()]).toEqual(origEdgeIds);
    expect(graph.c4Nodes.map((c) => c.id)).toEqual(origC4Ids);
    expect(graph.adjByNodeId.get("c4:desk-ui")?.length).toBe(origDeskAdjLen);
    expect(filtered.adjByNodeId.get("c4:desk-ui")).not.toBe(
      graph.adjByNodeId.get("c4:desk-ui"),
    );
  });
});

describe("reality-graph/working-set: 9-locale copy dictionary and toolbar rendering", () => {
  it("provides complete localized strings across all 9 locales without missing placeholders", () => {
    expect([...WORKING_SET_LOCALES].sort()).toEqual([
      "de",
      "en",
      "es",
      "fr",
      "ja",
      "ko",
      "pt-BR",
      "ru",
      "zh-CN",
    ]);

    for (const locale of WORKING_SET_LOCALES) {
      const raw = WORKING_SET_DICTIONARY[locale];
      expect(raw).toBeDefined();
      expect(raw.buttonLabel.trim().length).toBeGreaterThan(0);
      expect(raw.tooltip.trim().length).toBeGreaterThan(0);
      expect(raw.hiddenBadgeTemplate).toContain("{count}");
      expect(raw.showAllLabel.trim().length).toBeGreaterThan(0);
      expect(raw.noHiddenLabel.trim().length).toBeGreaterThan(0);

      const copy = getWorkingSetCopy(locale);
      const formatted = copy.formatHiddenBadge(7);
      expect(formatted).toContain("7");
      expect(formatted).not.toContain("{count}");
    }

    expect(getWorkingSetCopy("en").buttonLabel).toBe("Working Set");
    expect(getWorkingSetCopy("en").formatHiddenBadge(4)).toBe("4 background hidden");
    expect(getWorkingSetCopy("ru").buttonLabel).toBe("Рабочий набор");
    expect(getWorkingSetCopy("ru").formatHiddenBadge(4)).toBe("Скрыто 4 фоновых узлов");
    expect(getWorkingSetCopy("en").buttonLabel).not.toMatch(/[А-Яа-яЁё]/);
  });

  it("renders working-set toggle and hidden background badge in GraphArchifyToolbar and GraphOverlay", () => {
    const graph = buildScenarioGraph();
    setLocale("en", { persist: false, notifyBridge: false });

    const overlayHtml = renderToStaticMarkup(
      React.createElement(GraphOverlay, {
        open: true,
        embedded: true,
        graph,
        sheets: [],
        focusedSheetId: "",
        onClose: () => {},
        onSelectNode: () => {},
      }),
    );
    expect(overlayHtml).toContain('data-working-set-toggle="true"');
    expect(overlayHtml).toContain('aria-pressed="false"');
    expect(overlayHtml).toContain("Working Set");
    expect(overlayHtml).not.toContain('data-working-set-hidden-badge="true"');

    setLocale("ru", { persist: false, notifyBridge: false });
    const toolbarActiveHtml = renderToStaticMarkup(
      React.createElement(GraphArchifyToolbar, {
        embedded: true,
        availableKinds: [...ALL_NODE_KINDS],
        kindPreset: "all",
        allowedKinds: new Set(ALL_NODE_KINDS),
        onSelectKindPreset: () => {},
        onToggleKind: () => {},
        reachRootLabel: "VRN-821",
        reachMode: "all",
        upstreamCount: 1,
        downstreamCount: 3,
        onReachModeChange: () => {},
        routeActive: false,
        routeSourceLabel: null,
        routeTargetLabel: null,
        routeResult: null,
        routePathLabels: [],
        onToggleRouteProbe: () => {},
        onClearRouteProbe: () => {},
        workingSetOnly: true,
        workingSetHiddenCount: 6,
        onToggleWorkingSet: () => {},
      }),
    );
    expect(toolbarActiveHtml).toContain('data-working-set-toggle="true"');
    expect(toolbarActiveHtml).toContain('aria-pressed="true"');
    expect(toolbarActiveHtml).toContain("Рабочий набор");
    expect(toolbarActiveHtml).toContain('data-working-set-hidden-badge="true"');
    expect(toolbarActiveHtml).toContain("Скрыто 6 фоновых узлов");
  });

  it("reports emptyReason='no_seeds' when unseeded and renders honest no-seed badge instead of false all-nodes badge", () => {
    const closedOnlyGraph = makeGraph(
      [
        { id: "c4:desk-ui", kind: "c4_component" },
        { id: "adr:ADR-0010", kind: "adr" },
        { id: "task:VRN-900", kind: "task", status: "closed" },
      ],
      [{ from: "adr:ADR-0010", to: "c4:desk-ui" }],
    );

    const unseeded = computeWorkingSetProjection(closedOnlyGraph, [], { includeActiveWork: true });
    expect(unseeded.hasSeeds).toBe(false);
    expect(unseeded.emptyReason).toBe("no_seeds");
    expect(unseeded.visibleNodeIds.size).toBe(0);
    expect(unseeded.hiddenNodeCount).toBe(3);

    const seeded = computeWorkingSetProjection(buildScenarioGraph(), ["task:VRN-821"]);
    expect(seeded.hasSeeds).toBe(true);
    expect(seeded.emptyReason).toBeNull();

    setLocale("ru", { persist: false, notifyBridge: false });
    const noSeedsToolbarHtml = renderToStaticMarkup(
      React.createElement(GraphArchifyToolbar, {
        embedded: true,
        availableKinds: [...ALL_NODE_KINDS],
        kindPreset: "all",
        allowedKinds: new Set(ALL_NODE_KINDS),
        onSelectKindPreset: () => {},
        onToggleKind: () => {},
        reachRootLabel: null,
        reachMode: "all",
        upstreamCount: 0,
        downstreamCount: 0,
        onReachModeChange: () => {},
        routeActive: false,
        routeSourceLabel: null,
        routeTargetLabel: null,
        routeResult: null,
        routePathLabels: [],
        onToggleRouteProbe: () => {},
        onClearRouteProbe: () => {},
        workingSetOnly: true,
        workingSetHasSeeds: false,
        workingSetHiddenCount: 0,
        onToggleWorkingSet: () => {},
      }),
    );
    expect(noSeedsToolbarHtml).toContain('data-working-set-no-seeds-badge="true"');
    expect(noSeedsToolbarHtml).toContain("Нет опорного узла");
    expect(noSeedsToolbarHtml).not.toContain('data-working-set-hidden-badge="true"');
    expect(noSeedsToolbarHtml).not.toContain("Все узлы в рабочем наборе");
  });
});
