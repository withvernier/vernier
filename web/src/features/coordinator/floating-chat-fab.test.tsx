import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import {
  getGetCoordinatorChiefStatusQueryKey,
  getGetCoordinatorStatusQueryKey,
} from "@/api/generated/desk";
import { TooltipProvider } from "@/components/ui/tooltip";
import { getLocale, setLocale } from "@/lib/i18n";
import { overrideGlobals } from "../../../test/with-window";
import { AgentChatOverlayView } from "./agent-chat-overlay";
import { FloatingChatFab, FloatingChatFabView } from "./floating-chat-fab";
import type { CoordinatorChiefStatusResponse, CoordinatorSessionView, CoordinatorStatusResponse } from "./types";
import { coordinatorUIStore } from "./ui-store";
import { clearChiefChatHistoryCache } from "./use-chief-chat-history";

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  clearChiefChatHistoryCache();
  coordinatorUIStore.getState().reset();
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

function makeSession(id = 7): CoordinatorSessionView {
  return {
    id,
    project_key: "local",
    profile_id: "claude",
    cli_session_id: `cli-sess-${id}`,
    status: "active",
    turn_count: 2,
    tokens_in: 4000,
    tokens_out: 1200,
    created_at: "2026-12-27T10:00:00Z",
    updated_at: "2026-12-27T10:05:00Z",
  };
}

function makeChiefStatus(overrides: Partial<CoordinatorChiefStatusResponse> = {}): CoordinatorChiefStatusResponse {
  return {
    settings: {
      chief_enabled: true,
      chief_profile: "claude",
      coalesce_window_ms: 1500,
      max_turns_per_session: 20,
      intervention_budget_pct: 20,
      updated_at: "2026-12-27T10:00:00Z",
    },
    session: makeSession(),
    pending_cards: 0,
    state_digest: "digest-1",
    ...overrides,
  } as CoordinatorChiefStatusResponse;
}

function makeCoordStatus(overrides: Partial<CoordinatorStatusResponse> = {}): CoordinatorStatusResponse {
  return {
    mode: "manual",
    active_count: 0,
    total_active_runs: 0,
    pending_count: 0,
    stalled_count: 0,
    paused_by_breaker: false,
    dispatches: [],
    ...overrides,
  } as CoordinatorStatusResponse;
}

describe("FloatingChatFabView (VRN-1361 R1)", () => {
  it("renders bottom-right FAB with active runs, pending decisions, stream indicator, and M shortcut", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const html = renderToStaticMarkup(
      <TooltipProvider>
        <FloatingChatFabView
          visible
          minimized={false}
          activeRunsCount={3}
          pendingDecisionsCount={2}
          isStreaming
          onClick={() => {}}
        />
      </TooltipProvider>,
    );

    expect(html).toContain('data-floating-chat-fab-wrap="true"');
    expect(html).toContain("fixed bottom-4 right-4");
    expect(html).toContain('data-floating-chat-fab="true"');
    expect(html).toContain('data-floating-chat-fab-minimized="false"');
    expect(html).toContain('data-floating-chat-fab-streaming="true"');
    expect(html).toContain('data-floating-chat-fab-stream-dot="true"');
    expect(html).toContain('data-floating-chat-fab-stream-badge="true"');
    expect(html).toContain('data-floating-chat-fab-runs="3"');
    expect(html).toContain('data-floating-chat-fab-decisions="2"');
    expect(html).toContain("Чат");
    expect(html).toContain(">M<");
  });

  it("hides when visible is false and reflects minimized state when visible", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const hiddenHtml = renderToStaticMarkup(
      <TooltipProvider>
        <FloatingChatFabView
          visible={false}
          activeRunsCount={1}
          pendingDecisionsCount={1}
          onClick={() => {}}
        />
      </TooltipProvider>,
    );
    expect(hiddenHtml).toBe("");

    const minimizedHtml = renderToStaticMarkup(
      <TooltipProvider>
        <FloatingChatFabView
          visible
          minimized
          activeRunsCount={0}
          pendingDecisionsCount={0}
          isStreaming={false}
          onClick={() => {}}
        />
      </TooltipProvider>,
    );
    expect(minimizedHtml).toContain('data-floating-chat-fab-minimized="true"');
    expect(minimizedHtml).toContain('aria-pressed="true"');
    expect(minimizedHtml).not.toContain("data-floating-chat-fab-runs=");
    expect(minimizedHtml).not.toContain("data-floating-chat-fab-decisions=");
    expect(minimizedHtml).not.toContain('data-floating-chat-fab-stream-dot="true"');
  });

  it("wires live coordinator status, pending cards, unread count, and running turn into FloatingChatFab", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const qc = new QueryClient();
    qc.setQueryData(
      getGetCoordinatorStatusQueryKey(),
      makeCoordStatus({ active_count: 2, total_active_runs: 4 }),
    );
    qc.setQueryData(
      getGetCoordinatorChiefStatusQueryKey(),
      makeChiefStatus({
        pending_cards: 3,
        latest_turn: {
          id: 99,
          session_id: 7,
          status: "running",
          input_digest: "in-1",
          packet_bytes: 256,
          trigger_batch_id: "batch-1",
          trigger_kinds: ["operator"],
          trigger_rev: 1,
          started_at: "2026-12-27T10:05:00Z",
        },
      }),
    );

    const openHtml = renderToStaticMarkup(
      <QueryClientProvider client={qc}>
        <TooltipProvider>
          <FloatingChatFab
            isLive
            activeRunsCount={1}
            isOpen
            minimized={false}
            onOpen={() => {}}
          />
        </TooltipProvider>
      </QueryClientProvider>,
    );
    expect(openHtml).toBe("");

    const minimizedHtml = renderToStaticMarkup(
      <QueryClientProvider client={qc}>
        <TooltipProvider>
          <FloatingChatFab
            isLive
            activeRunsCount={1}
            isOpen
            minimized
            onOpen={() => {}}
          />
        </TooltipProvider>
      </QueryClientProvider>,
    );
    expect(minimizedHtml).toContain('data-floating-chat-fab="true"');
    expect(minimizedHtml).toContain('data-floating-chat-fab-minimized="true"');
    expect(minimizedHtml).toContain('data-floating-chat-fab-runs="4"');
    expect(minimizedHtml).toContain('data-floating-chat-fab-decisions="3"');
    expect(minimizedHtml).toContain('data-floating-chat-fab-streaming="true"');
  });
});

describe("AgentChatOverlay minimize & non-blocking drawer (VRN-1361 R1)", () => {
  it("renders minimize button in header, sets aria-modal=false in drawer layout, and preserves state across minimize/restore", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>");
    dom.window.HTMLElement.prototype.scrollIntoView = () => {};
    const restoreGlobals = overrideGlobals({
      IS_REACT_ACT_ENVIRONMENT: true,
      window: dom.window as unknown as Window & typeof globalThis,
      document: dom.window.document,
      Element: dom.window.Element,
      HTMLElement: dom.window.HTMLElement,
      Node: dom.window.Node,
      Event: dom.window.Event,
      MouseEvent: dom.window.MouseEvent,
      requestAnimationFrame: (cb: FrameRequestCallback) => setTimeout(() => cb(Date.now()), 0) as unknown as number,
      cancelAnimationFrame: (id: number) => clearTimeout(id),
    });

    const container = dom.window.document.getElementById("root")!;
    const root = createRoot(container);
    const streamingUpdates: boolean[] = [];

    function Harness() {
      const [minimized, setMinimized] = React.useState(false);
      const [draft, setDraft] = React.useState("Черновик задачи VRN-1361");
      const [streaming, setStreaming] = React.useState(false);
      const session = React.useMemo(() => makeSession(42), []);
      const status = React.useMemo(() => makeChiefStatus({ session }), [session]);
      const liveTurn = React.useMemo(
        () => ({
          turnId: 501,
          status: "running" as const,
          phase: "streaming" as const,
          streamedText: "Идёт анализ репозитория…",
          steps: [],
          usage: { inputTokens: 0, outputTokens: 0 },
          startedAtMs: Date.now() - 1000,
          lastSeq: 1,
          cancelling: false,
        }),
        [],
      );

      return (
        <TooltipProvider>
          <div data-chat-stage-hidden={minimized ? "true" : "false"} className={minimized ? "hidden" : ""}>
            <AgentChatOverlayView
              chiefStatus={status}
              sessions={[session]}
              selectedSessionId={42}
              onSelectSession={() => {}}
              cards={[]}
              chatEntries={[]}
              runners={[]}
              chiefProfile=""
              onChangeChiefProfile={() => {}}
              enabled
              busyAction={null}
              liveTurn={liveTurn}
              layout="drawer"
              draft={draft}
              onDraftChange={setDraft}
              onStreamingChange={(next) => {
                streamingUpdates.push(next);
                setStreaming(next);
              }}
              onMinimize={() => setMinimized(true)}
              onWake={() => {}}
              onResetSession={() => {}}
              onDecideCard={() => {}}
              onClose={() => {}}
            />
          </div>
          <FloatingChatFabView
            visible={minimized}
            minimized={minimized}
            activeRunsCount={2}
            pendingDecisionsCount={1}
            isStreaming={streaming}
            onClick={() => setMinimized(false)}
          />
        </TooltipProvider>
      );
    }

    try {
      await React.act(async () => {
        root.render(<Harness />);
      });

      const dialog = container.querySelector('[data-agent-chat-overlay="true"]');
      expect(dialog?.getAttribute("aria-modal")).toBe("false");
      expect(streamingUpdates.at(-1)).toBe(true);

      const minimizeBtn = container.querySelector('[data-chat-minimize="true"]') as HTMLButtonElement | null;
      expect(minimizeBtn).not.toBeNull();
      expect(container.querySelector('[data-floating-chat-fab="true"]')).toBeNull();

      await React.act(async () => {
        minimizeBtn?.click();
      });

      const stageWrap = container.querySelector('[data-chat-stage-hidden="true"]');
      expect(stageWrap).not.toBeNull();
      const fab = container.querySelector('[data-floating-chat-fab="true"]') as HTMLButtonElement | null;
      expect(fab).not.toBeNull();
      expect(fab?.getAttribute("data-floating-chat-fab-minimized")).toBe("true");
      expect(fab?.getAttribute("data-floating-chat-fab-streaming")).toBe("true");

      const textareaWhileMinimized = container.querySelector("textarea") as HTMLTextAreaElement | null;
      expect(textareaWhileMinimized?.value).toBe("Черновик задачи VRN-1361");

      await React.act(async () => {
        fab?.click();
      });

      expect(container.querySelector('[data-chat-stage-hidden="false"]')).not.toBeNull();
      expect(container.querySelector('[data-floating-chat-fab="true"]')).toBeNull();
      const textareaAfterRestore = container.querySelector("textarea") as HTMLTextAreaElement | null;
      expect(textareaAfterRestore?.value).toBe("Черновик задачи VRN-1361");
    } finally {
      await React.act(async () => {
        root.unmount();
      });
      dom.window.close();
      restoreGlobals();
    }
  });
});
