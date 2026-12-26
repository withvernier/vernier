import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import type { WaveEconomicsReport } from "@/api/desk/types";
import {
  getGetActivityTimelineQueryKey,
  getGetOptimizationMetricsQueryKey,
} from "@/api/generated/desk";
import { TooltipProvider } from "@/components/ui/tooltip";
import { AgentChatOverlayView } from "@/features/coordinator/agent-chat-overlay";
import { getLocale, setLocale } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { overrideGlobals } from "../../../test/with-window";
import {
  derivePulseShiftMetrics,
  PulseShiftStrip,
} from "./pulse-shift-strip";
import { StreamSheet } from "./stream-sheet";
import { TodayShiftOverlay } from "./today-shift-overlay";

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  const code = overrides.code ?? "VRN-1233";
  return {
    id: code,
    code,
    number: 1233,
    title: `Task ${code}`,
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    isPending: false,
    state: "in_progress",
    unread: false,
    time: "1m",
    author: "agent",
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
    hasConversation: false,
    hasDiff: false,
    ...overrides,
  };
}

function mountDom() {
  const dom = new JSDOM(
    '<!doctype html><html><body><div id="root"></div></body></html>',
    { url: "http://localhost/" },
  );
  if (!dom.window.HTMLElement.prototype.scrollIntoView) {
    dom.window.HTMLElement.prototype.scrollIntoView = () => {};
  }
  const restore = overrideGlobals({
    window: dom.window,
    document: dom.window.document,
    navigator: dom.window.navigator,
    HTMLElement: dom.window.HTMLElement,
    SVGElement: dom.window.SVGElement,
    Element: dom.window.Element,
    Node: dom.window.Node,
    Event: dom.window.Event,
    MouseEvent: dom.window.MouseEvent,
    IS_REACT_ACT_ENVIRONMENT: true,
  });
  const container = dom.window.document.getElementById("root")!;
  const root = createRoot(container);
  return {
    container,
    root,
    async cleanup() {
      await act(async () => root.unmount());
      restore();
      dom.window.close();
    },
  };
}

const ZERO_WAVE_ECONOMICS: WaveEconomicsReport = {
  cutoff: "2026-12-26T05:00:00Z",
  agent_compute_time: 0, active_wall_time: 0, accepted_agent_time: 0,
  useful_parallelism_gain: null, rework_time: 0, waste_ratio: null,
  pending_agent_time: 0, unknown_outcome_agent_time: 0,
  verification_time: { recorded_seconds: 0, elapsed_seconds: null, passed: 0, failed: 0 },
  pipeline_waiting_time: { union_seconds: 0, by_reason: {} },
  human_touchpoints: {}, autonomy_leverage: [],
  coverage: {
    state: "unknown", attempts: 0, attempts_with_runner_bounds: 0,
    attempts_without_wave: 0, attempts_with_outcome: 0, checks_without_artifact: 0,
    checks_without_bounds: 0, gates_without_policy: 0, source_gaps: [],
  },
};

describe("PulseShiftStrip (Zoom 0 ambient shift strip)", () => {
  it("renders quiet idle state with zero visual alarms in RU and EN", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const ruHtml = renderToStaticMarkup(
      <PulseShiftStrip activeRunsCount={0} waitingCount={0} mergeReadyCount={0} collisionCount={0} />,
    );
    expect(ruHtml).toContain('data-pulse-shift-strip="true"');
    expect(ruHtml).toContain('data-pulse-state="idle"');
    expect(ruHtml).toContain('data-pulse-idle="true"');
    expect(ruHtml).toContain("Тихо · активных агентов нет");
    expect(ruHtml).not.toContain("data-pulse-fleet-marker");
    expect(ruHtml).not.toContain("text-warning-fg");
    expect(ruHtml).not.toContain("text-danger-fg");
    expect(ruHtml).not.toMatch(/emerald-|amber-|red-|#[0-9a-fA-F]{3,6}/);

    setLocale("en", { persist: false, notifyBridge: false });
    const enHtml = renderToStaticMarkup(
      <PulseShiftStrip activeRunsCount={0} waitingCount={0} mergeReadyCount={0} collisionCount={0} onOpenToday={() => {}} />,
    );
    expect(enHtml).toContain('data-pulse-state="idle"');
    expect(enHtml).toContain("Quiet · no active agents");
    expect(enHtml).toContain('data-pulse-open-today="true"');
    expect(enHtml).toContain("Shift");
  });

  it("renders active agents, pending decisions, merge-ready count, and RU/EN pluralization", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const ruHtml = renderToStaticMarkup(
      <PulseShiftStrip activeRunsCount={2} waitingCount={5} mergeReadyCount={2} collisionCount={1} onOpenChat={() => {}} onOpenToday={() => {}} />,
    );
    expect(ruHtml).toContain('data-pulse-state="attention"');
    expect(ruHtml).toContain('data-pulse-agents="2"');
    expect(ruHtml).toContain('data-pulse-waiting="5"');
    expect(ruHtml).toContain('data-pulse-merge-ready="2"');
    expect(ruHtml).toContain('data-pulse-collisions="1"');
    expect(ruHtml).toContain("2 агента");
    expect(ruHtml).toContain("3 решения");
    expect(ruHtml).toContain("2 к слиянию");
    expect(ruHtml).toContain("1 пересечение");
    expect(ruHtml).toContain("≠ 1");
    expect(ruHtml).toContain("Смена");

    setLocale("en", { persist: false, notifyBridge: false });
    const enHtml = renderToStaticMarkup(
      <PulseShiftStrip activeRunsCount={1} waitingCount={0} mergeReadyCount={1} collisionCount={0} onOpenChat={() => {}} />,
    );
    expect(enHtml).toContain('data-pulse-state="active"');
    expect(enHtml).toContain("1 agent active");
    expect(enHtml).toContain("1 ready to merge");
    expect(enHtml).not.toContain('data-pulse-fact="waiting"');
    expect(enHtml).not.toContain("data-pulse-open-today");
  });

  it("wires interactive fleet marker (onOpenChat or fallback onOpenEntity) and Shift link", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const dom = mountDom();
    let chatClicks = 0;
    let todayClicks = 0;
    const focusedCodes: string[] = [];

    try {
      await act(async () => {
        dom.root.render(
          <PulseShiftStrip
            activeRunsCount={3}
            waitingCount={1}
            mergeReadyCount={0}
            collisionCount={0}
            firstActiveCode="VRN-404"
            onOpenChat={() => { chatClicks += 1; }}
            onOpenToday={() => { todayClicks += 1; }}
            onOpenEntity={(code) => focusedCodes.push(code)}
          />,
        );
      });

      const fleetBtn = dom.container.querySelector<HTMLButtonElement>(
        '[data-pulse-fleet-marker="true"]',
      );
      const todayBtn = dom.container.querySelector<HTMLButtonElement>(
        '[data-pulse-open-today="true"]',
      );
      expect(fleetBtn).not.toBeNull();
      expect(todayBtn).not.toBeNull();

      await act(async () => {
        fleetBtn!.click();
        todayBtn!.click();
      });
      expect(chatClicks).toBe(1);
      expect(todayClicks).toBe(1);
      expect(focusedCodes).toEqual([]);

      // Without onOpenChat, clicking fleet marker focuses the first active task.
      await act(async () => {
        dom.root.render(
          <PulseShiftStrip
            activeRunsCount={1}
            waitingCount={0}
            mergeReadyCount={0}
            collisionCount={0}
            firstActiveCode="VRN-404"
            onOpenEntity={(code) => focusedCodes.push(code)}
          />,
        );
      });
      await act(async () => {
        dom.container
          .querySelector<HTMLButtonElement>('[data-pulse-fleet-marker="true"]')!
          .click();
      });
      expect(focusedCodes).toEqual(["VRN-404"]);
    } finally {
      await dom.cleanup();
    }
  });

  it("derives pulse metrics accurately from stream entities and integrates inside StreamSheet", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const active = makeEntity({
      code: "VRN-201",
      number: 201,
      runs: [{ id: 1, part: "R1", branch: "b", base: "main", root: "r" }],
    });
    const mergeReady = makeEntity({
      code: "VRN-202",
      number: 202,
      kind: "merge",
      level: "L4",
      isPending: true,
      state: "merge_due",
      liveRef: {
        merge: {
          repo: "v",
          target: "main",
          sha: "abc",
          commits: ["abc"],
          tasks: ["VRN-202"],
          canMerge: true,
        },
      },
    });
    const metrics = derivePulseShiftMetrics({
      entities: [active, mergeReady],
      waitingItems: [mergeReady],
      inWorkItems: [active],
      mergeBatchCount: 0,
      activeCollisionsByCode: new Map([
        ["VRN-201", [{ id: "col-1" }]],
        ["VRN-202", [{ id: "col-1" }]],
      ]),
    });
    expect(metrics).toEqual({
      activeRunsCount: 1,
      waitingCount: 1,
      mergeReadyCount: 1,
      collisionCount: 1,
      firstActiveCode: "VRN-201",
    });

    const qc = new QueryClient();
    const html = renderToStaticMarkup(
      <QueryClientProvider client={qc}>
        <StreamSheet
          entities={[active, mergeReady]}
          sheets={[{ id: "stream:root", kind: "stream" }]}
          focusedSheetId="stream:root"
          scope="active"
          query=""
          levels={[]}
          risks={[]}
          canClose={false}
          isLive
          onScopeChange={() => {}}
          onQueryChange={() => {}}
          onLevelsChange={() => {}}
          onRisksChange={() => {}}
          onOpenEntity={() => {}}
          onStackEntity={() => {}}
          onCloseSheet={() => {}}
          onOpenToday={() => {}}
          onOpenChat={() => {}}
        />
      </QueryClientProvider>,
    );
    expect(html).toContain('data-pulse-shift-strip="true"');
    expect(html).toContain('data-pulse-agents="1"');
    expect(html).toContain('data-pulse-waiting="1"');
    expect(html).toContain('data-pulse-merge-ready="1"');
    expect(html).toContain('data-stream-external-empty="true"');
    qc.clear();
  });

  it("wraps shift facts cleanly without truncating individual counters in narrow 352px columns", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const dom = mountDom();
    try {
      await act(async () => {
        dom.root.render(
          <div style={{ width: 352 }}>
            <PulseShiftStrip activeRunsCount={2} waitingCount={6} mergeReadyCount={1} collisionCount={6} onOpenChat={() => {}} onOpenToday={() => {}} />
          </div>,
        );
      });
      const factsContainer = dom.container.querySelector<HTMLElement>('[data-pulse-facts="true"]');
      expect(factsContainer).not.toBeNull();
      expect(factsContainer!.className).toContain("flex-wrap");
      expect(factsContainer!.className).not.toContain("overflow-hidden");

      const fleetMarker = dom.container.querySelector<HTMLElement>('[data-pulse-fleet-marker="true"]');
      expect(fleetMarker).not.toBeNull();
      expect(fleetMarker!.className).toContain("shrink-0");
      expect(fleetMarker!.className).toContain("whitespace-nowrap");
      expect(fleetMarker!.className).toContain("text-foreground-secondary");
      expect(fleetMarker!.className).not.toContain("text-warning-fg");
      expect(fleetMarker!.querySelector("svg")).toBeNull();
      expect(fleetMarker!.innerHTML).not.toContain("truncate");

      const factEls = Array.from(dom.container.querySelectorAll<HTMLElement>("[data-pulse-fact]"));
      expect(factEls).toHaveLength(3);
      for (const el of factEls) {
        expect(el.className).toContain("shrink-0");
        expect(el.className).toContain("whitespace-nowrap");
        expect(el.className).not.toContain("truncate");
        expect(el.getAttribute("title")).toBe(el.getAttribute("data-pulse-fact") === "collisions" ? "6 пересечений" : el.textContent);
      }
      expect(factEls.map((el) => el.textContent)).toEqual(["5 решений", "1 к слиянию", "≠ 6"]);

      const collisionChip = dom.container.querySelector<HTMLElement>('[data-pulse-actions="true"] [data-pulse-fact="collisions"]');
      expect(collisionChip).not.toBeNull();
      expect(collisionChip!.getAttribute("aria-label")).toBe("6 пересечений");
      expect(factsContainer!.querySelector('[data-pulse-fact="collisions"]')).toBeNull();
    } finally {
      await dom.cleanup();
    }
  });

  it("avoids double-counting merge-ready items in waiting count and renders calm 1-line layout with right collision chip", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const dom = mountDom();
    try {
      await act(async () => {
        dom.root.render(
          <div style={{ width: 352 }}>
            <PulseShiftStrip activeRunsCount={2} waitingCount={1} mergeReadyCount={1} collisionCount={3} onOpenChat={() => {}} onOpenToday={() => {}} />
          </div>,
        );
      });
      const fleetMarker = dom.container.querySelector<HTMLElement>('[data-pulse-fleet-marker="true"]');
      expect(fleetMarker!.textContent).toBe("2 агента");
      expect(fleetMarker!.className).toContain("text-foreground-secondary");
      expect(fleetMarker!.className).not.toContain("text-warning-fg");
      expect(fleetMarker!.querySelector(".bg-info-fg")).not.toBeNull();
      expect(fleetMarker!.querySelector("svg")).toBeNull();
      expect(dom.container.querySelector('[data-pulse-fact="waiting"]')).toBeNull();
      expect(dom.container.textContent).not.toContain("1 решение");
      expect(dom.container.querySelector('[data-pulse-facts="true"] [data-pulse-fact="merge"]')!.textContent).toBe("1 к слиянию");
      expect(dom.container.querySelector('[data-pulse-facts="true"] [data-pulse-separator="true"]')!.textContent).toBe("·");

      const collisionChip = dom.container.querySelector<HTMLElement>('[data-pulse-actions="true"] [data-pulse-fact="collisions"]');
      expect(collisionChip!.textContent).toBe("≠ 3");
      expect(collisionChip!.getAttribute("title")).toBe("3 пересечения");
      expect(collisionChip!.getAttribute("aria-label")).toBe("3 пересечения");
      expect(collisionChip!.className).toContain("text-warning-fg");
      expect(dom.container.querySelector('[data-pulse-facts="true"] [data-pulse-fact="collisions"]')).toBeNull();
    } finally {
      await dom.cleanup();
    }
  });
});

describe("AgentChatOverlayView right drawer and width toggle", () => {
  const baseChatProps = {
    chiefStatus: null,
    sessions: [],
    selectedSessionId: null,
    onSelectSession: () => {},
    cards: [],
    chatEntries: [],
    runners: [],
    chiefProfile: "",
    onChangeChiefProfile: () => {},
    enabled: true,
    busyAction: null,
    onWake: () => {},
    onResetSession: () => {},
    onDecideCard: () => {},
    onClose: () => {},
  };

  it("opens as a right-aligned drawer by default and toggles to expanded mode in 1 click", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const dom = mountDom();
    try {
      await act(async () => {
        dom.root.render(
          <TooltipProvider>
            <AgentChatOverlayView {...baseChatProps} />
          </TooltipProvider>,
        );
      });

      const dialog = dom.container.querySelector<HTMLElement>(
        '[data-agent-chat-overlay="true"]',
      );
      const toggleBtn = dom.container.querySelector<HTMLButtonElement>(
        '[data-chat-layout-toggle="true"]',
      );
      expect(dialog).not.toBeNull();
      expect(toggleBtn).not.toBeNull();
      expect(dialog!.getAttribute("data-chat-layout")).toBe("drawer");
      expect(dialog!.className).toContain("ml-auto");
      expect(dialog!.className).toContain("max-w-[780px]");
      expect(toggleBtn!.getAttribute("aria-pressed")).toBe("false");
      expect(toggleBtn!.getAttribute("aria-label")).toBe("Развернуть чат");

      await act(async () => {
        toggleBtn!.click();
      });

      expect(dialog!.getAttribute("data-chat-layout")).toBe("expanded");
      expect(dialog!.className).toContain("mx-auto");
      expect(dialog!.className).toContain("max-w-[1040px]");
      expect(toggleBtn!.getAttribute("aria-pressed")).toBe("true");
      expect(toggleBtn!.getAttribute("aria-label")).toBe("Свернуть в панель");

      await act(async () => {
        toggleBtn!.click();
      });
      expect(dialog!.getAttribute("data-chat-layout")).toBe("drawer");
    } finally {
      await dom.cleanup();
    }
  });

  it("supports controlled stage-hosted layout without inner left void", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const dom = mountDom();
    const layoutChanges: Array<"drawer" | "expanded"> = [];
    try {
      await act(async () => {
        dom.root.render(
          <TooltipProvider>
            <AgentChatOverlayView
              {...baseChatProps}
              layout="drawer"
              onLayoutChange={(next) => layoutChanges.push(next)}
            />
          </TooltipProvider>,
        );
      });

      const dialog = dom.container.querySelector<HTMLElement>(
        '[data-agent-chat-overlay="true"]',
      );
      const toggleBtn = dom.container.querySelector<HTMLButtonElement>(
        '[data-chat-layout-toggle="true"]',
      );
      expect(dialog).not.toBeNull();
      expect(toggleBtn).not.toBeNull();
      expect(dialog!.getAttribute("data-chat-layout")).toBe("drawer");
      expect(dialog!.className).toContain("w-full");
      expect(dialog!.className).not.toContain("ml-auto");
      expect(dialog!.className).not.toContain("max-w-[780px]");

      await act(async () => {
        toggleBtn!.click();
      });
      expect(layoutChanges).toEqual(["expanded"]);
    } finally {
      await dom.cleanup();
    }
  });

  it("supports EN toggle labels and initialLayout='expanded'", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const html = renderToStaticMarkup(
      <TooltipProvider>
        <AgentChatOverlayView {...baseChatProps} initialLayout="expanded" />
      </TooltipProvider>,
    );
    expect(html).toContain('data-chat-layout="expanded"');
    expect(html).toContain('aria-label="Collapse to drawer"');
  });
});

describe("TodayShiftOverlay zero-state silence and Chat header link", () => {
  it("hides zero-data secondary cards on empty live shift and exposes optional onOpenChat action", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Number.POSITIVE_INFINITY } },
    });
    qc.setQueryData(getGetActivityTimelineQueryKey({ window: "12h" }), {
      window: "12h",
      from: 1_744_956_800,
      now: 1_745_000_000,
      to: 1_745_000_000,
      runs: [],
      commits: [],
      friction: {
        returns: 0,
        failed_runs: 0,
        test_guard_fails: 0,
        pending_reviews: 0,
        waivers: 0,
        total_events: 0,
        items: [],
      },
    });
    qc.setQueryData(getGetOptimizationMetricsQueryKey({ window: "12h" }), {
      wave_economics: ZERO_WAVE_ECONOMICS,
      top_friction: [],
    });

    const dom = mountDom();
    let chatOpened = 0;
    try {
      await act(async () => {
        dom.root.render(
          <QueryClientProvider client={qc}>
            <TodayShiftOverlay
              isLive
              onClose={() => {}}
              onOpenEntity={() => {}}
              onOpenChat={() => { chatOpened += 1; }}
            />
          </QueryClientProvider>,
        );
      });

      expect(dom.container.querySelector('[data-today-wave-economics="true"]')).toBeNull();
      expect(dom.container.querySelector('[data-today-friction-card="true"]')).toBeNull();
      expect(dom.container.textContent).not.toContain("Retrospective candidates");

      const chatBtn = dom.container.querySelector<HTMLButtonElement>(
        '[data-today-open-chat="true"]',
      );
      expect(chatBtn).not.toBeNull();
      await act(async () => {
        chatBtn!.click();
      });
      expect(chatOpened).toBe(1);

      // Without onOpenChat, no chat button is rendered.
      const withoutChatHtml = renderToStaticMarkup(
        <QueryClientProvider client={qc}>
          <TodayShiftOverlay isLive onClose={() => {}} onOpenEntity={() => {}} />
        </QueryClientProvider>,
      );
      expect(withoutChatHtml).not.toContain("data-today-open-chat");
    } finally {
      await dom.cleanup();
      qc.clear();
    }
  });
});
