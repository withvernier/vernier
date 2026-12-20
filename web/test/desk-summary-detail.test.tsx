import { describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { JSDOM } from "jsdom";
import { getGetStateQueryKey } from "@/api/generated/desk";
import {
  DEFAULT_DESK_STATE_PARAMS,
  useHydratedSheetEntity,
} from "@/api/desk/detail";
import { useDeskSync, type DeskEventSourceLike } from "@/api/desk/sse";
import { useDeskData } from "@/api/use-desk-data";
import { EntitySheet } from "@/features/desk/sheets/entity-sheet";
import { SpecSheet } from "@/features/desk/sheets/plan-sheet";
import type { EntitySheetProps } from "@/features/desk/sheets/use-entity-sheet";
import type { DeskNavigator } from "@/lib/nav-graph";
import type { StreamEntity } from "@/lib/stream-items";
import { overrideGlobals } from "./with-window";

class FakeEventSource implements DeskEventSourceLike {
  readonly listeners = new Map<string, Set<EventListenerOrEventListenerObject>>();
  onopen: ((ev: Event) => unknown) | null = null;
  onerror: ((ev: Event) => unknown) | null = null;
  onmessage: ((ev: MessageEvent) => unknown) | null = null;

  addEventListener(type: string, listener: EventListenerOrEventListenerObject): void {
    const set = this.listeners.get(type) ?? new Set();
    set.add(listener);
    this.listeners.set(type, set);
  }

  removeEventListener(type: string, listener: EventListenerOrEventListenerObject): void {
    this.listeners.get(type)?.delete(listener);
  }

  emit(type: string, payload: unknown): void {
    const data = typeof payload === "string" ? payload : JSON.stringify(payload);
    const ev = { type, data } as unknown as MessageEvent;
    for (const listener of Array.from(this.listeners.get(type) ?? [])) {
      if (typeof listener === "function") listener(ev);
      else listener.handleEvent(ev);
    }
  }

  open(): void {
    this.onopen?.(new Event("open"));
  }

  close(): void {}
}

function createDomEnv() {
  const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", {
    url: "http://127.0.0.1:8791/",
  });
  const raf = (cb: FrameRequestCallback) => setTimeout(() => cb(Date.now()), 0) as unknown as number;
  const caf = (id: number) => clearTimeout(id);
  dom.window.requestAnimationFrame = raf;
  dom.window.cancelAnimationFrame = caf;
  const restore = overrideGlobals({
    window: dom.window,
    document: dom.window.document,
    navigator: dom.window.navigator,
    HTMLElement: dom.window.HTMLElement,
    Node: dom.window.Node,
    Element: dom.window.Element,
    Event: dom.window.Event,
    CustomEvent: dom.window.CustomEvent,
    MutationObserver: dom.window.MutationObserver,
    ResizeObserver: class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
    getComputedStyle: dom.window.getComputedStyle.bind(dom.window),
    requestAnimationFrame: raf,
    cancelAnimationFrame: caf,
    IS_REACT_ACT_ENVIRONMENT: true,
  });
  const container = dom.window.document.getElementById("root")!;
  return {
    container,
    cleanup() {
      restore();
      dom.window.close();
    },
  };
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

async function waitForCondition(predicate: () => boolean, timeoutMs = 600): Promise<void> {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (predicate()) return;
    await React.act(async () => {
      await new Promise((r) => setTimeout(r, 15));
    });
  }
}

const noopNav: DeskNavigator = {
  openTask: () => {},
  openTaskThread: () => {},
  openReview: () => {},
  openKnowledge: () => {},
};

function makeSummaryTaskEntity(code = "VRN-734", number = 734): StreamEntity {
  const part = {
    key: "R1",
    text: "Slim state and lazy hydration",
    state: "missing",
    paths: ["web/src/api/desk/sse.ts"],
    requiredChecks: ["bun test"],
  };
  const historyEntry = {
    id: 1577,
    key: "R1",
    decision: "",
    at: "12:00",
    reason: "",
    evidence: [{ scenario: "S1", required: true, status: "passed" as const }],
  };
  return {
    id: code,
    code,
    number,
    title: "Summary task title",
    kind: "review",
    level: "L2",
    risk: "low",
    riskReason: "Summary risk",
    origin: "internal",
    isPending: true,
    state: "plan_review",
    unread: true,
    time: "12:00",
    author: "agent",
    summary: "Summary preview text",
    branch: "feat/vrn-734-r1",
    parentTaskId: null,
    paths: ["web/src/api/desk/sse.ts"],
    unblocks: [],
    openspecChange: null,
    openspecFiles: [],
    parts: [part],
    runs: [],
    inputChecks: [],
    history: [historyEntry],
    letters: [],
    timeline: [],
    markdownBody: "",
    liveRef: {
      taskId: "11111111-1111-4111-8111-111111111111",
      requestId: 1577,
      partKey: "R1",
      evidence: [{ scenario: "S1", required: true, status: "passed" }],
    },
    taskItem: {
      id: "11111111-1111-4111-8111-111111111111",
      code,
      number,
      title: "Summary task title",
      kind: "work",
      parent: null,
      state: "plan_review",
      branch: "feat/vrn-734-r1",
      risk: "low",
      parts: [part],
      runs: [],
      inputChecks: [],
      openspecChange: null,
      openspecFiles: [],
      letters: [],
      history: [historyEntry],
    },
    hasConversation: false,
    hasDiff: true,
  };
}

function makeEntitySheetProps(entity: StreamEntity): EntitySheetProps {
  return {
    entity,
    allEntities: [entity],
    remarks: [],
    replyTargetId: null,
    diffOpen: false,
    specOpen: false,
    nav: noopNav,
    canClose: true,
    onOpenDiffSheet: () => {},
    onOpenSpecSheet: () => {},
    onCloseSheet: () => {},
    onOpenRelatedTask: () => {},
    onSelectReplyTarget: () => {},
    onQuoteToReply: () => {},
    onAddTextRemark: () => {},
    onUpdateRemark: () => {},
    onDeleteRemark: () => {},
    onAnswerQuestion: () => {},
    onDecideCritical: () => {},
    onOpenReturnDialog: () => {},
    onOpenCloseDialog: () => {},
  };
}

function buildTaskDetailPayload(version: number) {
  return {
    rev: 70 + version,
    task: {
      id: "11111111-1111-4111-8111-111111111111",
      number: 734,
      title: "Summary task title",
      kind: "work",
      state: "plan_review",
      parts: [
        {
          key: "R1",
          text: "Slim state and lazy hydration",
          state: "missing",
          paths: ["web/src/api/desk/sse.ts"],
          required_checks: ["bun test"],
        },
      ],
      history: [
        {
          id: 1577,
          plan: 1,
          key: "R1",
          body: "Detailed review body",
          ref: "abcdef1234567",
          at: "2026-12-20T12:00:00Z",
          decision: "",
          reason: "",
          openspec: {
            change: "vrn-734-change",
            files: [{ path: "proposal.md", body: `Hydrated OpenSpec proposal v${version}` }],
          },
          evidence: [
            { scenario: "S1", required: true, status: "passed", report: `Detailed evidence report v${version}` },
          ],
        },
      ],
    },
  };
}

describe("slim /api/state summary query and lazy sheet detail hydration", () => {
  it("fetches /api/state with mode=summary, closed_limit=40, include_sources=false under the canonical cache key", async () => {
    expect(DEFAULT_DESK_STATE_PARAMS).toEqual({
      mode: "summary",
      closed_limit: 40,
      include_sources: false,
    });

    const env = createDomEnv();
    const fetchedUrls: string[] = [];
    const restore = overrideGlobals({
      EventSource: FakeEventSource,
      fetch: async (input: RequestInfo | URL) => {
        const url = String(input);
        fetchedUrls.push(url);
        if (url.startsWith("/api/state")) {
          return jsonResponse({
            project: "vernier",
            active_branch: "main",
            data: {
              rev: 70,
              tasks: [
                {
                  id: "11111111-1111-4111-8111-111111111111",
                  number: 734,
                  title: "M2b",
                  kind: "work",
                  state: "plan_review",
                },
              ],
              letters: [],
              sources: [],
            },
            merges: [],
            risks: {},
            unblocks: {},
          });
        }
        return jsonResponse({});
      },
    });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const root = createRoot(env.container);
    const latestRef: { current: ReturnType<typeof useDeskData> | null } = { current: null };

    function Probe() {
      latestRef.current = useDeskData("live");
      return null;
    }

    try {
      await React.act(async () => {
        root.render(
          <QueryClientProvider client={client}>
            <Probe />
          </QueryClientProvider>,
        );
      });
      await waitForCondition(() => Boolean(latestRef.current?.liveReady));

      const stateUrl = fetchedUrls.find((u) => u.startsWith("/api/state"));
      expect(stateUrl).toBeDefined();
      const parsed = new URL(stateUrl!, "http://127.0.0.1:8791");
      expect(parsed.searchParams.get("mode")).toBe("summary");
      expect(parsed.searchParams.get("closed_limit")).toBe("40");
      expect(parsed.searchParams.get("include_sources")).toBe("false");
      expect(client.getQueryData(getGetStateQueryKey())).toBeDefined();
      expect(latestRef.current?.tasks.map((t) => t.code)).toContain("VRN-734");

      await React.act(async () => {
        root.unmount();
      });
    } finally {
      client.clear();
      restore();
      env.cleanup();
    }
  });

  it("lazily hydrates SpecSheet from /api/tasks/{id} and refreshes open sheets on state SSE mutations", async () => {
    const env = createDomEnv();
    const createdSSE: FakeEventSource[] = [];
    let taskDetailCalls = 0;
    let proposalVersion = 1;
    const restore = overrideGlobals({
      EventSource: class TrackingEventSource extends FakeEventSource {
        constructor() {
          super();
          createdSSE.push(this);
        }
      },
      fetch: async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url === "/api/tasks/VRN-734") {
          taskDetailCalls += 1;
          return jsonResponse(buildTaskDetailPayload(proposalVersion));
        }
        return jsonResponse({});
      },
    });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const root = createRoot(env.container);
    const summaryEntity = makeSummaryTaskEntity();

    function OpenSpecWithSync() {
      useDeskSync("live");
      return (
        <SpecSheet
          entity={summaryEntity}
          allEntities={[summaryEntity]}
          onAddTextRemark={() => {}}
          onQuoteToReply={() => {}}
          onOpenDiffSheet={() => {}}
          onCloseSheet={() => {}}
        />
      );
    }

    try {
      await React.act(async () => {
        root.render(
          <QueryClientProvider client={client}>
            <OpenSpecWithSync />
          </QueryClientProvider>,
        );
      });

      expect(env.container.textContent).toContain("Slim state and lazy hydration");

      await waitForCondition(() =>
        (env.container.textContent ?? "").includes("Hydrated OpenSpec proposal v1"),
      );
      expect(taskDetailCalls).toBe(1);
      expect(env.container.textContent).toContain("Hydrated OpenSpec proposal v1");

      await React.act(async () => {
        createdSSE[0].open();
        createdSSE[0].emit("update", { rev: 72, kind: "chat" });
        createdSSE[0].emit("update", { rev: 73, kind: "dispatch" });
      });
      await new Promise((r) => setTimeout(r, 260));
      expect(taskDetailCalls).toBe(1);

      proposalVersion = 2;
      await React.act(async () => {
        createdSSE[0].emit("update", { rev: 74, kind: "decision", task: "VRN-734" });
      });
      await waitForCondition(() =>
        (env.container.textContent ?? "").includes("Hydrated OpenSpec proposal v2"),
      );
      expect(taskDetailCalls).toBe(2);
      expect(env.container.textContent).toContain("Hydrated OpenSpec proposal v2");

      await React.act(async () => {
        root.unmount();
      });
    } finally {
      client.clear();
      restore();
      env.cleanup();
    }
  });

  it("lazily hydrates standalone letter and review sheets and gracefully keeps summary data on 404", async () => {
    const env = createDomEnv();
    const fetchedUrls: string[] = [];
    const restore = overrideGlobals({
      fetch: async (input: RequestInfo | URL) => {
        const url = String(input);
        fetchedUrls.push(url);
        if (url === "/api/letters/42") {
          return jsonResponse({
            rev: 90,
            letter: {
              id: 42,
              title: "External request",
              body: "Full hydrated letter body from detail endpoint",
              sender: "colleague@example.com",
              status: "pending",
              task: null,
              created_at: "2026-12-20T12:00:00Z",
            },
          });
        }
        if (url === "/api/reviews/88") {
          return jsonResponse({
            rev: 91,
            task_id: "22222222-2222-4222-8222-222222222222",
            task: "VRN-88",
            review: {
              id: 88,
              plan: 1,
              key: "R1",
              body: "Hydrated review summary",
              ref: "1234567890abcdef",
              at: "2026-12-20T12:00:00Z",
              decision: "",
              reason: "",
              openspec: {
                change: "review-88-change",
                files: [{ path: "proposal.md", body: "Review 88 OpenSpec body" }],
              },
              evidence: [
                { scenario: "S-88", required: true, status: "passed", report: "Review 88 report" },
              ],
              diff_comments: [
                {
                  id: 501,
                  file_path: "web/src/api/desk/detail.ts",
                  line_number: 12,
                  body: "Hydrated diff comment",
                  author: "reviewer",
                },
              ],
            },
          });
        }
        if (url === "/api/tasks/VRN-735") {
          return jsonResponse({ detail: "not found" }, 404);
        }
        return jsonResponse({});
      },
    });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const root = createRoot(env.container);

    const letterEntity: StreamEntity = {
      ...makeSummaryTaskEntity("MSG-42", 42),
      kind: "question",
      level: "L1",
      taskItem: undefined,
      history: [],
      parts: [],
      liveRef: { letterId: 42 },
      letters: [
        {
          id: 42,
          parent: null,
          sender: "colleague@example.com",
          title: "External request",
          body: "",
          createdAt: "2026-12-20T12:00:00Z",
          timeLabel: "12:00",
          status: "pending",
          private: false,
          obsolete: false,
        },
      ],
      hasConversation: true,
      hasDiff: false,
    };

    const reviewEntity: StreamEntity = {
      ...makeSummaryTaskEntity("REV-88", 88),
      taskItem: undefined,
      liveRef: { requestId: 88, partKey: "R1" },
      history: [],
      openspecFiles: [],
    };
    const missingTaskEntity = makeSummaryTaskEntity("VRN-735", 735);
    let hydratedReview: StreamEntity = reviewEntity;

    function HydrationHarness() {
      hydratedReview = useHydratedSheetEntity(reviewEntity);
      const missingHydrated = useHydratedSheetEntity(missingTaskEntity);
      return (
        <>
          <EntitySheet {...makeEntitySheetProps(letterEntity)} />
          <div data-testid="missing-title">{missingHydrated.title}</div>
        </>
      );
    }

    try {
      await React.act(async () => {
        root.render(
          <QueryClientProvider client={client}>
            <HydrationHarness />
          </QueryClientProvider>,
        );
      });

      await waitForCondition(
        () =>
          (env.container.textContent ?? "").includes("Full hydrated letter body from detail endpoint") &&
          hydratedReview.openspecFiles.length > 0,
      );

      expect(fetchedUrls).toContain("/api/letters/42");
      expect(fetchedUrls).toContain("/api/reviews/88");
      expect(fetchedUrls).toContain("/api/tasks/VRN-735");
      expect(env.container.textContent).toContain("Full hydrated letter body from detail endpoint");
      expect(hydratedReview.openspecChange).toBe("review-88-change");
      expect(hydratedReview.openspecFiles[0]?.body).toBe("Review 88 OpenSpec body");
      expect(hydratedReview.history[0]?.evidence?.[0]?.report).toBe("Review 88 report");
      expect(hydratedReview.history[0]?.diffComments?.[0]?.body).toBe("Hydrated diff comment");
      expect(env.container.querySelector("[data-testid='missing-title']")?.textContent).toBe(
        "Summary task title",
      );

      await React.act(async () => {
        root.unmount();
      });
    } finally {
      client.clear();
      restore();
      env.cleanup();
    }
  });
});
