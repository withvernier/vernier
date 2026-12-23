import { expect, test } from "bun:test";
import { createHash } from "node:crypto";
import type { ClaimView } from "@/api/generated/model";
import type { KnowledgeDoc } from "@/data/mock-desk";
import {
  buildRealityGraph,
  selectForwardHorizon,
  selectStratifiedGraph,
} from "@/lib/reality-graph";
import { extractProposalADRs } from "@/lib/reality-graph/rules";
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
    state: "open",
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

function makeClaim(
  overrides: Partial<ClaimView> & { id: string; statement: string },
): ClaimView {
  return {
    claim_state: "unverified",
    confidentiality: "public",
    created_at: "2026-12-15T00:00:00Z",
    evidence: [],
    integrity: "trusted",
    scope: {},
    source_locator: {},
    ...overrides,
  };
}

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
        id: "desk",
        label: "HTTP и обработка команд",
        tech: "internal/desk",
        layer: "core",
        container: "server",
        codePaths: ["internal/desk", "cmd/vrn-desk"],
        capabilities: ["mail", "work-review"],
      },
      {
        id: "mail-ui",
        label: "Письма и решения",
        tech: "web/src",
        layer: "client",
        container: "mailbox",
        codePaths: ["web/src"],
        capabilities: ["mail"],
      },
      {
        id: "model",
        label: "Данные задач",
        tech: "internal/desk/tables.sql",
        layer: "storage",
        container: "postgres",
        codePaths: ["internal/desk/tables.sql"],
        capabilities: ["work-review"],
      },
    ],
    relations: [
      { from: "mail-ui", to: "desk", label: "HTTP JSON" },
      { from: "desk", to: "model", label: "SQL" },
    ],
  },
  {
    id: "live-spec-mail",
    category: "spec",
    code: "openspec/specs/mail/spec.md",
    title: "Почта",
    status: "Live",
    updated: "abc1234",
    summary: "Спека почты",
  },
  {
    id: "live-spec-work-review",
    category: "spec",
    code: "openspec/specs/work-review/spec.md",
    title: "Работа и решения",
    status: "Live",
    updated: "abc1234",
    summary: "Спека ревью",
  },
  {
    id: "live-adr-0004",
    category: "adr",
    code: "ADR-0004",
    title: "Восстановление входящих",
    status: "accepted",
    updated: "abc1234",
    summary: "ADR-0004",
    affectsC4: ["desk", "mail-ui"],
    capabilities: ["mail"],
  },
  {
    id: "live-adr-0013",
    category: "adr",
    code: "ADR-0013",
    title: "Утверждения и доказательства",
    status: "accepted",
    updated: "abc1234",
    summary: "ADR-0013",
    affectsC4: [],
    capabilities: ["work-review"],
  },
];

const nowMs = Date.parse("2026-12-17T12:00:00Z");
const baseTask = {
  code: "VRN-801",
  number: 801,
  isPending: true,
  hasDiff: true,
  paths: ["internal/desk/tables.sql", "web/src/app.tsx", "README.md"],
  unblocks: ["VRN-802", "VRN-803"],
  openspecFiles: [
    {
      path: "openspec/changes/demo/proposal.md",
      body: "---\nadrs: [ADR-0004]\n---\n",
    },
    { path: "openspec/specs/mail/spec.md", body: "Synthetic proof" },
  ],
};

test("keeps graph topology and both selectors stable at fixed time", () => {
  const entities = [
    makeEntity(baseTask),
    makeEntity({
      code: "VRN-802",
      number: 802,
      paths: ["web/src/app.tsx"],
      parentTaskId: "VRN-801",
    }),
    makeEntity({
      code: "VRN-803",
      number: 803,
      origin: "external_ai",
      paths: ["internal/desk/api.go"],
      markdownBody: "See ADR-0013.",
    }),
    ...Array.from({ length: 10 }, (_, i) =>
      makeEntity({ code: `VRN-${810 + i}`, number: 810 + i, hasDiff: true }),
    ),
  ];
  const claims = Array.from({ length: 8 }, (_, i) =>
    makeClaim({
      id: `synthetic-${i}`,
      statement: `Check ${i}`,
      claim_state: i < 4 ? "contradicted" : "verified",
      scope: { task_ids: ["VRN-801"] },
    }),
  );
  const compute = () => {
    const graph = buildRealityGraph({ entities, docs: BASE_DOCS, claims });
    const scene = selectStratifiedGraph(graph, {
      anchorNodeId: "plan:VRN-801",
      openTrailNodeIds: ["adr:ADR-0004", "plan:VRN-801", "task:VRN-803"],
      width: 1200,
      height: 680,
    });
    const horizon = selectForwardHorizon(graph, {
      anchorNodeId: "task:VRN-801",
      openTrailNodeIds: ["task:VRN-802"],
      lens: "architecture",
      cap: 3,
      nowMs,
    });
    const externalHorizon = selectForwardHorizon(graph, {
      anchorNodeId: "task:VRN-803",
      openTrailNodeIds: [],
      lens: "work",
      nowMs,
    });
    return {
      edges: [...graph.edgesById.values()],
      scene,
      horizon,
      externalHorizon,
    };
  };

  const result = compute();
  expect(compute()).toEqual(result);
  expect(
    result.scene.columns.find((c) => c.label === "Активные задачи")?.count,
  ).toBe(8);
  expect(result.scene.columns.find((c) => c.label === "Дифф и ≠")?.count).toBe(
    7,
  );
  expect(result.scene.nodes.find((n) => n.isFocused)?.node.id).toBe(
    "task:VRN-801",
  );
  expect(result.horizon.items.map((item) => item.tier)).toEqual([
    "conflict",
    "conflict",
    "conflict",
  ]);
  expect(
    result.externalHorizon.allItems.some(
      (item) =>
        item.node.id === "c4:desk" && item.edge.integrity === "untrusted",
    ),
  ).toBe(true);
  expect(
    result.externalHorizon.allItems.some(
      (item) => item.node.id === "adr:ADR-0004" && item.hops === 2,
    ),
  ).toBe(false);

  // The baseline digest covers the complete ordered edge list, geometry, and horizon results
  // with ADR-mediated OpenSpec links, direct task:VRN-N routing (no ghost plan:VRN-N node),
  // and [OpenSpec, ADR, C4, Tasks, Diff] column ordering.
  expect(result.scene.columns.slice(0, 3).map((c) => c.label)).toEqual([
    "OpenSpec",
    "ADR",
    "C4 Компоненты",
  ]);
  expect(
    createHash("sha256").update(JSON.stringify(result)).digest("hex"),
  ).toBe("c5feaeb2eb12fd543b4dd1a477180948f848814390e61ce15471e021e0e9d39f");
});

test("extractProposalADRs parses YAML block lists, flow lists, and scalar values", () => {
  const blockProposal = [
    "---",
    "change: vrn-572",
    "adrs:",
    "  - ADR-0001",
    '  - "adr-0004" # inbox recovery',
    "  - 'ADR-0005'",
    "  - ADR-0001",
    "capabilities:",
    "  - mail",
    "---",
    "# Proposal",
  ].join("\n");
  expect(extractProposalADRs(blockProposal)).toEqual([
    "ADR-0001",
    "ADR-0004",
    "ADR-0005",
  ]);

  expect(
    extractProposalADRs("---\nadrs: [ADR-0004, 'adr-0013'] # inline\n---\n"),
  ).toEqual(["ADR-0004", "ADR-0013"]);
  expect(extractProposalADRs('---\nadrs: "adr-0004" # single\n---\n')).toEqual([
    "ADR-0004",
  ]);
  expect(extractProposalADRs("---\nadrs: []\n---\n")).toEqual([]);

  const blockTask = makeEntity({
    code: "VRN-901",
    number: 901,
    state: "in_progress",
    openspecFiles: [
      { path: "openspec/changes/block/proposal.md", body: blockProposal },
      { path: "openspec/changes/block/specs/mail/spec.md", body: "## ADDED" },
    ],
  });
  const graph = buildRealityGraph({ entities: [blockTask], docs: BASE_DOCS });
  expect(graph.nodesById.has("plan:VRN-901")).toBe(false);
  expect(
    graph.edgesById.has("task:VRN-901--references_adr-->adr:ADR-0004"),
  ).toBe(true);
  expect(
    graph.adrMediation.findings.filter((f) => f.kind === "work_unmediated"),
  ).toEqual([]);
  expect(
    graph.edgesById.has("task:VRN-901--modifies_capability-->spec:mail"),
  ).toBe(false);
});

test("mediates work and OOB spec edits via touchedC4Ids and docs/adr paths", () => {
  const viaC4Task = makeEntity({
    code: "VRN-902",
    number: 902,
    state: "in_progress",
    paths: ["internal/desk/api.go"],
    openspecFiles: [
      { path: "openspec/changes/c4-med/specs/mail/spec.md", body: "## MODIFIED" },
    ],
  });
  const viaAdrPathTask = makeEntity({
    code: "VRN-903",
    number: 903,
    state: "in_progress",
    parts: [
      {
        key: "p1",
        text: "Update ADR and spec",
        state: "open",
        paths: ["docs/adr/ADR-0004-inbox-recovery.md"],
        requiredChecks: [],
      },
    ],
    openspecFiles: [
      { path: "openspec/changes/adr-path/specs/mail/spec.md", body: "## ADDED" },
    ],
  });
  const oobViaC4 = makeEntity({
    code: "MAIL-904",
    number: 904,
    origin: "external_human",
    isPending: true,
    state: "pending",
    oobCommit: {
      id: 904,
      repo: "vernier",
      branch: "main",
      commitSha: "abcdef123456",
      author: "dev",
      committedAt: "2026-12-17T10:00:00Z",
      subject: "update mail spec via desk",
      files: ["openspec/specs/mail/spec.md"],
      affectedC4: ["desk"],
      affectedSpecs: ["openspec/specs/mail/spec.md"],
      affectedAdrs: [],
      activeTaskOverlaps: [],
      status: "unreviewed",
      detectedAt: "2026-12-17T10:01:00Z",
    },
  });

  const graph = buildRealityGraph({
    entities: [viaC4Task, viaAdrPathTask, oobViaC4],
    docs: BASE_DOCS,
  });
  expect(
    graph.adrMediation.findings.filter((f) => f.kind === "work_unmediated"),
  ).toEqual([]);
  expect(
    [...graph.edgesById.values()].filter(
      (e) =>
        e.unmediatedAdrBypass &&
        (e.from.includes("902") ||
          e.from.includes("903") ||
          e.from.includes("904")),
    ),
  ).toEqual([]);
});

test("keeps live work_unmediated conflict for active tasks and unmediated OOB commits", () => {
  const activeUnmediated = makeEntity({
    code: "VRN-905",
    number: 905,
    state: "in_progress",
    hasDiff: true,
    paths: ["internal/desk/api.go"],
    openspecFiles: [
      {
        path: "openspec/changes/live-gap/specs/work-review/spec.md",
        body: "## MODIFIED",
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
            capability: "work-review",
            scenario: "live check",
            status: "passed",
            required: true,
          },
        ],
      },
    ],
  });
  const oobUnmediated = makeEntity({
    code: "MAIL-906",
    number: 906,
    origin: "external_human",
    isPending: true,
    state: "pending",
    oobCommit: {
      id: 906,
      repo: "vernier",
      branch: "main",
      commitSha: "999988887777",
      author: "dev",
      committedAt: "2026-12-17T10:00:00Z",
      subject: "direct spec edit without adr",
      files: ["openspec/specs/work-review/spec.md"],
      affectedC4: [],
      affectedSpecs: ["openspec/specs/work-review/spec.md"],
      affectedAdrs: [],
      activeTaskOverlaps: [],
      status: "unreviewed",
      detectedAt: "2026-12-17T10:01:00Z",
    },
  });

  const graph = buildRealityGraph({
    entities: [activeUnmediated, oobUnmediated],
    docs: BASE_DOCS,
  });

  const taskBypass = graph.edgesById.get(
    "task:VRN-905--modifies_capability-->spec:work-review",
  );
  expect(taskBypass?.tier).toBe("conflict");
  expect(taskBypass?.unmediatedAdrBypass).toBe(true);

  const diffBypass = graph.edgesById.get(
    "diff:VRN-905--verifies_scenario-->spec:work-review",
  );
  expect(diffBypass?.tier).toBe("conflict");
  expect(diffBypass?.unmediatedAdrBypass).toBe(true);

  const oobBypass = graph.edgesById.get(
    "task:MAIL-906--modifies_capability-->spec:work-review",
  );
  expect(oobBypass?.tier).toBe("conflict");
  expect(oobBypass?.unmediatedAdrBypass).toBe(true);

  const workFindings = graph.adrMediation.findings.filter(
    (f) => f.kind === "work_unmediated",
  );
  expect(workFindings).toEqual([
    { from: "task:VRN-905", to: "spec:work-review", kind: "work_unmediated" },
    { from: "diff:VRN-905", to: "spec:work-review", kind: "work_unmediated" },
    { from: "task:MAIL-906", to: "spec:work-review", kind: "work_unmediated" },
  ]);
});

test("routes completed historical tasks through governing ADRs as inferred while keeping orphan spec gaps", () => {
  const docsWithOrphan: KnowledgeDoc[] = [
    ...BASE_DOCS,
    {
      id: "live-spec-orphan",
      category: "spec",
      code: "openspec/specs/orphan-cap/spec.md",
      title: "Orphan Capability",
      status: "Live",
      updated: "abc1234",
      summary: "Spec without governing ADR",
    },
  ];
  const completedGoverned = makeEntity({
    code: "VRN-907",
    number: 907,
    state: "evidence_complete",
    hasDiff: true,
    openspecFiles: [
      {
        path: "openspec/changes/legacy/specs/work-review/spec.md",
        body: "## MODIFIED",
      },
    ],
    history: [
      {
        id: 2,
        key: "R1",
        decision: "approve",
        at: "2026-12-17",
        reason: "",
        hasProof: true,
        evidence: [
          {
            capability: "work-review",
            scenario: "historical check",
            status: "passed",
            required: true,
          },
        ],
      },
    ],
  });
  const completedOrphan = makeEntity({
    code: "VRN-908",
    number: 908,
    state: "done",
    closedStatus: "done",
    openspecFiles: [
      {
        path: "openspec/changes/legacy-orphan/specs/orphan-cap/spec.md",
        body: "## ADDED",
      },
    ],
  });

  const graph = buildRealityGraph({
    entities: [completedGoverned, completedOrphan],
    docs: docsWithOrphan,
  });

  const histTaskEdge = graph.edgesById.get(
    "task:VRN-907--references_adr-->adr:ADR-0013",
  );
  expect(histTaskEdge?.tier).toBe("inferred");
  expect(histTaskEdge?.unmediatedAdrBypass).toBeUndefined();

  const histDiffEdge = graph.edgesById.get(
    "diff:VRN-907--verifies_scenario-->adr:ADR-0013",
  );
  expect(histDiffEdge?.tier).toBe("inferred");
  expect(histDiffEdge?.unmediatedAdrBypass).toBeUndefined();

  expect(
    graph.edgesById.has("task:VRN-907--modifies_capability-->spec:work-review"),
  ).toBe(false);
  expect(
    graph.edgesById.has("diff:VRN-907--verifies_scenario-->spec:work-review"),
  ).toBe(false);

  const orphanEdge = graph.edgesById.get(
    "task:VRN-908--modifies_capability-->spec:orphan-cap",
  );
  expect(orphanEdge?.tier).toBe("conflict");
  expect(orphanEdge?.unmediatedAdrBypass).toBe(true);

  const workFindings = graph.adrMediation.findings.filter(
    (f) => f.kind === "work_unmediated",
  );
  expect(workFindings).toEqual([
    { from: "task:VRN-908", to: "spec:orphan-cap", kind: "work_unmediated" },
  ]);
});
