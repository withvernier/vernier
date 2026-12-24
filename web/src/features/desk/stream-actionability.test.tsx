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
import { StreamSheet, type StreamSheetProps } from "./stream-sheet";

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
  setLocale("en", { persist: false });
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
