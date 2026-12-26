import { expect, test } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import { act } from "react";
import { createRoot } from "react-dom/client";
import type { ActionabilityPage, TaskActionability } from "@/api/desk/actionability";
import type { DeskTaskItem } from "@/api/use-desk-data";
import { getLocale, setLocale } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { overrideGlobals } from "../../../test/with-window";
import { useDeskControls } from "./sliding/use-desk-controls";
import { StreamSheet, type StreamSheetProps } from "./stream-sheet";
import {
  clearStreamActionabilityCache,
  useStreamActionability,
} from "./use-stream-actionability";

const projectUrl = "http://localhost/p/example/";
const actionabilityPath = "/p/example/api/actionability";
const noop = () => {};

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  const code = overrides.code ?? "VRN-101";
  const number = overrides.number ?? 101;
  return {
    id: code,
    code,
    number,
    title: `Task ${code}`,
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "test",
    origin: "internal",
    isPending: false,
    state: "in_progress",
    unread: false,
    time: "1m",
    author: "Vernier",
    summary: "",
    branch: "main",
    parentTaskId: null,
    paths: [],
    unblocks: [],
    openspecFiles: [],
    parts: [],
    runs: [],
    inputChecks: [],
    history: [],
    letters: [],
    timeline: [],
    markdownBody: "",
    hasConversation: true,
    hasDiff: false,
    taskItem: { id: `task-${number}`, code } as DeskTaskItem,
    ...overrides,
  };
}

function makeProjectedTask(
  overrides: Partial<TaskActionability> & { task_id: string },
): TaskActionability {
  return {
    lifecycle: "open",
    phase: "results_due",
    group: "other",
    owner: { kind: "agent", id: "worker-1" },
    reason: "work_in_progress",
    ...overrides,
  };
}

class FakeEventSource {
  static instances: FakeEventSource[] = [];
  readyState = 1;
  onopen: ((ev: Event) => unknown) | null = null;
  onerror: ((ev: Event) => unknown) | null = null;
  onmessage: ((ev: MessageEvent) => unknown) | null = null;
  private listeners = new Map<string, Set<EventListenerOrEventListenerObject>>();

  constructor(public readonly url: string) {
    FakeEventSource.instances.push(this);
  }

  addEventListener(type: string, listener: EventListenerOrEventListenerObject) {
    let set = this.listeners.get(type);
    if (!set) {
      set = new Set();
      this.listeners.set(type, set);
    }
    set.add(listener);
  }

  removeEventListener(type: string, listener: EventListenerOrEventListenerObject) {
    this.listeners.get(type)?.delete(listener);
  }

  emit(type: string, payload: unknown) {
    const event = { data: JSON.stringify(payload) } as MessageEvent;
    for (const listener of Array.from(this.listeners.get(type) ?? [])) {
      if (typeof listener === "function") listener(event);
      else listener.handleEvent(event);
    }
  }

  close() {
    this.readyState = 2;
    this.listeners.clear();
  }
}

interface StreamHarnessOptions {
  isLive: boolean;
  entities: StreamEntity[];
  scope?: StreamSheetProps["scope"];
  locale?: "ru" | "en";
  onActionabilityRequest?: (url: URL) => ActionabilityPage | Response;
  withEventSource?: boolean;
}

async function waitFor(predicate: () => boolean, attempts = 80) {
  for (let i = 0; i < attempts; i++) {
    if (predicate()) return;
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 10));
    });
  }
}

async function withStream(
  options: StreamHarnessOptions,
  check: (ctx: {
    container: HTMLElement;
    requests: URL[];
  }) => Promise<void>,
) {
  FakeEventSource.instances = [];
  const dom = new JSDOM('<div id="root"></div>', { url: projectUrl });
  const requests: URL[] = [];
  const globals: Record<string, unknown> = {
    window: dom.window,
    document: dom.window.document,
    navigator: dom.window.navigator,
    Element: dom.window.Element,
    HTMLElement: dom.window.HTMLElement,
    Node: dom.window.Node,
    Event: dom.window.Event,
    getComputedStyle: dom.window.getComputedStyle.bind(dom.window),
    IS_REACT_ACT_ENVIRONMENT: true,
    fetch: async (input: string) => {
      const url = new URL(input, projectUrl);
      requests.push(url);
      if (url.pathname === actionabilityPath && options.onActionabilityRequest) {
        const result = options.onActionabilityRequest(url);
        return result instanceof Response ? result : Response.json(result);
      }
      return new Response(null, { status: 404 });
    },
  };
  if (options.withEventSource) {
    globals.EventSource = FakeEventSource;
  }
  const restore = overrideGlobals(globals);
  const locale = getLocale();
  setLocale(options.locale ?? "en", { persist: false });
  const container = dom.window.document.getElementById("root")!;
  const root = createRoot(container);
  const client = new QueryClient();

  try {
    await act(async () => {
      root.render(
        <QueryClientProvider client={client}>
          <StreamSheet
            entities={options.entities}
            sheets={[{ id: "stream:root", kind: "stream" }]}
            focusedSheetId="stream:root"
            scope={options.scope ?? "active"}
            query=""
            levels={[]}
            risks={[]}
            canClose={false}
            isLive={options.isLive}
            onScopeChange={noop}
            onQueryChange={noop}
            onLevelsChange={noop}
            onRisksChange={noop}
            onOpenEntity={noop}
            onStackEntity={noop}
            onCloseSheet={noop}
          />
        </QueryClientProvider>,
      );
    });
    await check({ container, requests });
  } finally {
    await act(async () => root.unmount());
    client.clear();
    setLocale(locale, { persist: false });
    restore();
    dom.window.close();
  }
}

function sectionText(container: HTMLElement, label: string): string {
  return container.querySelector(`section[aria-label="${label}"]`)?.textContent ?? "";
}

test("groups live stream tasks from /api/actionability even when local heuristics disagree", async () => {
  const entities = [
    // Local heuristic says inWork (isPending=false, in_progress), server says mine
    makeEntity({ code: "VRN-101", number: 101, isPending: false, state: "in_progress" }),
    // Local heuristic says waiting (isPending=true), server says other
    makeEntity({ code: "VRN-102", number: 102, isPending: true, state: "review" }),
    // Local heuristic says waiting (isPending=true), server says past (cancelled -> archive, not recentTail)
    makeEntity({ code: "VRN-103", number: 103, isPending: true, state: "review" }),
    // Local heuristic says past (done/closed), server says other (e.g. merge not verified)
    makeEntity({
      code: "VRN-104",
      number: 104,
      isPending: false,
      state: "done",
      closedStatus: "done",
    }),
    // Server says past & open -> recent completed tail
    makeEntity({ code: "VRN-105", number: 105, isPending: false, state: "in_progress" }),
  ];

  const page: ActionabilityPage = {
    rev: 42,
    counts: { mine: 1, other: 2, past: 2, total: 5 },
    items: [
      makeProjectedTask({ task_id: "task-101", code: "VRN-101", group: "mine", phase: "plan_review" }),
      makeProjectedTask({ task_id: "task-102", code: "VRN-102", group: "other", phase: "results_due" }),
      makeProjectedTask({
        task_id: "task-103",
        code: "VRN-103",
        group: "past",
        lifecycle: "cancelled",
        phase: "done",
      }),
      makeProjectedTask({ task_id: "task-104", code: "VRN-104", group: "other", phase: "merge_due" }),
      makeProjectedTask({ task_id: "task-105", code: "VRN-105", group: "past", phase: "evidence_complete" }),
    ],
  };

  await withStream(
    {
      isLive: true,
      entities,
      scope: "all",
      onActionabilityRequest: () => page,
    },
    async ({ container, requests }) => {
      await waitFor(() => sectionText(container, "Waiting for decision").includes("VRN-101"));

      const actionabilityCalls = requests.filter((u) => u.pathname === actionabilityPath);
      expect(actionabilityCalls).toHaveLength(1);
      expect(actionabilityCalls[0]?.searchParams.get("include_closed")).toBe("true");

      const waiting = sectionText(container, "Waiting for decision");
      const inWork = sectionText(container, "In progress");
      const recent = sectionText(container, "Recently completed");
      const archive =
        container.querySelector('[data-stream-archive-section="true"]')?.textContent ?? "";

      expect(waiting).toContain("VRN-101");
      expect(waiting).not.toContain("VRN-102");
      expect(waiting).not.toContain("VRN-103");

      expect(inWork).toContain("VRN-102");
      expect(inWork).toContain("VRN-104");
      expect(inWork).not.toContain("VRN-101");

      expect(recent).toContain("VRN-105");
      expect(recent).not.toContain("VRN-103");
      expect(archive).toContain("VRN-103");
      expect(archive).not.toContain("VRN-104");
    },
  );
});

test("pending scope filters by server mine group instead of local isPending", async () => {
  const entities = [
    makeEntity({ code: "VRN-201", number: 201, isPending: false, state: "in_progress" }),
    makeEntity({ code: "VRN-202", number: 202, isPending: true, state: "review" }),
  ];

  const page: ActionabilityPage = {
    rev: 12,
    counts: { mine: 1, other: 1, past: 0, total: 2 },
    items: [
      makeProjectedTask({ task_id: "task-201", code: "VRN-201", group: "mine" }),
      makeProjectedTask({ task_id: "task-202", code: "VRN-202", group: "other" }),
    ],
  };

  await withStream(
    {
      isLive: true,
      entities,
      scope: "pending",
      onActionabilityRequest: () => page,
    },
    async ({ container }) => {
      await waitFor(() => sectionText(container, "Waiting for decision").includes("VRN-201"));

      const waiting = sectionText(container, "Waiting for decision");
      expect(waiting).toContain("VRN-201");
      expect(waiting).not.toContain("VRN-202");
      expect(sectionText(container, "In progress")).toBe("");
    },
  );
});

test("invalidates and refetches /api/actionability on newer SSE rev and skips stale rev", async () => {
  const entities = [
    makeEntity({ code: "VRN-301", number: 301, isPending: false, state: "in_progress" }),
  ];
  let currentPage: ActionabilityPage = {
    rev: 10,
    counts: { mine: 0, other: 1, past: 0, total: 1 },
    items: [makeProjectedTask({ task_id: "task-301", code: "VRN-301", group: "other" })],
  };

  await withStream(
    {
      isLive: true,
      entities,
      withEventSource: true,
      onActionabilityRequest: () => currentPage,
    },
    async ({ container, requests }) => {
      await waitFor(() => sectionText(container, "In progress").includes("VRN-301"));
      expect(requests.filter((u) => u.pathname === actionabilityPath)).toHaveLength(1);
      expect(FakeEventSource.instances).toHaveLength(1);

      const source = FakeEventSource.instances[0]!;
      // Stale rev must not trigger a refetch.
      source.emit("update", { kind: "decision", rev: 10 });
      await act(async () => {
        await new Promise((resolve) => setTimeout(resolve, 260));
      });
      expect(requests.filter((u) => u.pathname === actionabilityPath)).toHaveLength(1);

      // Newer rev invalidates the query and moves VRN-301 from other to mine.
      currentPage = {
        rev: 11,
        counts: { mine: 1, other: 0, past: 0, total: 1 },
        items: [makeProjectedTask({ task_id: "task-301", code: "VRN-301", group: "mine" })],
      };
      source.emit("update", { kind: "decision", rev: 11 });

      await waitFor(() => sectionText(container, "Waiting for decision").includes("VRN-301"));
      expect(requests.filter((u) => u.pathname === actionabilityPath)).toHaveLength(2);
      expect(sectionText(container, "Waiting for decision")).toContain("VRN-301");
      expect(sectionText(container, "In progress")).toBe("");
    },
  );
});

test("falls back to local grouping in demo mode without requesting /api/actionability or SSE", async () => {
  const entities = [
    makeEntity({ code: "VRN-401", number: 401, isPending: true, state: "review" }),
    makeEntity({ code: "VRN-402", number: 402, isPending: false, state: "in_progress" }),
    makeEntity({
      code: "VRN-403",
      number: 403,
      isPending: false,
      state: "done",
      closedStatus: "done",
    }),
  ];

  await withStream(
    {
      isLive: false,
      entities,
      withEventSource: true,
    },
    async ({ container, requests }) => {
      expect(requests.filter((u) => u.pathname === actionabilityPath)).toHaveLength(0);
      expect(FakeEventSource.instances).toHaveLength(0);

      expect(sectionText(container, "Waiting for decision")).toContain("VRN-401");
      expect(sectionText(container, "In progress")).toContain("VRN-402");
      expect(sectionText(container, "Recently completed")).toContain("VRN-403");
    },
  );
});

test("separates interactive Desk decisions from execution steps (start/plan/rework/submit/renew_critical)", async () => {
  const entities = [
    makeEntity({ code: "VRN-501", number: 501, isPending: true, state: "results_due" }),
    makeEntity({ code: "VRN-502", number: 502, isPending: true, state: "needs_plan" }),
    makeEntity({ code: "VRN-503", number: 503, isPending: false, state: "results_due" }),
    makeEntity({ code: "VRN-504", number: 504, isPending: false, state: "results_due" }),
    makeEntity({ code: "VRN-505", number: 505, isPending: false, state: "results_due" }),
    makeEntity({ code: "VRN-506", number: 506, isPending: false, state: "needs_plan" }),
    makeEntity({ code: "VRN-507", number: 507, isPending: false, state: "plan_review" }),
    makeEntity({ code: "VRN-508", number: 508, isPending: false, state: "merge_due" }),
  ];

  const page: ActionabilityPage = {
    rev: 50,
    counts: { mine: 8, other: 0, past: 0, total: 8 },
    items: [
      makeProjectedTask({ task_id: "task-501", code: "VRN-501", group: "mine", phase: "ready", primary_action: "start", available_actions: ["start"] }),
      makeProjectedTask({ task_id: "task-502", code: "VRN-502", group: "mine", phase: "plan", primary_action: "plan", available_actions: ["plan"] }),
      makeProjectedTask({ task_id: "task-503", code: "VRN-503", group: "mine", phase: "rework", primary_action: "rework", available_actions: ["rework"] }),
      makeProjectedTask({ task_id: "task-504", code: "VRN-504", group: "mine", phase: "running", primary_action: "submit", available_actions: ["submit"] }),
      makeProjectedTask({ task_id: "task-505", code: "VRN-505", group: "mine", phase: "blocked", primary_action: "renew_critical", available_actions: ["renew_critical"] }),
      makeProjectedTask({ task_id: "task-506", code: "VRN-506", group: "mine", phase: "review", primary_action: "answer_question", available_actions: ["answer_question", "plan"] }),
      makeProjectedTask({ task_id: "task-507", code: "VRN-507", group: "mine", phase: "review", primary_action: "review_plan", available_actions: ["review_plan", "return"] }),
      makeProjectedTask({ task_id: "task-508", code: "VRN-508", group: "mine", phase: "ready", primary_action: "start", available_actions: ["start", "merge"] }),
    ],
  };

  await withStream(
    { isLive: true, entities, onActionabilityRequest: () => page },
    async ({ container }) => {
      await waitFor(() => sectionText(container, "Waiting for decision").includes("VRN-506"));
      const waiting = sectionText(container, "Waiting for decision");
      const inWork = sectionText(container, "In progress");

      for (const code of ["VRN-501", "VRN-502", "VRN-503", "VRN-504", "VRN-505"]) {
        expect(waiting).not.toContain(code);
        expect(inWork).toContain(code);
      }
      for (const code of ["VRN-506", "VRN-507", "VRN-508"]) {
        expect(waiting).toContain(code);
        expect(inWork).not.toContain(code);
      }
    },
  );
});

function FooterStatsHarness({ entities }: { entities: StreamEntity[] }) {
  const actionability = useStreamActionability({ isLive: true });
  const controls = useDeskControls({
    entities, actionabilityByKey: actionability.byKey,
    sheets: [{ id: "stream:root", kind: "stream" }], overlayMode: null,
    onFocusSheet: noop, onExposeChange: noop, onOpenEntitySheet: noop,
    onStackDiffSheet: noop, onStackSpecSheet: noop, onCloseSheet: noop,
    onDecide: noop, onReplyInbox: noop, onReplyTask: noop, onCloseTask: noop,
    onBulkCloseTasks: noop, setComposerSheetId: noop, remarksByCode: {},
    setRemarksByCode: noop, returnTargetCode: null, setReturnTargetCode: noop,
    returnReason: "", setReturnReason: noop, closeTargetCode: null,
    setCloseTargetCode: noop, closeReason: "", setCloseReason: noop,
    setDiffFocusByCode: noop, unfoldSheet: noop,
    focusedSheet: { id: "stream:root", kind: "stream" }, focusedEntity: undefined,
    openComposerFor: noop, requestApprove: noop,
  });
  return <div data-stats="true">{JSON.stringify(controls.streamStats)}</div>;
}

test("synchronizes streamStats in useDeskControls with useStreamActionability", async () => {
  const entities = [
    makeEntity({ code: "VRN-601", number: 601, isPending: false, state: "needs_plan" }),
    makeEntity({ code: "VRN-602", number: 602, isPending: true, state: "results_due" }),
    makeEntity({ code: "VRN-603", number: 603, isPending: true, state: "review" }),
  ];
  const page: ActionabilityPage = {
    rev: 60,
    counts: { mine: 2, other: 0, past: 1, total: 3 },
    items: [
      makeProjectedTask({ task_id: "task-601", code: "VRN-601", group: "mine", phase: "review", primary_action: "answer_question", available_actions: ["answer_question"] }),
      makeProjectedTask({ task_id: "task-602", code: "VRN-602", group: "mine", phase: "ready", primary_action: "start", available_actions: ["start"] }),
      makeProjectedTask({ task_id: "task-603", code: "VRN-603", group: "past", lifecycle: "cancelled", phase: "done" }),
    ],
  };

  const dom = new JSDOM('<div id="root"></div>', { url: projectUrl });
  const restore = overrideGlobals({
    window: dom.window, document: dom.window.document, navigator: dom.window.navigator,
    Element: dom.window.Element, HTMLElement: dom.window.HTMLElement, Node: dom.window.Node,
    Event: dom.window.Event, IS_REACT_ACT_ENVIRONMENT: true,
    fetch: async (input: string) => {
      const url = new URL(input, projectUrl);
      return url.pathname === actionabilityPath ? Response.json(page) : new Response(null, { status: 404 });
    },
  });
  const container = dom.window.document.getElementById("root")!;
  const root = createRoot(container);
  const client = new QueryClient();

  try {
    await act(async () => {
      root.render(
        <QueryClientProvider client={client}>
          <FooterStatsHarness entities={entities} />
        </QueryClientProvider>,
      );
    });
    const expected = JSON.stringify({ waiting: 1, external: 0, active: 1, archived: 1 });
    await waitFor(() => container.querySelector('[data-stats="true"]')?.textContent === expected);
    expect(container.querySelector('[data-stats="true"]')?.textContent).toBe(expected);
  } finally {
    await act(async () => root.unmount());
    client.clear();
    restore();
    dom.window.close();
  }
});

test("deduplicates concurrent and sequential /api/actionability requests across multiple subscribers", async () => {
  clearStreamActionabilityCache();
  let fetchCount = 0;
  let resolveFetch!: (res: Response) => void;
  const firstResponse = new Promise<Response>((resolve) => { resolveFetch = resolve; });
  const page: ActionabilityPage = {
    rev: 77, counts: { mine: 1, other: 0, past: 0, total: 1 },
    items: [makeProjectedTask({ task_id: "task-771", code: "VRN-771", group: "mine", action_scope: "desk_operator" })],
  };
  function Subscriber({ id }: { id: string }) {
    const state = useStreamActionability({ isLive: true });
    return <div data-sub={id}>{state.rev ?? "loading"}</div>;
  }
  const dom = new JSDOM('<div id="root"></div>', { url: projectUrl });
  const restore = overrideGlobals({
    window: dom.window, document: dom.window.document, navigator: dom.window.navigator,
    Element: dom.window.Element, HTMLElement: dom.window.HTMLElement, Node: dom.window.Node,
    Event: dom.window.Event, IS_REACT_ACT_ENVIRONMENT: true,
    fetch: async (input: string) => {
      if (new URL(input, projectUrl).pathname !== actionabilityPath) return new Response(null, { status: 404 });
      fetchCount += 1;
      return fetchCount === 1 ? firstResponse : Response.json({ ...page, rev: 78 });
    },
  });
  const container = dom.window.document.getElementById("root")!;
  const root = createRoot(container);
  const [clientA, clientB, clientC] = [new QueryClient(), new QueryClient(), new QueryClient()];
  try {
    await act(async () => {
      root.render(<div><QueryClientProvider client={clientA}><Subscriber id="a" /></QueryClientProvider><QueryClientProvider client={clientB}><Subscriber id="b" /></QueryClientProvider></div>);
    });
    expect(fetchCount).toBe(1);
    resolveFetch(Response.json(page));
    await waitFor(() => container.querySelector('[data-sub="a"]')?.textContent === "77" && container.querySelector('[data-sub="b"]')?.textContent === "77");
    expect(fetchCount).toBe(1);
    await act(async () => {
      root.render(<div><QueryClientProvider client={clientA}><Subscriber id="a" /></QueryClientProvider><QueryClientProvider client={clientB}><Subscriber id="b" /></QueryClientProvider><QueryClientProvider client={clientC}><Subscriber id="c" /></QueryClientProvider></div>);
    });
    await waitFor(() => container.querySelector('[data-sub="c"]')?.textContent === "77");
    expect(fetchCount).toBe(1);
  } finally {
    await act(async () => root.unmount());
    clientA.clear(); clientB.clear(); clientC.clear(); clearStreamActionabilityCache();
    restore(); dom.window.close();
  }
});

test("uses action_scope from /api/actionability to classify desk_operator vs agent_worker tasks", async () => {
  const entities = [
    makeEntity({ code: "VRN-801", number: 801, isPending: false, state: "results_due" }),
    makeEntity({ code: "VRN-802", number: 802, isPending: true, state: "review" }),
  ];
  const page: ActionabilityPage = {
    rev: 80, counts: { mine: 2, other: 0, past: 0, total: 2 },
    items: [
      makeProjectedTask({ task_id: "task-801", code: "VRN-801", group: "mine", action_scope: "desk_operator", primary_action: "start", available_actions: ["start"] }),
      makeProjectedTask({ task_id: "task-802", code: "VRN-802", group: "mine", action_scope: "agent_worker", primary_action: "review_result", available_actions: ["review_result"] }),
    ],
  };
  await withStream({ isLive: true, entities, onActionabilityRequest: () => page }, async ({ container }) => {
    await waitFor(() => sectionText(container, "Waiting for decision").includes("VRN-801"));
    expect(sectionText(container, "Waiting for decision")).toContain("VRN-801");
    expect(sectionText(container, "Waiting for decision")).not.toContain("VRN-802");
    expect(sectionText(container, "In progress")).toContain("VRN-802");
  });
});

test("keeps schedule_pending_result out of Waiting for decision and passes live actionability into StreamEntityRow", async () => {
  clearStreamActionabilityCache();
  const entities = [
    makeEntity({ code: "VRN-1243", number: 1243, isPending: true, state: "results_due", part: "R1" }),
    makeEntity({ code: "VRN-1244", number: 1244, isPending: true, state: "results_due", part: "R1" }),
    makeEntity({ code: "VRN-1245", number: 1245, isPending: false, state: "results_due", part: "R1" }),
  ];
  const page: ActionabilityPage = {
    rev: 91, counts: { mine: 2, other: 1, past: 0, total: 3 },
    items: [
      makeProjectedTask({ task_id: "task-1243", code: "VRN-1243", group: "mine", phase: "results_due", reason: "schedule_pending_result", blocked_by_task: "VRN-1223", blocked_by_part: "R1" }),
      makeProjectedTask({ task_id: "task-1244", code: "VRN-1244", group: "mine", phase: "results_due", reason: "schedule_deadlock", blocked_by_task: "VRN-1224" }),
      makeProjectedTask({ task_id: "task-1245", code: "VRN-1245", group: "other", phase: "results_due", reason: "schedule_path_conflict", blocked_by_task: "VRN-1225" }),
    ],
  };
  await withStream({ isLive: true, locale: "ru", entities, onActionabilityRequest: () => page }, async ({ container }) => {
    await waitFor(() => Boolean(container.querySelector('[data-flow-stream-card="VRN-1243"][data-schedule-blocker="pending_result"]')));
    expect(sectionText(container, "Ждут решения")).not.toContain("VRN-1243");
    expect(sectionText(container, "Ждут решения")).not.toContain("VRN-1244");
    expect(sectionText(container, "В работе")).toContain("VRN-1243");
    const row = (code: string) => container.querySelector<HTMLElement>(`[data-flow-stream-card="${code}"]`);
    expect(row("VRN-1243")?.querySelector('[data-row-status="true"]')?.textContent).toBe("Ждёт слияния VRN-1223");
    expect(row("VRN-1243")?.textContent).not.toContain("Приёмка");
    expect(row("VRN-1244")?.querySelector('[data-row-status="true"]')?.textContent).toBe("Циклическая блокировка");
    expect(row("VRN-1245")?.querySelector('[data-row-status="true"]')?.textContent).toBe("Ждёт освобождения файлов");
  });
  clearStreamActionabilityCache();
});
