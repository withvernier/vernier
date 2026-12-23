import { describe, expect, it } from "bun:test";
import type { ClaimView } from "@/api/generated/model";
import type { C4Node, KnowledgeDoc } from "@/data/mock-desk-types";
import {
  ALL_NODE_KINDS,
  buildC4RelationGraph,
  buildRealityGraph,
  filterByKindLens,
  type RealityGraph,
  selectEgoGraph,
  selectForwardHorizon,
  selectStratifiedGraph,
} from "@/lib/reality-graph";
import { EGO_MAX_NODES } from "@/lib/reality-graph/ego-layout";
import { findBestEdgeBetween } from "@/lib/reality-graph/rules";
import {
  computeWorkingSetProjection,
  filterGraphToWorkingSet,
} from "@/lib/reality-graph/working-set";
import type { StreamEntity } from "@/lib/stream-items";
import { makeEntity } from "../../../test/helpers/graph-test-fixtures";

const NOW_ISO = "2026-12-15T10:00:00Z";
const NOW_MS = Date.parse(NOW_ISO);

function prng(seed: number): () => number {
  let s = seed >>> 0;
  return () => {
    s = (Math.imul(1664525, s) + 1013904223) >>> 0;
    return s / 0x100000000;
  };
}

const task = (n: number, o: Partial<StreamEntity> = {}) =>
  makeEntity({ code: `VRN-${n}`, number: n, ...o });

const c4 = (id: string, codePaths?: string[]): C4Node => ({
  id,
  label: id,
  tech: "TS",
  layer: "core",
  ...(codePaths ? { codePaths } : {}),
});

const c4Doc = (
  c4Nodes: C4Node[],
  relations: Array<{ from: string; to: string; label: string }> = [],
): KnowledgeDoc => ({
  id: "c4",
  category: "c4",
  code: "c4",
  title: "C4",
  status: "live",
  updated: "2026-12-15",
  summary: "",
  c4Nodes,
  relations,
});

const adrDoc = (
  code: string,
  affectsC4: string[] = [],
  capabilities: string[] = [],
): KnowledgeDoc => ({
  id: code,
  category: "adr",
  code,
  title: code,
  status: "accepted",
  updated: "2026-12-15",
  summary: "",
  affectsC4,
  capabilities,
  sections: [],
});

const specDoc = (slug: string): KnowledgeDoc => ({
  id: `spec-${slug}`,
  category: "spec",
  code: `openspec/specs/${slug}/spec.md`,
  title: slug,
  status: "live",
  updated: "2026-12-15",
  summary: "",
  sections: [],
});

const claim = (
  id: string,
  state: ClaimView["claim_state"] = "verified",
): ClaimView => ({
  id,
  statement: id,
  claim_state: state,
  confidentiality: "public",
  created_at: NOW_ISO,
  evidence: [],
  integrity: "trusted",
  source_locator: {},
  scope: { task_ids: ["VRN-1"] },
});

const part = (
  key: string,
  paths: string[],
  extra: Partial<StreamEntity["parts"][number]> = {},
) => ({ key, text: key, state: "open", paths, requiredChecks: [], ...extra });

const hist = (
  id: number,
  key: string | null,
  hasProof: boolean,
  decision = "",
) => ({ id, key, decision, at: "1ч", reason: "", hasProof });

const rev = (
  code: string,
  paths: string[],
  requestId?: number,
): NonNullable<StreamEntity["reviewItem"]> => ({
  id: `rev-${code}`,
  code,
  ...(requestId !== undefined ? { requestId } : {}),
  title: "Review",
  branch: "feat/test",
  rev: 1,
  level: "L2",
  risk: "low",
  state: "pending",
  paths,
  body: "",
  evidence: [],
  isLive: true,
});

const horizon = (
  graph: RealityGraph,
  opts: Partial<Parameters<typeof selectForwardHorizon>[1]> = {},
) =>
  selectForwardHorizon(graph, {
    anchorNodeId: "task:VRN-1",
    openTrailNodeIds: [],
    lens: "work",
    nowMs: NOW_MS,
    ...opts,
  });

function activeDegrees(graph: RealityGraph): Record<string, number> {
  const out: Record<string, number> = {};
  for (const id of [...graph.nodesById.keys()].sort()) {
    out[id] = graph.activeDegreeByNodeId.get(id) ?? 0;
  }
  return out;
}

describe("RealityGraph layout, edges, and horizon regression invariants", () => {
  it("keeps active neighbor degree invariant across full graph and full slices", () => {
    const g = buildRealityGraph({
      entities: [
        task(1, { state: "done", paths: ["src/a.ts"] }),
        task(2, { state: "open", paths: ["src/a.ts"] }),
      ],
      docs: [c4Doc([c4("a", ["src/a.ts"])])],
    });
    const byKind = filterByKindLens(g, new Set(ALL_NODE_KINDS)).graph;
    const allIds = [...g.nodesById.keys()];
    const wsProj = computeWorkingSetProjection(g, allIds, { hops: 0 });
    const byWs = filterGraphToWorkingSet(g, wsProj);
    const expected = { "c4:a": 1, "task:VRN-1": 0, "task:VRN-2": 1 };
    expect(activeDegrees(g)).toEqual(expected);
    expect(activeDegrees(byKind)).toEqual(expected);
    expect(activeDegrees(byWs)).toEqual(expected);
  });

  it("enforces the 20-node Ego ceiling while keeping focus and direct neighbors", () => {
    const nodes = Array.from({ length: 21 }, (_, i) => c4(`c${i}`));
    const rels = Array.from({ length: 7 }, (_, i) => ({
      from: "c0",
      to: `c${i + 1}`,
      label: "dep",
    }));
    const g = buildC4RelationGraph(nodes, rels);
    for (const count of [12, 13, 18]) {
      const openTrailNodeIds = [
        ...Array.from({ length: count }, (_, i) => `c4:c${i + 8}`),
        "c4:c0",
      ];
      const scene = selectEgoGraph(g, {
        anchorNodeId: "c4:c0",
        openTrailNodeIds,
        lens: "work",
      });
      expect(scene.nodes.length).toBeLessThanOrEqual(EGO_MAX_NODES);
      const hasFocus = scene.nodes.some(
        (n) => n.node.id === "c4:c0" && n.isFocused,
      );
      expect(hasFocus).toBe(true);
      expect(scene.nodes.filter((n) => n.zone === "hop1")).toHaveLength(7);
      const ids = new Set(scene.nodes.map((n) => n.node.id));
      expect(scene.edges.every((e) => ids.has(e.from) && ids.has(e.to))).toBe(
        true,
      );
    }
  });

  it("never marks planned paths as verified git_proof without scoped Git proof", () => {
    const docs = [c4Doc([c4("a", ["src/a.ts"]), c4("b", ["src/b.ts"])])];
    const diffEdge = (ent: StreamEntity, comp: string) => {
      const e = buildRealityGraph({ entities: [ent], docs }).edgesById.get(
        `diff:${ent.code}--touches_component-->c4:${comp}`,
      );
      return [e?.tier, e?.provenance.source];
    };

    const planned = task(10, { hasDiff: true, paths: ["src/a.ts"] });
    expect(diffEdge(planned, "a")).toEqual(["declared", "postgres_state"]);

    const proven = task(11, {
      hasDiff: true,
      paths: ["src/a.ts"],
      history: [hist(1, "R1", true)],
    });
    expect(diffEdge(proven, "a")).toEqual(["verified", "git_proof"]);

    const partial = task(12, {
      hasDiff: true,
      paths: ["src/a.ts", "src/b.ts"],
      parts: [part("R1", ["src/a.ts"]), part("R2", ["src/b.ts"])],
      history: [hist(10, null, true)],
      reviewItem: rev("VRN-12", ["src/a.ts"]),
    });
    expect(diffEdge(partial, "a")).toEqual(["verified", "git_proof"]);
    expect(diffEdge(partial, "b")).toEqual(["declared", "postgres_state"]);

    const scoped = task(13, {
      hasDiff: true,
      paths: ["src/a.ts", "src/b.ts"],
      parts: [
        part("R1", ["src/a.ts"]),
        part("R2", ["src/b.ts"], { requestId: 20 }),
      ],
      history: [hist(10, "R1", true, "approve"), hist(20, "R2", false)],
      reviewItem: rev("VRN-13", ["src/b.ts"], 20),
    });
    expect(diffEdge(scoped, "a")).toEqual(["verified", "git_proof"]);
    expect(diffEdge(scoped, "b")).toEqual(["declared", "postgres_state"]);
  });

  it("applies historical ADR mediation consistently to completed-task checklists", () => {
    const docs = [
      adrDoc("ADR-0001", [], ["mail"]),
      specDoc("mail"),
      specDoc("orphan"),
    ];
    const specFile = {
      path: "openspec/changes/legacy/specs/mail/spec.md",
      body: "## ADDED",
    };
    const doneEnt = task(25, { state: "done", openspecFiles: [specFile] });
    const cl = (taskCode: string, cap: string) => ({
      x: { task: taskCode, capabilities: [cap], adrs: [], body: "" },
    });

    const noCl = buildRealityGraph({ entities: [doneEnt], docs });
    const withCl = buildRealityGraph({
      entities: [doneEnt],
      docs,
      checklists: cl("VRN-25", "mail"),
    });
    const unmed = (g: ReturnType<typeof buildRealityGraph>) =>
      g.adrMediation.findings.filter((f) => f.kind === "work_unmediated");
    expect(unmed(noCl)).toEqual([]);
    expect(unmed(withCl)).toEqual([]);
    const adrEdge = withCl.edgesById.get(
      "task:VRN-25--references_adr-->adr:ADR-0001",
    );
    expect(adrEdge?.tier).toBe("inferred");

    const active = buildRealityGraph({
      entities: [task(26, { state: "in_progress" })],
      docs,
      checklists: cl("VRN-26", "mail"),
    });
    expect(unmed(active).length).toBeGreaterThan(0);

    const orphan = buildRealityGraph({
      entities: [task(27, { state: "done" })],
      docs,
      checklists: cl("VRN-27", "orphan"),
    });
    expect(unmed(orphan).some((f) => f.to === "spec:orphan")).toBe(true);
  });

  it("preserves live C4 divergence over declared reverse dependency on Ego cross-edges", () => {
    const nodes = [c4("a"), c4("b"), c4("c")];
    for (const hasReverse of [true, false]) {
      const rels = [
        { from: "a", to: "b", label: "calls" },
        ...(hasReverse ? [{ from: "c", to: "b", label: "decl" }] : []),
      ];
      const g = buildRealityGraph({
        entities: [],
        docs: [c4Doc(nodes, rels)],
        reflexion: {
          ok: false,
          observed_edges: 1,
          convergences: [],
          divergences: [{ from: "b", to: "c", samples: ["src/b.ts:10"] }],
          absences: [],
          uninstrumented: [],
        },
      });
      expect(findBestEdgeBetween(g, "c4:c", "c4:b")?.kind).toBe(
        "c4_divergence",
      );
      const scene = selectEgoGraph(g, {
        anchorNodeId: "c4:a",
        openTrailNodeIds: ["c4:c", "c4:a"],
        lens: "work",
      });
      const cross = scene.edges.find(
        (e) => e.from === "c4:c" && e.to === "c4:b",
      );
      expect([cross?.tier, cross?.edge?.kind]).toEqual([
        "conflict",
        "c4_divergence",
      ]);
    }
  });

  it("counts archived tasks truncated by stratified column cap in hiddenArchiveCount", () => {
    const tasks = Array.from({ length: 9 }, (_, i) =>
      task(i + 1, { state: "done" }),
    );
    const g = buildRealityGraph({ entities: tasks, docs: [] });
    const ids = tasks.map((t) => `task:${t.code}`);
    for (const openCount of [9, 8]) {
      const scene = selectStratifiedGraph(g, {
        anchorNodeId: "task:VRN-1",
        openTrailNodeIds: ids.slice(0, openCount),
      });
      const shown = scene.nodes.filter(
        (n) => n.node.kind === "task" && n.node.isArchived,
      ).length;
      expect(shown).toBe(8);
      expect(scene.hiddenArchiveCount).toBe(1);
    }
  });

  it("enforces the global 3-conflict ceiling across all forward-horizon passes", () => {
    const root = task(1, {
      hasDiff: true,
      parts: [part("R1", [], { testGuardPassed: false })],
      unblocks: ["VRN-2", "VRN-3", "VRN-4", "VRN-5"],
    });
    const entities = [root, ...[2, 3, 4, 5].map((n) => task(n))];
    const claims = [1, 2, 3, 4].map((n) => claim(`C${n}`, "contradicted"));
    for (const n of [4, 2]) {
      const sub = claims.slice(0, n);
      const g = buildRealityGraph({ entities, docs: [], claims: sub });
      const { items } = horizon(g, { cap: 7 });
      expect(items.filter((i) => i.tier === "conflict")).toHaveLength(3);
      expect(items.filter((i) => i.node.kind === "task")).toHaveLength(3);
    }
    const g2 = buildRealityGraph({ entities: [root], docs: [], claims });
    const h2 = horizon(g2, { cap: 7 }).items;
    expect(h2.filter((i) => i.tier === "conflict")).toHaveLength(3);
    const adrs = [1, 2, 3, 4].map((n) => adrDoc(`ADR-000${n}`, ["a"]));
    const docs = [c4Doc([c4("a")]), ...adrs];
    const g3 = buildRealityGraph({ entities: [], docs });
    expect(horizon(g3, { anchorNodeId: "c4:a" }).items).toHaveLength(4);
  });

  it("keeps ADR-mediated specifications reachable when task title mentions the ADR", () => {
    const docs = [
      c4Doc([c4("a", ["src/"])]),
      adrDoc("ADR-0001", ["a"], ["mail"]),
      specDoc("mail"),
    ];
    const run = (entities: StreamEntity[], anchorNodeId = "task:VRN-1") =>
      horizon(buildRealityGraph({ entities, docs }), { anchorNodeId });

    const base = run([task(1, { title: "Plain", paths: ["src/a.ts"] })]);
    const mentioned = run([
      task(1, { title: "ADR-0001", paths: ["src/a.ts"] }),
    ]);
    const idsOf = (h: ReturnType<typeof horizon>) =>
      h.allItems.map((i) => i.node.id).sort();
    expect(idsOf(mentioned)).toEqual(idsOf(base));
    expect(idsOf(mentioned)).toContain("spec:mail");
    const adrItem = mentioned.allItems.find(
      (i) => i.node.id === "adr:ADR-0001",
    );
    expect(adrItem?.tier).toBe("declared");

    const hubPeers = Array.from({ length: 60 }, (_, i) =>
      task(i + 100, { paths: ["src/x.ts"] }),
    );
    const hub = run([
      task(1, { title: "ADR-0001", paths: ["src/a.ts"] }),
      ...hubPeers,
    ]);
    expect(idsOf(hub)).toContain("spec:mail");

    const onlyMention = run(
      [task(2, { title: "ADR-0001 only" })],
      "task:VRN-2",
    );
    const onlyAdr = onlyMention.allItems.find(
      (i) => i.node.id === "adr:ADR-0001",
    );
    expect(onlyAdr?.tier).toBe("inferred");
    expect(idsOf(onlyMention)).not.toContain("spec:mail");
  });

  it("includes signal layer in missingLayers until a claim or signal node is open", () => {
    const g = buildRealityGraph({
      entities: [task(1)],
      docs: [],
      claims: [claim("C1")],
    });
    const closed = horizon(g);
    expect(closed.missingLayers).toContain("signal");
    expect(closed.coveredLayers).not.toContain("signal");

    const opened = horizon(g, { openTrailNodeIds: ["claim:C1"] });
    expect(opened.coveredLayers).toContain("signal");
    expect(opened.missingLayers).not.toContain("signal");
  });
});

describe("RealityGraph deterministic randomized property tests", () => {
  it("never exceeds the Ego node ceiling and preserves focus and edge validity", () => {
    const rand = prng(0x5eed0001);
    for (let t = 0; t < 40; t += 1) {
      const n = 2 + Math.floor(rand() * 35);
      const rels: Array<{ from: string; to: string; label: string }> = [];
      for (let e = 0; e < Math.floor(rand() * n * 2); e += 1) {
        const a = Math.floor(rand() * n);
        const b = Math.floor(rand() * n);
        if (a !== b) rels.push({ from: `n${a}`, to: `n${b}`, label: "r" });
      }
      const nodes = Array.from({ length: n }, (_, i) => c4(`n${i}`));
      const g = buildC4RelationGraph(nodes, rels);
      const anchorNodeId = `c4:n${Math.floor(rand() * n)}`;
      const openTrailNodeIds = Array.from(
        { length: Math.floor(rand() * 32) },
        () => `c4:n${Math.floor(rand() * n)}`,
      );
      const lens = rand() < 0.5 ? "work" : "architecture";
      const scene = selectEgoGraph(g, { anchorNodeId, openTrailNodeIds, lens });
      const idSet = new Set(scene.nodes.map((x) => x.node.id));
      expect(scene.nodes.length).toBeLessThanOrEqual(EGO_MAX_NODES);
      expect(idSet.size).toBe(scene.nodes.length);
      expect(
        scene.nodes.some((x) => x.node.id === anchorNodeId && x.isFocused),
      ).toBe(true);
      expect(
        scene.edges.every((e) => idSet.has(e.from) && idSet.has(e.to)),
      ).toBe(true);
    }
  });

  it("keeps active neighbor degrees invariant under full-graph slices", () => {
    const rand = prng(0x5eed0002);
    for (let t = 0; t < 40; t += 1) {
      const cCount = 1 + Math.floor(rand() * 5);
      const comps = Array.from({ length: cCount }, (_, i) =>
        c4(`c${i}`, [`src/c${i}/`]),
      );
      const entities = Array.from(
        { length: 1 + Math.floor(rand() * 12) },
        (_, i) => {
          const paths = comps
            .filter(() => rand() < 0.45)
            .map((c) => `src/${c.id}/f${i}.ts`);
          return task(i + 1, { state: rand() < 0.5 ? "done" : "open", paths });
        },
      );
      const full = buildRealityGraph({ entities, docs: [c4Doc(comps)] });
      const expected = activeDegrees(full);
      const byKind = filterByKindLens(full, new Set(ALL_NODE_KINDS)).graph;
      const ws = computeWorkingSetProjection(full, [...full.nodesById.keys()], {
        hops: 0,
      });
      const byWs = filterGraphToWorkingSet(full, ws);
      expect(activeDegrees(byKind)).toEqual(expected);
      expect(activeDegrees(byWs)).toEqual(expected);
    }
  });

  it("never exceeds the 3-conflict ceiling in forward horizon across randomized inputs", () => {
    const rand = prng(0x5eed0003);
    const docs = [
      c4Doc([c4("a", ["src/a.ts"])]),
      adrDoc("ADR-0001", ["a"], ["mail"]),
      specDoc("mail"),
    ];
    for (let t = 0; t < 40; t += 1) {
      const unblocks = Array.from(
        { length: Math.floor(rand() * 8) },
        (_, i) => `VRN-${i + 2}`,
      );
      const failDiff = rand() < 0.7;
      const root = task(1, {
        hasDiff: failDiff,
        paths: rand() < 0.5 ? ["src/a.ts"] : [],
        parts: failDiff
          ? [part("R1", ["src/a.ts"], { testGuardPassed: false })]
          : [],
        unblocks,
      });
      const st = ["contradicted", "stale_conflict", "verified"] as const;
      const claims = Array.from({ length: Math.floor(rand() * 10) }, (_, i) =>
        claim(`CL-${i}`, st[rand() < 0.75 ? 0 : rand() < 0.5 ? 1 : 2]),
      );
      const peers = unblocks.map((_, i) => task(i + 2));
      const g = buildRealityGraph({ entities: [root, ...peers], docs, claims });
      const cap = 1 + Math.floor(rand() * 10);
      const lens = rand() < 0.5 ? "work" : "architecture";
      const { items } = horizon(g, { lens, cap });
      const lim = Math.min(3, cap);
      expect(items.length).toBeLessThanOrEqual(cap);
      const conflicts = items.filter((i) => i.tier === "conflict");
      expect(conflicts.length).toBeLessThanOrEqual(lim);
      for (const k of ["task", "claim", "signal"]) {
        const n = items.filter((i) => i.group === "work" && i.node.kind === k);
        expect(n.length).toBeLessThanOrEqual(lim);
      }
    }
  });

  it("never emits verified git_proof diff-component edges without Git proof", () => {
    const rand = prng(0x5eed0004);
    const comps = Array.from({ length: 6 }, (_, i) =>
      c4(`s${i}`, [`src/s${i}/`]),
    );
    const docs = [c4Doc(comps)];
    for (let t = 0; t < 40; t += 1) {
      const pCount = 1 + Math.floor(rand() * 4);
      const parts = Array.from({ length: pCount }, (_, p) =>
        part(`R${p + 1}`, [
          `src/s${Math.floor(rand() * comps.length)}/f${p}.ts`,
        ]),
      );
      const history = Array.from({ length: Math.floor(rand() * 4) }, (_, h) =>
        hist(h + 1, h === 0 ? null : `R${(h % pCount) + 1}`, false),
      );
      const ent = task(t + 1, {
        hasDiff: true,
        paths: Array.from(new Set(parts.flatMap((p) => p.paths))),
        parts,
        history,
      });
      const edges = [
        ...buildRealityGraph({ entities: [ent], docs }).edgesById.values(),
      ].filter(
        (e) => e.from === `diff:${ent.code}` && e.kind === "touches_component",
      );
      expect(edges.length).toBeGreaterThan(0);
      const allUnproven = edges.every(
        (e) => e.tier !== "verified" && e.provenance.source !== "git_proof",
      );
      expect(allUnproven).toBe(true);
    }
  });

  it("accounts for all archived tasks across visible stratified nodes and hiddenArchiveCount", () => {
    const rand = prng(0x5eed0005);
    for (let t = 0; t < 40; t += 1) {
      const count = 1 + Math.floor(rand() * 20);
      const entities = Array.from({ length: count }, (_, i) =>
        task(i + 1, {
          state: rand() < 0.6 ? "done" : "open",
          isPending: rand() < 0.25,
        }),
      );
      const g = buildRealityGraph({ entities, docs: [] });
      const tasks = [...g.nodesById.values()].filter(
        (n) => n.kind === "task" || n.kind === "signal",
      );
      const totalArchived = tasks.filter((n) => n.isArchived).length;
      const openTrailNodeIds = tasks
        .filter(() => rand() < 0.65)
        .map((n) => n.id);
      const scene = selectStratifiedGraph(g, {
        anchorNodeId: openTrailNodeIds[0] ?? tasks[0]?.id ?? null,
        openTrailNodeIds,
      });
      const shown = scene.nodes.filter(
        (n) =>
          (n.node.kind === "task" || n.node.kind === "signal") &&
          n.node.isArchived,
      ).length;
      expect(shown + scene.hiddenArchiveCount).toBe(totalArchived);
    }
  });
});
