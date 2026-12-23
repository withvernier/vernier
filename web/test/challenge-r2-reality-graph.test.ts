import { describe, expect, it } from "bun:test";
import type { Checklist, ReflexionReport } from "@/api/generated/model";
import type { C4Node, KnowledgeDoc } from "@/data/mock-desk-types";
import { buildRealityGraph, findShortestRoute } from "@/lib/reality-graph";
import {
  classifyUnobservedC4Relation,
  extractProposalADRs,
} from "@/lib/reality-graph/rules";
import type { StreamEntity } from "@/lib/stream-items";

function makeEntity(
  overrides: Partial<StreamEntity> & { code: string; number: number },
): StreamEntity {
  return {
    id: overrides.code,
    title: `Задача ${overrides.code}`,
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    isPending: false,
    state: "in_progress",
    closedStatus: null,
    unread: false,
    time: "1ч",
    author: "Агент",
    summary: "",
    branch: "main",
    parentTaskId: null,
    paths: [],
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

function makeCapDocs(options?: { extraCap?: boolean }): KnowledgeDoc[] {
  const capabilities = options?.extraCap ? ["cap", "more"] : ["cap"];
  const docs: KnowledgeDoc[] = [
    {
      id: "live-c4",
      category: "c4",
      code: "C4 · Live Architecture",
      title: "Test",
      status: "Live · main",
      updated: "abc1234",
      summary: "C4",
      c4Nodes: [
        {
          id: "client",
          label: "Client",
          tech: "Go",
          layer: "core",
          container: "app",
          codePaths: ["internal/client"],
          capabilities: ["cap"],
        },
        {
          id: "daemon",
          label: "Daemon",
          tech: "Go",
          layer: "core",
          container: "app",
          codePaths: ["internal/daemon"],
          capabilities: [],
        },
      ],
      relations: [{ from: "client", to: "daemon", label: "Unix-сокет" }],
    },
    {
      id: "spec-cap",
      category: "spec",
      code: "openspec/specs/cap/spec.md",
      title: "Cap",
      status: "Live",
      updated: "abc1234",
      summary: "Cap spec",
    },
    {
      id: "adr-0001",
      category: "adr",
      code: "ADR-0001",
      title: "ADR 0001",
      status: "accepted",
      updated: "abc1234",
      summary: "Governs client and cap",
      affectsC4: ["client"],
      capabilities,
    },
  ];
  if (options?.extraCap) {
    docs.push({
      id: "spec-more",
      category: "spec",
      code: "openspec/specs/more/spec.md",
      title: "More",
      status: "Live",
      updated: "abc1234",
      summary: "More spec",
    });
  }
  return docs;
}

describe("F1: summary snapshot without openspec file body", () => {
  it("extractProposalADRs handles undefined and null safely", () => {
    expect(extractProposalADRs(undefined)).toEqual([]);
    expect(extractProposalADRs(null)).toEqual([]);
    expect(extractProposalADRs("")).toEqual([]);
  });

  it("builds reality graph on summary, full, and no-openspec snapshots without crashing or false bypass", () => {
    const docs = makeCapDocs();
    const summaryEntity = makeEntity({
      code: "VRN-101",
      number: 101,
      openspecFiles: [
        {
          path: "openspec/changes/add-export/proposal.md",
          body: undefined as unknown as string,
        },
        {
          path: "openspec/changes/add-export/specs/cap/spec.md",
          body: undefined as unknown as string,
        },
      ],
    });
    const fullEntity = makeEntity({
      code: "VRN-101",
      number: 101,
      openspecFiles: [
        {
          path: "openspec/changes/add-export/proposal.md",
          body: "---\ntask: VRN-101\nadrs: [ADR-0001]\n---\n# Export",
        },
        {
          path: "openspec/changes/add-export/specs/cap/spec.md",
          body: "## ADDED",
        },
      ],
    });
    const emptyAdrsEntity = makeEntity({
      code: "VRN-101",
      number: 101,
      openspecFiles: [
        {
          path: "openspec/changes/add-export/proposal.md",
          body: "---\ntask: VRN-101\nadrs: []\n---\n# Export",
        },
        {
          path: "openspec/changes/add-export/specs/cap/spec.md",
          body: "## ADDED",
        },
      ],
    });
    const noOpenSpecEntity = makeEntity({ code: "VRN-101", number: 101 });

    const summaryGraph = buildRealityGraph({ entities: [summaryEntity], docs });
    expect(
      summaryGraph.adrMediation.findings.filter(
        (f) => f.kind === "work_unmediated",
      ),
    ).toEqual([]);
    expect(summaryGraph.adrMediation.unmediatedEdges).toBe(0);

    const fullGraph = buildRealityGraph({ entities: [fullEntity], docs });
    expect(
      fullGraph.edgesById.has("task:VRN-101--references_adr-->adr:ADR-0001"),
    ).toBe(true);
    expect(
      fullGraph.adrMediation.findings.filter(
        (f) => f.kind === "work_unmediated",
      ),
    ).toEqual([]);

    const emptyAdrsGraph = buildRealityGraph({
      entities: [emptyAdrsEntity],
      docs,
    });
    expect(
      emptyAdrsGraph.adrMediation.findings.filter(
        (f) => f.kind === "work_unmediated",
      ),
    ).toEqual([
      { from: "task:VRN-101", to: "spec:cap", kind: "work_unmediated" },
    ]);

    const noOpenSpecGraph = buildRealityGraph({
      entities: [noOpenSpecEntity],
      docs,
    });
    expect(noOpenSpecGraph.nodesById.has("task:VRN-101")).toBe(true);
  });
});

describe("F2: quoted YAML adrs key in proposal frontmatter", () => {
  it("parses unquoted, double-quoted, and single-quoted adrs keys identically", () => {
    const base = "---\ntask: VRN-101\nadrs: [ADR-0001]\n---\n# Export";
    const doubleQuoted =
      '---\ntask: VRN-101\n"adrs": [ADR-0001]\n---\n# Export';
    const singleQuoted =
      "---\ntask: VRN-101\n'adrs': [ADR-0001]\n---\n# Export";
    const blockDoubleQuoted =
      '---\ntask: VRN-101\n"adrs":\n  - ADR-0001\n---\n# Export';
    const mismatchedQuotes =
      "---\ntask: VRN-101\n\"adrs': [ADR-0001]\n---\n# Export";

    expect(extractProposalADRs(base)).toEqual(["ADR-0001"]);
    expect(extractProposalADRs(doubleQuoted)).toEqual(["ADR-0001"]);
    expect(extractProposalADRs(singleQuoted)).toEqual(["ADR-0001"]);
    expect(extractProposalADRs(blockDoubleQuoted)).toEqual(["ADR-0001"]);
    expect(extractProposalADRs(mismatchedQuotes)).toEqual([]);

    const docs = makeCapDocs();
    const graph = buildRealityGraph({
      entities: [
        makeEntity({
          code: "VRN-101",
          number: 101,
          openspecFiles: [
            { path: "openspec/changes/export/proposal.md", body: doubleQuoted },
            {
              path: "openspec/changes/export/specs/cap/spec.md",
              body: "## ADDED",
            },
          ],
        }),
      ],
      docs,
    });
    expect(
      graph.edgesById.has("task:VRN-101--references_adr-->adr:ADR-0001"),
    ).toBe(true);
    expect(
      graph.adrMediation.findings.filter((f) => f.kind === "work_unmediated"),
    ).toEqual([]);
  });
});

describe("A1: Cyrillic word boundary in Unix-сокет runtime classification", () => {
  it("classifies Unix-сокет labels as runtime while rejecting suffix X and preserving controls", () => {
    const client: C4Node = {
      id: "client",
      label: "Client",
      tech: "Go",
      layer: "core",
      container: "app",
      codePaths: ["internal/client"],
    };
    const daemon: C4Node = {
      id: "daemon",
      label: "Daemon",
      tech: "Go",
      layer: "core",
      container: "app",
      codePaths: ["internal/daemon"],
    };
    const emptyPairs = new Set<string>();

    expect(
      classifyUnobservedC4Relation(client, daemon, "Unix-сокет", emptyPairs),
    ).toBe("runtime");
    expect(
      classifyUnobservedC4Relation(
        client,
        daemon,
        "Unix-сокет (RPC)",
        emptyPairs,
      ),
    ).toBe("runtime");
    expect(
      classifyUnobservedC4Relation(client, daemon, "Unix-сокетX", emptyPairs),
    ).toBe("missing");
    expect(
      classifyUnobservedC4Relation(client, daemon, "SQL", emptyPairs),
    ).toBe("runtime");
    expect(
      classifyUnobservedC4Relation(client, daemon, "import", emptyPairs),
    ).toBe("missing");

    const buildWithLabel = (label: string) => {
      const docs = makeCapDocs();
      docs[0].relations = [{ from: "client", to: "daemon", label }];
      const reflexion: ReflexionReport = {
        absences: [{ from: "client", to: "daemon", label }],
        convergences: [],
        divergences: [],
        observed_edges: 0,
        uninstrumented: [],
        ok: false,
      };
      const graph = buildRealityGraph({ entities: [], docs, reflexion });
      return graph.edgesById.get("c4:client--c4_depends_on-->c4:daemon")
        ?.c4Status;
    };

    expect(buildWithLabel("Unix-сокет")).toBe("runtime");
    expect(buildWithLabel("Unix-сокет (RPC)")).toBe("runtime");
    expect(buildWithLabel("Unix-сокетX")).toBe("missing");
    expect(buildWithLabel("SQL")).toBe("runtime");
    expect(buildWithLabel("import")).toBe("missing");
  });
});

describe("A2: skipped required scenario is not marked verified", () => {
  it("does not mark single skipped check as verified while preserving passed and failed controls", () => {
    const docs = makeCapDocs();
    const buildWithStatus = (status: "skipped" | "passed" | "failed") => {
      const entity = makeEntity({
        code: "VRN-2",
        number: 2,
        hasDiff: true,
        openspecFiles: [
          {
            path: "openspec/changes/edit/proposal.md",
            body: "---\nadrs: [ADR-0001]\n---\n",
          },
        ],
        history: [
          {
            id: 1,
            key: "R1",
            decision: "approve",
            at: "2026-12-17",
            reason: "",
            hasProof: true,
            evidence: [
              {
                capability: "cap",
                scenario: "required scenario",
                required: true,
                status,
              },
            ],
          },
        ],
      });
      const graph = buildRealityGraph({ entities: [entity], docs });
      return graph.edgesById.get("diff:VRN-2--verifies_scenario-->adr:ADR-0001");
    };

    const skippedEdge = buildWithStatus("skipped");
    expect(skippedEdge).toBeDefined();
    expect(skippedEdge?.tier).not.toBe("verified");
    expect(skippedEdge?.forwardLabel).not.toContain("✓");
    expect(skippedEdge?.forwardLabel).not.toContain("проверено");
    expect(skippedEdge?.reverseLabel).not.toContain("✓");
    expect(skippedEdge?.reverseLabel).not.toContain("подтверждено");

    const passedEdge = buildWithStatus("passed");
    expect(passedEdge?.tier).toBe("verified");
    expect(passedEdge?.forwardLabel).toBe("✓ проверено 1/1");
    expect(passedEdge?.reverseLabel).toBe("✓ подтверждено в диффе");

    const failedEdge = buildWithStatus("failed");
    expect(failedEdge?.tier).toBe("conflict");
    expect(failedEdge?.forwardLabel).toBe("≠ не пройдено 1/1");
    expect(failedEdge?.reverseLabel).toBe("≠ провал проверки в диффе");
  });
});

describe("A3: mutual mentions suppressed under concurrent_touch regardless of order", () => {
  it("keeps only concurrent_touch and identical route direction in both entity orders", () => {
    const task1 = makeEntity({
      code: "VRN-1",
      number: 1,
      paths: ["src/file.ts"],
      markdownBody: "Связано с VRN-2.",
    });
    const task2 = makeEntity({
      code: "VRN-2",
      number: 2,
      paths: ["src/file.ts"],
      markdownBody: "Связано с VRN-1.",
    });

    const graph12 = buildRealityGraph({ entities: [task1, task2], docs: [] });
    const graph21 = buildRealityGraph({ entities: [task2, task1], docs: [] });

    const edges12 = [...graph12.edgesById.values()].map((e) => e.id);
    const edges21 = [...graph21.edgesById.values()].map((e) => e.id);

    expect(edges12).toEqual(["task:VRN-1--concurrent_touch-->task:VRN-2"]);
    expect(edges21).toEqual(["task:VRN-1--concurrent_touch-->task:VRN-2"]);

    const route12 = findShortestRoute(graph12, "task:VRN-2", "task:VRN-1");
    const route21 = findShortestRoute(graph21, "task:VRN-2", "task:VRN-1");
    expect(route12).toEqual(route21);
    expect(route12.found).toBe(true);
    expect(route12.directed).toBe(false);
  });
});

describe("A4: recognized ADR file path materializes task -> ADR -> spec route", () => {
  it("connects task through ADR to spec without bypass when docs/adr path is present", () => {
    const docs = makeCapDocs();

    const unmediated = makeEntity({
      code: "VRN-4",
      number: 4,
      openspecFiles: [
        { path: "openspec/changes/edit/specs/cap/spec.md", body: "## ADDED" },
      ],
    });
    const unmediatedGraph = buildRealityGraph({
      entities: [unmediated],
      docs,
    });
    expect(
      unmediatedGraph.adrMediation.findings.filter(
        (f) => f.kind === "work_unmediated",
      ),
    ).toEqual([
      { from: "task:VRN-4", to: "spec:cap", kind: "work_unmediated" },
    ]);

    const viaAdrPath = makeEntity({
      code: "VRN-4",
      number: 4,
      paths: ["docs/adr/ADR-0001-example.md"],
      openspecFiles: [
        { path: "openspec/changes/edit/specs/cap/spec.md", body: "## ADDED" },
      ],
    });
    const pathGraph = buildRealityGraph({ entities: [viaAdrPath], docs });
    expect(
      pathGraph.adrMediation.findings.filter(
        (f) => f.kind === "work_unmediated",
      ),
    ).toEqual([]);
    expect(
      pathGraph.edgesById.has("task:VRN-4--modifies_capability-->spec:cap"),
    ).toBe(false);
    expect(
      pathGraph.edgesById.has("task:VRN-4--references_adr-->adr:ADR-0001"),
    ).toBe(true);

    const route = findShortestRoute(pathGraph, "task:VRN-4", "spec:cap");
    expect(route.found).toBe(true);
    expect(route.directed).toBe(true);
    expect(route.nodePath).toEqual(["task:VRN-4", "adr:ADR-0001", "spec:cap"]);
  });
});

describe("A6: checklist does not emit false work_unmediated when mediated via C4 component", () => {
  it("matches component-mediated behavior with checklist and preserves bypass without component", () => {
    const docs = makeCapDocs();
    const checklists: Record<string, Checklist> = {
      edit: {
        task: "VRN-1",
        capabilities: ["cap"],
        adrs: [],
        body: "",
      },
    };

    const withComponent = makeEntity({
      code: "VRN-1",
      number: 1,
      paths: ["internal/client/main.go"],
      openspecFiles: [
        { path: "openspec/changes/edit/specs/cap/spec.md", body: "## ADDED" },
      ],
    });

    const withoutChecklistGraph = buildRealityGraph({
      entities: [withComponent],
      docs,
    });
    const withChecklistGraph = buildRealityGraph({
      entities: [withComponent],
      docs,
      checklists,
    });

    expect(
      withoutChecklistGraph.adrMediation.findings.filter(
        (f) => f.kind === "work_unmediated",
      ),
    ).toEqual([]);
    expect(
      withChecklistGraph.adrMediation.findings.filter(
        (f) => f.kind === "work_unmediated",
      ),
    ).toEqual([]);
    expect(
      withChecklistGraph.edgesById.has(
        "task:VRN-1--modifies_capability-->spec:cap",
      ),
    ).toBe(false);
    expect(
      withChecklistGraph.edgesById.has(
        "task:VRN-1--touches_component-->c4:client",
      ),
    ).toBe(true);

    const withoutComponent = makeEntity({
      code: "VRN-1",
      number: 1,
      paths: [],
      openspecFiles: [
        { path: "openspec/changes/edit/specs/cap/spec.md", body: "## ADDED" },
      ],
    });
    const unmediatedGraph = buildRealityGraph({
      entities: [withoutComponent],
      docs,
      checklists,
    });
    expect(
      unmediatedGraph.adrMediation.findings.filter(
        (f) => f.kind === "work_unmediated",
      ),
    ).toEqual([
      { from: "task:VRN-1", to: "spec:cap", kind: "work_unmediated" },
    ]);
    expect(
      unmediatedGraph.edgesById.get("task:VRN-1--modifies_capability-->spec:cap")
        ?.unmediatedAdrBypass,
    ).toBe(true);
  });
});

describe("A8: verifies_scenario aggregates checks across capabilities of one ADR", () => {
  it("reports all 3 passed checks regardless of evidence array ordering", () => {
    const docs = makeCapDocs({ extraCap: true });
    const capCheck = {
      capability: "cap",
      scenario: "cap check",
      required: true,
      status: "passed" as const,
    };
    const moreCheck1 = {
      capability: "more",
      scenario: "more check 1",
      required: true,
      status: "passed" as const,
    };
    const moreCheck2 = {
      capability: "more",
      scenario: "more check 2",
      required: true,
      status: "passed" as const,
    };

    const buildWithEvidence = (
      evidence: (typeof capCheck | typeof moreCheck1 | typeof moreCheck2)[],
    ) => {
      const entity = makeEntity({
        code: "VRN-8",
        number: 8,
        hasDiff: true,
        openspecFiles: [
          {
            path: "openspec/changes/multi/proposal.md",
            body: "---\nadrs: [ADR-0001]\n---\n",
          },
        ],
        history: [
          {
            id: 1,
            key: "R1",
            decision: "approve",
            at: "2026-12-17",
            reason: "",
            hasProof: true,
            evidence,
          },
        ],
      });
      const graph = buildRealityGraph({ entities: [entity], docs });
      return graph.edgesById.get("diff:VRN-8--verifies_scenario-->adr:ADR-0001");
    };

    const orderA = buildWithEvidence([capCheck, moreCheck1, moreCheck2]);
    const orderB = buildWithEvidence([moreCheck1, moreCheck2, capCheck]);

    expect(orderA?.tier).toBe("verified");
    expect(orderA?.forwardLabel).toBe("✓ проверено 3/3");
    expect(orderB?.tier).toBe("verified");
    expect(orderB?.forwardLabel).toBe("✓ проверено 3/3");
    expect(orderA).toEqual(orderB);
  });
});
