import { describe, expect, it } from "bun:test";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { computeC4NodeRelations } from "@/features/desk/c4-node-contracts";
import {
  buildRealityGraph,
  type GraphEdge,
  type GraphNode,
  type RealityGraph,
} from "@/lib/reality-graph";
import type { StreamEntity } from "@/lib/stream-items";

const BASE_DOCS: KnowledgeDoc[] = [
  {
    id: "live-c4",
    category: "c4",
    code: "C4 · Live Architecture",
    title: "Vernier",
    status: "Live · main",
    updated: "abc1234",
    summary: "C4",
    c4Nodes: [
      {
        id: "ui-desk",
        label: "Sliding Desk",
        tech: "web/src/features/desk",
        layer: "client",
        container: "mailbox",
        codePaths: ["web/src/features/desk"],
        capabilities: ["work-review"],
      },
      {
        id: "desk",
        label: "HTTP server",
        tech: "internal/desk",
        layer: "core",
        container: "server",
        codePaths: ["internal/desk"],
        capabilities: ["work-review"],
      },
    ],
    relations: [{ from: "ui-desk", to: "desk", label: "HTTP JSON" }],
  },
  {
    id: "live-spec-work-review",
    category: "spec",
    code: "openspec/specs/work-review/spec.md",
    title: "Work review",
    status: "Live",
    updated: "abc1234",
    summary: "Spec",
  },
  {
    id: "live-adr-0015",
    category: "adr",
    code: "ADR-0015",
    title: "C4 node sheet",
    status: "accepted",
    updated: "abc1234",
    summary: "ADR",
    affectsC4: ["ui-desk"],
    capabilities: ["work-review"],
  },
];

function makeEntity(
  overrides: Partial<StreamEntity> & { code: string; number: number },
): StreamEntity {
  return {
    id: overrides.code,
    title: `Task ${overrides.code}`,
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    isPending: false,
    state: "in_progress",
    closedStatus: null,
    unread: false,
    time: "1h",
    author: "Agent",
    summary: "",
    branch: "main",
    parentTaskId: null,
    paths: ["web/src/features/desk/c4-node-contracts.tsx"],
    unblocks: [],
    openspecFiles: [],
    parts: [],
    runs: [],
    inputChecks: [],
    history: [],
    letters: [],
    timeline: [],
    markdownBody: "",
    hasConversation: true,
    hasDiff: false,
    ...overrides,
  };
}

function makeManualGraph(nodes: GraphNode[], edges: GraphEdge[]): RealityGraph {
  const nodesById = new Map<string, GraphNode>();
  const edgesById = new Map<string, GraphEdge>();
  const adjByNodeId = new Map<string, GraphEdge[]>();
  const outDegreeByNodeId = new Map<string, number>();
  const activeDegreeByNodeId = new Map<string, number>();

  for (const n of nodes) {
    nodesById.set(n.id, n);
    adjByNodeId.set(n.id, []);
    outDegreeByNodeId.set(n.id, 0);
    activeDegreeByNodeId.set(n.id, 0);
  }
  for (const e of edges) {
    edgesById.set(e.id, e);
    adjByNodeId.get(e.from)?.push(e);
    adjByNodeId.get(e.to)?.push(e);
  }
  return {
    nodesById,
    edgesById,
    adjByNodeId,
    outDegreeByNodeId,
    activeDegreeByNodeId,
    c4Nodes: BASE_DOCS[0].c4Nodes ?? [],
  };
}

function makeC4GraphNode(id = "ui-desk"): GraphNode {
  return {
    id: `c4:${id}`,
    kind: "c4_component",
    layer: "boundary",
    badge: `C4 · ${id}`,
    title: id,
    subtitle: "mailbox",
    tone: "c4",
    sheetId: `c4:${id}`,
    sheetTarget: { kind: "c4", nodeId: id },
    integrity: "trusted",
    confidentiality: "public",
  };
}

function makeTouchEdge(
  from: string,
  to: string,
  overrides: Partial<GraphEdge> = {},
): GraphEdge {
  return {
    id: `${from}--touches_component-->${to}`,
    from,
    to,
    kind: "touches_component",
    forwardLabel: "touches",
    reverseLabel: "touched by",
    tier: "declared",
    weight: 1,
    provenance: { source: "postgres_state" },
    integrity: "trusted",
    confidentiality: "public",
    ...overrides,
  };
}

function makeDiffNode(code: string, entity?: StreamEntity, isArchived = false): GraphNode {
  return {
    id: `diff:${code}`,
    kind: "diff",
    layer: "proof",
    badge: `Дифф · ${code}`,
    title: `Изменения и проверки ${code}`,
    subtitle: "main",
    tone: "l1",
    sheetId: `diff:${code}`,
    sheetTarget: { kind: "diff", code },
    isArchived,
    integrity: "trusted",
    confidentiality: "public",
    meta: entity ? { entity } : undefined,
  };
}

function makeTaskNode(
  code: string,
  entity?: StreamEntity,
  opts: { isArchived?: boolean; kind?: "task" | "signal" } = {},
): GraphNode {
  const kind = opts.kind ?? "task";
  return {
    id: `task:${code}`,
    kind,
    layer: kind === "signal" ? "signal" : "work",
    badge: code,
    title: `Task ${code}`,
    subtitle: "В работе",
    tone: "l1",
    sheetId: `entity:${code}`,
    sheetTarget: { kind: "entity", code },
    isArchived: opts.isArchived ?? false,
    integrity: kind === "signal" ? "untrusted" : "trusted",
    confidentiality: "public",
    meta: entity ? { entity } : undefined,
  };
}

describe("computeC4NodeRelations", () => {
  it("deduplicates 4 active tasks that each have both task and diff nodes", () => {
    const entities: StreamEntity[] = [
      makeEntity({
        code: "VRN-388",
        number: 388,
        hasDiff: true,
        sha: "sha256:4b9eb60685433fb74cb7f734936d5dd01d96207a77f494e681a1a78ec58c0a32",
        history: [{ id: 1, key: null, decision: "approve", at: "1h", reason: "plan" }],
      }),
      makeEntity({
        code: "VRN-389",
        number: 389,
        hasDiff: true,
        sha: "a1b2c3d",
        history: [
          { id: 2, key: "R1", decision: "", at: "1h", reason: "submit", commitSha: "a1b2c3d", hasProof: true },
        ],
      }),
      makeEntity({
        code: "VRN-390",
        number: 390,
        hasDiff: true,
        oobCommit: {
          id: 10,
          repo: "vernier",
          branch: "main",
          commitSha: "deadbeef1234",
          author: "dev",
          committedAt: "2026-12-17T10:00:00Z",
          subject: "fix",
          files: ["web/src/features/desk/c4-node-contracts.tsx"],
          affectedC4: ["ui-desk"],
          affectedSpecs: [],
          affectedAdrs: [],
          activeTaskOverlaps: [],
          status: "open",
          detectedAt: "2026-12-17T10:00:00Z",
        },
      }),
      makeEntity({
        code: "VRN-391",
        number: 391,
        hasDiff: true,
        history: [{ id: 4, key: "R1", decision: "", at: "1h", reason: "proof", hasProof: true }],
      }),
    ];

    const graph = buildRealityGraph({ entities, docs: BASE_DOCS });
    for (const ent of entities) {
      expect(graph.nodesById.has(`task:${ent.code}`)).toBe(true);
      expect(graph.nodesById.has(`diff:${ent.code}`)).toBe(true);
    }

    const rel = computeC4NodeRelations(graph, "ui-desk");

    expect(rel.activeTasks).toHaveLength(4);
    expect(rel.activeTasks.every((item) => !item.isDiff && item.node.kind === "task")).toBe(true);
    expect(rel.activeTasks.map((item) => item.node.id)).toEqual([
      "task:VRN-388",
      "task:VRN-389",
      "task:VRN-390",
      "task:VRN-391",
    ]);
    expect(rel.adrs.map((a) => a.node.id)).toEqual(["adr:ADR-0015"]);
    expect(rel.specs.map((s) => s.node.id)).toEqual(["spec:work-review"]);
    expect(rel.contracts).toHaveLength(1);
    expect(rel.declaredOutCount).toBe(1);
  });

  it("prefers the task card over a diff card even when the diff edge comes first", () => {
    const ent = makeEntity({
      code: "VRN-410",
      number: 410,
      hasDiff: true,
      sha: "abcdef12",
    });
    const c4 = makeC4GraphNode("ui-desk");
    const diffNode = makeDiffNode("VRN-410", ent);
    const taskNode = makeTaskNode("VRN-410", ent);

    const graph = makeManualGraph(
      [c4, diffNode, taskNode],
      [
        makeTouchEdge(diffNode.id, c4.id, { tier: "verified", provenance: { source: "git_proof" } }),
        makeTouchEdge(taskNode.id, c4.id, { tier: "declared" }),
      ],
    );

    const rel = computeC4NodeRelations(graph, "ui-desk");
    expect(rel.activeTasks).toHaveLength(1);
    expect(rel.activeTasks[0].node.id).toBe("task:VRN-410");
    expect(rel.activeTasks[0].isDiff).toBe(false);
  });

  it("drops standalone empty diff nodes with no real commit or patch", () => {
    const c4 = makeC4GraphNode("ui-desk");
    const planOnlyEntity = makeEntity({
      code: "VRN-420",
      number: 420,
      hasDiff: true,
      sha: "sha256:4b9eb60685433fb74cb7f734936d5dd01d96207a77f494e681a1a78ec58c0a32",
      history: [{ id: 842, key: null, decision: "approve", at: "now", reason: "plan only" }],
    });
    const planOnlyDiff = makeDiffNode("VRN-420", planOnlyEntity);
    const bareDiff = makeDiffNode("VRN-421", undefined);
    const archivedEmptyDiff = makeDiffNode(
      "VRN-422",
      makeEntity({ code: "VRN-422", number: 422, hasDiff: true, closedStatus: "closed" }),
      true,
    );

    const graph = makeManualGraph(
      [c4, planOnlyDiff, bareDiff, archivedEmptyDiff],
      [
        makeTouchEdge(planOnlyDiff.id, c4.id, { tier: "verified", provenance: { source: "git_proof" } }),
        makeTouchEdge(bareDiff.id, c4.id, { tier: "verified", provenance: { source: "git_proof" } }),
        makeTouchEdge(archivedEmptyDiff.id, c4.id, { tier: "verified", provenance: { source: "git_proof" } }),
      ],
    );

    const rel = computeC4NodeRelations(graph, "ui-desk");
    expect(rel.activeTasks).toHaveLength(0);
    expect(rel.archivedTasks).toHaveLength(0);
  });

  it("keeps a standalone diff node only when it represents a real commit or proof", () => {
    const c4 = makeC4GraphNode("ui-desk");
    const committedDiff = makeDiffNode(
      "VRN-430",
      makeEntity({
        code: "VRN-430",
        number: 430,
        hasDiff: true,
        history: [{ id: 10, key: "R1", decision: "", at: "now", reason: "submit", commitSha: "1234567" }],
      }),
    );
    const mergeDiff = makeDiffNode(
      "VRN-431",
      makeEntity({
        code: "VRN-431",
        number: 431,
        hasDiff: true,
        liveRef: {
          merge: {
            commits: ["fedcba98"],
            tasks: ["VRN-431"],
            source: "feat/vrn-431",
            target: "main",
            sha: "fedcba98",
            repo: "vernier",
          },
        },
      }),
    );

    const graph = makeManualGraph(
      [c4, committedDiff, mergeDiff],
      [
        makeTouchEdge(committedDiff.id, c4.id, { tier: "verified", provenance: { source: "git_proof" } }),
        makeTouchEdge(mergeDiff.id, c4.id, { tier: "verified", provenance: { source: "git_proof" } }),
      ],
    );

    const rel = computeC4NodeRelations(graph, "ui-desk");
    expect(rel.activeTasks).toHaveLength(2);
    expect(rel.activeTasks.map((t) => ({ id: t.node.id, isDiff: t.isDiff }))).toEqual([
      { id: "diff:VRN-430", isDiff: true },
      { id: "diff:VRN-431", isDiff: true },
    ]);
  });

  it("keeps archived tasks in archivedTasks without diff duplication unless tier is conflict", () => {
    const archivedDone = makeEntity({
      code: "VRN-100",
      number: 100,
      state: "done",
      closedStatus: "closed",
      hasDiff: true,
      sha: "abcdef1",
    });
    const graphFromBuild = buildRealityGraph({ entities: [archivedDone], docs: BASE_DOCS });
    const builtRel = computeC4NodeRelations(graphFromBuild, "ui-desk");
    expect(builtRel.activeTasks).toHaveLength(0);
    expect(builtRel.archivedTasks).toHaveLength(1);
    expect(builtRel.archivedTasks[0].node.id).toBe("task:VRN-100");

    // Archived task with a conflict edge must stay in activeTasks and conflicts, not archivedTasks.
    const c4 = makeC4GraphNode("ui-desk");
    const archivedConflictEntity = makeEntity({
      code: "VRN-101",
      number: 101,
      state: "done",
      closedStatus: "closed",
      hasDiff: true,
      sha: "abcdef1",
    });
    const archivedConflictTask = makeTaskNode("VRN-101", archivedConflictEntity, { isArchived: true });
    const archivedConflictDiff = makeDiffNode("VRN-101", archivedConflictEntity, true);
    const signalNode = makeTaskNode("EXT-1", undefined, { kind: "signal" });

    const manualGraph = makeManualGraph(
      [c4, archivedConflictTask, archivedConflictDiff, signalNode],
      [
        makeTouchEdge(archivedConflictTask.id, c4.id, { tier: "declared" }),
        makeTouchEdge(archivedConflictDiff.id, c4.id, {
          tier: "conflict",
          provenance: { source: "git_oob_watcher", locator: "abcdef1" },
        }),
        makeTouchEdge(signalNode.id, c4.id, { tier: "declared" }),
      ],
    );

    const rel = computeC4NodeRelations(manualGraph, "ui-desk");
    expect(rel.archivedTasks).toHaveLength(0);
    expect(rel.conflicts).toHaveLength(1);
    expect(rel.activeTasks.map((t) => ({ id: t.node.id, isDiff: t.isDiff }))).toEqual([
      { id: "task:VRN-101", isDiff: false },
      { id: "task:EXT-1", isDiff: false },
    ]);
  });
});

it("keeps static imports separate for each direction of a C4 contract", () => {
  const out = { values: 20, types: 7, checked: true, partial: false };
  const incoming = { values: 0, types: 1, checked: false, partial: true };
  const graph = buildRealityGraph({
    entities: [],
    docs: BASE_DOCS,
    reflexion: {
      ok: false,
      observed_edges: 2,
      absences: [],
      uninstrumented: [],
      convergences: [{ from: "ui-desk", to: "desk", signals: ["ts_import"], typescript: out }],
      divergences: [{ from: "desk", to: "ui-desk", signals: ["ts_import"], typescript: incoming }],
    },
  });
  const [contract] = computeC4NodeRelations(graph, "ui-desk").contracts;
  expect(contract.direction).toBe("both");
  expect(contract.imports).toEqual({ out, in: incoming });
});
