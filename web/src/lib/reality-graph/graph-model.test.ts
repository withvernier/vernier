import { expect, test } from "bun:test";
import { createHash } from "node:crypto";
import type { DeskOobCommit } from "@/data/mock-desk-types";
import { buildRealityGraph, selectEgoGraph } from "@/lib/reality-graph";
import { BASE_DOCS, makeEntity } from "../../../test/helpers/graph-test-fixtures";

function makeOobCommit(overrides: Partial<DeskOobCommit> = {}): DeskOobCommit {
  return {
    id: 1,
    repo: "vernier",
    branch: "main",
    commitSha: "deadbeef12345678",
    author: "dev",
    committedAt: "2026-12-15T10:00:00Z",
    subject: "direct commit on main",
    files: ["web/src/app.tsx"],
    affectedC4: [],
    affectedSpecs: [],
    affectedAdrs: [],
    activeTaskOverlaps: [],
    status: "pending",
    detectedAt: "2026-12-15T10:01:00Z",
    ...overrides,
  };
}

test("preserves ordered architecture edges and the ego scene on fixed data", () => {
  const entities = [
    makeEntity({
      code: "VRN-801",
      number: 801,
      hasDiff: true,
      isPending: true,
      paths: ["internal/desk/tables.sql", "web/src/app.tsx"],
      unblocks: ["VRN-802"],
    }),
    makeEntity({ code: "VRN-802", number: 802, paths: ["web/src/app.tsx"] }),
    makeEntity({
      code: "VRN-803",
      number: 803,
      origin: "external_ai",
      paths: ["internal/desk/api.go"],
    }),
  ];
  const docs = BASE_DOCS.map((doc) =>
    doc.category !== "c4"
      ? doc
      : {
          ...doc,
          relations: [
            { from: "mail-ui", to: "desk", label: "HTTP JSON" },
            { from: "desk", to: "model", label: "SQL" },
            { from: "model", to: "desk", label: "Expected import" },
          ],
        },
  );
  const graph = buildRealityGraph({
    entities,
    docs,
    reflexion: {
      ok: false,
      observed_edges: 2,
      convergences: [
        { from: "mail-ui", to: "desk", samples: ["synthetic/http.ts:10"] },
      ],
      divergences: [
        { from: "mail-ui", to: "model", samples: ["synthetic/layout.ts:2"] },
      ],
      uninstrumented: [{ from: "desk", to: "model", samples: [] }],
      absences: [
        { from: "model", to: "desk", samples: [] },
        { from: "model", to: "mail-ui", samples: [] },
      ],
    },
  });
  const scene = selectEgoGraph(graph, {
    anchorNodeId: "task:VRN-801",
    openTrailNodeIds: ["c4:mail-ui", "adr:ADR-0004", "task:VRN-801"],
    width: 1200,
    height: 680,
    lens: "architecture",
  });
  const fallback = selectEgoGraph(graph, {
    anchorNodeId: "task:missing",
    openTrailNodeIds: [],
    lens: "work",
  });
  const architectureEdges = [...graph.edgesById.values()].filter(
    (edge) => edge.c4Status,
  );
  expect(architectureEdges.map((edge) => edge.c4Status)).toEqual([
    "verified",
    "runtime",
    "runtime",
    "divergence",
    "missing",
  ]);
  expect(scene.nodes.find((entry) => entry.isFocused)?.node.id).toBe(
    "task:VRN-801",
  );
  expect(scene.edges.map((edge) => edge.id)).toContain(
    "ft:task:VRN-801->c4:mail-ui",
  );
  expect(fallback.nodes).toHaveLength(1);
  // Captured after ADR-mediated OpenSpec routing and removal of ghost plan:VRN-N
  // nodes, including ordered nodes, labels, trust, scopes, provenance and coordinates.
  const signature = createHash("sha256")
    .update(JSON.stringify({ architectureEdges, scene, fallback }))
    .digest("hex");
  expect(signature).toBe(
    "bd27ec3df7dde01c0917c398782464127fbda091fa72433b23f0ee8536ef754d",
  );
});

test("suppresses synthetic collision for an older OOB commit against a newer task", () => {
  const staleOob = makeEntity({
    code: "MAIL-10",
    number: 10,
    origin: "external_human",
    isPending: true,
    paths: ["web/src/app.tsx"],
    oobCommit: makeOobCommit({
      committedAt: "2026-12-15T10:00:00Z",
      detectedAt: "2026-12-15T10:01:00Z",
      files: ["web/src/app.tsx"],
      activeTaskOverlaps: [],
      status: "pending",
    }),
  });
  const newerTask = makeEntity({
    code: "VRN-546",
    number: 546,
    isPending: true,
    paths: ["web/src/app.tsx"],
    lastActivityAt: "2026-12-18T14:00:00Z",
    letters: [
      {
        id: 652,
        parent: null,
        sender: "Агент",
        title: "Новая задача",
        body: "",
        createdAt: "2026-12-18T09:00:00Z",
        timeLabel: "18 дек",
        status: "accepted",
      },
    ],
  });

  const graph = buildRealityGraph({
    entities: [staleOob, newerTask],
    docs: BASE_DOCS,
  });
  const collisionEdges = [...graph.edgesById.values()].filter(
    (edge) => edge.kind === "concurrent_touch",
  );
  expect(collisionEdges).toHaveLength(0);
});

test("keeps collision for a fresh OOB commit after task creation or explicit activeTaskOverlaps", () => {
  const freshOob = makeEntity({
    code: "MAIL-11",
    number: 11,
    origin: "external_human",
    isPending: true,
    paths: ["web/src/app.tsx"],
    oobCommit: makeOobCommit({
      id: 2,
      commitSha: "cafebabe12345678",
      committedAt: "2026-12-18T12:00:00Z",
      detectedAt: "2026-12-18T12:01:00Z",
      files: ["web/src/app.tsx"],
      activeTaskOverlaps: [],
      status: "pending",
    }),
  });
  const reportedOldOob = makeEntity({
    code: "MAIL-12",
    number: 12,
    origin: "external_human",
    isPending: true,
    paths: ["web/src/other.tsx"],
    oobCommit: makeOobCommit({
      id: 3,
      commitSha: "1234abcd5678ef90",
      committedAt: "2026-12-15T10:00:00Z",
      detectedAt: "2026-12-15T10:01:00Z",
      files: ["web/src/other.tsx"],
      activeTaskOverlaps: [
        { taskKey: "VRN-546", overlappingPaths: ["web/src/other.tsx"] },
      ],
      status: "pending",
    }),
  });
  const task = makeEntity({
    code: "VRN-546",
    number: 546,
    isPending: true,
    paths: ["web/src/app.tsx", "web/src/other.tsx"],
    lastActivityAt: "2026-12-18T15:00:00Z",
    letters: [
      {
        id: 653,
        parent: null,
        sender: "Агент",
        title: "Активная задача",
        body: "",
        createdAt: "2026-12-18T09:00:00Z",
        timeLabel: "18 дек",
        status: "accepted",
      },
    ],
  });

  const graph = buildRealityGraph({
    entities: [freshOob, reportedOldOob, task],
    docs: BASE_DOCS,
  });
  const collisionEdges = [...graph.edgesById.values()].filter(
    (edge) => edge.kind === "concurrent_touch",
  );
  expect(
    collisionEdges.map((edge) => `${edge.from}->${edge.to}`).sort(),
  ).toEqual(["task:MAIL-11->task:VRN-546", "task:MAIL-12->task:VRN-546"]);
  expect(
    collisionEdges.every(
      (edge) => edge.provenance.source === "git_oob_watcher",
    ),
  ).toBe(true);
});

test("excludes acknowledged, dismissed, and resolved OOB commits from active collisions", () => {
  const task = makeEntity({
    code: "VRN-546",
    number: 546,
    isPending: true,
    paths: ["web/src/app.tsx"],
    lastActivityAt: "2026-12-18T09:00:00Z",
  });
  const resolvedStatuses = ["acknowledged", "dismissed", "resolved"] as const;
  const oobEntities = resolvedStatuses.map((status, index) =>
    makeEntity({
      code: `MAIL-${20 + index}`,
      number: 20 + index,
      origin: "external_human",
      isPending: true,
      paths: ["web/src/app.tsx"],
      oobCommit: makeOobCommit({
        id: 20 + index,
        commitSha: `aaaa000${index}12345678`,
        committedAt: "2026-12-18T12:00:00Z",
        detectedAt: "2026-12-18T12:01:00Z",
        files: ["web/src/app.tsx"],
        activeTaskOverlaps: [
          { taskKey: "VRN-546", overlappingPaths: ["web/src/app.tsx"] },
        ],
        status,
      }),
    }),
  );

  const graph = buildRealityGraph({
    entities: [task, ...oobEntities],
    docs: BASE_DOCS,
  });
  const collisionEdges = [...graph.edgesById.values()].filter(
    (edge) => edge.kind === "concurrent_touch",
  );
  expect(collisionEdges).toHaveLength(0);
  for (const oob of oobEntities) {
    expect(graph.nodesById.get(`task:${oob.code}`)?.isArchived).toBe(true);
  }
});
