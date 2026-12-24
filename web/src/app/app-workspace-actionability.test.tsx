import { getLocale, setLocale } from "@/lib/i18n";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { overrideGlobals } from "../../test/with-window";
import { AppDeskView } from "./app-workspace";
import { useAppWorkspace, useWorkspaceControls } from "./use-app-workspace";

const taskId = "853aae21-d7eb-49ec-9a7a-f1855336c57f";
const mine = {
  task_id: taskId,
  group: "mine",
  phase: "review",
  lifecycle: "open",
  primary_part: "R2",
  primary_action: "review_result",
  available_actions: ["review_result", "return"],
  reason: "result_review_due",
};
const other = {
  task_id: "background",
  title: "Background build",
  group: "other",
  phase: "running",
  lifecycle: "open",
  reason: "active_run",
};
const past = {
  task_id: "done",
  title: "Completed migration",
  group: "past",
  phase: "done",
  lifecycle: "open",
  reason: "evidence_complete",
};
const task = {
  id: taskId,
  number: 1149,
  title: "Verify migration",
  kind: "work",
  state: "results_due",
  plan: 1,
  parts: [{ key: "R2", text: "Verify the schema", state: "review", request: 29 }],
  history: [{ id: 29, key: "R2", plan: 1, body: "Schema reviewed.", at: "2026-12-24T12:00:00Z" }],
};

class EventStream extends EventTarget {
  static current: EventStream;
  readyState = 1;
  onopen: ((event: Event) => void) | null = null;
  onerror = null;
  onmessage = null;

  constructor(readonly url: string) {
    super();
    EventStream.current = this;
  }

  close() {
    this.readyState = 2;
  }

  update(rev: number) {
    this.dispatchEvent(new MessageEvent("update", {
      data: JSON.stringify({ kind: "decision", rev }),
    }));
  }
}

function Workspace() {
  const workspace = useAppWorkspace();
  const controls = useWorkspaceControls(workspace);
  return <AppDeskView workspace={workspace} controls={controls} />;
}

let dom: JSDOM;
let root: Root;
let client: QueryClient;
let restore: () => void;
let initialLocale: string;
let container: HTMLElement;
let projectionRev: number;
let stateRev: number;
let actionStatus: number;
let delayProjection: ((response: Response) => Promise<Response>) | undefined;
let requests: URL[];
let writes: Record<string, unknown>[];

function settle() {
  return new Promise<void>((resolve) => setTimeout(resolve, 10));
}

function handleDeskRequest(input: string, init?: RequestInit) {
  const url = new URL(input, "http://localhost");
  requests.push(url);
  switch (url.pathname) {
    case "/api/state":
      return Response.json({
        project: "vernier", task_prefix: "VRN", data: { rev: stateRev, tasks: [task] },
      });
    case "/api/actionability": {
      expect(init?.method).toBe("GET");
      const current = projectionRev === 12;
      const groups = { mine: current ? [mine] : [], other: current ? [other] : [other, mine], past: [past] };
      const group = url.searchParams.get("group") as keyof typeof groups;
      const items = groups[group].map((item) =>
        !current && item === mine ? { ...other, task_id: taskId, title: "Migration moved on" } : item,
      );
      const response = Response.json({
        items, rev: projectionRev,
        counts: { mine: groups.mine.length, other: groups.other.length, past: 1, total: 3 },
      });
      const delay = delayProjection;
      delayProjection = undefined;
      return delay ? delay(response) : response;
    }
    case "/api/action":
      expect(init?.method).toBe("POST");
      writes.push(JSON.parse(String(init?.body)));
      projectionRev = stateRev = 13;
      return Response.json({ rev: 13 }, { status: actionStatus });
    case "/api/signals":
      return Response.json({ signals: [] });
    case "/api/capabilities":
      return Response.json({ mode: "local", auth_required: false });
    case "/api/auth/me":
      return Response.json({ authenticated: false });
    case "/api/onboarding/status":
      return Response.json({ ready: true, repo: { repo_name: "vernier" } });
    default:
      return Response.json({});
  }
}

beforeEach(() => {
  initialLocale = getLocale();
  setLocale("en", { persist: false, notifyBridge: false });
  dom = new JSDOM("<div id='root'></div>", { url: "http://localhost", pretendToBeVisual: true });
  const window = dom.window;
  window.HTMLElement.prototype.scrollTo = () => {};
  projectionRev = stateRev = 12;
  actionStatus = 200;
  delayProjection = undefined;
  requests = [];
  writes = [];
  restore = overrideGlobals({
    window, document: window.document, localStorage: window.localStorage,
    sessionStorage: window.sessionStorage, HTMLElement: window.HTMLElement,
    Element: window.Element, Node: window.Node, MutationObserver: window.MutationObserver,
    IS_REACT_ACT_ENVIRONMENT: true,
    requestAnimationFrame: window.requestAnimationFrame.bind(window),
    cancelAnimationFrame: window.cancelAnimationFrame.bind(window),
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: EventStream,
    fetch: async (url: string, init?: RequestInit) => handleDeskRequest(url, init),
  });
  container = window.document.getElementById("root")!;
  root = createRoot(container);
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
});

afterEach(async () => {
  await act(async () => {
    root.unmount();
    await settle();
  });
  client.clear();
  restore();
  dom.window.close();
  setLocale(initialLocale, { persist: false, notifyBridge: false });
});

async function mount() {
  await act(async () => root.render(
    <QueryClientProvider client={client}><Workspace /></QueryClientProvider>,
  ));
}

function queue() {
  return container.querySelector('[aria-label="Queue"]');
}

function button(label: string, scope: ParentNode = container) {
  return [...scope.querySelectorAll("button")].find((item) =>
    item.textContent?.trim() === label && !item.closest("[hidden]"),
  );
}

async function until(assertion: () => void) {
  for (let attempt = 0; ; attempt++) {
    try {
      assertion();
      return;
    } catch (error) {
      if (attempt === 60) throw error;
    }
    await act(settle);
  }
}

async function click(label: string) {
  await until(() => expect(button(label)?.disabled).toBe(false));
  await act(async () => button(label)?.click());
}

async function openQueue() {
  await mount();
  await click("Queue");
  await until(() => expect(queue()?.textContent).toContain(task.title));
}

it("opens the live queue from the workspace and switches among all groups and external signals", async () => {
  await mount();
  await until(() => expect(button("Queue")).toBeDefined());
  expect(requests.some(({ pathname }) => pathname === "/api/actionability")).toBe(false);
  await click("Queue");
  await until(() => expect(queue()?.textContent).toContain("How the action was chosen"));
  expect(requests.find(({ pathname }) => pathname === "/api/actionability")?.search)
    .toBe("?group=mine&limit=50&offset=0");
  expect(queue()?.querySelector("article")?.querySelectorAll("button")).toHaveLength(1);
  await click("No action needed from you 1");
  await until(() => expect(queue()?.querySelector("article")?.textContent).toContain(other.title));
  expect(queue()?.querySelector("article button")).toBeNull();
  await click("History 1");
  await until(() => expect(queue()?.querySelector("article")?.textContent).toContain(past.title));
  await click("External signals");
  await until(() => expect(queue()?.textContent).toContain("No external signals yet."));
  expect(requests.some(({ pathname }) => pathname === "/api/signals")).toBe(true);
  await click("Stream");
  expect(queue()).toBeNull();
});

for (const { button: label, body } of [
  { button: "Approve", body: { Action: "approve", ID: 29, Part: "R2" } },
  { button: "Return for revision", body: { Action: "return", ID: 29, Part: "R2", Body: "Please add a check." } },
  { button: "Close", body: { Action: "close_task", status: "cancelled", Part: "", reason: "Please add a check." } },
]) {
  it(`submits a revision-bound ${label} command and refreshes the queue`, async () => {
    await openQueue();
    await click("Review result");
    expect(writes).toEqual([]);
    if (label === "Close") await click("Close task VRN-1149");
    if (label !== "Approve") {
      const textarea = queue()?.querySelector("textarea")!;
      await act(async () => {
        textarea.value = "Please add a check.";
        textarea.dispatchEvent(new dom.window.Event("input", { bubbles: true }));
      });
    }
    await click(label);
    await until(() => expect(button("Your decision 0")).toBeDefined());
    expect(writes).toHaveLength(1);
    const expected = { Task: taskId, Rev: 12, ...body };
    for (const [field, value] of Object.entries(expected)) {
      expect(writes[0][field]).toBe(value);
    }
  });
}

it("refreshes the projection on Desk SSE without waiting for the state snapshot", async () => {
  await openQueue();
  expect(EventStream.current.url).toBe("/api/events");
  projectionRev = 13;
  await act(async () => EventStream.current.update(13));
  await until(() => expect(button("Your decision 0")).toBeDefined());
  expect(stateRev).toBe(12);
  expect(button("Review result")).toBeUndefined();
  await click("No action needed from you 2");
  await click("VRN-1149Migration moved on");
  expect(queue()?.querySelector("article")?.textContent).toContain("Migration moved on");
});

it("rejects a stale confirmation before posting the action", async () => {
  await openQueue();
  await click("Review result");
  projectionRev = 13;
  await click("Approve");
  await until(() => expect(queue()?.querySelector("[role=alert]")?.textContent).toContain("Desk has changed"));
  expect(writes).toEqual([]);
});

it("blocks a preflight response overtaken by a newer SSE revision", async () => {
  await openQueue();
  await click("Review result");
  let release: (() => void) | undefined;
  delayProjection = (response) => new Promise((resolve) => {
    release = () => resolve(response);
  });
  await click("Approve");
  expect(release).toBeDefined();
  const projectionReads = () => requests.filter(({ pathname }) => pathname === "/api/actionability").length;
  const beforeUpdate = projectionReads();
  await act(async () => EventStream.current.update(13));
  await until(() => expect(projectionReads()).toBeGreaterThan(beforeUpdate));
  projectionRev = 13;
  await act(async () => release?.());
  await until(() => expect(queue()?.querySelector("[role=alert]")?.textContent).toContain("Desk has changed"));
  await until(() => expect(button("Your decision 0")).toBeDefined());
  expect(writes).toEqual([]);
});

it("shows a revision conflict and reloads the queue after POST", async () => {
  await openQueue();
  const stateReads = () => requests.filter(({ pathname }) => pathname === "/api/state").length;
  const initialReads = stateReads();
  actionStatus = 409;
  await click("Review result");
  await click("Approve");
  await until(() => expect(queue()?.querySelector("[role=alert]")?.textContent).toContain("Desk has changed"));
  await until(() => expect(button("Your decision 0")).toBeDefined());
  await until(() => expect(stateReads()).toBeGreaterThan(initialReads));
  expect(writes).toHaveLength(1);
});
