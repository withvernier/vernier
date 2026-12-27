import { expect, test } from "bun:test";
import {
  environmentManager,
  QueryClient,
  QueryClientProvider,
} from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import { act, type ReactElement } from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { clearRunHoldState, setRunHoldState } from "@/api/desk/hold";
import { getLiveDiff, type LiveDiffSnapshot } from "@/api/desk/live-diff";
import { ensureLocaleLoaded, getLocale, setLocale, t } from "@/lib/i18n";
import { overrideGlobals } from "../../../test/with-window";
import { ChatLiveAgentsDock } from "./chat-live-agents-dock";
import { LIVE_DIFF_POLL_MS, LiveDiffBody } from "./live-diff-drawer";
import type { CoordinatorStatusResponse } from "./types";

const dispatchId = 31;
const path = "/api/coordinator/dispatches/31/live-diff";
const patch = "+<img src=x onerror=alert(1)>\n";
const initial: LiveDiffSnapshot = {
  dispatch_id: 31,
  diff_sha: "a".repeat(64),
  updated_at: "2026-12-24T00:00:00.123456789Z",
  running: true,
  truncated: false,
  unchanged: false,
  files: [{ path: "src/app.ts", status: "modified", added: 1, deleted: 2 }],
  patch,
};

function unchanged(snapshot: LiveDiffSnapshot, running: boolean) {
  const { files, patch, ...metadata } = snapshot;
  return { ...metadata, unchanged: true, running, updated_at: "2026-12-24T00:00:18Z" };
}

function dock(active: boolean) {
  const status: CoordinatorStatusResponse = {
    active_count: active ? 1 : 0,
    dispatches: active ? [{
      id: dispatchId, task_key: "VRN-1074", part_key: "R2", task_title: "Live worktree diff",
      status: "running", branch: "coord/live-diff", work_run_id: 1607, plan_version: 1,
      priority: 1, paths: [], created_at: initial.updated_at, updated_at: initial.updated_at,
    }] : [],
    manual_runs: [], runners: [], waiting: [], max_parallel: 2, mode: "suggest",
    paused_by_breaker: false, ready_count: 0, rev: 1, stalled_count: 0,
    total_active_runs: active ? 1 : 0, wave_budget: 10, wave_used: 1,
  };
  return <ChatLiveAgentsDock status={status} runners={[]} enabled busyAction={null} initialExpanded />;
}

function mount(fetchImpl: typeof fetch) {
  const dom = new JSDOM("<!doctype html><div id='root'></div>", {
    url: "http://127.0.0.1:8791/",
    pretendToBeVisual: true,
  });
  const win = dom.window;
  const setInt = globalThis.setInterval;
  const clearInt = globalThis.clearInterval;
  const polls = new Map<ReturnType<typeof setInt>, () => void>();
  environmentManager.setIsServer(() => false);
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  });
  const restore = overrideGlobals({
    window: win,
    document: win.document,
    navigator: win.navigator,
    Window: win.Window,
    Document: win.Document,
    HTMLElement: win.HTMLElement,
    SVGElement: win.SVGElement,
    HTMLButtonElement: win.HTMLButtonElement,
    Node: win.Node,
    Element: win.Element,
    Event: win.Event,
    MouseEvent: win.MouseEvent,
    MutationObserver: win.MutationObserver,
    getComputedStyle: win.getComputedStyle.bind(win),
    requestAnimationFrame: win.requestAnimationFrame.bind(win),
    cancelAnimationFrame: win.cancelAnimationFrame.bind(win),
    IS_REACT_ACT_ENVIRONMENT: true,
    fetch: fetchImpl,
    setInterval: (callback: () => void, delay?: number, ...args: unknown[]) => {
      if (delay !== LIVE_DIFF_POLL_MS) return setInt(callback, delay, ...args);
      const timer = setInt(() => {}, delay);
      polls.set(timer, callback);
      return timer;
    },
    clearInterval: (timer: ReturnType<typeof setInt>) => {
      polls.delete(timer);
      clearInt(timer);
    },
  });
  const content = win.document.getElementById("root")!;
  const root = createRoot(content);
  const flush = () =>
    act(async () => {
      await new Promise((r) => setTimeout(r, 0));
    });
  return {
    render: async (element: ReactElement | null) => {
      await act(async () =>
        root.render(
          element ? (
            <QueryClientProvider client={queryClient}>{element}</QueryClientProvider>
          ) : null,
        ),
      );
      await flush();
    },
    click: async (selector: string) => {
      await act(async () => content.querySelector<HTMLButtonElement>(selector)!.click());
      await flush();
    },
    content,
    pendingPolls: () => polls.size,
    poll: async () => {
      const [, callback] = [...polls.entries()][0]!;
      await act(async () => { callback(); });
      await flush();
    },
    cleanup: async () => {
      await act(async () => root.unmount());
      queryClient.clear();
      environmentManager.setIsServer(() => typeof window === "undefined");
      restore();
      win.close();
    },
  };
}

test("the dock offers a live diff button for an active dispatch with a worktree", () => {
  const expectedAria = `aria-label="${t("liveDiff.buttonLabel")}"`;
  expect(renderToStaticMarkup(dock(true))).toContain(expectedAria);
  expect(renderToStaticMarkup(dock(false))).not.toContain(expectedAria);
});

test("the dock shows hold badge and release action when an active dispatch run is held", () => {
  setRunHoldState({ runId: 1607, taskCode: "VRN-1074", part: "R2", holdActive: true });
  try {
    const html = renderToStaticMarkup(dock(true));
    expect(html).toContain('data-dock-hold-badge="1607"');
    expect(html).toContain('data-dock-hold-release="1607"');
  } finally {
    clearRunHoldState();
  }
});

test("the drawer polls by digest and retains the final snapshot when the run ends", async () => {
  const changed: LiveDiffSnapshot = {
    ...initial,
    diff_sha: "b".repeat(64),
    patch: "+next revision\n",
    truncated: true,
    files: [{ path: "asset.png", status: "untracked", binary: true, added: 0, deleted: 0 }],
  };
  const responses = [initial, unchanged(initial, true), changed, unchanged(changed, false)];
  const requests: string[] = [];
  const app = mount(async (input) => {
    requests.push(String(input));
    return Response.json(responses.shift());
  });
  try {
    expect(requests).toEqual([]);
    await app.render(<LiveDiffBody dispatchId={dispatchId} />);
    expect(app.content.textContent).toContain("src/app.ts");
    expect(app.content.textContent).toContain("+1 −2");
    expect(app.content.querySelector("pre")?.textContent).toBe(patch);
    expect(app.content.querySelector("img")).toBeNull();
    await app.poll();
    expect(app.content.querySelector("pre")?.textContent).toBe(patch);
    await app.poll();
    expect(app.content.textContent).toContain("asset.png");
    expect(app.content.textContent).toContain(t("liveDiff.binaryLabel"));
    expect(app.content.textContent).toContain(t("liveDiff.truncatedNotice"));
    await app.poll();
    expect(app.content.querySelector("pre")?.textContent).toBe(changed.patch);
    expect(app.content.textContent).toContain(t("liveDiff.statusEnded"));
    expect(app.content.querySelector("time")?.dateTime).toBe("2026-12-24T00:00:18Z");
    expect(app.pendingPolls()).toBe(0);
    expect(requests).toEqual([
      path, `${path}?since_sha=${initial.diff_sha}`, `${path}?since_sha=${initial.diff_sha}`,
      `${path}?since_sha=${changed.diff_sha}`,
    ]);
  } finally {
    await app.cleanup();
  }
});

test("an unavailable worktree can be retried, and closing cancels an in-flight refresh", async () => {
  let requestCount = 0;
  let inFlight: AbortSignal | undefined;
  let resolve: (response: Response) => void = () => {};
  const empty = { ...initial, files: [], patch: "" };
  const app = mount(async (_input, options) => {
    requestCount++;
    if (requestCount === 1) return Response.json({}, { status: 404 });
    if (requestCount === 2) return Response.json(empty);
    inFlight = options?.signal ?? undefined;
    return new Promise<Response>((done) => { resolve = done; });
  });
  try {
    await app.render(<LiveDiffBody dispatchId={dispatchId} />);
    expect(app.content.querySelector('[role="alert"]')?.textContent).toContain(t("liveDiff.errors.notFound"));
    expect(app.pendingPolls()).toBe(0);
    await app.click("button");
    expect(app.content.textContent).toContain(t("liveDiff.emptyNotice"));
    await app.poll();
    expect(inFlight?.aborted).toBe(false);
    await app.render(null);
    expect(inFlight?.aborted).toBe(true);
    await act(async () => resolve(Response.json(initial)));
    expect(app.content.textContent).toBe("");
    expect(app.pendingPolls()).toBe(0);
  } finally {
    await app.cleanup();
  }
});

test("the client rejects mismatched dispatches, incomplete snapshots, and unchanged responses without a matching digest", async () => {
  const responses = [
    { ...initial, dispatch_id: 32 },
    { ...initial, files: undefined },
    unchanged(initial, true),
    { ...unchanged(initial, true), diff_sha: "c".repeat(64) },
  ];
  const restore = overrideGlobals({ fetch: async () => Response.json(responses.shift()) });
  try {
    const readError = (previous?: LiveDiffSnapshot) =>
      getLiveDiff(31, { previous }).catch((error: Error) => error);
    expect(await readError()).toEqual(new Error("Live diff response belongs to a different dispatch."));
    expect(await readError()).toBeInstanceOf(Error);
    expect(await readError()).toEqual(new Error("Unchanged live diff response has no matching snapshot."));
    expect(await readError(initial)).toEqual(new Error("Unchanged live diff response has no matching snapshot."));
  } finally {
    restore();
  }
});

test("the drawer renders unified git patches via @pierre/diffs without injecting raw HTML", async () => {
  const unifiedPatch = [
    "diff --git a/src/app.ts b/src/app.ts",
    "--- a/src/app.ts",
    "+++ b/src/app.ts",
    "@@ -1,1 +1,1 @@",
    '-const a = "<img src=x onerror=alert(1)>";',
    '+const a = "safe";',
    "",
  ].join("\n");
  const snapshot: LiveDiffSnapshot = {
    ...initial,
    running: false,
    patch: unifiedPatch,
  };
  const app = mount(async () => Response.json(snapshot));
  try {
    await app.render(<LiveDiffBody dispatchId={dispatchId} />);
    expect(app.content.querySelector('[data-live-diff-pierre="true"]')).not.toBeNull();
    expect(app.content.querySelector("diffs-container")).not.toBeNull();
    expect(app.content.querySelector("img")).toBeNull();
  } finally {
    await app.cleanup();
  }
});

test("live diff drawer renders localized ru strings when locale is switched", async () => {
  const prevLocale = getLocale();
  await ensureLocaleLoaded("ru");
  setLocale("ru", { persist: false, notifyBridge: false });
  const app = mount(async () =>
    Response.json({ ...initial, running: false, files: [], patch: "" }),
  );
  try {
    expect(renderToStaticMarkup(dock(true))).toContain('aria-label="Живой дифф"');
    await app.render(<LiveDiffBody dispatchId={dispatchId} />);
    expect(app.content.textContent).toContain("Запуск завершён");
    expect(app.content.textContent).toContain("В рабочей копии нет изменений.");
  } finally {
    setLocale(prevLocale, { persist: false, notifyBridge: false });
    await app.cleanup();
  }
});
