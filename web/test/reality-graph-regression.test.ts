import { expect, test } from "bun:test";
import { createHash } from "node:crypto";
import type { ClaimView } from "@/api/generated/model";
import type { KnowledgeDoc } from "@/data/mock-desk";
import {
  buildRealityGraph,
  selectForwardHorizon,
  selectStratifiedGraph,
} from "@/lib/reality-graph";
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
  // with ADR-mediated OpenSpec links and [OpenSpec, ADR, C4, Tasks, Diff] column ordering.
  expect(result.scene.columns.slice(0, 3).map((c) => c.label)).toEqual([
    "OpenSpec",
    "ADR",
    "C4 Компоненты",
  ]);
  expect(
    createHash("sha256").update(JSON.stringify(result)).digest("hex"),
  ).toBe("1639ce71d51971a5d24044f06c960c3eeba36123f715f0e226203ef505a4f075");
});
