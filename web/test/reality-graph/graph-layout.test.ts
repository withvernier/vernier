import { describe, expect, it } from "bun:test";
import type { ClaimView } from "@/api/generated/model";
import type { KnowledgeDoc } from "@/data/mock-desk";
import { buildGraphBezier } from "@/features/desk/graph-overlay";
import {
  buildRealityGraph,
  selectEgoGraph,
  selectStratifiedGraph,
} from "@/lib/reality-graph";

import type { StreamEntity } from "@/lib/stream-items";
import { BASE_DOCS, makeClaim, makeEntity } from "./fixtures";

describe("Wave 2-A Reality Graph Entry-Point Invariant & Topology", () => {
  it("projects isFocused and trailNumber onto task: when anchored on plan:, prioritizes openSet in all 5 column caps, and upgrades synthetic spine edges", () => {
    // 14 C4 components (>12 cap), 12 specs (>10 cap), 10 active tasks (>8 cap), 10 danger claims (>7 cap)
    const manyC4 = Array.from({ length: 14 }, (_, i) => ({
      id: `comp-${String(i).padStart(2, "0")}`,
      label: `Component ${i}`,
      tech: `pkg/c${i}`,
      layer: "core" as const,
      container: "server",
      codePaths: [`pkg/c${i}`],
      capabilities: [`cap-${String(i % 12).padStart(2, "0")}`],
    }));
    const manySpecs: KnowledgeDoc[] = Array.from({ length: 12 }, (_, i) => ({
      id: `spec-${i}`,
      category: "spec",
      code: `openspec/specs/cap-${String(i).padStart(2, "0")}/spec.md`,
      title: `Cap ${i}`,
      status: "live",
      updated: "2026-12-15",
      summary: `Cap ${i}`,
    }));
    const adrDoc: KnowledgeDoc = {
      id: "adr-0016",
      category: "adr",
      code: "ADR-0016",
      title: "Architecture Invariant",
      status: "accepted",
      updated: "2026-12-15",
      summary: "ADR-0016",
      affectsC4: ["comp-13"],
      capabilities: ["cap-11"],
    };
    const docs: KnowledgeDoc[] = [
      {
        id: "live-c4",
        category: "c4",
        code: "C4 · Live Architecture",
        title: "System",
        status: "live",
        updated: "2026-12-15",
        summary: "C4",
        c4Nodes: manyC4,
        relations: [],
      },
      ...manySpecs,
      adrDoc,
    ];

    const entities: StreamEntity[] = Array.from({ length: 10 }, (_, i) =>
      makeEntity({
        code: `VRN-${300 + i}`,
        number: 300 + i,
        isPending: i < 8,
        hasDiff: i === 9,
        paths: [`pkg/c${i}/main.go`],
        parts:
          i === 9
            ? [
                {
                  key: "p1",
                  text: "Plan part",
                  state: "open",
                  paths: ["pkg/c13/file.go"],
                  requiredChecks: [],
                },
              ]
            : [],
        openspecFiles:
          i === 9
            ? [
                {
                  path: "openspec/changes/demo/proposal.md",
                  body: "---\nadrs: [ADR-0016]\n---\n",
                },
              ]
            : [],
      }),
    );

    const manyDangerClaims: ClaimView[] = Array.from({ length: 9 }, (_, i) =>
      makeClaim({
        id: `danger-${i}`,
        statement: `Conflict ${i}`,
        claim_state: "contradicted",
        scope: { task_ids: [`VRN-${300 + i}`] },
      }),
    );

    const graph = buildRealityGraph({ entities, docs, claims: manyDangerClaims });

    // Open trail includes nodes that would otherwise be sliced off by caps:
    // c4:comp-13 (14th C4), spec:cap-11 (12th spec), adr:ADR-0016, plan:VRN-309 (10th task), diff:VRN-309 (non-danger vs 9 danger claims)
    const scene = selectStratifiedGraph(graph, {
      anchorNodeId: "plan:VRN-309",
      openTrailNodeIds: ["c4:comp-13", "spec:cap-11", "adr:ADR-0016", "plan:VRN-309", "diff:VRN-309"],
    });

    // 5-column stratified scene defaults to W = 1320 so inter-column gutter >= 80px
    expect(scene.columns).toHaveLength(5);
    expect(scene.width).toBe(1320);
    for (let i = 0; i < scene.columns.length - 1; i++) {
      const gutter = scene.columns[i + 1].x - scene.columns[i].x - 186;
      expect(gutter).toBeGreaterThanOrEqual(80);
    }

    // All open nodes survive column caps
    const nodeById = new Map(scene.nodes.map((n) => [n.node.id, n]));
    expect(nodeById.has("c4:comp-13")).toBe(true);
    expect(nodeById.has("spec:cap-11")).toBe(true);
    expect(nodeById.has("adr:ADR-0016")).toBe(true);
    expect(nodeById.has("task:VRN-309")).toBe(true);
    expect(nodeById.has("diff:VRN-309")).toBe(true);

    // Projected anchor plan:VRN-309 marks task:VRN-309 as focused and carries its trailNumber (4)
    const focusedTask = nodeById.get("task:VRN-309");
    expect(focusedTask?.isFocused).toBe(true);
    expect(focusedTask?.trailNumber).toBe(4);

    // Spine edge between adr:ADR-0016 and task:VRN-309 MUST resolve the real plan:VRN-309 --references_adr--> adr:ADR-0016 edge (NOT synthetic "открыт далее на столе")
    const adrTaskSpine = scene.edges.find(
      (e) =>
        e.isSpine &&
        ((e.from === "adr:ADR-0016" && e.to === "task:VRN-309") ||
          (e.from === "task:VRN-309" && e.to === "adr:ADR-0016")),
    );
    expect(adrTaskSpine).toBeDefined();
    expect(adrTaskSpine?.edge?.kind).toBe("references_adr");
    expect(adrTaskSpine?.forwardLabel).not.toBe("открыт далее на столе");
  });

  it("preserves direct structural edges between focusNode and non-adjacent trailNodes in selectEgoGraph", () => {
    const task = makeEntity({
      code: "VRN-280",
      number: 280,
      isPending: true,
      paths: ["web/src/app.tsx"],
    });
    const graph = buildRealityGraph({ entities: [task], docs: BASE_DOCS });

    // Trail is [c4:mail-ui, adr:ADR-0004, task:VRN-280] with focus on task:VRN-280.
    // c4:mail-ui is non-adjacent to task:VRN-280 in the trail, yet task:VRN-280 directly touches c4:mail-ui.
    const ego = selectEgoGraph(graph, {
      anchorNodeId: "task:VRN-280",
      openTrailNodeIds: ["c4:mail-ui", "adr:ADR-0004", "task:VRN-280"],
      lens: "work",
    });

    const directFocusToTrail = ego.edges.find(
      (e) =>
        (e.from === "task:VRN-280" && e.to === "c4:mail-ui") ||
        (e.from === "c4:mail-ui" && e.to === "task:VRN-280"),
    );
    expect(directFocusToTrail).toBeDefined();
    expect(directFocusToTrail?.edge?.kind).toBe("touches_component");

    // Adjacent spine edge (adr:ADR-0004 -> task:VRN-280) should NOT be duplicated
    const adrTaskEdges = ego.edges.filter(
      (e) =>
        (e.from === "adr:ADR-0004" && e.to === "task:VRN-280") ||
        (e.from === "task:VRN-280" && e.to === "adr:ADR-0004"),
    );
    expect(adrTaskEdges).toHaveLength(1);
  });

  it("anchors cross-column Beziers to card outer edges and keeps same-column arcs clear of neighboring columns", () => {
    // Cross-column: col 0 (x=128) -> col 1 (x=394)
    const cross = buildGraphBezier(128, 200, 394, 300, {
      colIdx: 0,
      colCount: 5,
      sceneWidth: 1320,
    });
    // Starts at 128 + 93 = 221.0 and ends at 394 - 93 = 301.0
    expect(cross.d.startsWith("M 221.0 200.0")).toBe(true);
    expect(cross.d.endsWith("301.0 300.0")).toBe(true);
    expect(cross.midX).toBe(261);

    // Same-column left outer (col 0, x=128): bows outward left (< 35, never entering col 1)
    const leftArc = buildGraphBezier(128, 150, 128, 350, {
      colIdx: 0,
      colCount: 5,
      sceneWidth: 1320,
    });
    expect(leftArc.d.startsWith("M 35.0 150.0")).toBe(true);
    expect(leftArc.midX).toBeLessThan(35);
    expect(leftArc.midX).toBeGreaterThan(0);

    // Same-column inner (col 1, x=394; next col card starts at 660 - 93 = 567): bows tightly in gutter (< 567)
    const innerArc = buildGraphBezier(394, 150, 394, 450, {
      colIdx: 1,
      colCount: 5,
      sceneWidth: 1320,
    });
    expect(innerArc.d.startsWith("M 487.0 150.0")).toBe(true);
    expect(innerArc.midX).toBeGreaterThan(487);
    expect(innerArc.midX).toBeLessThan(567);

    // Same-column right outer (col 4, x=1192): bows outward right (> 1285, inside 1320)
    const rightArc = buildGraphBezier(1192, 150, 1192, 350, {
      colIdx: 4,
      colCount: 5,
      sceneWidth: 1320,
    });
    expect(rightArc.d.startsWith("M 1285.0 150.0")).toBe(true);
    expect(rightArc.midX).toBeGreaterThan(1285);
    expect(rightArc.midX).toBeLessThan(1320);
  });
});
