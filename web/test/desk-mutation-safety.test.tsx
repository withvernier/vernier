import { afterEach, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { getGetStateQueryKey } from "@/api/generated/desk";
import type { Command, Integration, StateSnapshot } from "@/api/generated/model";
import { mapSnapshotToLiveItems, useDeskData, type DeskInboxItem } from "@/api/use-desk-data";
import { dispatchNativeCommand } from "@/app/use-macos-bridge";
import { buildMergeBatchPayload } from "@/features/desk/batch-selection";
import { CaliperMergeBar } from "@/features/desk/sheets/vernier-caliper-sections";
import { resolveDeskApprovalTarget } from "@/features/desk/sliding/desk-decision-dialogs";
import { parseMacosNativeCommand } from "@/lib/runtime-schemas";
import { buildStreamEntities } from "@/lib/stream-items";

const originalFetch = globalThis.fetch;
afterEach(() => { globalThis.fetch = originalFetch; });

const merge: Integration = {
  repo: "repo", source: "work", target: "main", sha: "c".repeat(40),
  targetHead: "a".repeat(40), commits: ["c".repeat(40)], tasks: ["VRN-3"], canMerge: true,
};

function snapshot(): StateSnapshot {
  return {
    project: "repo", scope: "project", repos: {}, unblocks: {}, merges: [merge],
    data: { rev: 43, tasks: [{ id: "task", title: "Feature", number: 3, kind: "work", state: "merge_due" }] },
  };
}

function desk(mode: "live" | "demo", ready: boolean, data = snapshot()) {
  const client = new QueryClient();
  if (ready) client.setQueryData(getGetStateQueryKey(), data);
  let result!: ReturnType<typeof useDeskData>;
  function Probe() { result = useDeskData(mode); return null; }
  renderToStaticMarkup(<QueryClientProvider client={client}><Probe /></QueryClientProvider>);
  return result;
}

it("only confirms the exact integration reviewed, ignoring unrelated revisions", () => {
  const { tasks, items, reviews } = mapSnapshotToLiveItems(snapshot());
  const entity = buildStreamEntities(tasks, items, reviews)[0];
  const confirmation = { entity, reasons: ["Draft"] };
  const current = { ...entity, summary: "Other activity" };
  expect(resolveDeskApprovalTarget([current], confirmation)).toBe(current);
  for (const change of [
    { repo: "another" }, { target: "dev" }, { source: "peer" }, { sha: "d".repeat(40) },
    { targetHead: "b".repeat(40) }, { syncHead: "e".repeat(40) }, { updateCheckout: true },
    { tasks: ["VRN-3", "VRN-4"] }, { commits: ["c".repeat(40), "f".repeat(40)] },
  ]) {
    const changed = { ...entity, liveRef: { merge: { ...merge, ...change } } };
    expect(resolveDeskApprovalTarget([changed], confirmation)).toBeUndefined();
  }
});

it("keeps single and batch worktrees unless cleanup was requested", async () => {
  const batch = {
    repo: "repo", target: "main", targetHead: "a".repeat(40), updateCheckout: false,
    items: [merge, { ...merge, source: "other", sha: "e".repeat(40) }], excluded: [], dryRunVerified: true,
  };
  expect(buildMergeBatchPayload(batch, 43).cleanup_worktree).toBe(false);
  expect(buildMergeBatchPayload(batch, 43, { cleanupWorktree: true }).cleanup_worktree).toBe(true);
  expect(renderToStaticMarkup(<CaliperMergeBar />)).toContain('checked=""');
  expect(renderToStaticMarkup(<CaliperMergeBar cleanupWorktree={false} />)).not.toContain('checked=""');
  expect(renderToStaticMarkup(<CaliperMergeBar cleanupWorktree />)).toContain('checked=""');
  const sent: boolean[] = [];
  globalThis.fetch = (async (_input, init) => {
    sent.push(JSON.parse(String(init?.body)).cleanup_worktree);
    return Response.json({ merged: true });
  }) as typeof fetch;
  const live = desk("live", true);
  await live.decideItems(live.inboxItems, "approved");
  await live.decideItems(live.inboxItems, "approved", undefined, { cleanupWorktree: true });
  expect(sent).toEqual([false, true]);
});

it("rejects a blank critical return locally and forwards the operator's reason and gate pins", async () => {
  const live = desk("live", true);
  const item: DeskInboxItem = {
    ...live.inboxItems[0], kind: "review", level: "L3",
    liveRef: {
      taskId: "task", letterId: 12,
      critical: { part: "R1", plan: 1, page_sha256: "1".repeat(64), before: "a", change: "b", verdict: null },
    },
  };
  const sent: Command[] = [];
  globalThis.fetch = (async (_input, init) => {
    sent.push(JSON.parse(String(init?.body)));
    return Response.json({ task: "task" });
  }) as typeof fetch;
  expect(await live.decideItems([item], "returned", "  ")).toBe(false);
  expect(sent).toHaveLength(0);
  expect(await live.decideItems([item], "returned", "Keep current API")).toBe(true);
  const { Action, Verdict, Body, ID, Plan, Part, page_sha256, confirm_l3 } = sent[0];
  expect({ Action, Verdict, Body, ID, Plan, Part, page_sha256, confirm_l3 }).toEqual({
    Action: "decide_critical", Verdict: "return", Body: "Keep current API", ID: 12, Plan: 1,
    Part: "R1", page_sha256: "1".repeat(64), confirm_l3: true,
  });
});

it("keeps a live create draft until Desk acknowledges the task, with demo isolated", async () => {
  const sent: Command[] = [];
  globalThis.fetch = (async (_input, init) => {
    sent.push(JSON.parse(String(init?.body)));
    if (sent.length === 1) return Response.json({}, { status: 409 });
    if (sent.length === 2) return Response.json({});
    return Response.json({ task: "task" });
  }) as typeof fetch;
  expect(await desk("live", false).createTask("Test")).toBe(false);
  expect(await desk("demo", false).createTask("Test")).toBe(true);
  expect(sent).toHaveLength(0);
  const live = desk("live", true);
  expect(await live.createTask("Test", "Details")).toBe(false);
  expect(await live.createTask("Test", "Details")).toBe(false);
  expect(await live.createTask("Test", "Details")).toBe(true);
  const { Action, Title, Body, Rev } = sent[2];
  expect({ Action, Title, Body, Rev }).toEqual({ Action: "create", Title: "Test", Body: "Details", Rev: 43 });
});

it("never submits a decision with an invented or missing live revision", async () => {
  let calls = 0;
  globalThis.fetch = (async () => { calls++; return Response.json({}); }) as typeof fetch;
  const item = { id: "1", task: "VRN-3", liveRef: { requestId: 7 } } as DeskInboxItem;
  const missing = desk("live", true, { ...snapshot(), data: {} });
  expect(missing.rev).toBe(0);
  expect(await missing.decideItems([item], "approved")).toBe(false);
  expect(await desk("live", false).decideItems([item], "approved")).toBe(false);
  expect(calls).toBe(0);
});

it("accepts and dispatches the native macOS ⌘2 chat command", () => {
  expect(parseMacosNativeCommand("chat")).toEqual({ ok: true, data: "chat" });
  let kitOpen: boolean | null = null;
  let overlayClosed = false;
  const handled = dispatchNativeCommand("chat", {
    setKitOpen: (v) => { kitOpen = Boolean(v); },
    setActiveOverlay: (v) => { overlayClosed = v === null; },
    toggleOverlay: () => {},
    openPrimaryEntity: () => {},
    openStreamSheet: () => {},
    setNewTaskOpen: () => {},
    refresh: () => {},
  });
  expect(handled).toBe(true);
  expect(kitOpen).toBe(false);
  expect(overlayClosed).toBe(true);
});
