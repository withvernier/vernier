import { describe, expect, it } from "bun:test";
import type { KnowledgeDoc } from "@/data/mock-desk-types";

import {
  buildRealityGraph,
  selectEgoGraph,
  selectForwardHorizon,
  selectStratifiedGraph,
} from "@/lib/reality-graph";
import { BASE_DOCS, makeEntity } from "./graph-test-fixtures";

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
    expect(stratified.columns.length).toBeGreaterThanOrEqual(4);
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
    // Construct dense 16 ADRs x 4 C4 components (64 C4<->ADR edges!) + ADR->OpenSpec + plan->OpenSpec/ADR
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
          body: "---\nadrs: [ADR-0016]\n---\n",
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

    // All 16 ADRs must be visible (not sliced to 13!)
    const adrNodes = stratified.nodes.filter((n) => n.node.kind === "adr");
    expect(adrNodes).toHaveLength(16);

    // ADR -> OpenSpec band MUST have idle-visible edges (not starved by C4<->ADR!)
    const adrToSpecIdle = stratified.edges.filter(
      (e) =>
        e.idleVisible !== false &&
        ((e.from.startsWith("adr:") && e.to.startsWith("spec:")) ||
          (e.to.startsWith("adr:") && e.from.startsWith("spec:"))),
    );
    expect(adrToSpecIdle.length).toBeGreaterThan(0);

    // Projected plan:VRN-280 -> spec:mail and plan:VRN-280 -> adr:ADR-0016 MUST appear on task:VRN-280!
    const taskToSpec = stratified.edges.find(
      (e) =>
        (e.from === "task:VRN-280" && e.to === "spec:mail") ||
        (e.to === "task:VRN-280" && e.from === "spec:mail"),
    );
    expect(taskToSpec).toBeDefined();
    expect(taskToSpec?.idleVisible).toBe(true);

    const taskToAdr16 = stratified.edges.find(
      (e) =>
        (e.from === "task:VRN-280" && e.to === "adr:ADR-0016") ||
        (e.to === "task:VRN-280" && e.from === "adr:ADR-0016"),
    );
    expect(taskToAdr16).toBeDefined();
    expect(taskToAdr16?.idleVisible).toBe(true);

    // Bridge E in selectForwardHorizon surfaces spec:mail and adr:ADR-0016 from task:VRN-280 via plan!
    const horizon = selectForwardHorizon(graph, {
      anchorNodeId: "task:VRN-280",
      openTrailNodeIds: ["task:VRN-280"],
      lens: "work",
    });
    expect(horizon.allItems.some((i) => i.node.id === "spec:mail")).toBe(true);
    expect(horizon.allItems.some((i) => i.node.id === "adr:ADR-0016")).toBe(true);
  });
});
