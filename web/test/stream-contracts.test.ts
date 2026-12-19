import { describe, expect, it } from "bun:test";
import type { DeskInboxItem, DeskReviewItem, DeskTaskItem } from "@/api/use-desk-data";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { buildRawDiffFiles, parsePatchToLines } from "@/features/stream/stream-diff-data";
import {
  buildDiffCommentsByFile,
  collectEntityDiffTargets,
  resolveEntityGitDiffTarget,
} from "@/features/stream/stream-diff-pane";
import { parsePlanRows, summarizePlanOrText } from "@/lib/plan-rows";
import { buildRealityGraph, extractAffectedPlanContext } from "@/lib/reality-graph";
import {
  buildStreamEntities,
  computeEntityProgress,
  entityStateMeta,
} from "@/lib/stream-items";

function makeTask(overrides: Partial<DeskTaskItem>): DeskTaskItem {
  return {
    id: "t-1",
    code: "VRN-100",
    number: 100,
    title: "Задача",
    kind: "task",
    parent: null,
    state: "in_progress",
    risk: "low",
    branch: "feat/vrn-100",
    parts: [],
    runs: [],
    inputChecks: [],
    letters: [],
    history: [],
    unblocks: [],
    ...overrides,
  };
}

function makeInbox(overrides: Partial<DeskInboxItem>): DeskInboxItem {
  return {
    id: "in-1",
    task: "VRN-100",
    title: "Запрос",
    kind: "decision",
    level: "L2",
    risk: "medium",
    riskReason: "План L2",
    unread: true,
    status: "pending",
    author: "codex",
    time: "10м",
    summary: "Сводка",
    body: ["Текст"],
    messages: [],
    unblocks: [],
    paths: [],
    timeline: [],
    ...overrides,
  };
}

describe("stream entities and plan contracts", () => {
  it("groups parent and child tasks and computes child completion progress accurately", () => {
    const tasks: DeskTaskItem[] = [
      makeTask({ id: "g-1", code: "VRN-200", number: 200, kind: "group", title: "Группа релиз", state: "in_progress" }),
      makeTask({ id: "t-201", code: "VRN-201", number: 201, parent: "g-1", state: "evidence_complete" }),
      makeTask({ id: "t-202", code: "VRN-202", number: 202, parent: "g-1", state: "in_progress" }),
    ];

    const entities = buildStreamEntities(tasks, [], []);
    const group = entities.find((e) => e.code === "VRN-200");
    expect(group).toBeDefined();
    expect(group?.kind).toBe("group");

    const progress = computeEntityProgress(group!, entities);
    expect(progress).toEqual({ done: 1, total: 2, percent: 50 });
  });

  it("preserves pending proposals and tasks without plans with accurate state metadata", () => {
    const task = makeTask({
      code: "VRN-250",
      number: 250,
      state: "needs_plan",
      parts: [],
      risk: "low",
    });
    const proposal = makeInbox({
      id: "prop-1",
      task: "VRN-250",
      kind: "decision",
      status: "pending",
      level: "L2",
      risk: "high",
      riskReason: "Новый API контракт",
      unblocks: ["VRN-251"],
    });

    const entities = buildStreamEntities([task], [proposal], []);
    expect(entities).toHaveLength(1);
    const ent = entities[0];
    expect(ent.isPending).toBe(true);
    expect(ent.risk).toBe("high");
    expect(ent.unblocks).toContain("VRN-251");
    expect(ent.parts).toHaveLength(0);
    expect(entityStateMeta(ent).label).toContain("Ждёт");
  });

  it("parses criterion-only JSON plan rows without inventing prose and keeps fallback clean", () => {
    const raw = JSON.stringify([
      { Text: "Добавить проверку tree_sha", Paths: ["internal/eval/evaluator.go"], required_checks: ["go test"] },
      { Text: "Обновить ADR-0014", Impact: true },
    ]);

    const rows = parsePlanRows(raw);
    expect(rows).toHaveLength(2);
    expect(rows?.[0].Text).toBe("Добавить проверку tree_sha");
    expect(rows?.[1].Impact).toBe(true);

    expect(summarizePlanOrText(raw)).toBe("Добавить проверку tree_sha (+ ещё 1 ч.)");
    expect(parsePlanRows("Просто markdown без массива")).toBeNull();
    expect(summarizePlanOrText("", "Пустой план")).toBe("Пустой план");
  });

  it("keeps live review evidence pinned to its own task without leaking to sibling tasks", () => {
    const tasks = [
      makeTask({ code: "VRN-301", number: 301, title: "Задача с ревью", state: "ready_for_review", risk: "high" }),
      makeTask({ code: "VRN-302", number: 302, title: "Соседняя задача", state: "in_progress", risk: "low" }),
    ];
    const reviews: DeskReviewItem[] = [
      {
        id: "rev-301",
        code: "VRN-301",
        title: "Ревью VRN-301",
        branch: "feat/vrn-301",
        rev: 1,
        level: "L3",
        risk: "high",
        state: "pending",
        paths: ["a.go"],
        body: "Diff body",
        evidence: [{ scenario: "check passes", required: true, status: "passed" }],
        isLive: true,
      },
    ];

    const entities = buildStreamEntities(tasks, [], reviews);
    const e1 = entities.find((e) => e.code === "VRN-301");
    const e2 = entities.find((e) => e.code === "VRN-302");
    expect(e1?.hasDiff).toBe(true);
    expect(e1?.reviewItem?.branch).toBe("feat/vrn-301");
    expect(e1?.reviewItem?.evidence).toHaveLength(1);
    expect(e2?.hasDiff).toBe(false);
    expect(e2?.reviewItem).toBeUndefined();
  });

  it("resolves Git diff target across merge, OOB commit, and task history", () => {
    const taskWithHistory = makeTask({
      code: "VRN-286",
      number: 286,
      state: "evidence_complete",
      history: [
        {
          id: 441,
          key: "R1",
          decision: "approve",
          at: "сейчас",
          reason: "",
          repo: "vernier",
          baseSha: "91f0dfb86c7b814327d3887f04b8d1915ca1e6ed",
          commitSha: "1df114ded03d09072a14d48aef1a1239239b30ab",
        },
      ],
    });
    const [entity] = buildStreamEntities([taskWithHistory], [], []);
    expect(entity.hasDiff).toBe(true);
    expect(resolveEntityGitDiffTarget(entity)).toEqual({
      repo: "vernier",
      base: "91f0dfb86c7b814327d3887f04b8d1915ca1e6ed",
      head: "1df114ded03d09072a14d48aef1a1239239b30ab",
    });

    const oobEntity = {
      ...entity,
      history: [],
      oobCommit: {
        id: 1,
        repo: "vernier",
        branch: "main",
        commitSha: "1df114ded03d09072a14d48aef1a1239239b30ab",
        parentSha: "91f0dfb86c7b814327d3887f04b8d1915ca1e6ed",
        author: "Dev",
        committedAt: "2026-12-15T08:00:00Z",
        subject: "direct commit",
        files: ["a.go"],
        affectedC4: [],
        affectedSpecs: [],
        affectedAdrs: [],
        activeTaskOverlaps: [],
        status: "pending",
        detectedAt: "2026-12-15T08:00:01Z",
      },
    };
    expect(resolveEntityGitDiffTarget(oobEntity)).toEqual({
      repo: "vernier",
      base: "91f0dfb86c7b814327d3887f04b8d1915ca1e6ed",
      head: "1df114ded03d09072a14d48aef1a1239239b30ab",
    });
  });

  it("collectEntityDiffTargets collects L4 merge and all multi-part R1..R4 history commits", () => {
    const multiPartTask = makeTask({
      code: "VRN-289",
      number: 289,
      state: "review",
      history: [
        {
          id: 504,
          key: "R4",
          decision: "",
          at: "1м",
          reason: "",
          repo: "vernier",
          baseSha: "3333333333333333333333333333333333333333",
          commitSha: "4444444444444444444444444444444444444444",
        },
        {
          id: 503,
          key: "R3",
          decision: "approve",
          at: "5м",
          reason: "",
          repo: "vernier",
          baseSha: "2222222222222222222222222222222222222222",
          commitSha: "3333333333333333333333333333333333333333",
        },
        {
          id: 502,
          key: "R2",
          decision: "approve",
          at: "10м",
          reason: "",
          repo: "vernier",
          baseSha: "1111111111111111111111111111111111111111",
          commitSha: "2222222222222222222222222222222222222222",
        },
        {
          id: 501,
          key: "R1",
          decision: "approve",
          at: "15м",
          reason: "",
          repo: "vernier",
          baseSha: "0000000000000000000000000000000000000000",
          commitSha: "1111111111111111111111111111111111111111",
        },
        {
          id: 500,
          key: null,
          decision: "approve",
          at: "20м",
          reason: "План без коммита",
        },
      ],
    });
    const mergeInbox = makeInbox({
      id: "merge-289",
      task: "VRN-289",
      kind: "merge",
      level: "L4",
      liveRef: {
        merge: {
          repo: "vernier",
          target: "main",
          source: "feat/vrn-289",
          targetHead: "0000000000000000000000000000000000000000",
          sha: "5555555555555555555555555555555555555555",
          syncHead: "0000000000000000000000000000000000000000",
          commits: [],
          tasks: ["VRN-289"],
        },
      },
    });

    const [entity] = buildStreamEntities([multiPartTask], [mergeInbox], []);
    const targets = collectEntityDiffTargets(entity);

    expect(targets).toHaveLength(5);
    expect(targets.map((t) => t.label)).toEqual(["Слияние A4", "R4", "R3", "R2", "R1"]);
    expect(targets[0].kind).toBe("merge");
    expect(targets[0].repo).toBe("vernier");
    expect(targets[0].base).toBe("0000000000000000000000000000000000000000");
    expect(targets[0].head).toBe("5555555555555555555555555555555555555555");

    expect(targets[1].kind).toBe("history");
    expect(targets[1].partKey).toBe("R4");
    expect(targets[1].requestId).toBe(504);
    expect(targets[1].base).toBe("3333333333333333333333333333333333333333");
    expect(targets[1].head).toBe("4444444444444444444444444444444444444444");

    expect(targets[4].kind).toBe("history");
    expect(targets[4].partKey).toBe("R1");
    expect(targets[4].requestId).toBe(501);
    expect(targets[4].head).toBe("1111111111111111111111111111111111111111");
  });

  it("extractAffectedPlanContext derives C4, base OpenSpec specs, and ADRs for pair fast-track tasks with no openspec/changes files", () => {
    const fastTrackTask = makeTask({
      code: "VRN-289",
      number: 289,
      title: "Быстрое улучшение Sliding Desk",
      state: "in_progress",
      sessionMode: "pair",
      openspecChange: null,
      openspecFiles: [],
      parts: [
        {
          key: "R4",
          text: "Обновить Sliding Desk и Diff v2",
          state: "open",
          paths: ["web/src/features/desk/sliding-desk.tsx"],
          requiredChecks: ["bun test"],
        },
      ],
    });

    const docs: KnowledgeDoc[] = [
      {
        id: "live-c4",
        category: "c4",
        code: "C4 · Live Architecture",
        title: "Vernier",
        status: "Live",
        updated: "abc1234",
        summary: "C4",
        c4Nodes: [
          {
            id: "mail-ui",
            label: "Sliding Desk UI",
            tech: "React + TypeScript",
            layer: "client",
            container: "mailbox",
            codePaths: ["web/src"],
            capabilities: ["desk-ui"],
          },
          {
            id: "desk",
            label: "Desk API",
            tech: "Go",
            layer: "core",
            container: "server",
            codePaths: ["internal/desk"],
            capabilities: ["mail"],
          },
        ],
      },
      {
        id: "spec-desk-ui",
        category: "spec",
        code: "openspec/specs/desk-ui/spec.md",
        title: "Desk UI",
        status: "Live",
        updated: "abc1234",
        summary: "Sliding Desk UX spec",
      },
      {
        id: "adr-0015",
        category: "adr",
        code: "ADR-0015",
        title: "Sliding Desk Canvas",
        status: "Accepted",
        updated: "2026-04-12",
        summary: "Sliding panes architecture",
        affectsC4: ["mail-ui"],
        capabilities: ["desk-ui"],
      },
      {
        id: "adr-0004",
        category: "adr",
        code: "ADR-0004",
        title: "Desk API",
        status: "Accepted",
        updated: "2026-04-01",
        summary: "Server API",
        affectsC4: ["desk"],
        capabilities: ["mail"],
      },
    ];

    const entities = buildStreamEntities([fastTrackTask], [], []);
    const graph = buildRealityGraph({ entities, docs });
    const affected = extractAffectedPlanContext(entities[0], graph);

    expect(affected.c4.map((c) => c.id)).toEqual(["mail-ui"]);
    expect(affected.specs.map((s) => s.slug)).toEqual(["desk-ui"]);
    expect(affected.specs[0].docQuery).toBe("openspec/specs/desk-ui/spec.md");
    expect(affected.adrs.map((a) => a.code)).toEqual(["ADR-0015"]);
  });
});

describe("stream patch lines", () => {
  it("distinguishes file headers from content and resets both counters at each hunk", () => {
    const patch = [
      "--- a/demo.ts", "+++ b/demo.ts",
      "@@ -7,2 +12,2 @@ fn", "---i", "+++i", " next",
      "@@ -23 +28 @@", "----", "++++",
    ].join("\n");
    expect(parsePatchToLines(patch)).toEqual({
      additions: 2,
      deletions: 2,
      lines: [
        { type: "hunk", text: "@@ -7,2 +12,2 @@ fn" },
        { type: "del", oldLine: 7, text: "--i" },
        { type: "add", newLine: 12, text: "++i" },
        { type: "ctx", oldLine: 8, newLine: 13, text: "next" },
        { type: "hunk", text: "@@ -23 +28 @@" },
        { type: "del", oldLine: 23, text: "---" },
        { type: "add", newLine: 28, text: "+++" },
      ],
    });
  });

  it("keeps visible rows and comment anchors when the Git response stops mid-hunk", () => {
    const path = "demo.ts";
    const [entity] = buildStreamEntities([makeTask({})], [], []);
    const files = buildRawDiffFiles({
      entityCode: entity.code, isLive: true, demoDiffFixtures: null, openspecFiles: [],
      gitDiff: {
        repo: "demo", head: "abcdef1",
        files: [{
          path, status: "modified", additions: 3, deletions: 1, truncated: true,
          patch: "@@ -7,2 +12,4 @@\n---i\n+++i",
        }],
      },
    });
    expect(files[0].additions).toBe(3);
    expect(files[0].deletions).toBe(1);
    expect(files[0].lines).toEqual([
      { type: "hunk", text: "@@ -7,2 +12,4 @@" },
      { type: "del", oldLine: 7, text: "--i" },
      { type: "add", newLine: 12, text: "++i" },
      { type: "hunk", text: "@@ … патч файла усечён по лимиту размера @@" },
    ]);
    const comments = buildDiffCommentsByFile([
      { id: "1", source: "code", anchor: path, filePath: path, lineNum: 7, note: "before" },
      { id: "2", source: "code", anchor: path, filePath: path, lineNum: 12, note: "after" },
    ], entity, null, files);
    expect(comments[path].map((c) => c.lineKey)).toEqual(["demo.ts:1", "demo.ts:2"]);
  });
});
