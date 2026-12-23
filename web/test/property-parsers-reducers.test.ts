import { describe, expect, it } from "bun:test";
import * as fc from "fast-check";
import * as dh from "@/app/desk-trail-helpers";
import * as ts from "@/app/trail-storage";
import { resolveFallbackSheets } from "@/app/use-desk-trail";
import * as cs from "@/features/coordinator/chief-stream-reducer";
import { parseStreamJsonLogEntry } from "@/features/coordinator/coordinator-log-parser";
import type { DeskSheet } from "@/features/desk/sliding-desk";
import type { ParsedPlanRow } from "@/lib/plan-rows";
import * as pd from "@/lib/proposal-plan-draft";
import type { StreamEntity } from "@/lib/stream-items";
import { withGlobalProperty } from "./with-window";

const NOW = 1_750_000_000_000;
const STREAM: DeskSheet = { id: "stream:root", kind: "stream" };
const json = JSON.stringify;
const opt = <T>(a: fc.Arbitrary<T>) => fc.option(a, { nil: undefined });
const gStr = (max = 24, min = 0) =>
  fc.string({ unit: "grapheme", minLength: min, maxLength: max });
const aStr = (max = 24, min = 0) =>
  fc.string({ unit: "grapheme-ascii", minLength: min, maxLength: max });
const pick = <T extends string>(s: string) =>
  fc.constantFrom(...(s.split("|") as T[]));
const int = (min: number, max: number) => fc.integer({ min, max });
const arr = <T>(a: fc.Arbitrary<T>, max: number, min = 0) =>
  fc.array(a, { minLength: min, maxLength: max });
const check = <T>(seed: number, arb: fc.Arbitrary<T>, fn: (v: T) => void) =>
  fc.assert(fc.property(arb, fn), { numRuns: 100, seed });
const entityOf = (code: string) =>
  ({ id: code, code, kind: "work", isPending: false }) as StreamEntity;

const LONE_SURROGATE =
  /[\uD800-\uDBFF](?![\uDC00-\uDFFF])|(?<![\uD800-\uDBFF])[\uDC00-\uDFFF]/;

function withStorage<T>(run: () => T): T {
  const m = new Map<string, string>();
  const s = {
    get length() {
      return m.size;
    },
    clear: () => m.clear(),
    getItem: (k: string) => m.get(k) ?? null,
    key: (i: number) => [...m.keys()][i] ?? null,
    removeItem: (k: string) => void m.delete(k),
    setItem: (k: string, v: string) => void m.set(k, String(v)),
  } as Storage;
  return withGlobalProperty("localStorage", s, run);
}

function checkChiefInvariants(
  s: cs.ChiefStreamReducerState,
  prevSeq: Record<number, number>,
): void {
  for (const [k, v] of Object.entries(prevSeq)) {
    expect(s.lastSeqByTurn[Number(k)] ?? 0).toBeGreaterThanOrEqual(v);
  }
  if (s.activeTurnId !== null && s.turns[s.activeTurnId]) {
    expect(s.turns[s.activeTurnId].phase).not.toBe("done");
  }
  for (const t of Object.values(s.turns)) {
    if (t.phase === "done") {
      expect(t.status).not.toBe("running");
      expect(t.steps.some((st) => st.status === "running")).toBe(false);
      continue;
    }
    expect(t.status).toBe("running");
    if (t.phase === "cancelling") continue;
    const isRun = (k: string) =>
      t.steps.some((st) => st.kind === k && st.status === "running");
    const exp = isRun("cards_generating")
      ? "cards_generating"
      : isRun("tool")
        ? "tools"
        : t.streamedText.length > 0
          ? "streaming"
          : "thinking";
    expect(t.phase).toBe(exp);
  }
}

function makeProviderLine(kind: number, a: string, b: string): string {
  const [qa, qb] = [json(a), json(b)];
  return [
    `{"step_update":{"step_type":"tool","state":"DONE","tool_name":"run","parameters":{"CommandLine":${qa}}}}`,
    `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"edit","input":{"Path":${qa}}},{"type":"text","text":${qb}}]}}`,
    `{"type":"user","message":{"content":[{"type":"tool_result","content":${qa}},{"type":"tool_result","content":${qb}}]}}`,
    `{"type":"item.completed","item":{"type":"file_change","changes":[{"path":${qa}}]}}`,
  ][kind];
}

function makeTrailData(code: string, rev: number): ts.PersistedTrails {
  const id = `entity:${code}`;
  const sheets: DeskSheet[] = [{ id, kind: "entity", code }];
  const trail = { sheets, focusedId: id, updatedAt: NOW, lastSeenRev: rev };
  return { activeRoot: code, trails: { [code]: trail } };
}

function makeSheet(kind: number, n: number): DeskSheet {
  const code = `VRN-${n}`;
  if (kind === 0) return { id: `entity:${code}`, kind: "entity", code };
  if (kind === 1) return { id: `diff:${code}`, kind: "diff", code };
  if (kind === 2) return { id: `doc:d-${n}`, kind: "doc", docQuery: `d-${n}` };
  return { id: `c4:n-${n}`, kind: "c4", nodeId: `n-${n}` };
}

const atoms = pick("a|я|🚀|👨‍👩‍👧‍👦|𠮷|🧪| |/|\x1b[31m|\x1b[0m");
const longUni = arr(atoms, 205, 145).map(
  (xs) => xs.join("").trim() || "🚀".repeat(150),
);

const chaoticLine = fc.oneof(
  fc.string({ unit: "binary", maxLength: 160 }),
  gStr(160),
  fc
    .tuple(
      pick("|[out] |[err] |[stdout] |\x1b[32m"),
      fc.jsonValue({ maxDepth: 2 }),
      int(0, 120),
      pick("|\r\n|\n|\x1b[0m"),
    )
    .map(([p, v, cut, suf]) => `${p}${json(v).slice(0, cut)}${suf}`),
  fc
    .tuple(
      pick("|[out] |[stderr] "),
      pick(
        "step_update|item.started|item.completed|assistant|user|result|error|turn.failed",
      ),
      gStr(60),
    )
    .map(([p, type, text]) => `${p}${json({ type, text, message: text })}`),
);

describe("coordinator-log-parser properties", () => {
  it("is total and deterministic on ANSI, UTF-8, surrogate pairs, CRLF, and broken JSON", () =>
    check(102001, chaoticLine, (line) => {
      const out = parseStreamJsonLogEntry(line);
      expect(parseStreamJsonLogEntry(line)).toEqual(out);
      if (out) {
        expect(out.isStreamJson).toBe(true);
        expect(typeof out.summary).toBe("string");
        expect(["default", "info", "muted", "error"]).toContain(out.tone);
      }
    }));

  it("never splits UTF-16 surrogate pairs when truncating provider payloads", () =>
    check(102002, fc.tuple(int(0, 3), longUni, longUni), ([kind, a, b]) => {
      const line = makeProviderLine(kind, a, b);
      const res = parseStreamJsonLogEntry(line);
      expect(res).not.toBeNull();
      expect(LONE_SURROGATE.test(res?.summary ?? "")).toBe(false);
      expect(LONE_SURROGATE.test(res?.detail ?? "")).toBe(false);
      expect(parseStreamJsonLogEntry(line)).toEqual(res);
    }));
});

const chiefEvArb: fc.Arbitrary<cs.ChiefStreamEvent> = fc.record({
  type: fc.constantFrom(...cs.CHIEF_STREAM_EVENT_TYPES),
  seq: opt(int(0, 12)),
  turn_id: opt(int(1, 3)),
  kind: opt(
    pick<cs.ChiefStreamStepKind>(
      "thinking|tool_start|tool_end|progress|cards_generating",
    ),
  ),
  tool_name: opt(pick("read_file|run_cmd|search")),
  call_id: opt(pick("c1|c2|c3")),
  summary: opt(gStr()),
  delta: opt(gStr()),
  is_error: opt(fc.boolean()),
  input_tokens: opt(int(0, 5000)),
  output_tokens: opt(int(0, 5000)),
  status: opt(pick("completed|failed|cancelled|error")),
  turn_summary: opt(gStr()),
  error_message: opt(gStr()),
});

type Action =
  | { kind: "ev"; ev: cs.ChiefStreamEvent }
  | { kind: "cancel"; id: number }
  | { kind: "clear"; id: number }
  | { kind: "reconcile"; id: number; status: string };

const actionArb: fc.Arbitrary<Action> = fc.oneof(
  chiefEvArb.map((ev) => ({ kind: "ev" as const, ev })),
  int(0, 3).map((id) => ({ kind: "cancel" as const, id })),
  int(0, 3).map((id) => ({ kind: "clear" as const, id })),
  fc
    .tuple(int(1, 3), pick("running|completed|failed|cancelled"))
    .map(([id, status]) => ({
      kind: "reconcile" as const,
      id,
      status,
    })),
);

function stepChief(st: cs.ChiefStreamReducerState, a: Action, idx: number) {
  if (a.kind === "ev") {
    const next = cs.reduceChiefStreamState(st, a.ev, NOW + idx);
    if (typeof a.ev.seq === "number" && a.ev.seq > 0) {
      const dup = cs.reduceChiefStreamState(next, a.ev, NOW + idx);
      expect(dup.turns).toEqual(next.turns);
      expect(dup.lastSeqByTurn).toEqual(next.lastSeqByTurn);
    }
    return next;
  }
  if (a.kind === "cancel") return cs.markTurnCancelling(st, a.id);
  if (a.kind === "clear") return cs.clearTurnCancelling(st, a.id);
  return cs.reconcileSettledTurns(st, [{ id: a.id, status: a.status }]);
}

function checkCumulativeReplay(
  chunks: string[],
  extra: string,
  exact: boolean,
) {
  const apply = (s: cs.ChiefStreamReducerState, ev: cs.ChiefStreamEvent) =>
    cs.reduceChiefStreamState(s, ev, NOW);
  const td = (seq: number, delta: string): cs.ChiefStreamEvent => ({
    type: "text_delta",
    turn_id: 7,
    seq,
    delta,
  });
  let st = apply(cs.createInitialChiefStreamState(), {
    type: "turn_start",
    turn_id: 7,
    seq: 1,
  });
  let seq = 1;
  for (const d of chunks) st = apply(st, td((seq += 1), d));
  const acc = chunks.join("");
  expect(st.turns[7]?.streamedText).toBe(acc);
  st = apply(st, { type: "connected", turn_id: 7 });
  if (chunks.length >= 2) {
    st = apply(st, td(2, chunks[0]));
    expect(st.turns[7]?.streamedText).toBe(acc);
  }
  const suffix = exact ? "" : extra;
  st = apply(st, td(seq + 1, `${acc}${suffix}`));
  return { st, want: `${acc}${suffix}` };
}

describe("chief-stream-reducer properties", () => {
  it("preserves invariants under arbitrary SSE sequences, duplicates, reconnects, and cancels", () =>
    check(
      102003,
      fc.tuple(
        arr(actionArb, 45, 1),
        fc.string({ unit: "binary", maxLength: 100 }),
      ),
      ([actions, raw]) => {
        const parsed = cs.parseChiefStreamEvent(raw);
        if (parsed) expect(cs.CHIEF_STREAM_EVENT_TYPES).toContain(parsed.type);
        let st = cs.createInitialChiefStreamState();
        for (let i = 0; i < actions.length; i += 1) {
          const prevSeq = { ...st.lastSeqByTurn };
          st = stepChief(st, actions[i], i);
          checkChiefInvariants(st, prevSeq);
        }
      },
    ));

  it("does not duplicate accumulated text when replaying cumulative deltas after reconnect", () => {
    const arb = fc.tuple(arr(gStr(20, 1), 8, 1), gStr(20), fc.boolean());
    return check(102004, arb, ([chunks, extra, exact]) => {
      const { st, want } = checkCumulativeReplay(chunks, extra, exact);
      expect(st.turns[7]?.streamedText).toBe(want);
      expect(st.replayingTurnId).toBeNull();
    });
  });
});

const safeProse = gStr(40).map((s) => s.replace(/[\r\n`~]/g, " "));
const planRowArb: fc.Arbitrary<ParsedPlanRow> = fc.record(
  {
    Text: gStr(50),
    Source: opt(int(-1_000_000, 1_000_000)),
    Paths: opt(arr(gStr(24), 4)),
    Depends: opt(arr(gStr(12), 3)),
    Inputs: opt(arr(fc.record({ task: gStr(12), part: gStr(8) }), 3)),
    required_checks: opt(arr(gStr(20), 3)),
  },
  { requiredKeys: ["Text"] },
);

describe("proposal-plan-draft properties", () => {
  it("never throws on arbitrary Markdown, nested fences, CRLF, and arbitrary JSON", () => {
    const lineArb = fc.oneof(
      gStr(40),
      pick("```vrn-plan|```|````md|````|~~~|~~~~md|  ```vrn-plan  "),
      fc.jsonValue({ maxDepth: 3 }).map((v) => json(v)),
    );
    const mdArb = fc
      .tuple(arr(lineArb, 18), pick("\n|\r\n"))
      .map(([l, e]) => l.join(e));
    return check(102005, mdArb, (body) => {
      const ex = pd.extractProposalPlanDraft(body);
      expect(pd.hasServerProposalPlanFence(body)).toBe(ex.found);
      expect(ex.found).toBe(ex.blocks.length > 0);
      expect(ex.serverBlock).toEqual(ex.blocks[0] ?? null);
      for (let i = 0; i < ex.blocks.length; i += 1) {
        const b = ex.blocks[i];
        expect(b.index).toBe(i);
        expect(body.slice(b.start, b.end)).toBe(b.fullMatch);
        expect(pd.parseProposalPlanDraftPayload(b.rawPayload)).toEqual(
          b.parsed,
        );
        pd.parseJsonAst(b.rawPayload);
      }
    });
  });

  it("ignores vrn-plan blocks nested inside outer backtick or tilde code fences", () => {
    const outerArb = fc.oneof(
      int(4, 6).map((n) => "`".repeat(n)),
      int(3, 6).map((n) => "~".repeat(n)),
    );
    const arb = fc.tuple(
      outerArb,
      arr(planRowArb, 4, 1),
      safeProse,
      pick("\n|\r\n"),
    );
    return check(102006, arb, ([f, rows, prose, eol]) => {
      const inner = ["```vrn-plan", json(rows), "```"].join(eol);
      const body = [prose, `${f}md`, inner, f, prose].join(eol);
      const ex = pd.extractProposalPlanDraft(body);
      expect(ex.found).toBe(false);
      expect(ex.blocks).toHaveLength(0);
      expect(pd.hasServerProposalPlanFence(body)).toBe(false);
    });
  });

  it("round-trips valid plan rows in array and envelope forms without loss", () => {
    const arb = fc.tuple(
      arr(planRowArb, 5, 1),
      fc.boolean(),
      pick("\n|\r\n"),
      safeProse,
    );
    return check(102007, arb, ([rows, env, eol, prose]) => {
      const payload = json(env ? { rows } : rows);
      const body = [prose, "```vrn-plan", payload, "```", prose].join(eol);
      const ex = pd.extractProposalPlanDraft(body);
      expect(ex.found).toBe(true);
      expect(ex.error).toBeNull();
      expect(ex.rows).toEqual(
        rows.map((r) => ({
          Text: r.Text,
          Source: r.Source === 0 ? 0 : r.Source,
          Paths: r.Paths,
          Impact: undefined,
          Inputs: r.Inputs,
          required_checks: r.required_checks,
          ...(r.Depends !== undefined ? { Depends: r.Depends } : {}),
        })),
      );
    });
  });
});

const codeArb = int(1, 30).map((n) => `VRN-${n}`);
const sheetArb = fc
  .tuple(int(0, 3), int(1, 20))
  .map(([k, n]) => makeSheet(k, n));
const projArb = aStr(24, 1);

function runTrailIdempotency(proj: string, raw: DeskSheet[], rev: number) {
  const uniq = raw.filter(
    (s, i, list) => list.findIndex((o) => o.id === s.id) === i,
  );
  const root = "VRN-1";
  const ents = [
    entityOf(root),
    ...uniq.flatMap((s) => ("code" in s ? [entityOf(s.code)] : [])),
  ];
  return withStorage(() => {
    const upd = dh.computePersistedTrailUpdate;
    const base = {
      activeTrailRoot: root,
      sheets: [STREAM, ...uniq],
      focusedSheetId: uniq[0].id,
      currentRev: rev,
      nowMs: NOW,
    };
    const u1 = upd({ ...base, prev: {}, persistedActiveRoot: null });
    const u2 = upd({ ...base, prev: u1.nextTrails, persistedActiveRoot: root });
    const data = { activeRoot: root, trails: u1.nextTrails };
    ts.savePersistedTrails("live", data, NOW, proj);
    const l1 = ts.loadPersistedTrails("live", NOW, proj);
    ts.savePersistedTrails("live", l1, NOW, proj);
    const l2 = ts.loadPersistedTrails("live", NOW, proj);
    const p1 = ts.pruneStaleTrails(l2, NOW);
    const p2 = ts.pruneStaleTrails(p1.data, NOW);
    const r1 = resolveFallbackSheets([], ents, root, l2.trails, STREAM);
    const nr = r1.nextRoot ?? root;
    const r2 = resolveFallbackSheets(r1.sheets, ents, nr, l2.trails, STREAM);
    return { u1, u2, l1, l2, p1, p2, r1, r2 };
  });
}

type IsoTuple = [string, string, "live" | "demo", string, string, string];

function runProjectIsolation([kA, kB, mode, cA, cB, draftA]: IsoTuple) {
  const nA = ts.normalizeProjectKey(kA);
  fc.pre(nA !== ts.normalizeProjectKey(kB));
  return withStorage(() => {
    const snapA = { ...makeTrailData(cA, 10), chiefChatDraft: draftA };
    ts.saveWorkspaceRecovery(mode, snapA, kA, NOW);
    ts.savePersistedTrails(mode, makeTrailData(cB, 20), NOW, kB);
    const a = ts.loadWorkspaceRecovery(mode, `  ${kA.toUpperCase()}  `, NOW);
    const b = ts.loadWorkspaceRecovery(mode, kB, NOW);
    return {
      nA,
      a,
      b,
      wsA: ts.workspaceStorageKey(mode, kA),
      wsB: ts.workspaceStorageKey(mode, kB),
    };
  });
}

type BoundsTuple = [DeskSheet[], DeskSheet[], string, number];

function runTrailBounds([open, evicted, query, draftLen]: BoundsTuple) {
  const res = dh.computeOpenedStreamState(open, evicted);
  const codes = [
    ...new Set(open.flatMap((s) => ("code" in s ? [s.code] : []))),
  ];
  const root = codes[0] ?? "VRN-1";
  const ents = [...new Set([root, ...codes])].map(entityOf);
  const focusedId = open[0]?.id ?? `entity:${root}`;
  const trail = { sheets: open, focusedId, updatedAt: NOW, lastSeenRev: 1 };
  const resolved = dh.resolveEntityHashTrail(
    root,
    STREAM,
    { [root]: trail },
    ents,
  );
  const filters = ts.sanitizeStreamFilters({
    query,
    levels: ["L1", "L1", "L2", "BAD"],
  });
  return {
    res,
    resolved,
    filters,
    draft: ts.sanitizeChiefChatDraft("x".repeat(draftLen)),
  };
}

describe("desk trail and storage properties", () => {
  it("isolates persisted trails and workspace recovery by normalized project key", () => {
    const modeArb = pick<"live" | "demo">("live|demo");
    const arb = fc.tuple(projArb, projArb, modeArb, codeArb, codeArb, gStr(80));
    return check(102008, arb, (tuple) => {
      const [, , , cA, cB, draftA] = tuple;
      const out = runProjectIsolation(tuple);
      expect(ts.normalizeProjectKey(out.nA)).toBe(out.nA);
      expect(out.wsA).not.toBe(out.wsB);
      expect(out.a.activeRoot).toBe(cA);
      expect(out.a.chiefChatDraft).toBe(draftA);
      expect(out.b.activeRoot).toBe(cB);
      expect(out.b.chiefChatDraft).toBe("");
    });
  });

  it("bounds open sheet history, evicted stack, query length, and chat draft length", () => {
    const s14 = arr(sheetArb, 14);
    const arb = fc.tuple(s14, s14, aStr(700), int(0, 25_000));
    return check(102009, arb, (tuple) => {
      const [open, evicted] = tuple;
      const { res, resolved, filters, draft } = runTrailBounds(tuple);
      if (!open.some((s) => s.id === "stream:root")) {
        expect(res.sheets.length).toBeLessThanOrEqual(6);
        const cap = open.length >= 6 ? 6 : evicted.length;
        expect(res.evicted.length).toBeLessThanOrEqual(cap);
      }
      expect(resolved.sheets.length).toBeLessThanOrEqual(6);
      expect(filters.query.length).toBeLessThanOrEqual(500);
      expect(filters.levels).toEqual(["L1", "L2"]);
      expect(draft.length).toBeLessThanOrEqual(20_000);
    });
  });

  it("keeps trail persistence, pruning, update checks, and fallback resolution idempotent", () => {
    const arb = fc.tuple(projArb, arr(sheetArb, 5, 1), int(1, 50));
    return check(102010, arb, ([p, raw, rev]) => {
      const out = runTrailIdempotency(p, raw, rev);
      expect(out.u1.shouldSave).toBe(true);
      expect(out.u2.shouldSave).toBe(false);
      expect(out.u2.trailsChanged).toBe(false);
      expect(out.l2).toEqual(out.l1);
      expect(out.p2.prunedCount).toBe(0);
      expect(out.p2.data).toEqual(out.p1.data);
      expect(out.r2.sheets).toEqual(out.r1.sheets);
    });
  });
});
