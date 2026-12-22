import { describe, expect, test } from "bun:test";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { buildActiveCollisionsMap } from "@/features/desk/stream-sheet-filters";
import { reuseUnchangedEntities, type StreamEntity } from "@/lib/stream-items";
import { buildCausalWavesGraph } from "./causal-waves";
import { detectStreamCollisions } from "./collisions";
import { collectEntityPaths, isOpenEntity, pathsOverlap } from "./paths";
import type { StreamCollision } from "./types";

function makeEntity(
  index: number,
  overrides: Partial<StreamEntity> = {},
): StreamEntity {
  const num = index + 1;
  return {
    id: `e-${num}`,
    code: `VRN-${num}`,
    number: num,
    title: `Task ${num}`,
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    isPending: false,
    state: "running",
    unread: false,
    time: "10:00",
    author: "agent",
    summary: "",
    branch: `feat/vrn-${num}`,
    parentTaskId: null,
    paths: [`src/mod-${index}/file.ts`],
    unblocks: [],
    openspecFiles: [],
    parts: [],
    runs: [],
    inputChecks: [],
    history: [],
    letters: [],
    timeline: [],
    markdownBody: "",
    hasConversation: false,
    hasDiff: false,
    ...overrides,
  };
}

function attachPathGetterSpy(
  entities: StreamEntity[],
  onRead: () => void,
): void {
  for (const entity of entities) {
    const value = entity.paths;
    Object.defineProperty(entity, "paths", {
      configurable: true,
      enumerable: true,
      get() {
        onRead();
        return value;
      },
    });
  }
}

function referenceExactFileOverlap(p1: string, p2: string): string | null {
  const a = p1.replace(/^\.\//, "").trim();
  const b = p2.replace(/^\.\//, "").trim();
  if (!a || !b || a.endsWith("/") || b.endsWith("/")) return null;
  return a === b ? a : null;
}

function referenceSharedPaths(
  paList: string[],
  pbList: string[],
  requireExactFile: boolean,
): string[] {
  const shared = new Set<string>();
  for (const pa of paList) {
    for (const pb of pbList) {
      if (requireExactFile) {
        const match = referenceExactFileOverlap(pa, pb);
        if (match) shared.add(match);
      } else if (pathsOverlap(pa, pb)) {
        shared.add(pa.length >= pb.length ? pa : pb);
      }
    }
  }
  return [...shared];
}

function referenceCollisionForPair(
  a: StreamEntity,
  paList: string[],
  b: StreamEntity,
  pbList: string[],
): StreamCollision | null {
  const aOobMail =
    Boolean(a.oobCommit) && (a.code.startsWith("MAIL-") || !a.taskItem);
  const bOobMail =
    Boolean(b.oobCommit) && (b.code.startsWith("MAIL-") || !b.taskItem);
  if (aOobMail && bOobMail) return null;

  const hasOob = Boolean(a.oobCommit || b.oobCommit);
  const isOobPair = aOobMail || bOobMail;
  const requireExactFile =
    hasOob || a.code.startsWith("MAIL-") || b.code.startsWith("MAIL-");

  const sharedList = referenceSharedPaths(paList, pbList, requireExactFile);
  if (sharedList.length === 0) return null;

  const isLive =
    a.runs.length > 0 ||
    b.runs.length > 0 ||
    Boolean(a.liveRef?.merge || b.liveRef?.merge) ||
    (a.isPending && a.level === "L4") ||
    (b.isPending && b.level === "L4") ||
    (a.isPending && Boolean(a.part)) ||
    (b.isPending && Boolean(b.part));

  const kind: StreamCollision["kind"] = isOobPair
    ? "oob_overlap"
    : isLive
      ? "active_run"
      : hasOob
        ? "oob_overlap"
        : "planned_overlap";

  return {
    id: [a.code, b.code].sort().join("::"),
    aCode: a.code,
    bCode: b.code,
    sharedPaths: sharedList.slice(0, 4),
    kind,
  };
}

function referenceDetectStreamCollisions(
  entities: StreamEntity[],
): StreamCollision[] {
  const open = entities.filter(isOpenEntity);
  const collisions: StreamCollision[] = [];
  const seen = new Set<string>();

  for (let i = 0; i < open.length; i++) {
    const a = open[i];
    const paList = collectEntityPaths(a);
    if (paList.length === 0) continue;

    for (let j = i + 1; j < open.length; j++) {
      const b = open[j];
      const pbList = collectEntityPaths(b);
      if (pbList.length === 0) continue;

      const collision = referenceCollisionForPair(a, paList, b, pbList);
      if (!collision || seen.has(collision.id)) continue;
      seen.add(collision.id);
      collisions.push(collision);
    }
  }

  const rank = { active_run: 0, oob_overlap: 1, planned_overlap: 2 } as const;
  return collisions.sort(
    (x, y) =>
      rank[x.kind] - rank[y.kind] || y.sharedPaths.length - x.sharedPaths.length,
  );
}

function buildTaskOverlapCorpus(): StreamEntity[] {
  return [
    makeEntity(0, {
      code: "VRN-101",
      paths: ["./src/auth/login.ts", " src/shared/util.ts "],
    }),
    makeEntity(1, {
      code: "VRN-102",
      paths: ["src/auth/login.ts", "src/shared/util.ts"],
      runs: [{ id: "r1", status: "running" } as never],
    }),
    makeEntity(2, {
      code: "VRN-103",
      paths: ["web/src/features/", "./web/src/lib/"],
    }),
    makeEntity(3, {
      code: "VRN-104",
      paths: ["web/src/features/desk/sheet.tsx", "web/src/features2/other.tsx"],
    }),
    makeEntity(4, {
      code: "VRN-105",
      paths: ["web/src/features/desk/", "web/src/lib/collisions.ts"],
      isPending: true,
      level: "L4",
    }),
    makeEntity(5, {
      code: "VRN-106",
      paths: ["pkg/done.go", "pkg/active.go"],
      parts: [
        { id: "R1", state: "accepted", paths: ["pkg/done.go"] } as never,
        { id: "R2", state: "running", paths: ["pkg/active.go"] } as never,
      ],
    }),
    makeEntity(6, { code: "VRN-107", paths: ["pkg/done.go"] }),
    makeEntity(7, {
      code: "VRN-108",
      paths: ["pkg/active.go"],
      isPending: true,
      part: "R1",
    }),
    makeEntity(8, {
      code: "VRN-109",
      kind: "merge",
      level: "L4",
      isPending: true,
      paths: ["pkg/merged-part.go"],
      parts: [
        { id: "R1", state: "accepted", paths: ["pkg/merged-part.go"] } as never,
      ],
    }),
    makeEntity(9, { code: "VRN-110", paths: ["pkg/merged-part.go"] }),
  ];
}

function buildOobAndEdgeCorpus(): StreamEntity[] {
  return [
    makeEntity(10, {
      code: "MAIL-1",
      paths: [],
      oobCommit: {
        sha: "aaa111",
        status: "open",
        files: ["src/auth/login.ts", "web/src/features/desk/sheet.tsx"],
      } as never,
    }),
    makeEntity(11, {
      code: "MAIL-2",
      paths: [],
      oobCommit: {
        sha: "bbb222",
        status: "open",
        files: ["src/auth/login.ts"],
      } as never,
    }),
    makeEntity(12, {
      code: "OOB-3",
      paths: [],
      oobCommit: {
        sha: "ccc333",
        status: "open",
        files: ["web/src/features/only-dir-parent.ts"],
      } as never,
    }),
    makeEntity(13, {
      code: "VRN-114",
      paths: ["src/hybrid.ts"],
      taskItem: { id: "t-114", title: "Hybrid" } as never,
      oobCommit: {
        sha: "ddd444",
        status: "open",
        files: ["src/hybrid.ts"],
      } as never,
    }),
    makeEntity(14, { code: "VRN-115", paths: ["src/hybrid.ts"] }),
    makeEntity(15, {
      code: "MAIL-99",
      paths: [],
      oobCommit: {
        sha: "eee555",
        status: "resolved",
        files: ["src/auth/login.ts"],
      } as never,
    }),
    makeEntity(16, { code: "VRN-116", state: "done", paths: ["src/auth/login.ts"] }),
    makeEntity(17, { code: "VRN-117", kind: "group", paths: ["src/auth/login.ts"] }),
    makeEntity(18, {
      code: "VRN-118",
      paths: ["bulk/f1.ts", "bulk/f2.ts", "bulk/f3.ts", "bulk/f4.ts", "bulk/f5.ts"],
    }),
    makeEntity(19, {
      code: "VRN-119",
      paths: ["bulk/f1.ts", "bulk/f2.ts", "bulk/f3.ts", "bulk/f4.ts", "bulk/f5.ts"],
    }),
    makeEntity(20, { code: "VRN-101", paths: ["src/auth/login.ts"] }),
  ];
}

describe("detectStreamCollisions performance and cache stability", () => {
  test("unread change on 1 of 400 tasks reuses cached collisions without pairwise recomputation", () => {
    const count = 400;
    const rows = Array.from({ length: count }, (_, i) =>
      makeEntity(i, {
        paths:
          i === 250
            ? ["src/mod-10/file.ts", "src/mod-250/extra.ts"]
            : [`src/mod-${i}/file.ts`, `src/mod-${i}/helper.ts`],
        runs: i === 10 ? [{ id: "run-1", status: "running" } as never] : [],
      }),
    );

    let reads = 0;
    attachPathGetterSpy(rows, () => {
      reads += 1;
    });

    const cold = detectStreamCollisions(rows);
    expect(cold).toHaveLength(1);
    expect(cold[0]?.id).toBe("VRN-11::VRN-251");
    expect(cold[0]?.kind).toBe("active_run");
    expect(reads).toBe(count);

    reads = 0;
    const warm = detectStreamCollisions(rows);
    expect(warm).toBe(cold);
    expect(reads).toBe(0);

    reads = 0;
    const shallowCopy = [...rows];
    const fromCopy = detectStreamCollisions(shallowCopy);
    expect(fromCopy).toBe(cold);
    expect(reads).toBeLessThanOrEqual(count);

    const activeMapBefore = buildActiveCollisionsMap(rows);

    const fresh = Array.from({ length: count }, (_, i) =>
      makeEntity(i, {
        unread: i === 0,
        paths:
          i === 250
            ? ["src/mod-10/file.ts", "src/mod-250/extra.ts"]
            : [`src/mod-${i}/file.ts`, `src/mod-${i}/helper.ts`],
        runs: i === 10 ? [{ id: "run-1", status: "running" } as never] : [],
      }),
    );
    const afterUnread = reuseUnchangedEntities(rows, fresh);
    expect(afterUnread).not.toBe(rows);
    expect(afterUnread.filter((e, i) => e === rows[i])).toHaveLength(count - 1);

    const changedItem = afterUnread[0];
    const changedPaths = changedItem.paths;
    Object.defineProperty(changedItem, "paths", {
      configurable: true,
      enumerable: true,
      get() {
        reads += 1;
        return changedPaths;
      },
    });

    reads = 0;
    const afterUnreadResult = detectStreamCollisions(afterUnread);
    expect(afterUnreadResult).toBe(cold);
    expect(reads).toBeLessThanOrEqual(count);

    const activeMapAfter = buildActiveCollisionsMap(afterUnread);
    expect(activeMapAfter).toBe(activeMapBefore);
  });

  test("closing a task, changing a path, or changing live status invalidates the cache immediately", () => {
    const a = makeEntity(0, { paths: ["src/shared/core.ts"] });
    const b = makeEntity(1, { paths: ["src/shared/core.ts"] });
    const initial = [a, b];

    const col1 = detectStreamCollisions(initial);
    expect(col1).toHaveLength(1);
    expect(col1[0]?.kind).toBe("planned_overlap");

    // Closing task b removes the collision
    const closedList = [a, { ...b, state: "done" }];
    const colClosed = detectStreamCollisions(closedList);
    expect(colClosed).toHaveLength(0);

    // Reopening task b restores the collision
    const reopenedList = [a, { ...b, state: "running" }];
    expect(detectStreamCollisions(reopenedList)).toHaveLength(1);

    // Changing path removes the collision
    const pathChangedList = [a, { ...b, paths: ["src/other/file.ts"] }];
    expect(detectStreamCollisions(pathChangedList)).toHaveLength(0);

    // Adding an active run promotes planned_overlap to active_run
    const liveList = [
      a,
      { ...b, runs: [{ id: "run-42", status: "running" } as never] },
    ];
    const colLive = detectStreamCollisions(liveList);
    expect(colLive).toHaveLength(1);
    expect(colLive[0]?.kind).toBe("active_run");

    // Accepting a part drops its exclusive path from collisions
    const withActivePart = [
      makeEntity(10, {
        paths: ["src/part-a.ts", "src/part-b.ts"],
        parts: [
          { id: "P1", state: "in_progress", paths: ["src/part-a.ts"] } as never,
          { id: "P2", state: "in_progress", paths: ["src/part-b.ts"] } as never,
        ],
      }),
      makeEntity(11, { paths: ["src/part-a.ts"] }),
    ];
    expect(detectStreamCollisions(withActivePart)).toHaveLength(1);

    const withAcceptedPart = [
      makeEntity(10, {
        paths: ["src/part-a.ts", "src/part-b.ts"],
        parts: [
          { id: "P1", state: "accepted", paths: ["src/part-a.ts"] } as never,
          { id: "P2", state: "in_progress", paths: ["src/part-b.ts"] } as never,
        ],
      }),
      makeEntity(11, { paths: ["src/part-a.ts"] }),
    ];
    expect(detectStreamCollisions(withAcceptedPart)).toHaveLength(0);
  });

  test("full equivalence with pairwise reference across exact files, directory prefixes, closed parts, active runs, and OOB commits", () => {
    const corpus = [...buildTaskOverlapCorpus(), ...buildOobAndEdgeCorpus()];
    const expected = referenceDetectStreamCollisions(corpus);
    const actual = detectStreamCollisions(corpus);
    expect(actual).toEqual(expected);

    const reversed = [...corpus].reverse();
    expect(detectStreamCollisions(reversed)).toEqual(
      referenceDetectStreamCollisions(reversed),
    );
  });

  test("buildCausalWavesGraph does not bust detectStreamCollisions cache", () => {
    const count = 400;
    const rows = Array.from({ length: count }, (_, i) =>
      makeEntity(i, {
        paths:
          i === 1 ? ["src/mod-0/file.ts"] : [`src/mod-${i}/file.ts`],
      }),
    );

    let reads = 0;
    attachPathGetterSpy(rows, () => {
      reads += 1;
    });

    // Warm collision cache first
    const collisions = detectStreamCollisions(rows);
    expect(collisions).toHaveLength(1);
    expect(reads).toBe(count);

    // Building causal waves reuses detectStreamCollisions(rows) with 0 collision reads
    // (only 1 read per open node inside computeEntityBlastRadius)
    reads = 0;
    const layout1 = buildCausalWavesGraph(rows, []);
    expect(reads).toBe(count);
    expect(
      layout1.edges.some((edge) => edge.kind === "planned_overlap"),
    ).toBe(true);

    // Changing docs re-runs buildCausalWavesGraph without invalidating collision cache
    const docs: KnowledgeDoc[] = [
      {
        id: "doc-1",
        title: "Arch",
        c4Nodes: [{ id: "c4-1", name: "Mod0", codePaths: ["src/mod-0"] }],
      } as never,
    ];
    reads = 0;
    const layout2 = buildCausalWavesGraph(rows, docs);
    expect(reads).toBe(count);
    expect(layout2.edges).toEqual(layout1.edges);

    // detectStreamCollisions(rows) is still warm after buildCausalWavesGraph
    reads = 0;
    expect(detectStreamCollisions(rows)).toBe(collisions);
    expect(reads).toBe(0);

    // Cold buildCausalWavesGraph populates detectStreamCollisions cache for subsequent calls
    const freshRows = Array.from({ length: count }, (_, i) =>
      makeEntity(i, {
        code: `NEW-${i + 1}`,
        paths: [`pkg/item-${i}/index.ts`],
      }),
    );
    reads = 0;
    attachPathGetterSpy(freshRows, () => {
      reads += 1;
    });
    buildCausalWavesGraph(freshRows, []);
    // 400 reads in detectStreamCollisions + 400 reads in computeEntityBlastRadius
    expect(reads).toBe(count * 2);

    reads = 0;
    expect(detectStreamCollisions(freshRows)).toEqual([]);
    expect(reads).toBe(0);
  });
});
