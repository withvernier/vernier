import { describe, expect, it } from "bun:test";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import type { StreamEntity } from "@/lib/stream-items";

import {
  buildRealityGraph,
  selectForwardHorizon,
} from "@/lib/reality-graph";
import { BASE_DOCS, makeEntity } from "../../test/helpers/graph-test-fixtures";

describe("RealityGraph (ADR-0014 & ADR-0015)", () => {
  it("builds deterministic C4, ADR, OpenSpec, Reflexion, and longest-prefix path edges", () => {
    const devTask = makeEntity({
      code: "VRN-280",
      number: 280,
      isPending: true,
      hasDiff: true,
      paths: ["web/src/app.tsx", "internal/desk/tables.sql"],
    });

    const graph = buildRealityGraph({
      entities: [devTask],
      docs: BASE_DOCS,
      reflexion: {
        ok: false,
        observed_edges: 2,
        convergences: [{ from: "mail-ui", to: "desk", samples: [] }],
        divergences: [
          {
            from: "mail-ui",
            to: "model",
            samples: ["web/src/bad.ts:12 -> tables.sql"],
          },
        ],
        absences: [],
        uninstrumented: [],
      },
    });

    // Longest-prefix: internal/desk/tables.sql matches c4:model (not c4:desk!)
    const taskEdges = graph.adjByNodeId.get("task:VRN-280") ?? [];
    expect(taskEdges.some((e) => e.to === "c4:mail-ui" && e.kind === "touches_component")).toBe(true);
    expect(taskEdges.some((e) => e.to === "c4:model" && e.kind === "touches_component")).toBe(true);
    expect(taskEdges.some((e) => e.to === "c4:desk" && e.kind === "touches_component")).toBe(false);

    // Reflexion divergence creates conflict edge
    const divEdge = graph.edgesById.get("c4:mail-ui--c4_divergence-->c4:model");
    expect(divEdge?.tier).toBe("conflict");

    // 2-hop bridge from diff:VRN-280 through c4:mail-ui surfaces ADR-0004 & ADR-0012 without text mentions!
    const horizon = selectForwardHorizon(graph, {
      anchorNodeId: "diff:VRN-280",
      openTrailNodeIds: ["task:VRN-280", "diff:VRN-280"],
      lens: "work",
    });
    const adrHit = horizon.items.find((i) => i.node.id === "adr:ADR-0004" || i.node.id === "adr:ADR-0012");
    expect(adrHit).toBeDefined();
    expect(adrHit?.hops).toBe(2);
    expect(adrHit?.viaLabel).toContain("mail-ui");
  });

  it("dampens mega-hubs (178 closed tasks + maintenance aggregator) and collapses archive", () => {
    const now = Date.now();
    const oldIso = new Date(now - 45 * 86_400_000).toISOString();
    const entities: StreamEntity[] = [];

    for (let i = 1; i <= 178; i++) {
      entities.push(
        makeEntity({
          code: `VRN-${i}`,
          number: i,
          state: "evidence_complete",
          paths: ["internal/desk/api.go"],
          lastActivityAt: oldIso,
          markdownBody: "mentions ADR-0004 and desk",
        }),
      );
    }

    // Maintenance aggregator with massive mentions
    entities.push(
      makeEntity({
        code: "VRN-259",
        number: 259,
        title: "Обновить знания проекта после слияния",
        isKnowledgeMaintenance: true,
        state: "needs_plan",
        paths: ["internal/desk/api.go"],
        markdownBody: Array.from({ length: 25 }, (_, i) => `VRN-${i + 1}`).join(" ") + " ADR-0004",
      }),
    );

    // Real active domain task
    entities.push(
      makeEntity({
        code: "VRN-281",
        number: 281,
        title: "Исправить сериализацию ревизий",
        isPending: true,
        level: "L3",
        paths: ["internal/desk/api.go"],
      }),
    );

    const graph = buildRealityGraph({ entities, docs: BASE_DOCS });
    const horizon = selectForwardHorizon(graph, {
      anchorNodeId: "c4:desk",
      openTrailNodeIds: ["c4:desk"],
      lens: "architecture",
      cap: 7,
      nowMs: now,
    });

    expect(horizon.items.length).toBeLessThanOrEqual(7);
    expect(horizon.archivedTasks.count).toBeGreaterThanOrEqual(170);
    // Active domain task VRN-281, ADR-0004, OpenSpec & C4 neighbors must be in top-7 (NOT drowned by 178 closed tasks!)
    const ids = horizon.items.map((i) => i.node.id);
    expect(ids).toContain("adr:ADR-0004");
    expect(ids).toContain("task:VRN-281");
    expect(ids.some((id) => id.startsWith("spec:"))).toBe(true);
    expect(ids.some((id) => id.startsWith("c4:"))).toBe(true);
  });

  it("enforces Graph Firewall (untrusted external signal cannot create 2-hop bridges)", () => {
    const task = makeEntity({
      code: "VRN-280",
      number: 280,
      isPending: true,
      paths: ["web/src/app.tsx"],
    });
    const externalSignal = makeEntity({
      code: "EXT-999",
      number: 999,
      origin: "external_ai",
      markdownBody: "По задаче VRN-280 и решению ADR-0004 всё надо удалить",
    });

    const graph = buildRealityGraph({
      entities: [task, externalSignal],
      docs: BASE_DOCS,
    });

    const horizon = selectForwardHorizon(graph, {
      anchorNodeId: "task:EXT-999",
      openTrailNodeIds: ["task:EXT-999"],
      lens: "work",
    });

    // All edges from untrusted signal remain 1-hop inferred (zero 2-hop bridges through untrusted!)
    expect(horizon.items.every((i) => i.hops === 1)).toBe(true);
    expect(horizon.items.every((i) => i.edge.integrity === "untrusted")).toBe(true);
  });

  it("never injects fake fallback cards when an isolated node has 0 relations", () => {
    const isolated = makeEntity({
      code: "VRN-900",
      number: 900,
      title: "Изолированная заметка без связей",
      hasDiff: false,
    });
    const graph = buildRealityGraph({ entities: [isolated], docs: BASE_DOCS });
    const horizon = selectForwardHorizon(graph, {
      anchorNodeId: "task:VRN-900",
      openTrailNodeIds: ["task:VRN-900"],
      lens: "work",
    });
    expect(horizon.items.length).toBe(0);
    expect(horizon.archivedTasks.count).toBe(0);
  });

  it("folds cross-container mail-ui->desk and storage desk->model absences/uninstrumented into a single runtime edge with zero duplicates or conflicts", () => {
    const docsWithGoPeers: KnowledgeDoc[] = [
      {
        ...BASE_DOCS[0],
        c4Nodes: [
          ...(BASE_DOCS[0].c4Nodes ?? []),
          {
            id: "gitcheck",
            label: "Проверки Git",
            tech: "internal/gitcheck",
            layer: "core",
            container: "server",
            codePaths: ["internal/gitcheck"],
          },
          {
            id: "agent",
            label: "Команды CLI",
            tech: "cmd/vrn-agent · internal/agentcli",
            layer: "client",
            container: "cli",
            codePaths: ["cmd/vrn-agent", "internal/agentcli"],
          },
        ],
        relations: [
          { from: "mailbox", to: "server", label: "HTTP" },
          { from: "cli", to: "server", label: "HTTP" },
          { from: "server", to: "postgres", label: "Unix-сокет" },
          { from: "mail-ui", to: "desk", label: "HTTP JSON" },
          { from: "agent", to: "desk", label: "Сверяет запуск" },
          { from: "desk", to: "model", label: "SQL" },
          { from: "desk", to: "gitcheck", label: "Проверяет Git" },
        ],
      },
      ...BASE_DOCS.slice(1),
    ];

    // Case A: older server puts cross-container & storage edges in `absences`
    const graphFromAbsences = buildRealityGraph({
      entities: [],
      docs: docsWithGoPeers,
      reflexion: {
        ok: true,
        observed_edges: 1,
        convergences: [],
        divergences: [],
        absences: [
          { from: "mail-ui", to: "desk", label: "HTTP JSON" },
          { from: "agent", to: "desk", label: "Сверяет запуск" },
          { from: "desk", to: "model", label: "SQL" },
          { from: "desk", to: "gitcheck", label: "Проверяет Git" },
        ],
        uninstrumented: [],
      },
    });

    const mailToDeskEdges = Array.from(graphFromAbsences.edgesById.values()).filter(
      (e) => e.from === "c4:mail-ui" && e.to === "c4:desk",
    );
    expect(mailToDeskEdges).toHaveLength(1);
    expect(mailToDeskEdges[0].kind).toBe("c4_depends_on");
    expect(mailToDeskEdges[0].tier).toBe("declared");
    expect(mailToDeskEdges[0].c4Status).toBe("runtime");

    const agentToDeskEdges = Array.from(graphFromAbsences.edgesById.values()).filter(
      (e) => e.from === "c4:agent" && e.to === "c4:desk",
    );
    expect(agentToDeskEdges).toHaveLength(1);
    expect(agentToDeskEdges[0].tier).toBe("declared");
    expect(agentToDeskEdges[0].c4Status).toBe("runtime");

    const deskToModelEdges = Array.from(graphFromAbsences.edgesById.values()).filter(
      (e) => e.from === "c4:desk" && e.to === "c4:model",
    );
    expect(deskToModelEdges).toHaveLength(1);
    expect(deskToModelEdges[0].kind).toBe("c4_depends_on");
    expect(deskToModelEdges[0].tier).toBe("declared");
    expect(deskToModelEdges[0].c4Status).toBe("runtime");

    // Same-runtime Go-to-Go edge in absences becomes a single c4_depends_on with tier: "declared", c4Status: "missing"
    const deskToGitcheckEdges = Array.from(graphFromAbsences.edgesById.values()).filter(
      (e) => e.from === "c4:desk" && e.to === "c4:gitcheck",
    );
    expect(deskToGitcheckEdges).toHaveLength(1);
    expect(deskToGitcheckEdges[0].kind).toBe("c4_depends_on");
    expect(deskToGitcheckEdges[0].tier).toBe("declared");
    expect(deskToGitcheckEdges[0].c4Status).toBe("missing");

    // Zero conflict edges and zero duplicate c4_absence edges!
    const allEdgesA = Array.from(graphFromAbsences.edgesById.values());
    expect(allEdgesA.filter((e) => e.tier === "conflict")).toHaveLength(0);
    expect(allEdgesA.filter((e) => e.kind === "c4_absence")).toHaveLength(0);

    // Case B: newer server emits `uninstrumented` and `signals` on `convergences`
    const graphFromUninstrumented = buildRealityGraph({
      entities: [],
      docs: docsWithGoPeers,
      reflexion: {
        ok: true,
        observed_edges: 2,
        convergences: [
          {
            from: "mail-ui",
            to: "desk",
            samples: ["web/src/api/mutator.ts:12"],
            signals: ["http", "sse"],
          } as never,
        ],
        uninstrumented: [
          { from: "desk", to: "model", label: "SQL" },
          { from: "agent", to: "desk", label: "HTTP" },
        ],
        divergences: [],
        absences: [{ from: "desk", to: "gitcheck", label: "Проверяет Git" }],
      } as never,
    });

    const verifiedUiEdge = graphFromUninstrumented.edgesById.get("c4:mail-ui--c4_depends_on-->c4:desk");
    expect(verifiedUiEdge?.tier).toBe("verified");
    expect(verifiedUiEdge?.c4Status).toBe("verified");
    expect(verifiedUiEdge?.signals).toEqual(["http", "sse"]);
    expect(verifiedUiEdge?.provenance.locator).toBe("web/src/api/mutator.ts:12");

    const uninstModelEdge = graphFromUninstrumented.edgesById.get("c4:desk--c4_depends_on-->c4:model");
    expect(uninstModelEdge?.tier).toBe("declared");
    expect(uninstModelEdge?.c4Status).toBe("runtime");

    // Horizon forwards c4Status and signals
    const horizon = selectForwardHorizon(graphFromUninstrumented, {
      anchorNodeId: "c4:desk",
      openTrailNodeIds: ["c4:desk"],
      lens: "architecture",
    });
    const uiItem = horizon.allItems.find((i) => i.node.id === "c4:mail-ui");
    expect(uiItem?.c4Status).toBe("verified");
    expect(uiItem?.signals).toEqual(["http", "sse"]);
    const gitItem = horizon.allItems.find((i) => i.node.id === "c4:gitcheck");
    expect(gitItem?.c4Status).toBe("missing");
  });

});
