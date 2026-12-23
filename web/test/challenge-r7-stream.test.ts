import { afterEach, describe, expect, it } from "bun:test";
import type { Integration } from "@/api/generated/model";
import type {
  DeskInboxItem,
  DeskReviewItem,
  DeskTaskItem,
} from "@/api/use-desk-data";
import { getLocale, setLocale, t } from "@/lib/i18n";
import {
  buildStreamEntities,
  dedupeUnblocks,
  parseUnblockEntry,
} from "@/lib/stream-entities";
import {
  inferSystemArea,
  isKnowledgeMaintenanceTask,
} from "@/lib/stream-entity-labels";
import { computeEntityProgress, entityStateMeta } from "@/lib/stream-items";
import type { DeskThreadLetter } from "@/lib/thread-tree";

const INITIAL_LOCALE = getLocale();
const CYRILLIC_RE = /[А-Яа-яЁё]/;
const SHA_A = "a".repeat(40);
const SHA_B = "b".repeat(40);
const SHA_HEAD = "0".repeat(40);

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

function createRng(seed: number): () => number {
  let state = seed >>> 0;
  return () => {
    state = (state + 0x6d2b79f5) >>> 0;
    let x = Math.imul(state ^ (state >>> 15), 1 | state);
    x = (x + Math.imul(x ^ (x >>> 7), 61 | x)) ^ x;
    return ((x ^ (x >>> 14)) >>> 0) / 4294967296;
  };
}

const makeTask = (ov: Partial<DeskTaskItem> = {}): DeskTaskItem => ({
  id: "t42",
  number: 42,
  code: "VRN-42",
  title: "Search",
  kind: "work",
  state: "results_due",
  risk: "low",
  parent: null,
  branch: "feature/search",
  parts: [],
  runs: [],
  inputChecks: [],
  letters: [],
  history: [],
  unblocks: [],
  ...ov,
});

const makeInbox = (ov: Partial<DeskInboxItem> = {}): DeskInboxItem => ({
  id: "inbox-1",
  task: "VRN-42",
  kind: "review",
  status: "pending",
  title: "Review",
  risk: "low",
  riskReason: "Review",
  level: "L2",
  summary: "Code",
  author: "Dev",
  time: "10:00",
  unread: false,
  timeline: [],
  paths: [],
  body: [],
  messages: [],
  unblocks: [],
  ...ov,
});

const makeReview = (
  requestId: number,
  ov: Partial<DeskReviewItem> = {},
): DeskReviewItem => ({
  id: `rev-${requestId}`,
  requestId,
  code: "VRN-42",
  branch: "feature/search",
  sha: String(requestId).padStart(2, "0").repeat(20),
  title: "Review",
  rev: 1,
  level: "L2",
  risk: "low",
  state: "pending",
  paths: [],
  body: "Body",
  evidence: [{ scenario: `sc-${requestId}`, required: true, status: "passed" }],
  isLive: true,
  ...ov,
});

const makeLetter = (
  id: number,
  ov: Partial<DeskThreadLetter> = {},
): DeskThreadLetter => ({
  id,
  parent: null,
  sender: `User${id}`,
  senderKind: "agent",
  channelLabel: "desk",
  title: "Message",
  body: `Body ${id}`,
  createdAt: `2026-12-22T10:00:0${id}Z`,
  timeLabel: "10:00",
  status: "linked",
  ...ov,
});

const makeMerge = (
  idx: number,
  mergeOv: Partial<Integration> = {},
  itemOv: Partial<DeskInboxItem> = {},
): DeskInboxItem => {
  const sha = String(idx).repeat(40).slice(0, 40);
  const merge: Integration = {
    repo: "vernier",
    target: "main",
    targetHead: SHA_HEAD,
    source: `feat/r${idx}`,
    sha,
    tasks: ["VRN-42"],
    commits: [sha],
    canMerge: true,
    ...mergeOv,
  };
  return makeInbox({
    id: `m-${idx}`,
    kind: "merge",
    level: "L4",
    branch: merge.source || "main",
    commitSha: merge.sha,
    liveRef: { merge },
    ...itemOv,
  });
};

const firstEntity = (
  tasks: DeskTaskItem[],
  inbox: DeskInboxItem[] = [],
  reviews: DeskReviewItem[] = [],
) => buildStreamEntities(tasks, inbox, reviews)[0];

describe("stream entity parsing, review binding, and provenance regressions", () => {
  it("extracts trailing task numbers when standalone inbox task keys contain digits in the prefix", () => {
    for (const prefix of ["A2", "AA"]) {
      const inbox = [42, 37].map((n) =>
        makeInbox({ id: `${prefix}-${n}`, task: `${prefix}-${n}` }),
      );
      const got = buildStreamEntities([], inbox, []).map((e) => [
        e.code,
        e.number,
      ]);
      expect(got).toEqual([
        [`${prefix}-42`, 42],
        [`${prefix}-37`, 37],
      ]);
    }
  });

  it("matches the active part review by requestId regardless of order and never leaks plan scenarios", () => {
    const partInbox = makeInbox({
      id: "i22",
      part: "R2",
      liveRef: { taskId: "t42", partKey: "R2", requestId: 22 },
    });
    const planRev = makeReview(11, {
      code: "VRN-42",
      taskId: "t42",
      state: "approved",
      evidence: [],
    });
    const partRev = makeReview(22, {
      code: "VRN-42 · R2",
      taskId: "t42",
      evidence: [
        { scenario: "Roundtrip CSV", required: true, status: "passed" },
      ],
    });
    const orders = [
      [planRev, partRev],
      [partRev, planRev],
      [makeReview(11), makeReview(22)],
      [makeReview(22), makeReview(11)],
    ];
    for (const revs of orders) {
      const ent = firstEntity([makeTask()], [partInbox], revs);
      expect(ent.reviewItem?.requestId).toBe(22);
      expect(ent.reviewItem?.evidence.length).toBeGreaterThan(0);
      expect(ent.sha).toBe("22".repeat(20));
    }
    expect(
      firstEntity([makeTask()], [partInbox], [planRev]).reviewItem,
    ).toBeUndefined();
  });

  it("uses history commitSha for entity sha and never leaks non-SHA artifact refs", () => {
    const ok = {
      id: 22,
      key: "R1",
      decision: "approve",
      at: "11:00",
      reason: "OK",
      repo: "vernier",
      baseSha: SHA_B,
      commitSha: SHA_A,
    };
    const plan = { id: 900, key: null, decision: "", at: "11:00", reason: "" };
    const cases: Array<[DeskTaskItem["history"][number], string | undefined]> =
      [
        [ok, SHA_A],
        [{ ...ok, ref: SHA_A }, SHA_A],
        [{ ...ok, ref: "refs/vernier/part-1" }, SHA_A],
        [{ ...plan, ref: "refs/vernier/plan-1" }, undefined],
        [plan, undefined],
        [{ ...plan, ref: SHA_B }, SHA_B],
      ];
    for (const [entry, expected] of cases) {
      const state = entry.key ? "done" : "plan_review";
      expect(firstEntity([makeTask({ state, history: [entry] })]).sha).toBe(
        expected,
      );
    }
  });

  it("preserves group progress when completed child tasks are closed as done", () => {
    const g = makeTask({ kind: "group", id: "g", code: "VRN-41", number: 41 });
    const kid = (num: number, state: string, closedStatus: string | null) =>
      makeTask({
        id: `c-${num}`,
        code: `VRN-${num}`,
        number: num,
        parent: "g",
        state,
        closedStatus,
      });
    const prog = (kids: DeskTaskItem[]) => {
      const all = buildStreamEntities([g, ...kids], [], []);
      return computeEntityProgress(all[0], all);
    };
    expect(prog([kid(42, "done", null), kid(43, "results_due", null)])).toEqual(
      { done: 1, total: 2, percent: 50 },
    );
    expect(
      prog([kid(42, "done", "done"), kid(43, "results_due", null)]),
    ).toEqual({ done: 1, total: 2, percent: 50 });
    expect(prog([kid(42, "done", "done")])).toEqual({
      done: 1,
      total: 1,
      percent: 100,
    });
    expect(
      prog([kid(42, "done", "done"), kid(43, "in_progress", "cancelled")]),
    ).toEqual({ done: 1, total: 1, percent: 100 });
  });

  it("localizes generated task builder strings for English and Russian without Cyrillic leakage in en", () => {
    const group = makeTask({
      kind: "group",
      id: "g",
      code: "VRN-41",
      number: 41,
    });
    const failed = makeTask({
      inputChecks: [{ id: 1, part: "R1", status: "failed" }],
    });
    const thread = makeTask({ letters: [makeLetter(1), makeLetter(2)] });

    setLocale("en", { persist: false, notifyBridge: false });
    const gEn = firstEntity([group]);
    const fEn = firstEntity([failed]);
    const tEn = firstEntity([thread]);
    const enText = [
      gEn.summary,
      fEn.riskReason,
      tEn.riskReason,
      ...fEn.timeline.map((s) => s.label),
      fEn.discrepancy?.summary ?? "",
      fEn.discrepancy?.targetLabel ?? "",
    ].join(" | ");
    expect(enText).not.toMatch(CYRILLIC_RE);
    expect(fEn.discrepancy?.summary).toContain("R1");

    setLocale("ru", { persist: false, notifyBridge: false });
    const gRu = firstEntity([group]);
    const fRu = firstEntity([failed]);
    expect(gRu.summary).toBe(t("footer.taskGroup", undefined, "ru"));
    expect(fRu.discrepancy?.summary).toContain("R1");
    expect(fRu.discrepancy?.summary).toMatch(CYRILLIC_RE);
    expect(fRu.timeline[0]?.label).toMatch(CYRILLIC_RE);
    expect(fRu.riskReason).toMatch(CYRILLIC_RE);
  });

  it("never combines channelLabel and senderKind from different letters into a synthetic system/agent source", () => {
    const title = "Update project knowledge after merge";
    const sysH = makeLetter(1, { channelLabel: "system", senderKind: "human" });
    const deskA = makeLetter(2, { channelLabel: "desk", senderKind: "agent" });
    const sysA = makeLetter(2, { channelLabel: "system", senderKind: "agent" });
    const swapped = [
      { ...sysH, createdAt: deskA.createdAt },
      { ...deskA, createdAt: sysH.createdAt },
    ];
    for (const letters of [[sysH, deskA], swapped]) {
      const ent = firstEntity([makeTask({ title, letters })]);
      expect(isKnowledgeMaintenanceTask({ title, letters })).toBe(false);
      expect(ent.isKnowledgeMaintenance).toBe(false);
      expect(ent.channelLabel === "system" && ent.senderKind === "agent").toBe(
        false,
      );
    }
    const genuine = firstEntity([makeTask({ title, letters: [sysH, sysA] })]);
    expect(genuine.isKnowledgeMaintenance).toBe(true);
    expect([genuine.channelLabel, genuine.senderKind]).toEqual([
      "system",
      "agent",
    ]);
  });

  it("matches internal and openspec/specs only as full path segments in inferSystemArea", () => {
    const cases: Array<[string, string]> = [
      ["web/src/components/noninternal/Button.tsx", "ui-kit"],
      ["web/src/components/other/Button.tsx", "ui-kit"],
      ["internal/core/handler.go", "core"],
      ["cmd/internal/core/handler.go", "core"],
      ["openspec/specs/work-review/spec.md", "work-review"],
      ["web/src/components/myopenspec/specs/Badge.tsx", "ui-kit"],
    ];
    for (const [path, area] of cases)
      expect(inferSystemArea([path])).toBe(area);
    const ent = firstEntity(
      [],
      [makeInbox({ paths: ["web/src/components/noninternal/Button.tsx"] })],
    );
    expect(ent.systemArea).toBe("ui-kit");
  });

  it("never marks a blocked L4 merge as ready to merge in entityStateMeta", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const blocked = firstEntity(
      [],
      [makeMerge(1, { canMerge: false, mergeBlocked: "Behind main" })],
    );
    const ready = firstEntity([], [makeMerge(1, { canMerge: true })]);
    expect(entityStateMeta(blocked).label).not.toBe(
      t("state.toMerge", undefined, "en"),
    );
    expect(entityStateMeta(blocked).variant).toBe("danger");
    expect(entityStateMeta(ready)).toEqual({
      label: t("state.toMerge", undefined, "en"),
      variant: "success",
    });
  });

  it("parses and deduplicates unblock chips with custom prefixes without preferring VRN mentions", () => {
    const cases: Array<
      [string, string | undefined, string | undefined, string | undefined]
    > = [
      ["A2-42 · Search", undefined, "A2-42", "Search"],
      ["A2-42 · Port VRN-16", "VRN", "A2-42", "Port VRN-16"],
      ["APP-101: Ship API", undefined, "APP-101", "Ship API"],
      ["VRN-42 · Search", undefined, "VRN-42", "Search"],
      ["Plain note", undefined, undefined, undefined],
    ];
    for (const [raw, prefix, code, title] of cases) {
      const parsed = parseUnblockEntry(raw, prefix);
      expect(parsed.code).toBe(code);
      expect(parsed.title).toBe(title);
    }
    expect(
      dedupeUnblocks(["VRN-16", "A2-42", "A2-42 · Port VRN-16"], "VRN"),
    ).toEqual(["VRN-16", "A2-42 · Port VRN-16"]);
  });

  it("excludes branches with batchReason or missing dry-run confirmation from pendingMergeItems fail-closed", () => {
    const m1 = makeMerge(1, { batchCompatible: true });
    const m2 = makeMerge(2, { batchCompatible: true });
    const omitted = makeMerge(3, { batchReason: "Excluded from dry run" });
    const explicit = makeMerge(3, {
      batchReason: "Excluded from dry run",
      batchCompatible: false,
    });
    const unconfirmed = makeMerge(3, {});

    expect(
      firstEntity([makeTask()], [m1, m2, omitted]).pendingMergeItems?.map(
        (i) => i.id,
      ),
    ).toEqual(["m-1", "m-2"]);
    for (const bad of [omitted, explicit, unconfirmed]) {
      expect(
        firstEntity([makeTask()], [m1, bad]).pendingMergeItems,
      ).toBeUndefined();
    }
    expect(
      firstEntity([makeTask()], [m1, m2]).pendingMergeItems?.map((i) => i.id),
    ).toEqual(["m-1", "m-2"]);
  });
});

describe("deterministic property invariants for stream state, batching, progress, and task keys", () => {
  it("invariant: a blocked merge never receives ready-to-merge label or success variant", () => {
    const rng = createRng(0x5eed0001);
    const locales = ["en", "ru"] as const;
    const reasons = [undefined, "", " ", "Behind main", "Conflicts with main"];
    for (let i = 0; i < 120; i += 1) {
      const locale = locales[i % 2];
      setLocale(locale, { persist: false, notifyBridge: false });
      const canMerge = rng() < 0.5 ? false : rng() < 0.7 ? true : undefined;
      const mergeBlocked = reasons[Math.floor(rng() * reasons.length)];
      const conflicts = rng() < 0.25 ? ["web/src/lib/stream-items.ts"] : [];
      const pending = rng() < 0.85;
      const ent = firstEntity(
        [],
        [
          makeMerge(
            i + 1,
            { canMerge, mergeBlocked, conflicts },
            { status: pending ? "pending" : "returned" },
          ),
        ],
      );
      const meta = entityStateMeta(ent);
      const blocked =
        canMerge === false ||
        Boolean(mergeBlocked?.trim()) ||
        conflicts.length > 0;
      const readyLabel = t("state.toMerge", undefined, locale);
      if (blocked) {
        expect(meta.label).not.toBe(readyLabel);
        expect(meta.variant).not.toBe("success");
      } else if (pending) {
        expect(meta).toEqual({ label: readyLabel, variant: "success" });
      }
    }
  });

  it("invariant: excluded or unconfirmed branches never enter pendingMergeItems", () => {
    const rng = createRng(0x5eed0002);
    const reasons = [
      undefined,
      "",
      " ",
      "No common ancestor",
      "Dry-run conflict",
    ];
    for (let trial = 0; trial < 120; trial += 1) {
      const count = 2 + Math.floor(rng() * 5);
      const hasDryRun = rng() < 0.75;
      const items = Array.from({ length: count }, (_, i) =>
        makeMerge(i + 1, {
          source: `feat/b-${trial}-${i}`,
          sha: (trial * 10 + i + 1).toString(16).padStart(40, "0"),
          canMerge: rng() < 0.85,
          mergeBlocked: rng() < 0.15 ? "Behind main" : undefined,
          warnings: rng() < 0.15 ? ["Stale branch"] : undefined,
          conflicts: rng() < 0.15 ? ["src/conflict.ts"] : undefined,
          batchCompatible: hasDryRun
            ? rng() < 0.45
              ? true
              : rng() < 0.5
                ? false
                : undefined
            : undefined,
          batchReason:
            hasDryRun && rng() < 0.35
              ? reasons[Math.floor(rng() * reasons.length)]
              : undefined,
          batchConflicts: hasDryRun && rng() < 0.2 ? ["src/f.ts"] : undefined,
        }),
      );
      const group = firstEntity([makeTask()], items).pendingMergeItems ?? [];
      const hasAnyDryRun = items.some((it) => {
        const m = it.liveRef?.merge;
        return Boolean(
          m &&
            (m.batchCompatible !== undefined ||
              m.batchReason?.trim() ||
              m.batchConflicts?.length),
        );
      });
      for (const sel of group) {
        const m = sel.liveRef?.merge;
        expect(m?.canMerge).not.toBe(false);
        expect(m?.batchCompatible).not.toBe(false);
        expect(m?.mergeBlocked?.trim() ?? "").toBe("");
        expect(m?.batchReason?.trim() ?? "").toBe("");
        expect(m?.conflicts?.length ?? 0).toBe(0);
        expect(m?.warnings?.length ?? 0).toBe(0);
        expect(m?.batchConflicts?.length ?? 0).toBe(0);
        if (hasAnyDryRun) expect(m?.batchCompatible).toBe(true);
      }
      if (group.length > 0) expect(group.length).toBeGreaterThanOrEqual(2);
    }
  });

  it("invariant: closing child tasks with completed status never decreases group progress", () => {
    const rng = createRng(0x5eed0003);
    const states = ["in_progress", "results_due", "done", "evidence_complete"];
    const doneClosed = ["done", "completed", "merged"];
    for (let trial = 0; trial < 100; trial += 1) {
      const n = 1 + Math.floor(rng() * 10);
      const group = makeTask({
        kind: "group",
        id: `g-${trial}`,
        code: `VRN-${trial + 1}`,
        number: trial + 1,
      });
      const working = Array.from({ length: n }, (_, idx) =>
        makeTask({
          id: `c-${trial}-${idx}`,
          code: `VRN-${1000 + trial * 20 + idx}`,
          number: 1000 + trial * 20 + idx,
          parent: group.id,
          state: states[Math.floor(rng() * states.length)],
          closedStatus: null,
        }),
      );
      let all = buildStreamEntities([group, ...working], [], []);
      let prev = computeEntityProgress(all[0], all)!;
      expect(prev).not.toBeNull();
      const order = Array.from({ length: n }, (_, i) => i);
      for (let i = n - 1; i > 0; i -= 1) {
        const j = Math.floor(rng() * (i + 1));
        [order[i], order[j]] = [order[j], order[i]];
      }
      for (const idx of order) {
        working[idx] = {
          ...working[idx],
          closedStatus: doneClosed[Math.floor(rng() * doneClosed.length)],
        };
        all = buildStreamEntities([group, ...working], [], []);
        const next = computeEntityProgress(all[0], all)!;
        expect(next).not.toBeNull();
        expect(next.total).toBe(prev.total);
        expect(next.done).toBeGreaterThanOrEqual(prev.done);
        expect(next.percent).toBeGreaterThanOrEqual(prev.percent);
        prev = next;
      }
      expect(prev).toEqual({ done: n, total: n, percent: 100 });
    }
  });

  it("invariant: task keys with digits in prefixes parse unambiguously in inbox entities and unblock chips", () => {
    const rng = createRng(0x5eed0004);
    const letters = "ABCDEFGHIJKLMNOPQRSTUVWXYZ";
    const alnum = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789";
    for (let trial = 0; trial < 120; trial += 1) {
      const len = 2 + Math.floor(rng() * 6);
      const digitPos = 1 + Math.floor(rng() * (len - 1));
      let prefix = letters[Math.floor(rng() * letters.length)];
      for (let i = 1; i < len; i += 1) {
        prefix +=
          i === digitPos
            ? String(Math.floor(rng() * 10))
            : alnum[Math.floor(rng() * alnum.length)];
      }
      const num = 1 + Math.floor(rng() * 99999);
      const other = 1 + Math.floor(rng() * 99999);
      const code = `${prefix}-${num}`;
      const ent = firstEntity(
        [],
        [makeInbox({ id: `in-${trial}`, task: code })],
      );
      expect([ent.code, ent.number]).toEqual([code, num]);
      expect(parseUnblockEntry(`${code} · Port VRN-${other}`, "VRN")).toEqual({
        code,
        title: `Port VRN-${other}`,
        raw: `${code} · Port VRN-${other}`,
      });
    }
  });
});
