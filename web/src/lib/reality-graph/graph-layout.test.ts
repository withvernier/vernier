import { describe, expect, it } from "bun:test";
import type { KnowledgeDoc } from "@/data/mock-desk-types";

import {
  buildRealityGraph,
  extractAffectedPlanContext,
  selectEgoGraph,
  selectForwardHorizon,
  selectStratifiedGraph,
} from "@/lib/reality-graph";
import { STRATIFIED_ROW_STEP } from "@/lib/reality-graph/stratified-layout";
import { buildGraphBezier, computeParallelEdgeOffsets } from "@/features/desk/graph-geometry";
import { BASE_DOCS, makeEntity } from "../../../test/helpers/graph-test-fixtures";

describe("RealityGraph (ADR-0014 & ADR-0015)", () => {
  it("keeps Ego Graph 1-hop synced 1-to-1 with selectForwardHorizon and renders Stratified Map cleanly", () => {
    const task = makeEntity({
      code: "VRN-280",
      number: 280,
      isPending: true,
      hasDiff: true,
      paths: ["web/src/app.tsx"],
    });
    const graph = buildRealityGraph({ entities: [task], docs: BASE_DOCS });

    const horizon = selectForwardHorizon(graph, {
      anchorNodeId: "task:VRN-280",
      openTrailNodeIds: ["task:VRN-280"],
      lens: "work",
      cap: 7,
    });
    const ego = selectEgoGraph(graph, {
      anchorNodeId: "task:VRN-280",
      openTrailNodeIds: ["task:VRN-280"],
      lens: "work",
    });

    const egoHop1Ids = ego.nodes.filter((n) => n.zone === "hop1").map((n) => n.node.id);
    expect(egoHop1Ids).toEqual(horizon.items.map((i) => i.node.id));
    expect(ego.nodes.length).toBeLessThanOrEqual(20);

    const stratified = selectStratifiedGraph(graph, {
      anchorNodeId: "task:VRN-280",
      openTrailNodeIds: ["task:VRN-280"],
    });
    expect(stratified.columns.map((c) => c.label)).toEqual([
      "OpenSpec",
      "ADR",
      "C4 Компоненты",
      "Активные задачи",
      "Дифф и ≠",
    ]);
    expect(stratified.nodes.some((n) => n.node.id === "c4:desk")).toBe(true);
  });

  it("picks highest-TIER_RANK edge on Lit Spine in Ego and Stratified layouts", () => {
    const graph = buildRealityGraph({
      entities: [],
      docs: BASE_DOCS,
      reflexion: {
        ok: false,
        observed_edges: 1,
        convergences: [],
        divergences: [
          {
            from: "desk",
            to: "mail-ui",
            samples: ["internal/desk/bad.go:42"],
          },
        ],
        absences: [{ from: "mail-ui", to: "desk", label: "HTTP JSON" }],
        uninstrumented: [],
      },
    });

    // Both mail-ui -> desk (declared/runtime) and desk -> mail-ui (conflict/divergence) exist between the pair
    const ego = selectEgoGraph(graph, {
      anchorNodeId: "c4:desk",
      openTrailNodeIds: ["c4:mail-ui", "c4:desk"],
      lens: "architecture",
    });
    const egoSpine = ego.edges.find((e) => e.isSpine);
    expect(egoSpine?.tier).toBe("conflict");
    expect(egoSpine?.edge?.kind).toBe("c4_divergence");

    const stratified = selectStratifiedGraph(graph, {
      anchorNodeId: "c4:desk",
      openTrailNodeIds: ["c4:mail-ui", "c4:desk"],
    });
    const stratSpine = stratified.edges.find((e) => e.isSpine);
    expect(stratSpine?.tier).toBe("conflict");
    expect(stratSpine?.edge?.kind).toBe("c4_divergence");
  });

  it("preserves ADR->OpenSpec and projected plan->task edges in Stratified Layer Map with 16+ ADRs", () => {
    // Construct dense 16 ADRs x 3 C4 components + ADR->OpenSpec + plan->ADR (mediating spec:mail)
    const denseADRs: KnowledgeDoc[] = Array.from({ length: 16 }, (_, idx) => {
      const code = `ADR-${String(idx + 1).padStart(4, "0")}`;
      return {
        id: code,
        category: "adr",
        code,
        title: `Решение ${code}`,
        status: idx < 8 ? "accepted" : "proposed",
        updated: "2026-12-15",
        summary: `Summary for ${code}`,
        affectsC4: ["mail-ui", "desk", "model"],
        capabilities: idx % 2 === 0 ? ["mail"] : ["work-review"],
        sections: [{ heading: "Контекст", body: "Context" }],
      };
    });
    const docsWith16ADRs: KnowledgeDoc[] = [
      BASE_DOCS[0],
      ...denseADRs,
      {
        id: "spec-mail",
        category: "spec",
        code: "openspec/specs/mail/spec.md",
        title: "mail",
        status: "live",
        updated: "2026-12-15",
        summary: "Mail spec",
        sections: [{ heading: "Purpose", body: "Mail" }],
      },
      {
        id: "spec-work-review",
        category: "spec",
        code: "openspec/specs/work-review/spec.md",
        title: "work-review",
        status: "live",
        updated: "2026-12-15",
        summary: "Work review spec",
        sections: [{ heading: "Purpose", body: "Work review" }],
      },
    ];
    const activeTask = makeEntity({
      code: "VRN-280",
      number: 280,
      isPending: true,
      hasDiff: false,
      openspecChange: "mail-cards",
      openspecFiles: [
        {
          path: "openspec/changes/mail-cards/specs/mail/spec.md",
          body: "## ADDED Requirements",
        },
        {
          path: "openspec/changes/mail-cards/proposal.md",
          body: "---\nadrs: [ADR-0015]\n---\n",
        },
      ],
    });

    const graph = buildRealityGraph({
      entities: [activeTask],
      docs: docsWith16ADRs,
    });

    const stratified = selectStratifiedGraph(graph, {
      anchorNodeId: "task:VRN-280",
      openTrailNodeIds: ["task:VRN-280"],
    });

    expect(stratified.columns.map((c) => c.label)).toEqual([
      "OpenSpec",
      "ADR",
      "C4 Компоненты",
      "Активные задачи",
    ]);

    // All 16 ADRs must be visible
    const adrNodes = stratified.nodes.filter((n) => n.node.kind === "adr");
    expect(adrNodes).toHaveLength(16);

    // ADR -> OpenSpec band MUST have idle-visible edges
    const adrToSpecIdle = stratified.edges.filter(
      (e) =>
        e.idleVisible !== false &&
        ((e.from.startsWith("adr:") && e.to.startsWith("spec:")) ||
          (e.to.startsWith("adr:") && e.from.startsWith("spec:"))),
    );
    expect(adrToSpecIdle.length).toBeGreaterThan(0);

    // Direct bypass task:VRN-280 -> spec:mail is suppressed when ADR-0015 mediates spec:mail
    const taskToSpec = stratified.edges.find(
      (e) =>
        (e.from === "task:VRN-280" && e.to === "spec:mail") ||
        (e.to === "task:VRN-280" && e.from === "spec:mail"),
    );
    expect(taskToSpec).toBeUndefined();

    // Projected plan:VRN-280 -> adr:ADR-0015 MUST appear on task:VRN-280 and stay idleVisible
    const taskToAdr15 = stratified.edges.find(
      (e) =>
        (e.from === "task:VRN-280" && e.to === "adr:ADR-0015") ||
        (e.to === "task:VRN-280" && e.from === "adr:ADR-0015"),
    );
    expect(taskToAdr15).toBeDefined();
    expect(taskToAdr15?.idleVisible).toBe(true);

    // Zero unmediated OpenSpec edges in the fully mediated graph
    expect(graph.adrMediation.unmediatedEdges).toBe(0);
    expect(graph.adrMediation.findings).toEqual([]);

    // selectForwardHorizon still surfaces spec:mail from task:VRN-280 via adr:ADR-0015!
    const horizon = selectForwardHorizon(graph, {
      anchorNodeId: "task:VRN-280",
      openTrailNodeIds: ["task:VRN-280"],
      lens: "work",
    });
    const specHit = horizon.allItems.find((i) => i.node.id === "spec:mail");
    expect(specHit).toBeDefined();
    expect(specHit?.viaNode?.id).toBe("adr:ADR-0015");
    expect(horizon.allItems.some((i) => i.node.id === "adr:ADR-0015")).toBe(true);
  });

  it("enforces zero bypass edges to OpenSpec when ADR-mediated and surfaces unmediated gaps as conflicts", () => {
    const mediatedTask = makeEntity({
      code: "VRN-564",
      number: 564,
      isPending: true,
      hasDiff: true,
      paths: ["web/src/app.tsx"],
      openspecFiles: [
        {
          path: "openspec/changes/adr-route/proposal.md",
          body: "---\nadrs: [ADR-0004]\n---\n",
        },
        {
          path: "openspec/changes/adr-route/specs/mail/spec.md",
          body: "## MODIFIED Requirements",
        },
      ],
      reviewItem: {
        id: "rev-564",
        code: "VRN-564",
        title: "Review",
        branch: "feat/vrn-564",
        rev: 1,
        level: "L2",
        risk: "low",
        state: "pending",
        paths: ["web/src/app.tsx"],
        body: "",
        evidence: [
          { scenario: "mail check", capability: "mail", required: true, status: "passed" },
        ],
        isLive: true,
      },
    });
    const cleanGraph = buildRealityGraph({
      entities: [mediatedTask],
      docs: BASE_DOCS,
      claims: [
        {
          id: "cl-mail",
          statement: "Mail invariant holds",
          claim_state: "verified",
          confidentiality: "public",
          created_at: "2026-12-18T00:00:00Z",
          evidence: [],
          integrity: "trusted",
          scope: { capabilities: ["mail"] },
          source_locator: {},
        },
      ],
    });

    const bypassEdges = [...cleanGraph.edgesById.values()].filter((e) => {
      const fromKind = cleanGraph.nodesById.get(e.from)?.kind;
      const toKind = cleanGraph.nodesById.get(e.to)?.kind;
      const touchesSpec = fromKind === "openspec" || toKind === "openspec";
      const touchesAdr = fromKind === "adr" || toKind === "adr";
      return touchesSpec && !touchesAdr;
    });
    expect(bypassEdges).toHaveLength(0);
    expect(cleanGraph.adrMediation).toEqual({
      specsTotal: 2,
      specsGoverned: 2,
      c4LinksTotal: 4,
      c4LinksMediated: 4,
      unmediatedEdges: 0,
      findings: [],
    });

    // Horizon still discovers spec:mail from task:VRN-564 via ADR
    const horizon = selectForwardHorizon(cleanGraph, {
      anchorNodeId: "task:VRN-564",
      openTrailNodeIds: ["task:VRN-564"],
      lens: "work",
    });
    expect(horizon.allItems.some((i) => i.node.id === "spec:mail")).toBe(true);
    const affected = extractAffectedPlanContext(mediatedTask, cleanGraph);
    expect(affected.specs.map((s) => s.slug)).toContain("mail");
    expect(affected.adrs.map((a) => a.code)).toContain("ADR-0004");

    // Now test honest gap reporting: C4 capability + orphan spec + task modifying spec with NO governing ADR
    const gapDocs: KnowledgeDoc[] = [
      {
        ...BASE_DOCS[0],
        c4Nodes: [
          ...(BASE_DOCS[0].c4Nodes ?? []),
          {
            id: "skill-catalog",
            label: "Skill Catalog",
            tech: "internal/skills",
            layer: "core",
            container: "server",
            codePaths: ["internal/skills"],
            capabilities: ["spec-governance"],
          },
        ],
      },
      ...BASE_DOCS.slice(1),
      {
        id: "spec-governance",
        category: "spec",
        code: "openspec/specs/spec-governance/spec.md",
        title: "Spec Governance",
        status: "live",
        updated: "2026-12-18",
        summary: "Orphan spec without governing ADR",
      },
    ];
    const unmediatedTask = makeEntity({
      code: "VRN-565",
      number: 565,
      isPending: true,
      openspecFiles: [
        {
          path: "openspec/changes/no-adr/specs/spec-governance/spec.md",
          body: "## ADDED Requirements",
        },
      ],
    });
    const gapGraph = buildRealityGraph({
      entities: [unmediatedTask],
      docs: gapDocs,
    });

    const c4Bypass = gapGraph.edgesById.get(
      "c4:skill-catalog--implements_capability-->spec:spec-governance",
    );
    expect(c4Bypass).toBeDefined();
    expect(c4Bypass?.tier).toBe("conflict");
    expect(c4Bypass?.unmediatedAdrBypass).toBe(true);
    expect(c4Bypass?.forwardLabel).toContain("Обход ADR");

    expect(gapGraph.nodesById.has("plan:VRN-565")).toBe(false);
    const taskBypass = gapGraph.edgesById.get(
      "task:VRN-565--modifies_capability-->spec:spec-governance",
    );
    expect(taskBypass).toBeDefined();
    expect(taskBypass?.tier).toBe("conflict");
    expect(taskBypass?.unmediatedAdrBypass).toBe(true);

    expect(gapGraph.adrMediation.unmediatedEdges).toBe(2);
    expect(gapGraph.adrMediation.specsTotal).toBe(3);
    expect(gapGraph.adrMediation.specsGoverned).toBe(2);
    expect(gapGraph.adrMediation.findings).toEqual([
      {
        from: "c4:skill-catalog",
        to: "spec:spec-governance",
        kind: "c4_unmediated",
      },
      {
        from: "task:VRN-565",
        to: "spec:spec-governance",
        kind: "work_unmediated",
      },
      {
        from: "spec:spec-governance",
        to: "spec:spec-governance",
        kind: "spec_orphan",
      },
    ]);
  });

  it("enforces 76px vertical row step in dense stratified columns and separates parallel edges cleanly", () => {
    expect(STRATIFIED_ROW_STEP).toBe(76);
    const denseADRs: KnowledgeDoc[] = Array.from({ length: 16 }, (_, idx) => {
      const code = `ADR-${String(idx + 1).padStart(4, "0")}`;
      return {
        id: code,
        category: "adr",
        code,
        title: `Decision ${code}`,
        status: "accepted",
        updated: "2026-12-21",
        summary: `Summary for ${code}`,
        affectsC4: ["mail-ui"],
        capabilities: ["mail"],
      };
    });
    const graph = buildRealityGraph({
      entities: [],
      docs: [BASE_DOCS[0], ...denseADRs, BASE_DOCS[2]],
    });
    const scene = selectStratifiedGraph(graph, {
      anchorNodeId: null,
      openTrailNodeIds: [],
      height: 620,
    });
    expect(scene.height).toBe(130 + 15 * 76);

    const adrYs = scene.nodes
      .filter((n) => n.node.kind === "adr")
      .map((n) => n.y)
      .sort((a, b) => a - b);
    expect(adrYs).toHaveLength(16);
    for (let i = 1; i < adrYs.length; i++) {
      expect(adrYs[i] - adrYs[i - 1]).toBeGreaterThanOrEqual(76);
    }

    const offsets = computeParallelEdgeOffsets([
      {
        id: "e1",
        from: "a",
        to: "b",
        forwardLabel: "calls",
        reverseLabel: "called by",
        tier: "declared",
      },
      {
        id: "e2",
        from: "b",
        to: "a",
        forwardLabel: "replies",
        reverseLabel: "replied by",
        tier: "verified",
      },
    ]);
    expect(offsets.get("e1")).not.toBe(0);
    expect(offsets.get("e2")).not.toBe(0);
    expect(offsets.get("e1")).toBe(-(offsets.get("e2") ?? 0));

    const bez1 = buildGraphBezier(128, 200, 394, 200, { curveOffset: offsets.get("e1") });
    const bez2 = buildGraphBezier(394, 200, 128, 200, { curveOffset: offsets.get("e2") });
    expect(bez1.midY).not.toBe(bez2.midY);
  });
});
