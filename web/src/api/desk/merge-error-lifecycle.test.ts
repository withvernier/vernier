import { expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import { act, createElement } from "react";
import { createRoot } from "react-dom/client";
import type { Integration, StateSnapshot } from "@/api/generated/model";
import { mapSnapshotToLiveItems } from "./snapshot";
import type { RawTask } from "./types";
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
  snapshot,
  rev,
  onUpdate,
}: {
  snapshot?: StateSnapshot;
  rev: number;
  onUpdate: (value: DeskMutationsResult) => void;
}) {
  onUpdate(useDeskMutations({
    mode: "live", liveReady: true, rev, snapshot, defaultRepo: "vernier",
    invalidateAll: () => {}, demoItems: [], setDemoItems: () => {},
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
