import { normalizeSpecSlug } from "@/lib/nav-graph";
import { type StreamEntity } from "@/lib/stream-items";
import {
  componentTestPath,
  indexComponentTestTraces,
} from "./component-test-edges";
import { matchPathToC4Component } from "./rules";
import { type RealityGraph } from "./types";

export interface AffectedC4Item {
  id: string;
  label: string;
}

export interface AffectedSpecItem {
  slug: string;
  title: string;
  docQuery: string;
}

export interface AffectedAdrItem {
  code: string;
  title: string;
  docQuery: string;
}

export interface AffectedPlanContext {
  c4: AffectedC4Item[];
  specs: AffectedSpecItem[];
  adrs: AffectedAdrItem[];
}

function createAffectedContext(graph?: RealityGraph) {
  const c4Map = new Map<string, AffectedC4Item>();
  const specMap = new Map<string, AffectedSpecItem>();
  const adrMap = new Map<string, AffectedAdrItem>();

  const addC4 = (rawCompId: string) => {
    const id = rawCompId.trim().replace(/^c4:/, "");
    if (!id || c4Map.has(id)) return;
    const node = graph?.nodesById.get(`c4:${id}`);
    const c4Node =
      node?.meta?.c4Node ?? graph?.c4Nodes.find((c) => c.id === id);
    c4Map.set(id, { id, label: c4Node?.label || node?.title || id });
  };

  const addSpec = (rawSlugOrPath: string) => {
    const slug = normalizeSpecSlug(rawSlugOrPath.replace(/^spec:/, ""));
    if (!slug || specMap.has(slug)) return;
    const node = graph?.nodesById.get(`spec:${slug}`);
    const docQuery =
      node?.sheetTarget?.kind === "doc"
        ? node.sheetTarget.docQuery
        : `openspec/specs/${slug}/spec.md`;
    specMap.set(slug, {
      slug,
      title: node?.title || slug,
      docQuery,
    });
  };

  const addAdr = (rawCode: string) => {
    const code = rawCode.trim().replace(/^adr:/i, "").toUpperCase();
    if (!code || adrMap.has(code)) return;
    const node = graph?.nodesById.get(`adr:${code}`);
    const docQuery =
      node?.sheetTarget?.kind === "doc" ? node.sheetTarget.docQuery : code;
    adrMap.set(code, {
      code,
      title: node?.title || code,
      docQuery,
    });
  };
  return { c4Map, specMap, adrMap, addC4, addSpec, addAdr };
}

type AffectedContext = ReturnType<typeof createAffectedContext>;

function collectDirectContext(
  entity: StreamEntity,
  graph: RealityGraph,
  { addC4, addSpec, addAdr }: AffectedContext,
): Set<string> {
  const directAdrCodes = new Set<string>();
  const code = entity.code.toUpperCase();
  for (const anchorId of [`task:${code}`, `plan:${code}`, `diff:${code}`]) {
    for (const edge of graph.adjByNodeId.get(anchorId) ?? []) {
      const otherId = edge.from === anchorId ? edge.to : edge.from;
      const other = graph.nodesById.get(otherId);
      if (!other) continue;
      if (other.kind === "c4_component") {
        addC4(other.id);
      } else if (other.kind === "openspec") {
        addSpec(other.id);
      } else if (other.kind === "adr") {
        addAdr(other.id);
        directAdrCodes.add(other.id.replace(/^adr:/i, "").toUpperCase());
      }
    }
  }
  return directAdrCodes;
}

function collectOpenspecFileSpecs(
  entity: StreamEntity,
  addSpec: AffectedContext["addSpec"],
): void {
  for (const f of entity.openspecFiles) {
    const capMatch = f.path.match(
      /openspec\/(?:specs|changes\/[^/]+\/specs)\/([a-z0-9-]+)\/spec\.md$/i,
    );
    if (capMatch) addSpec(capMatch[1].toLowerCase());
  }
}

function matchAffectedPaths(
  entity: StreamEntity,
  graph: RealityGraph,
  addC4: AffectedContext["addC4"],
): void {
  if (graph.c4Nodes.length === 0) return;
  const allPaths = Array.from(
    new Set([
      ...entity.paths,
      ...entity.parts.flatMap((p) => p.paths ?? []),
      ...(entity.oobCommit?.files ?? []),
    ]),
  );
  const testTraces = indexComponentTestTraces(graph.c4Nodes);
  for (const rawPath of allPaths) {
    const testComponents = testTraces.get(componentTestPath(rawPath));
    if (testComponents) {
      for (const component of testComponents) addC4(component);
      continue;
    }
    const norm = rawPath
      .trim()
      .replace(/^\.?\//, "")
      .replace(/\/+$/, "");
    if (!norm) continue;
    const direct = matchPathToC4Component(norm, graph.c4Nodes);
    if (direct) {
      addC4(direct.id);
      continue;
    }
    for (const comp of graph.c4Nodes) {
      for (const cp of comp.codePaths ?? []) {
        const normCp = cp
          .trim()
          .replace(/^\.?\//, "")
          .replace(/\/+$/, "");
        if (normCp && (normCp === norm || normCp.startsWith(`${norm}/`))) {
          addC4(comp.id);
        }
      }
    }
  }
}

function collectAdrGoverningSpecs(
  graph: RealityGraph,
  adrNodeId: string,
  addSpec: AffectedContext["addSpec"],
): void {
  for (const edge of graph.adjByNodeId.get(adrNodeId) ?? []) {
    if (edge.kind !== "governs_capability") continue;
    const specId = edge.from === adrNodeId ? edge.to : edge.from;
    if (graph.nodesById.get(specId)?.kind === "openspec") {
      addSpec(specId);
    }
  }
}

function collectComponentGoverningContext(
  graph: RealityGraph,
  compId: string,
  { addSpec, addAdr }: Pick<AffectedContext, "addSpec" | "addAdr">,
): void {
  const c4NodeId = `c4:${compId}`;
  const c4Node =
    graph.nodesById.get(c4NodeId)?.meta?.c4Node ??
    graph.c4Nodes.find((c) => c.id === compId);
  const declaredCaps = c4Node?.capabilities ?? [];
  for (const cap of declaredCaps) {
    addSpec(cap);
  }
  for (const edge of graph.adjByNodeId.get(c4NodeId) ?? []) {
    const otherId = edge.from === c4NodeId ? edge.to : edge.from;
    const other = graph.nodesById.get(otherId);
    if (!other) continue;
    if (other.kind === "openspec" && edge.kind === "implements_capability") {
      addSpec(other.id);
    } else if (other.kind === "adr" && edge.kind === "governs_component") {
      addAdr(other.id);
      if (declaredCaps.length === 0) {
        collectAdrGoverningSpecs(graph, other.id, addSpec);
      }
    }
  }
}

function collectSpecGoverningAdrs(
  graph: RealityGraph,
  slug: string,
  addAdr: AffectedContext["addAdr"],
): void {
  const specNodeId = `spec:${slug}`;
  for (const edge of graph.adjByNodeId.get(specNodeId) ?? []) {
    const otherId = edge.from === specNodeId ? edge.to : edge.from;
    const other = graph.nodesById.get(otherId);
    if (other?.kind === "adr" && edge.kind === "governs_capability") {
      addAdr(other.id);
    }
  }
}

function collectGoverningContext(
  graph: RealityGraph,
  context: AffectedContext,
  directAdrCodes: ReadonlySet<string>,
): void {
  for (const compId of Array.from(context.c4Map.keys())) {
    collectComponentGoverningContext(graph, compId, context);
  }

  // Derive governing OpenSpec capabilities from ADRs directly referenced by task/plan/diff
  for (const adrCode of directAdrCodes) {
    collectAdrGoverningSpecs(graph, `adr:${adrCode}`, context.addSpec);
  }

  // Derive governing ADRs from every affected OpenSpec capability
  for (const slug of Array.from(context.specMap.keys())) {
    collectSpecGoverningAdrs(graph, slug, context.addAdr);
  }
}

/**
 * Derives affected C4 components, base OpenSpec specs, and ADRs for a task/plan
 * from RealityGraph edges touching task/plan/diff nodes AND by matching task/part
 * write paths against C4 component codePaths (so even pair fast-track tasks with
 * zero openspec/changes/ files surface their governing specs, ADRs, and C4 nodes).
 */
export function extractAffectedPlanContext(
  entity: StreamEntity,
  graph?: RealityGraph,
): AffectedPlanContext {
  const context = createAffectedContext(graph);
  const { c4Map, specMap, adrMap, addC4, addSpec, addAdr } = context;
  let directAdrCodes = new Set<string>();
  if (graph) {
    directAdrCodes = collectDirectContext(entity, graph, context);
    matchAffectedPaths(entity, graph, addC4);
  }
  collectOpenspecFileSpecs(entity, addSpec);
  // 3. Explicit OOB commit impact lists (if present)
  if (entity.oobCommit) {
    for (const compId of entity.oobCommit.affectedC4 ?? []) addC4(compId);
    for (const rawSpec of entity.oobCommit.affectedSpecs ?? [])
      addSpec(rawSpec);
    for (const rawAdr of entity.oobCommit.affectedAdrs ?? []) {
      addAdr(rawAdr);
      const code = rawAdr.trim().replace(/^adr:/i, "").toUpperCase();
      if (code) directAdrCodes.add(code);
    }
  }
  if (graph) collectGoverningContext(graph, context, directAdrCodes);

  return {
    c4: Array.from(c4Map.values()),
    specs: Array.from(specMap.values()),
    adrs: Array.from(adrMap.values()),
  };
}
