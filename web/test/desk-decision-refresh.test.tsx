import { afterEach, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { getGetStateQueryKey } from "@/api/generated/desk";
import type { Command, StateSnapshot } from "@/api/generated/model";
import { mapSnapshotToLiveItems, useDeskData } from "@/api/use-desk-data";
import { executeDeskDecision } from "@/api/desk/decision-refresh";
import { DeskApiError } from "@/api/mutator";

const original = globalThis.fetch;
afterEach(() => { globalThis.fetch = original; });
const stale = "Карточка изменилась. Обновите страницу и проверьте новую версию.";
const when = "2026-03-15T09:00:00Z";
const plan = {
  id: "task", number: 7, title: "Plan", kind: "work", state: "plan_review", updated_rev: 42, request: 21,
  history: [{ id: 21, plan: 1, body: "Reviewed plan", decision: "", at: when }],
};
const proposal = {
  id: 10, title: "Proposal", body: "Reviewed text", task: null, sender: "agent",
  status: "pending", thread: "thread", created_at: when,
};
function snapshot(rev = 42, tasks: unknown[] = [plan], letters: unknown[] = []): StateSnapshot {
  return { project: "repo", scope: "local", repos: {}, merges: [], unblocks: {}, data: { rev, tasks, letters } };
}

function submit(before: StateSnapshot, after: StateSnapshot, overrides = {}) {
  const calls: Command[] = [];
  let reads = 0;
  globalThis.fetch = (async (url, opts) => {
    expect(String(url)).toBe("/api/state?mode=summary&closed_limit=40&include_sources=false");
    expect(opts?.cache).toBe("no-store");
    reads++;
    return Response.json(after);
  }) as typeof fetch;
  const result = executeDeskDecision({
    targets: mapSnapshotToLiveItems(before).items,
    initialRev: 42, defaultRepo: "repo", verdict: "approved",
    postAction: async command => {
      calls.push(command);
      if (calls.length === 1) throw new DeskApiError(409, stale);
      return { rev: 46 };
    },
    postMerge: async () => { throw new Error("unexpected merge"); },
    ...overrides,
  }, before);
  return { calls, result, reads: () => reads };
}

it("replays one unchanged plan after unrelated activity with a distinct command ID", async () => {
  const other = { ...plan, id: "other", number: 9 };
  const flow = submit(snapshot(), snapshot(45, [plan, other]));
  expect(await flow.result).toBe(46);
  expect(flow.reads()).toBe(1);
  expect(flow.calls.map(c => [c.Action, c.ID, c.Rev])).toEqual([["approve",21,42],["approve",21,45]]);
  expect(flow.calls[0].command_id).not.toEqual(flow.calls[1].command_id);
});

it("does not accept a replacement, an edited plan, an old snapshot or a new message", async () => {
  for (const fresh of [
    snapshot(42), snapshot(41), { ...snapshot(43), project: "elsewhere" },
    snapshot(43, [{ ...plan, request: 22 }]),
    snapshot(43, [{ ...plan, updated_rev: 43 }]),
    snapshot(43, [{ ...plan, history: [{ ...plan.history[0], body: "changed" }] }]),
    snapshot(43, [{ ...plan, history: [{ ...plan.history[0], decision: "approve" }] }]),
    snapshot(43, [plan], [{ ...proposal, task: "task" }]),
  ]) {
    const flow = submit(snapshot(), fresh);
    expect(await flow.result.catch(error => error.message)).toBe(stale);
    expect(flow.calls).toHaveLength(1);
  }
});

it("matches the whole pending proposal thread before a second take", async () => {
  const before = snapshot(42, [], [proposal]);
  const flow = submit(before, snapshot(43, [], [proposal]));
  expect(await flow.result).toBe(46);
  expect(flow.calls.map(c => [c.Action, c.ID, c.Rev])).toEqual([["take",10,42],["take",10,43]]);
  for (const thread of [[proposal, { ...proposal, id: 12 }], [{ ...proposal, private: true }], [{ ...proposal, status: "accepted" }]]) {
    const changed = submit(before, snapshot(43, [], thread));
    expect(await changed.result.catch(error => error.message)).toBe(stale);
    expect(changed.calls).toHaveLength(1);
  }
});

it("never repeats a batch, a return, a critical gate or a merge", async () => {
  const [item] = mapSnapshotToLiveItems(snapshot()).items;
  const critical = { ...item, level: "L3", liveRef: { letterId: 9, critical: { part: "R1" } } };
  const merge = { ...item, level: "L4", liveRef: { merge: { repo: "repo" } } };
  for (const opts of [{ targets: [item,item] }, { verdict: "returned" }, { targets: [critical] }, { targets: [merge] }]) {
    let calls = 0;
    const reject = async () => { calls++; throw new DeskApiError(409, stale); };
    const flow = submit(snapshot(), snapshot(45), { ...opts, postAction: reject, postMerge: reject });
    expect(await flow.result.catch(error => error.message)).toBe(stale);
    expect(flow.reads()).toBe(0);
    expect(calls).toBe(1);
  }
});

it("will not replay an ambiguous failure, another kind of conflict or a second stale response", async () => {
  for (const error of [new Error("offline"), new DeskApiError(409, "different conflict"), new DeskApiError(409, stale)]) {
    let calls = 0;
    const flow = submit(snapshot(), snapshot(45), { postAction: async () => { calls++; throw error; } });
    expect(await flow.result.catch(error => error.message)).toBe(error.message);
    expect(calls).toBe(error.message === stale ? 2 : 1);
  }
});

it("keeps the rejection if a fresh snapshot cannot be obtained", async () => {
  const flow = submit(snapshot(), snapshot(45));
  globalThis.fetch = (async () => { throw new Error("offline"); }) as typeof fetch;
  expect(await flow.result.catch(error => error.message)).toBe(stale);
  expect(flow.calls).toHaveLength(1);
});

it("blocks a second click before React commits the pending state", async () => {
  const client = new QueryClient();
  client.setQueryData(getGetStateQueryKey(), snapshot());
  let live!: ReturnType<typeof useDeskData>;
  function Probe() { live = useDeskData("live"); return null; }
  renderToStaticMarkup(<QueryClientProvider client={client}><Probe /></QueryClientProvider>);
  const calls: Command[] = [];
  globalThis.fetch = (async (_url, init) => {
    calls.push(JSON.parse(String(init?.body)));
    return Response.json({ rev: 43 });
  }) as typeof fetch;
  const click = () => live.decideItems(live.inboxItems, "approved");
  expect(await Promise.all([click(), click()])).toEqual([true, false]);
  expect(calls.map(c => c.ID)).toEqual([21]);
  client.clear();
});
