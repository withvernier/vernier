import { describe, expect, it } from "bun:test";
import type { ClaimView } from "@/api/generated/model";
import { hasTrailUpdates, pruneStaleTrails, TRAIL_TTL_MS } from "@/app";
import { normalizeSpecSlug as navNormalizeSpecSlug } from "@/lib/nav-graph";
import {
  buildRealityGraph,
  normalizeSpecSlug,
  selectForwardHorizon,
  selectStratifiedGraph,
  sheetToGraphNodeId,
} from "@/lib/reality-graph";
import { BASE_DOCS, makeClaim, makeEntity } from "./reality-graph/fixtures";

describe("Wave 2-A Reality Graph Entry-Point Invariant & Topology", () => {
  it("cascades non-task Claim sheetTarget across c4_components, adrs, capabilities and links empty-scope claims via origin_message_id / topic_key", () => {
    const task = makeEntity({
      code: "VRN-280",
      number: 280,
      letters: [
        {
          id: 4201,
          parent: null,
          sender: "agent",
          title: "Письмо 4201",
          body: "Контекст задачи",
          createdAt: "2026-12-15T00:00:00Z",
          timeLabel: "1м",
          status: "open",
        },
      ],
    });

    const claims: ClaimView[] = [
      makeClaim({
        id: "cl-c4",
        statement: "Компонент desk нарушает контракт",
        claim_state: "contradicted",
        scope: { c4_components: ["desk"] },
      }),
      makeClaim({
        id: "cl-adr",
        statement: "ADR-0004 требует пересмотра",
        claim_state: "verified",
        scope: { adrs: ["ADR-0004"] },
      }),
      makeClaim({
        id: "cl-cap",
        statement: "Спецификация mail неполная",
        claim_state: "unverified",
        scope: { capabilities: ["openspec/specs/mail/spec.md"] },
      }),
      makeClaim({
        id: "cl-origin",
        statement: "Свежее утверждение из письма",
        claim_state: "contradicted",
        origin_message_id: 4201,
        scope: {},
      }),
      makeClaim({
        id: "cl-topic",
        statement: "Утверждение с topic_key задачи",
        claim_state: "verified",
        topic_key: "vrn-280",
        scope: {},
      }),
    ];

    const graph = buildRealityGraph({ entities: [task], docs: BASE_DOCS, claims });

    expect(graph.nodesById.get("claim:cl-c4")?.sheetTarget).toEqual({ kind: "c4", nodeId: "desk" });
    expect(graph.nodesById.get("claim:cl-c4")?.sheetId).toBe("c4:desk");

    expect(graph.nodesById.get("claim:cl-adr")?.sheetTarget).toEqual({
      kind: "doc",
      docQuery: "ADR-0004",
    });
    expect(graph.nodesById.get("claim:cl-adr")?.sheetId).toBe("doc:adr-0004");

    expect(graph.nodesById.get("claim:cl-cap")?.sheetTarget).toEqual({
      kind: "doc",
      docQuery: "openspec/specs/mail/spec.md",
    });

    // Empty-scope fallback via origin_message_id
    expect(graph.nodesById.get("claim:cl-origin")?.sheetTarget).toEqual({
      kind: "entity",
      code: "VRN-280",
    });
    expect(
      (graph.adjByNodeId.get("claim:cl-origin") ?? []).some((e) => e.to === "task:VRN-280"),
    ).toBe(true);

    // Empty-scope fallback via topic_key
    expect(graph.nodesById.get("claim:cl-topic")?.sheetTarget).toEqual({
      kind: "entity",
      code: "VRN-280",
    });
    expect(
      (graph.adjByNodeId.get("claim:cl-topic") ?? []).some((e) => e.to === "task:VRN-280"),
    ).toBe(true);

    expect(normalizeSpecSlug("openspec/specs/Mail/spec.md")).toBe("mail");
    expect(navNormalizeSpecSlug("spec:work-review")).toBe("work-review");
  });

  it("emits touches_component from planId and bridges plan/diff <-> task <-> c4/claim/unblocks and adr <-> openspec <-> c4_component", () => {
    const blockedTask = makeEntity({
      code: "VRN-281",
      number: 281,
      title: "Следующая задача",
      isPending: true,
    });
    const planTask = makeEntity({
      code: "VRN-280",
      number: 280,
      isPending: true,
      hasDiff: true,
      unblocks: ["VRN-281"],
      paths: ["internal/desk/api.go"],
      parts: [
        {
          key: "p1",
          text: "Обновить UI",
          state: "open",
          paths: ["web/src/features/desk/graph-overlay.tsx"],
          requiredChecks: [],
        },
      ],
    });
    const partOnlyTask = makeEntity({
      code: "VRN-282",
      number: 282,
      isPending: true,
      paths: [],
      parts: [
        {
          key: "p1",
          text: "Только part.paths",
          state: "open",
          paths: ["web/src/features/desk/graph-overlay.tsx"],
          requiredChecks: [],
        },
      ],
    });
    const claim = makeClaim({
      id: "cl-280",
      statement: "Противоречие по VRN-280",
      claim_state: "contradicted",
      scope: { task_ids: ["VRN-280"] },
    });

    const graph = buildRealityGraph({
      entities: [planTask, blockedTask, partOnlyTask],
      docs: BASE_DOCS,
      claims: [claim],
    });

    // Ghost plan:VRN-280 node is removed; task:VRN-280 and part-only task emit touches_component directly
    expect(graph.nodesById.has("plan:VRN-280")).toBe(false);
    const taskEdges = graph.adjByNodeId.get("task:VRN-280") ?? [];
    expect(taskEdges.some((e) => e.kind === "touches_component" && e.to === "c4:mail-ui")).toBe(true);
    expect(taskEdges.some((e) => e.kind === "touches_component" && e.to === "c4:desk")).toBe(true);
    const partOnlyEdges = graph.adjByNodeId.get("task:VRN-282") ?? [];
    expect(partOnlyEdges.some((e) => e.kind === "touches_component" && e.to === "c4:mail-ui")).toBe(true);

    // Entering via task:VRN-280 surfaces C4 components, unblocked task, and contradicted claim via trusted bridges
    const taskHorizon = selectForwardHorizon(graph, {
      anchorNodeId: "task:VRN-280",
      openTrailNodeIds: ["task:VRN-280"],
      lens: "work",
      cap: 10,
    });
    const taskHorizonIds = taskHorizon.allItems.map((i) => i.node.id);
    expect(taskHorizonIds).toContain("c4:mail-ui");
    expect(taskHorizonIds).toContain("c4:desk");
    expect(taskHorizonIds).toContain("task:VRN-281");
    expect(taskHorizonIds).toContain("claim:cl-280");
    expect(taskHorizonIds).toContain("adr:ADR-0004");

    // Entering via ADR-0013 (which has NO affectsC4, only capabilities: ["work-review"]) bridges through spec:work-review to C4 components!
    const adrHorizon = selectForwardHorizon(graph, {
      anchorNodeId: "adr:ADR-0013",
      openTrailNodeIds: ["adr:ADR-0013"],
      lens: "architecture",
      cap: 10,
    });
    const adrHorizonIds = adrHorizon.allItems.map((i) => i.node.id);
    expect(adrHorizonIds).toContain("spec:work-review");
    expect(adrHorizonIds).toContain("c4:desk");
    expect(adrHorizonIds).toContain("c4:model");

    // sheetToGraphNodeId must NOT arbitrarily anchor the full C4 Architecture Map doc onto c4:desk
    expect(
      sheetToGraphNodeId(
        { id: "doc:c4", kind: "doc", docQuery: "C4 · Live Architecture" },
        graph,
      ),
    ).toBeNull();
    expect(
      sheetToGraphNodeId({ id: "doc:c4-map", kind: "doc", docQuery: "c4" }, graph),
    ).toBeNull();
  });

});

describe("ADR-0016 Stage 1 Temporal Intelligence (Collision Radar, Conflict Cooling & Trail TTL)", () => {
  it("emits concurrent_touch warning conflict between active tasks sharing exact files while ignoring closed tasks and generic dirs", () => {
    const activeA = makeEntity({
      code: "VRN-401",
      number: 401,
      state: "in_progress",
      paths: ["internal/desk/knowledge.go", "internal/desk", "web/src/"],
    });
    const activeB = makeEntity({
      code: "VRN-402",
      number: 402,
      isPending: true,
      paths: ["web/src/", "internal/desk"],
      parts: [
        {
          key: "p1",
          text: "Обновить индекс знаний",
          state: "open",
          paths: ["./internal/desk/knowledge.go"],
          requiredChecks: [],
        },
      ],
    });
    const closedC = makeEntity({
      code: "VRN-403",
      number: 403,
      state: "done",
      closedStatus: "done",
      paths: ["internal/desk/knowledge.go"],
    });
    const evidenceCompleteD = makeEntity({
      code: "VRN-404",
      number: 404,
      state: "evidence_complete",
      paths: ["internal/desk/knowledge.go"],
    });
    const genericDirOnlyE = makeEntity({
      code: "VRN-405",
      number: 405,
      state: "in_progress",
      paths: ["internal/desk", "web/src/**", "."],
    });
    // Parallel OpenSpec delta edits on the same capability
    const specA = makeEntity({
      code: "VRN-406",
      number: 406,
      state: "in_progress",
      openspecFiles: [
        { path: "openspec/changes/alpha/specs/mail/spec.md", body: "## ADDED" },
      ],
    });
    const specB = makeEntity({
      code: "VRN-407",
      number: 407,
      state: "in_progress",
      openspecFiles: [
        { path: "openspec/changes/beta/specs/mail/spec.md", body: "## MODIFIED" },
      ],
    });

    const graph = buildRealityGraph({
      entities: [activeA, activeB, closedC, evidenceCompleteD, genericDirOnlyE, specA, specB],
      docs: BASE_DOCS,
    });

    const collisionEdges = Array.from(graph.edgesById.values()).filter(
      (e) => e.kind === "concurrent_touch",
    );
    expect(collisionEdges).toHaveLength(2);

    const fileCollision = collisionEdges.find(
      (e) =>
        (e.from === "task:VRN-401" && e.to === "task:VRN-402") ||
        (e.from === "task:VRN-402" && e.to === "task:VRN-401"),
    );
    expect(fileCollision).toBeDefined();
    expect(fileCollision?.tier).toBe("conflict");
    expect(fileCollision?.tone).toBe("warning");
    expect(fileCollision?.reason).toBe("параллельная правка: internal/desk/knowledge.go");
    expect(fileCollision?.forwardLabel).toBe("параллельная правка: internal/desk/knowledge.go");

    const specCollision = collisionEdges.find(
      (e) =>
        (e.from === "task:VRN-406" && e.to === "task:VRN-407") ||
        (e.from === "task:VRN-407" && e.to === "task:VRN-406"),
    );
    expect(specCollision).toBeDefined();
    expect(specCollision?.reason).toBe("параллельная правка: openspec/specs/mail/spec.md");

    // Closed / evidence_complete / generic-dir-only tasks must NEVER emit concurrent_touch
    expect(
      collisionEdges.some(
        (e) =>
          e.from === "task:VRN-403" ||
          e.to === "task:VRN-403" ||
          e.from === "task:VRN-404" ||
          e.to === "task:VRN-404" ||
          e.from === "task:VRN-405" ||
          e.to === "task:VRN-405",
      ),
    ).toBe(false);
  });

  it("ranks live contradicted and concurrent_touch conflicts strictly ahead of stale_input claims in Ghost Rail and Stratified Layer Map", () => {
    const nowMs = Date.parse("2026-12-15T12:00:00Z");
    const taskA = makeEntity({
      code: "VRN-501",
      number: 501,
      isPending: true,
      paths: ["internal/desk/knowledge.go"],
    });
    const taskB = makeEntity({
      code: "VRN-502",
      number: 502,
      state: "in_progress",
      paths: ["internal/desk/knowledge.go"],
    });

    const staleClaims: ClaimView[] = Array.from({ length: 5 }, (_, i) =>
      makeClaim({
        id: `aaa-stale-${i}`,
        statement: `Устаревшее утверждение ${i}`,
        claim_state: "stale_input",
        created_at: "2026-12-15T11:59:00Z",
        scope: { task_ids: ["VRN-501"] },
      }),
    );

    const liveContradictions: ClaimView[] = [
      makeClaim({
        id: "zzz-live-1",
        statement: "Свежее противоречие 1",
        claim_state: "contradicted",
        created_at: "2026-12-15T11:00:00Z",
        scope: { task_ids: ["VRN-501"] },
      }),
      makeClaim({
        id: "zzz-live-2",
        statement: "Свежее противоречие 2",
        claim_state: "contradicted",
        created_at: "2026-12-15T11:00:00Z",
        scope: { task_ids: ["VRN-501"] },
      }),
    ];

    const graph = buildRealityGraph({
      entities: [taskA, taskB],
      docs: BASE_DOCS,
      claims: [...staleClaims, ...liveContradictions],
    });

    // Ghost Rail (selectForwardHorizon): top-3 conflict slots are filled strictly by the 2 live contradicted claims + 1 concurrent_touch!
    const horizon = selectForwardHorizon(graph, {
      anchorNodeId: "task:VRN-501",
      openTrailNodeIds: ["task:VRN-501"],
      lens: "work",
      cap: 7,
      nowMs,
    });
    const top3Ids = horizon.items.slice(0, 3).map((i) => i.node.id);
    expect(top3Ids).toContain("claim:zzz-live-1");
    expect(top3Ids).toContain("claim:zzz-live-2");
    expect(top3Ids).toContain("task:VRN-502");
    expect(top3Ids.every((id) => !id.includes("stale"))).toBe(true);

    // Every live conflict in allItems strictly precedes every stale_input claim
    const allIds = horizon.allItems.map((i) => i.node.id);
    const lastLiveIdx = Math.max(
      allIds.indexOf("claim:zzz-live-1"),
      allIds.indexOf("claim:zzz-live-2"),
      allIds.indexOf("task:VRN-502"),
    );
    const firstStaleIdx = allIds.findIndex((id) => id.startsWith("claim:aaa-stale-"));
    if (firstStaleIdx >= 0) {
      expect(lastLiveIdx).toBeLessThan(firstStaleIdx);
    }

    // Stratified Layer Map: live contradicted claims survive evidenceCol cap and appear ahead of stale_input claims
    const stratified = selectStratifiedGraph(graph, {
      anchorNodeId: "task:VRN-501",
      openTrailNodeIds: ["task:VRN-501"],
    });
    const stratifiedEvidenceIds = stratified.nodes
      .filter((n) => n.node.kind === "claim")
      .map((n) => n.node.id);
    expect(stratifiedEvidenceIds).toContain("claim:zzz-live-1");
    expect(stratifiedEvidenceIds).toContain("claim:zzz-live-2");

    // concurrent_touch edge is idleVisible on Stratified Layer Map
    const collisionStratEdge = stratified.edges.find(
      (e) => e.edge?.kind === "concurrent_touch",
    );
    expect(collisionStratEdge).toBeDefined();
    expect(collisionStratEdge?.idleVisible).toBe(true);
  });

  it("prunes persisted trails older than 7 days and computes lastSeenRev hasTrailUpdates", () => {
    const nowMs = Date.parse("2026-12-15T12:00:00Z");
    const staleAt = nowMs - TRAIL_TTL_MS - 1000;
    const freshAt = nowMs - 2 * 86_400 * 1000;

    const { data, prunedCount } = pruneStaleTrails(
      {
        activeRoot: "VRN-100",
        trails: {
          "VRN-100": {
            sheets: [{ id: "entity:VRN-100", kind: "entity", code: "VRN-100" }],
            focusedId: "entity:VRN-100",
            updatedAt: staleAt,
            lastSeenRev: 10,
          },
          "VRN-200": {
            sheets: [{ id: "entity:VRN-200", kind: "entity", code: "VRN-200" }],
            focusedId: "entity:VRN-200",
            updatedAt: freshAt,
            lastSeenRev: 15,
          },
        },
      },
      nowMs,
    );

    expect(prunedCount).toBe(1);
    expect(data.activeRoot).toBeNull();
    expect(data.trails["VRN-100"]).toBeUndefined();
    expect(data.trails["VRN-200"]).toBeDefined();
    expect(hasTrailUpdates(data.trails["VRN-200"], 15)).toBe(false);
    expect(hasTrailUpdates(data.trails["VRN-200"], 18)).toBe(true);
    expect(hasTrailUpdates({ lastSeenRev: 0 }, 18)).toBe(false);
  });

  it("emits structural git_oob_watcher signal->C4/OpenSpec/ADR edges and concurrent_touch Collision Radar edges against overlapping active tasks", () => {
    const activeTaskByPath = makeEntity({
      code: "VRN-701",
      number: 701,
      state: "in_progress",
      paths: ["internal/desk/knowledge.go"],
    });
    const activeTaskByExplicitOverlap = makeEntity({
      code: "VRN-702",
      number: 702,
      state: "in_progress",
      paths: ["web/src/features/desk/sheet-views.tsx"],
    });
    const closedTask = makeEntity({
      code: "VRN-703",
      number: 703,
      state: "done",
      closedStatus: "done",
      paths: ["internal/desk/knowledge.go"],
    });
    const oobSignal = makeEntity({
      code: "MAIL-901",
      number: 901,
      origin: "external_human",
      channelLabel: "Git · main",
      quarantined: true,
      isPending: true,
      state: "pending",
      paths: ["internal/desk/knowledge.go"],
      oobCommit: {
        id: 44,
        repo: "sdd-harness-next",
        branch: "main",
        commitSha: "f00ba4789abc",
        author: "dev",
        committedAt: "2026-12-15T01:00:00Z",
        subject: "direct commit to main",
        files: ["internal/desk/knowledge.go"],
        affectedC4: ["desk", "mail-ui"],
        affectedSpecs: ["openspec/specs/mail/spec.md"],
        affectedAdrs: ["ADR-0004"],
        activeTaskOverlaps: [
          {
            taskKey: "VRN-702",
            overlappingPaths: ["web/src/features/desk/sheet-views.tsx"],
          },
        ],
        reflexionOk: false,
        letterId: 901,
        status: "unreviewed",
        detectedAt: "2026-12-15T01:00:05Z",
      },
    });
    const secondOobSignal = makeEntity({
      code: "MAIL-902",
      number: 902,
      origin: "external_human",
      channelLabel: "Git · main",
      quarantined: true,
      isPending: true,
      state: "pending",
      paths: ["internal/desk/knowledge.go"],
      oobCommit: {
        id: 45,
        repo: "sdd-harness-next",
        branch: "main",
        commitSha: "111222333444",
        author: "dev2",
        committedAt: "2026-12-15T01:02:00Z",
        subject: "another direct commit",
        files: ["internal/desk/knowledge.go"],
        affectedC4: ["desk"],
        affectedSpecs: [],
        affectedAdrs: [],
        activeTaskOverlaps: [],
        reflexionOk: true,
        letterId: 902,
        status: "unreviewed",
        detectedAt: "2026-12-15T01:02:05Z",
      },
    });

    const graph = buildRealityGraph({
      entities: [activeTaskByPath, activeTaskByExplicitOverlap, closedTask, oobSignal, secondOobSignal],
      docs: BASE_DOCS,
    });

    const signalNode = graph.nodesById.get("task:MAIL-901");
    expect(signalNode?.kind).toBe("signal");

    const signalEdges = graph.adjByNodeId.get("task:MAIL-901") ?? [];

    // 1. Structural git_oob_watcher edges: signal -> c4, spec, adr
    const c4DeskEdge = signalEdges.find(
      (e) => e.kind === "touches_component" && e.to === "c4:desk",
    );
    expect(c4DeskEdge).toBeDefined();
    expect(c4DeskEdge?.provenance.source).toBe("git_oob_watcher");
    expect(c4DeskEdge?.tier).toBe("conflict");

    const c4MailUiEdge = signalEdges.find(
      (e) => e.kind === "touches_component" && e.to === "c4:mail-ui",
    );
    expect(c4MailUiEdge).toBeDefined();
    expect(c4MailUiEdge?.provenance.source).toBe("git_oob_watcher");

    // spec:mail is mediated by ADR-0004 (also affected by MAIL-901), so no direct bypass edge is emitted
    const specEdge = signalEdges.find(
      (e) => e.kind === "modifies_capability" && e.to === "spec:mail",
    );
    expect(specEdge).toBeUndefined();

    const adrEdge = signalEdges.find(
      (e) => e.kind === "references_adr" && e.to === "adr:ADR-0004",
    );
    expect(adrEdge).toBeDefined();
    expect(adrEdge?.provenance.source).toBe("git_oob_watcher");
    expect(graph.edgesById.has("adr:ADR-0004--governs_capability-->spec:mail")).toBe(true);

    // 2. Collision Radar concurrent_touch edges against both path-overlapping and explicitly overlapping active tasks
    const collisionEdges = Array.from(graph.edgesById.values()).filter(
      (e) => e.kind === "concurrent_touch",
    );
    const pathOverlapEdge = collisionEdges.find(
      (e) =>
        (e.from === "task:MAIL-901" && e.to === "task:VRN-701") ||
        (e.from === "task:VRN-701" && e.to === "task:MAIL-901"),
    );
    expect(pathOverlapEdge).toBeDefined();
    expect(pathOverlapEdge?.tier).toBe("conflict");
    expect(pathOverlapEdge?.tone).toBe("warning");
    expect(pathOverlapEdge?.provenance.source).toBe("git_oob_watcher");
    expect(pathOverlapEdge?.reason).toContain("internal/desk/knowledge.go");

    const explicitOverlapEdge = collisionEdges.find(
      (e) =>
        (e.from === "task:MAIL-901" && e.to === "task:VRN-702") ||
        (e.from === "task:VRN-702" && e.to === "task:MAIL-901"),
    );
    expect(explicitOverlapEdge).toBeDefined();
    expect(explicitOverlapEdge?.tier).toBe("conflict");
    expect(explicitOverlapEdge?.tone).toBe("warning");
    expect(explicitOverlapEdge?.provenance.source).toBe("git_oob_watcher");
    expect(explicitOverlapEdge?.reason).toContain("web/src/features/desk/sheet-views.tsx");

    // Closed task and OOB-to-OOB pairs must NOT emit concurrent_touch
    expect(
      collisionEdges.some(
        (e) => e.from === "task:VRN-703" || e.to === "task:VRN-703",
      ),
    ).toBe(false);
    expect(
      collisionEdges.some(
        (e) =>
          (e.from === "task:MAIL-901" && e.to === "task:MAIL-902") ||
          (e.from === "task:MAIL-902" && e.to === "task:MAIL-901"),
      ),
    ).toBe(false);
  });
});
