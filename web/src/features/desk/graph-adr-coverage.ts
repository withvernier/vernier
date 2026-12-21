import * as React from "react";
import type { GraphEdge, RealityGraph } from "@/lib/reality-graph";

export type GraphViewMode = "horizon" | "waves" | "layers" | "http";

export interface AdrCoverageGapItem {
  id: string;
  kind: "orphan_c4" | "c4_unmediated" | "work_unmediated";
  nodeId: string;
  nodeLabel: string;
  targetNodeId?: string;
  targetLabel?: string;
  edgeId?: string;
}

export interface AdrCoverageSummary {
  c4Total: number;
  c4Governed: number;
  c4ProposedOnly: number;
  c4Covered: number;
  orphanC4Ids: string[];
  proposedOnlyC4Ids: string[];
  specsTotal: number;
  specsGoverned: number;
  c4LinksTotal: number;
  c4LinksMediated: number;
  unmediatedEdges: number;
  unmediatedEdgeIds: string[];
  gapNodeIds: string[];
  gaps: AdrCoverageGapItem[];
  gapsCount: number;
}

export interface AdrSpotlightState {
  coverage: AdrCoverageSummary;
  open: boolean;
  focusedNodeId: string | null;
  focusedEdgeId: string | null;
  toggle: () => void;
  dismiss: () => void;
  focusGap: (gap: AdrCoverageGapItem) => void;
}

function classifyAdrStatus(status?: string): "accepted" | "proposed" | "inactive" {
  const s = (status ?? "").trim().toLowerCase();
  if (s === "deprecated" || s === "superseded" || s === "rejected" || s === "archived") {
    return "inactive";
  }
  if (s === "proposed" || s === "draft" || s === "предложено") {
    return "proposed";
  }
  return "accepted";
}

export function shortNodeLabel(graph: RealityGraph, nodeId: string): string {
  const node = graph.nodesById.get(nodeId);
  if (!node) return nodeId;
  return node.kind === "c4_component"
    ? node.meta?.c4Node?.id || node.badge
    : node.badge || node.title || nodeId;
}

function collectCoverageEdges(graph: RealityGraph) {
  const acceptedC4 = new Set<string>();
  const proposedC4 = new Set<string>();
  const governedSpecs = new Set<string>();
  const bypassEdges: GraphEdge[] = [];
  for (const edge of graph.edgesById.values()) {
    const a = graph.nodesById.get(edge.from);
    const b = graph.nodesById.get(edge.to);
    if (edge.kind === "governs_component" && a && b) {
      const adr = a.kind === "adr" ? a : b.kind === "adr" ? b : null;
      const c4 = a.kind === "c4_component" ? a : b.kind === "c4_component" ? b : null;
      if (adr && c4) {
        const cls = classifyAdrStatus(adr.status);
        if (cls === "accepted") acceptedC4.add(c4.id);
        else if (cls === "proposed") proposedC4.add(c4.id);
      }
    }
    if (edge.kind === "governs_capability" && a && b) {
      const adr = a.kind === "adr" ? a : b.kind === "adr" ? b : null;
      const spec = a.kind === "openspec" ? a : b.kind === "openspec" ? b : null;
      if (adr && spec && classifyAdrStatus(adr.status) !== "inactive") {
        governedSpecs.add(spec.id);
      }
    }
    const touchesSpec = a?.kind === "openspec" || b?.kind === "openspec";
    const touchesAdr = a?.kind === "adr" || b?.kind === "adr";
    if (edge.unmediatedAdrBypass || (touchesSpec && !touchesAdr)) {
      bypassEdges.push(edge);
    }
  }
  bypassEdges.sort((x, y) => x.id.localeCompare(y.id));
  return { acceptedC4, proposedC4, governedSpecs, bypassEdges };
}

export function computeAdrCoverageSummary(graph: RealityGraph): AdrCoverageSummary {
  const c4Nodes = Array.from(graph.nodesById.values())
    .filter((n) => n.kind === "c4_component")
    .sort((a, b) => a.id.localeCompare(b.id));
  const specsCount = Array.from(graph.nodesById.values()).filter((n) => n.kind === "openspec").length;
  const { acceptedC4, proposedC4, governedSpecs, bypassEdges } = collectCoverageEdges(graph);

  let c4Governed = 0;
  const proposedOnlyC4Ids: string[] = [];
  const orphanC4Ids: string[] = [];
  for (const node of c4Nodes) {
    if (acceptedC4.has(node.id)) c4Governed += 1;
    else if (proposedC4.has(node.id)) proposedOnlyC4Ids.push(node.id);
    else orphanC4Ids.push(node.id);
  }

  const gapNodeSet = new Set<string>(orphanC4Ids);
  const gaps: AdrCoverageGapItem[] = orphanC4Ids.map((c4Id) => ({
    id: `orphan:${c4Id}`,
    kind: "orphan_c4",
    nodeId: c4Id,
    nodeLabel: shortNodeLabel(graph, c4Id),
  }));
  const seenPairs = new Set<string>();
  for (const edge of bypassEdges) {
    const fromNode = graph.nodesById.get(edge.from);
    if (fromNode) gapNodeSet.add(edge.from);
    if (graph.nodesById.has(edge.to)) gapNodeSet.add(edge.to);
    seenPairs.add(`${edge.from}->${edge.to}`);
    gaps.push({
      id: `edge:${edge.id}`,
      kind: fromNode?.kind === "c4_component" ? "c4_unmediated" : "work_unmediated",
      nodeId: edge.from,
      nodeLabel: shortNodeLabel(graph, edge.from),
      targetNodeId: edge.to,
      targetLabel: shortNodeLabel(graph, edge.to),
      edgeId: edge.id,
    });
  }
  for (const f of graph.adrMediation?.findings ?? []) {
    if (f.kind === "spec_orphan" || seenPairs.has(`${f.from}->${f.to}`)) continue;
    if (graph.nodesById.has(f.from)) gapNodeSet.add(f.from);
    if (graph.nodesById.has(f.to)) gapNodeSet.add(f.to);
    gaps.push({
      id: `finding:${f.kind}:${f.from}:${f.to}`,
      kind: f.kind,
      nodeId: f.from,
      nodeLabel: shortNodeLabel(graph, f.from),
      targetNodeId: f.to,
      targetLabel: shortNodeLabel(graph, f.to),
    });
  }
  const m = graph.adrMediation;
  const unmediatedEdges = m?.unmediatedEdges ?? bypassEdges.length;
  const c4ProposedOnly = proposedOnlyC4Ids.length;
  return {
    c4Total: c4Nodes.length,
    c4Governed,
    c4ProposedOnly,
    c4Covered: c4Governed + c4ProposedOnly,
    orphanC4Ids,
    proposedOnlyC4Ids,
    specsTotal: m?.specsTotal ?? specsCount,
    specsGoverned: m?.specsGoverned ?? governedSpecs.size,
    c4LinksTotal: m?.c4LinksTotal ?? 0,
    c4LinksMediated: m?.c4LinksMediated ?? 0,
    unmediatedEdges,
    unmediatedEdgeIds: bypassEdges.map((e) => e.id),
    gapNodeIds: Array.from(gapNodeSet),
    gaps,
    gapsCount: orphanC4Ids.length + unmediatedEdges,
  };
}

export function useAdrCoverageSpotlight(
  graph: RealityGraph,
  viewMode: GraphViewMode,
  setViewMode: React.Dispatch<React.SetStateAction<GraphViewMode>>,
): AdrSpotlightState {
  const coverage = React.useMemo(() => computeAdrCoverageSummary(graph), [graph]);
  const [open, setOpen] = React.useState(false);
  const [focusedNodeId, setFocusedNodeId] = React.useState<string | null>(null);
  const [focusedEdgeId, setFocusedEdgeId] = React.useState<string | null>(null);

  const toggle = React.useCallback(() => {
    setOpen((prev) => {
      const next = !prev;
      const first = next ? (coverage.gaps[0] ?? null) : null;
      setFocusedNodeId(first?.nodeId ?? null);
      setFocusedEdgeId(first?.edgeId ?? null);
      if (first && viewMode !== "layers") setViewMode("layers");
      return next;
    });
  }, [coverage.gaps, viewMode, setViewMode]);

  const dismiss = React.useCallback(() => {
    setOpen(false);
    setFocusedNodeId(null);
    setFocusedEdgeId(null);
  }, []);

  const focusGap = React.useCallback(
    (gap: AdrCoverageGapItem) => {
      setFocusedNodeId(gap.nodeId);
      setFocusedEdgeId(gap.edgeId ?? null);
      if (viewMode === "waves" || viewMode === "http") setViewMode("layers");
    },
    [viewMode, setViewMode],
  );

  return { coverage, open, focusedNodeId, focusedEdgeId, toggle, dismiss, focusGap };
}
