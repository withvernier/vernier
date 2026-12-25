import { expect, it } from "bun:test";
import { QueryClient, QueryClientProvider, QueryObserver } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import { act, createElement, type Dispatch, type SetStateAction } from "react";
import { createRoot } from "react-dom/client";
import { getGetStateQueryKey } from "@/api/generated/desk";
import type { Integration, StateSnapshot } from "@/api/generated/model";
import { mapSnapshotToLiveItems } from "./snapshot";
import type { DataMode, DeskInboxItem, RawTask } from "./types";
import { useDeskMutations } from "./use-desk-mutations";

const mergeFailure = "Merge conflict in app.ts";

function makeSnapshot(rev: number, tasks: RawTask[], merges: Integration[] | null): StateSnapshot {
  return {
    project: "vernier", scope: "all", task_prefix: "OPS", repos: {}, unblocks: {},
    data: { rev, tasks },
    merges,
  };
}

function makeTask(number: number): RawTask {
  return { id: `task-${number}`, number, title: `Task ${number}`, kind: "work", state: "merge_due" };
}

function makeMerge(task: RawTask): Integration {
  const sha = task.number.toString(16).padStart(40, "0");
  return {
    repo: "vernier", target: "main", targetHead: "1".repeat(40), source: `feat/task-${task.number}`,
    sha, commits: [sha], tasks: [`VRN-${task.number}`], canMerge: false,
  };
}

type DeskMutationsResult = ReturnType<typeof useDeskMutations>;

function Harness({
  mode = "live",
  liveReady = true,
  snapshot,
  rev,
  invalidateAll = () => {},
  setDemoItems = () => {},
  onUpdate,
}: {
  mode?: DataMode;
  liveReady?: boolean;
  snapshot?: StateSnapshot;
  rev: number;
  invalidateAll?: () => void;
  setDemoItems?: Dispatch<SetStateAction<DeskInboxItem[]>>;
  onUpdate: (value: DeskMutationsResult) => void;
}) {
  onUpdate(useDeskMutations({
    mode, liveReady, rev, snapshot, defaultRepo: "vernier",
    invalidateAll, demoItems: [], setDemoItems,
  }));
  return null;
}

it("keeps pending merge errors and removes errors for missing, completed, or closed merges on refresh", async () => {
  const tasks = [101, 102, 103, 104].map(makeTask);
  const merges = tasks.map(makeMerge);
  const initialSnapshot = makeSnapshot(10, tasks, merges);
  const { items } = mapSnapshotToLiveItems(initialSnapshot);
  const dom = new JSDOM("<!doctype html><div id='root'></div>");
  const globals = globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean };
  const saved = {
    window: globals.window, document: globals.document, navigator: globals.navigator,
    fetch: globals.fetch, IS_REACT_ACT_ENVIRONMENT: globals.IS_REACT_ACT_ENVIRONMENT,
  };
  const queryClient = new QueryClient();
  let latest!: DeskMutationsResult;
  const onUpdate = (value: DeskMutationsResult) => { latest = value; };

  Object.assign(globals, {
    window: dom.window, document: dom.window.document, navigator: dom.window.navigator,
    IS_REACT_ACT_ENVIRONMENT: true,
    fetch: async (url: string) => {
      expect(url).toBe("/api/git/merge");
      return Response.json({ detail: mergeFailure }, { status: 422 });
    },
  });
  const root = createRoot(dom.window.document.getElementById("root")!);
  const refresh = (rev: number, snapshot?: StateSnapshot) => act(async () => {
    root.render(createElement(QueryClientProvider, { client: queryClient }, createElement(Harness, { snapshot, rev, onUpdate })));
  });

  try {
    await refresh(10, initialSnapshot);
    await act(async () => {
      for (const item of items) expect(await latest.decideItems([item], "approved")).toBe(false);
    });
    const allErrors = Object.fromEntries(tasks.map(({ number }) => [`OPS-${number}`, mergeFailure]));
    expect(latest.mergeErrorsByCode).toEqual(allErrors);

    await refresh(10);
    expect(latest.mergeErrorsByCode).toEqual(allErrors);

    await refresh(11, makeSnapshot(11, [
      tasks[0],
      { ...tasks[1], state: "open" },
      { ...tasks[2], state: "evidence_complete" },
      { ...tasks[3], closed_status: "cancelled" },
    ], [merges[0], merges[2], merges[3]]));
    expect(latest.mergeErrorsByCode).toEqual({ "OPS-101": mergeFailure });

    await refresh(12, makeSnapshot(12, tasks, merges));
    expect(latest.mergeErrorsByCode).toEqual({ "OPS-101": mergeFailure });

    await refresh(13, makeSnapshot(13, tasks, null));
    expect(latest.mergeErrorsByCode).toEqual({});

    await act(async () => {
      expect(await latest.decideItems([items[0]], "approved")).toBe(false);
    });
    expect(latest.mergeErrorsByCode).toEqual({});
  } finally {
    await act(async () => { root.unmount(); });
    queryClient.clear();
    Object.assign(globals, saved);
    dom.window.close();
  }
});

it("guards answerQuestion against demo fallback in live mode, blocks double-clicks, and awaits state/actionability refresh", async () => {
  const questionSnapshot: StateSnapshot = {
    project: "vernier", scope: "all", task_prefix: "VRN", repos: {}, merges: [], unblocks: {},
    data: {
      rev: 20,
      tasks: [],
      letters: [{
        id: 77, title: "Question", body: "Pick one", sender: "Agent", status: "pending",
        task: null, thread: "q-thread", options: ["Alpha", "Beta"], answer: null,
        created_at: "2026-12-25T10:00:00Z",
      }],
    },
  };
  const [questionItem] = mapSnapshotToLiveItems(questionSnapshot).items;
  const dom = new JSDOM("<!doctype html><div id='root'></div>");
  const globals = globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean };
  const saved = {
    window: globals.window, document: globals.document, navigator: globals.navigator,
    fetch: globals.fetch, IS_REACT_ACT_ENVIRONMENT: globals.IS_REACT_ACT_ENVIRONMENT,
  };
  const queryClient = new QueryClient();
  let latest!: DeskMutationsResult;
  let invalidated = 0;
  let demoMutations = 0;
  let actionCalls = 0;
  let resolveAction!: (res: Response) => void;
  let resolveActionability!: (val: { rev: number }) => void;

  const stateKey = getGetStateQueryKey();
  const actionabilityKey = ["/api/actionability", "stream", { includeClosed: true }] as const;
  let stateRefetches = 0;
  let actionabilityRefetches = 0;
  queryClient.setQueryData(stateKey, { data: { rev: 20 } });
  queryClient.setQueryData(actionabilityKey, { rev: 20 });

  const stopState = new QueryObserver(queryClient, {
    queryKey: stateKey,
    staleTime: 60_000,
    retry: false,
    queryFn: async () => {
      stateRefetches += 1;
      return { data: { rev: 21 } };
    },
  }).subscribe(() => {});
  const stopActionability = new QueryObserver(queryClient, {
    queryKey: actionabilityKey,
    staleTime: 60_000,
    retry: false,
    queryFn: async () => {
      actionabilityRefetches += 1;
      return new Promise<{ rev: number }>((res) => { resolveActionability = res; });
    },
  }).subscribe(() => {});

  Object.assign(globals, {
    window: dom.window, document: dom.window.document, navigator: dom.window.navigator,
    IS_REACT_ACT_ENVIRONMENT: true,
    fetch: (url: string) => {
      expect(url).toBe("/api/action");
      actionCalls += 1;
      return new Promise<Response>((res) => { resolveAction = res; });
    },
  });
  const root = createRoot(dom.window.document.getElementById("root")!);
  const render = (liveReady: boolean, rev: number) => act(async () => {
    root.render(createElement(QueryClientProvider, { client: queryClient }, createElement(Harness, {
      mode: "live", liveReady, rev, snapshot: questionSnapshot,
      invalidateAll: () => { invalidated += 1; },
      setDemoItems: () => { demoMutations += 1; },
      onUpdate: (value) => { latest = value; },
    })));
  });

  try {
    // Live mode when not ready must NOT fall into demo branch.
    await render(false, 0);
    await act(async () => {
      expect(await latest.answerQuestion(questionItem, "Alpha")).toBe(false);
    });
    expect(demoMutations).toBe(0);
    expect(invalidated).toBe(1);
    expect(actionCalls).toBe(0);

    // Live mode when ready: block concurrent double-click and keep isMutating true until refresh finishes.
    await render(true, 20);
    let firstDone = false;
    let secondResult: boolean | undefined;
    let firstPromise!: Promise<boolean>;
    await act(async () => {
      firstPromise = latest.answerQuestion(questionItem, "Alpha").then((ok) => { firstDone = true; return ok; });
      secondResult = await latest.answerQuestion(questionItem, "Beta");
    });
    expect(secondResult).toBe(false);
    expect(actionCalls).toBe(1);
    expect(latest.isMutating).toBe(true);

    // Resolve POST /api/action -> state & actionability invalidation starts, answerQuestion awaits it.
    await act(async () => {
      resolveAction(Response.json({ rev: 21 }));
      await Promise.resolve();
    });
    expect(firstDone).toBe(false);
    expect(latest.isMutating).toBe(true);
    expect(stateRefetches).toBeGreaterThanOrEqual(1);
    expect(actionabilityRefetches).toBe(1);

    await act(async () => {
      resolveActionability({ rev: 21 });
      expect(await firstPromise).toBe(true);
    });
    expect(firstDone).toBe(true);
    expect(latest.isMutating).toBe(false);
    expect(queryClient.getQueryData(actionabilityKey)).toEqual({ rev: 21 });
  } finally {
    stopState();
    stopActionability();
    await act(async () => { root.unmount(); });
    queryClient.clear();
    Object.assign(globals, saved);
    dom.window.close();
  }
});
