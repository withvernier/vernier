import { afterEach, describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { TooltipProvider } from "@/components/ui/tooltip";
import { getLocale, type Locale, setLocale } from "@/lib/i18n";
import { overrideGlobals } from "../../../test/with-window";
import {
  AgentChatContextHealth,
  AgentChatHeaderMeta,
  evaluateContextHealth,
  SessionDetailsPopoverBody,
} from "./agent-chat-context-health";
import { AgentChatOverlayView } from "./agent-chat-overlay";
import { SettingsWorkspacePanelsSection } from "./global-settings-dialog";
import type { CoordinatorChiefStatusResponse, CoordinatorSessionView } from "./types";
import { clearChiefChatHistoryCache } from "./use-chief-chat-history";

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  clearChiefChatHistoryCache();
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

function makeSession(overrides: Partial<CoordinatorSessionView> = {}): CoordinatorSessionView {
  return {
    id: 12,
    project_key: "local",
    profile_id: "claude",
    cli_session_id: "cli-sess-health-01",
    status: "active",
    turn_count: 3,
    tokens_in: 12000,
    tokens_out: 3000,
    created_at: "2026-12-21T10:00:00Z",
    updated_at: "2026-12-21T10:10:00Z",
    ...overrides,
  };
}

function makeChiefStatus(session: CoordinatorSessionView): CoordinatorChiefStatusResponse {
  return {
    settings: {
      chief_enabled: true,
      chief_profile: "claude",
      coalesce_window_ms: 1500,
      max_turns_per_session: 20,
      intervention_budget_pct: 20,
      updated_at: "2026-12-21T10:00:00Z",
    },
    session,
    coalescer: {
      batches_flushed: 1,
      budget: {
        budget_pct: 20,
        cards_created: 0,
        deferred_count: 0,
        escalation_pct: 0,
        exceeded: false,
        processed_events: 1,
      },
      dropped_self_trigger: 0,
      events_collapsed: 0,
      events_ingested: 1,
      pending_events: 0,
      pending_unique: 0,
      suppressed_cooldown: 0,
      suppressed_quiet: 0,
    },
    card_counts: {},
    pending_cards: 0,
    state_digest: "digest-health",
    rev: 10,
  };
}

describe("AgentChatContextHealth (Quiet Precision)", () => {
  it("evaluates healthy, aging, and compact_recommended thresholds across tokens and turns", () => {
    const healthy = evaluateContextHealth(
      makeSession({ turn_count: 4, tokens_in: 20000, tokens_out: 5000 }),
      { max_turns_per_session: 20 },
    );
    expect(healthy?.status).toBe("healthy");
    expect(healthy?.utilizationPct).toBe(20);

    const agingByTokens = evaluateContextHealth(
      makeSession({ turn_count: 4, tokens_in: 110000, tokens_out: 10000 }),
      { max_turns_per_session: 20 },
    );
    expect(agingByTokens?.status).toBe("aging");
    expect(agingByTokens?.utilizationPct).toBe(60);

    const compactByTokens = evaluateContextHealth(
      makeSession({ turn_count: 5, tokens_in: 155000, tokens_out: 15000 }),
      { max_turns_per_session: 20 },
    );
    expect(compactByTokens?.status).toBe("compact_recommended");
    expect(compactByTokens?.utilizationPct).toBe(85);

    const compactByTurns = evaluateContextHealth(
      makeSession({ turn_count: 16, tokens_in: 5000, tokens_out: 1000 }),
      { max_turns_per_session: 20 },
    );
    expect(compactByTurns?.status).toBe("compact_recommended");
    expect(compactByTurns?.turnPct).toBe(80);
  });

  it("hides warning details and reset button while healthy, and hides entirely in history view", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const healthyHtml = renderToStaticMarkup(
      <TooltipProvider>
        <AgentChatContextHealth
          session={makeSession({ turn_count: 2, tokens_in: 4000, tokens_out: 1000 })}
          settings={{ max_turns_per_session: 20 }}
          onResetSession={() => {}}
        />
      </TooltipProvider>,
    );
    expect(healthyHtml).toContain('data-agent-chat-context-health="healthy"');
    expect(healthyHtml).toContain("2/20");
    expect(healthyHtml).not.toContain("data-agent-chat-context-reset");

    const archiveHtml = renderToStaticMarkup(
      <TooltipProvider>
        <AgentChatContextHealth
          session={makeSession({ turn_count: 19, tokens_in: 180000, tokens_out: 10000 })}
          settings={{ max_turns_per_session: 20 }}
          isViewingHistory
          onResetSession={() => {}}
        />
      </TooltipProvider>,
    );
    expect(archiveHtml).toBe("");
  });

  it("shows aging and compact_recommended badges with 1-click reset wired in AgentChatOverlayView", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", {
      url: "http://127.0.0.1:8791/",
    });
    const origScrollIntoView = dom.window.HTMLElement.prototype.scrollIntoView;
    dom.window.HTMLElement.prototype.scrollIntoView = () => {};
    const restore = overrideGlobals({
      IS_REACT_ACT_ENVIRONMENT: true,
      window: dom.window,
      document: dom.window.document,
      navigator: dom.window.navigator,
      HTMLElement: dom.window.HTMLElement,
      HTMLButtonElement: dom.window.HTMLButtonElement,
      SVGElement: dom.window.SVGElement,
      Node: dom.window.Node,
      Element: dom.window.Element,
      Event: dom.window.Event,
      MouseEvent: dom.window.MouseEvent,
      FocusEvent: dom.window.FocusEvent,
      KeyboardEvent: dom.window.KeyboardEvent,
      DocumentFragment: dom.window.DocumentFragment,
      getComputedStyle: dom.window.getComputedStyle.bind(dom.window),
      requestAnimationFrame: (cb: FrameRequestCallback) =>
        dom.window.setTimeout(() => cb(0), 0),
      cancelAnimationFrame: (id: number) => dom.window.clearTimeout(id),
      MutationObserver: dom.window.MutationObserver,
      ResizeObserver: class {
        observe() {}
        unobserve() {}
        disconnect() {}
      },
    });
    const container = dom.window.document.getElementById("root") as HTMLDivElement;
    const root = createRoot(container);
    const resetReasons: Array<string | undefined> = [];

    try {
      const agingHtml = renderToStaticMarkup(
        <TooltipProvider>
          <AgentChatContextHealth
            session={makeSession({ turn_count: 12, tokens_in: 100000, tokens_out: 20000 })}
            settings={{ max_turns_per_session: 20 }}
            onResetSession={() => {}}
          />
        </TooltipProvider>,
      );
      expect(agingHtml).toContain('data-agent-chat-context-health="aging"');
      expect(agingHtml).toContain('data-agent-chat-context-reset="true"');

      const highUsageSession = makeSession({
        turn_count: 17,
        tokens_in: 150000,
        tokens_out: 20000,
      });
      await React.act(async () => {
        root.render(
          <TooltipProvider>
            <AgentChatOverlayView
              chiefStatus={makeChiefStatus(highUsageSession)}
              sessions={[highUsageSession]}
              selectedSessionId={null}
              onSelectSession={() => {}}
              cards={[]}
              chatEntries={[]}
              runners={[]}
              chiefProfile="claude"
              onChangeChiefProfile={() => {}}
              enabled
              busyAction={null}
              onWake={() => {}}
              onResetSession={(reason) => {
                resetReasons.push(reason);
              }}
              onDecideCard={() => {}}
              onClose={() => {}}
            />
          </TooltipProvider>,
        );
      });

      const indicator = container.querySelector('[data-agent-chat-context-health="compact_recommended"]');
      expect(indicator).not.toBeNull();
      expect(indicator?.textContent).toContain("85%");
      const resetBtn = container.querySelector<HTMLButtonElement>('[data-agent-chat-context-reset="true"]');
      expect(resetBtn).not.toBeNull();
      expect(resetBtn?.disabled).toBe(false);

      await React.act(async () => {
        resetBtn?.click();
      });
      expect(resetReasons).toHaveLength(1);
    } finally {
      await React.act(async () => {
        root.unmount();
      });
      dom.window.HTMLElement.prototype.scrollIntoView = origScrollIntoView;
      restore();
      dom.window.close();
    }
  });

  it("keeps raw cli UUID and token counters out of the visible header row and exposes them in click popover", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const session = makeSession({
      turn_count: 1,
      tokens_in: 57900,
      tokens_out: 6300,
      cli_session_id: "5b63d3c2-4d71-9988-aabbccddeeff",
    });

    const staticHtml = renderToStaticMarkup(
      <TooltipProvider>
        <AgentChatOverlayView
          chiefStatus={makeChiefStatus(session)}
          sessions={[session]}
          selectedSessionId={null}
          onSelectSession={() => {}}
          cards={[]}
          chatEntries={[]}
          runners={[]}
          chiefProfile="claude"
          onChangeChiefProfile={() => {}}
          enabled
          busyAction={null}
          onWake={() => {}}
          onResetSession={() => {}}
          onDecideCard={() => {}}
          onClose={() => {}}
        />
      </TooltipProvider>,
    );
    const visibleText = staticHtml.replace(/<[^>]+>/g, " ");
    expect(staticHtml).toContain('data-agent-chat-session-trigger="true"');
    expect(visibleText).toContain("Сессия активна");
    expect(visibleText).not.toContain("cli:5b63d3c2");
    expect(visibleText).not.toContain("57.9k↑/6.3k↓");

    const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", {
      url: "http://127.0.0.1:8791/",
    });
    const origScrollIntoView = dom.window.HTMLElement.prototype.scrollIntoView;
    dom.window.HTMLElement.prototype.scrollIntoView = () => {};
    const restore = overrideGlobals({
      IS_REACT_ACT_ENVIRONMENT: true,
      window: dom.window,
      document: dom.window.document,
      navigator: dom.window.navigator,
      HTMLElement: dom.window.HTMLElement,
      HTMLButtonElement: dom.window.HTMLButtonElement,
      SVGElement: dom.window.SVGElement,
      Node: dom.window.Node,
      Element: dom.window.Element,
      Event: dom.window.Event,
      MouseEvent: dom.window.MouseEvent,
      FocusEvent: dom.window.FocusEvent,
      KeyboardEvent: dom.window.KeyboardEvent,
      DocumentFragment: dom.window.DocumentFragment,
      getComputedStyle: dom.window.getComputedStyle.bind(dom.window),
      requestAnimationFrame: (cb: FrameRequestCallback) =>
        dom.window.setTimeout(() => cb(0), 0),
      cancelAnimationFrame: (id: number) => dom.window.clearTimeout(id),
      MutationObserver: dom.window.MutationObserver,
      ResizeObserver: class {
        observe() {}
        unobserve() {}
        disconnect() {}
      },
    });
    const container = dom.window.document.getElementById("root") as HTMLDivElement;
    const root = createRoot(container);
    const resets: Array<string | undefined> = [];

    try {
      await React.act(async () => {
        root.render(
          <TooltipProvider>
            <AgentChatHeaderMeta
              session={session}
              settings={{ max_turns_per_session: 20 }}
              selectedSessionId={null}
              isViewingHistory={false}
              isRunning={false}
              enabled
              disabled={false}
              onResetSession={() => {
                resets.push("header-reset");
              }}
            />
            <SessionDetailsPopoverBody
              session={session}
              statusText="Сессия активна"
              turnsLabel="1/20"
              healthLabel="Контекст в норме"
              tokenPair="57.9k↑/6.3k↓"
              isViewingHistory={false}
              isRunning={false}
              enabled
              disabled={false}
              onReset={() => {
                resets.push("popover-reset");
              }}
            />
          </TooltipProvider>,
        );
      });

      const trigger = container.querySelector<HTMLButtonElement>('[data-agent-chat-session-trigger="true"]');
      expect(trigger).not.toBeNull();
      expect(trigger?.getAttribute("title")).toContain("cli:5b63d3c2-4d71-9988-aabbccddeeff");

      const popover = container.querySelector('[data-agent-chat-session-popover="true"]');
      expect(popover).not.toBeNull();
      expect(popover?.textContent).toContain("1/20");
      expect(popover?.textContent).toContain("57.9k↑/6.3k↓");
      expect(popover?.textContent).toContain("5b63d3c2-4d71-9988");

      const resetBtn = container.querySelector<HTMLButtonElement>(
        '[data-agent-chat-session-popover-reset="true"]',
      );
      expect(resetBtn).not.toBeNull();
      await React.act(async () => {
        resetBtn?.click();
      });
      expect(resets).toHaveLength(1);
    } finally {
      await React.act(async () => {
        root.unmount();
      });
      dom.window.HTMLElement.prototype.scrollIntoView = origScrollIntoView;
      restore();
      dom.window.close();
    }
  });

  it("keeps the session status pill and chevron on a single non-wrapping line", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const session = makeSession({ status: "active" });

    const html = renderToStaticMarkup(
      <TooltipProvider>
        <AgentChatHeaderMeta
          session={session}
          settings={{ max_turns_per_session: 20 }}
          selectedSessionId={null}
          isViewingHistory={false}
          isRunning={false}
          enabled
          disabled={false}
          onResetSession={() => {}}
        />
      </TooltipProvider>,
    );

    const dom = new JSDOM(`<!doctype html><html><body>${html}</body></html>`);
    try {
      const trigger = dom.window.document.querySelector('[data-agent-chat-session-trigger="true"]');
      expect(trigger?.className).toContain("whitespace-nowrap");
      expect(trigger?.className).toContain("shrink-0");

      const statusPill = trigger?.querySelector('[data-slot="status"]');
      expect(statusPill?.className).toContain("whitespace-nowrap");
      expect(statusPill?.className).toContain("shrink-0");

      const statusLabel = statusPill?.querySelector('[data-slot="status-label"]');
      const inlineRow = statusLabel?.firstElementChild;
      expect(inlineRow?.className).toContain("inline-flex");
      expect(inlineRow?.className).toContain("items-center");
      expect(inlineRow?.className).toContain("whitespace-nowrap");
      expect(inlineRow?.textContent).toBe("Сессия активна");

      const chevron = inlineRow?.querySelector("svg");
      expect(chevron).not.toBeNull();
      expect(chevron?.getAttribute("class")).toContain("shrink-0");
    } finally {
      dom.window.close();
    }

    const noSessionHtml = renderToStaticMarkup(
      <TooltipProvider>
        <AgentChatHeaderMeta
          session={null}
          settings={{ max_turns_per_session: 20 }}
          selectedSessionId={null}
          isViewingHistory={false}
          isRunning
          enabled
          disabled={false}
          onResetSession={() => {}}
        />
      </TooltipProvider>,
    );
    expect(noSessionHtml).toContain("whitespace-nowrap");
    expect(noSessionHtml).toContain("shrink-0");
  });

  it("renders session details, workspace panels toggle, and chat layout labels via i18n across ru, en, and Tier-2 (de)", () => {
    const cyrillicRe = /[А-Яа-яЁё]/;
    const session = makeSession({ cli_session_id: "cli-i18n-01" });
    const cases: Array<{
      locale: Locale;
      turns: string;
      tokens: string;
      cli: string;
      panelsLabel: string;
      panelsDesc: string;
      expand: string;
      collapse: string;
    }> = [
      {
        locale: "ru",
        turns: "Ходы",
        tokens: "Токены",
        cli: "Сессия CLI",
        panelsLabel: "Показывать все инженерные панели",
        panelsDesc: "Раскрыть Территорию, пакетные действия и расширенные панели даже в новом проекте",
        expand: "Развернуть чат",
        collapse: "Свернуть в панель",
      },
      {
        locale: "en",
        turns: "Turns",
        tokens: "Tokens",
        cli: "CLI session",
        panelsLabel: "Show all engineering panels",
        panelsDesc: "Reveal Territory, batch actions, and advanced panels even in a new project",
        expand: "Expand chat",
        collapse: "Collapse to drawer",
      },
      {
        locale: "de",
        turns: "Züge",
        tokens: "Token",
        cli: "CLI-Sitzung",
        panelsLabel: "Alle Engineering-Panels anzeigen",
        panelsDesc: "Territorium, Stapelaktionen und erweiterte Panels auch in einem neuen Projekt einblenden",
        expand: "Chat erweitern",
        collapse: "Als Seitenleiste einklappen",
      },
    ];

    for (const c of cases) {
      setLocale(c.locale, { persist: false, notifyBridge: false });
      const popoverHtml = renderToStaticMarkup(
        <SessionDetailsPopoverBody
          session={session}
          statusText="OK"
          turnsLabel="3/20"
          healthLabel="OK"
          tokenPair="12.0k↑/3.0k↓"
          isViewingHistory={false}
          isRunning={false}
          enabled
          disabled={false}
          onReset={() => {}}
        />,
      );
      expect(popoverHtml).toContain(`>${c.turns}</dt>`);
      expect(popoverHtml).toContain(`>${c.tokens}</dt>`);
      expect(popoverHtml).toContain(`>${c.cli}</dt>`);

      const panelsHtml = renderToStaticMarkup(
        <SettingsWorkspacePanelsSection showAllEngineeringPanels={false} />,
      );
      expect(panelsHtml).toContain(c.panelsLabel);
      expect(panelsHtml).toContain(c.panelsDesc);
      expect(panelsHtml).toContain(`aria-label="${c.panelsLabel}"`);

      const renderChat = (layout: "drawer" | "expanded") =>
        renderToStaticMarkup(
          <TooltipProvider>
            <AgentChatOverlayView
              chiefStatus={makeChiefStatus(session)}
              sessions={[session]}
              selectedSessionId={null}
              onSelectSession={() => {}}
              cards={[]}
              chatEntries={[]}
              runners={[]}
              chiefProfile="claude"
              onChangeChiefProfile={() => {}}
              layout={layout}
              enabled
              busyAction={null}
              onWake={() => {}}
              onResetSession={() => {}}
              onDecideCard={() => {}}
              onClose={() => {}}
            />
          </TooltipProvider>,
        );
      const drawerHtml = renderChat("drawer");
      const expandedHtml = renderChat("expanded");
      expect(drawerHtml).toContain(`aria-label="${c.expand}"`);
      expect(expandedHtml).toContain(`aria-label="${c.collapse}"`);

      if (c.locale !== "ru") {
        expect(popoverHtml).not.toContain("Ходы");
        expect(popoverHtml).not.toContain("Токены");
        expect(popoverHtml).not.toContain("Сессия CLI");
        expect(panelsHtml).not.toMatch(cyrillicRe);
        expect(drawerHtml).not.toMatch(cyrillicRe);
        expect(expandedHtml).not.toMatch(cyrillicRe);
      }
    }
  });
});
