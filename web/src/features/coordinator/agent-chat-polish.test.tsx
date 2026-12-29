import { afterEach, describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { TooltipProvider } from "@/components/ui/tooltip";
import { getLocale, setLocale } from "@/lib/i18n";
import { overrideGlobals } from "../../../test/with-window";
import { AgentChatHeaderBar } from "./agent-chat-header-bar";
import {
  AgentChatMessageItem,
  parseOperatorMessage,
} from "./agent-chat-message";
import { AgentChatOverlayView } from "./agent-chat-overlay";
import type {
  ChiefChatEntry,
  CoordinatorActionCardView,
  CoordinatorChiefStatusResponse,
  CoordinatorSessionView,
} from "./types";

const INITIAL_LOCALE = getLocale();
const DEV_PREFIX =
  "[Режим разработчика / Developer Mode: отвечай технически точно — указывай пути файлов, SHA коммитов, диагностику логов/SQL и конкретные шаги.]\n\n";
const noop = () => {};

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

function makeSession(
  overrides: Partial<CoordinatorSessionView> = {},
): CoordinatorSessionView {
  return {
    id: 14,
    project_key: "local",
    profile_id: "claude",
    cli_session_id: "cli-sess-polish-14",
    status: "active",
    turn_count: 2,
    tokens_in: 4000,
    tokens_out: 1200,
    created_at: "2026-12-29T10:00:00Z",
    updated_at: "2026-12-29T10:05:00Z",
    ...overrides,
  };
}

function makeChiefStatus(
  session = makeSession(),
): CoordinatorChiefStatusResponse {
  return {
    settings: {
      chief_enabled: true,
      chief_profile: "claude",
      coalesce_window_ms: 1500,
      max_turns_per_session: 20,
      intervention_budget_pct: 20,
      updated_at: "2026-12-29T10:00:00Z",
    },
    session,
    coalescer: {
      batches_flushed: 1,
      budget: {
        budget_pct: 20,
        cards_created: 1,
        deferred_count: 0,
        escalation_pct: 5,
        exceeded: false,
        processed_events: 2,
      },
      dropped_self_trigger: 0,
      events_collapsed: 0,
      events_ingested: 2,
      pending_events: 0,
      pending_unique: 0,
      suppressed_cooldown: 0,
      suppressed_quiet: 0,
    },
    card_counts: { pending: 1 },
    pending_cards: 1,
    state_digest: "digest-polish",
    rev: 20,
  };
}

function makeCard(
  overrides: Partial<CoordinatorActionCardView> = {},
): CoordinatorActionCardView {
  return {
    id: 101,
    turn_id: 0,
    kind: "dispatch_batch",
    priority: 1,
    risk_level: "medium",
    confidentiality: "public",
    dedupe_key: "dispatch:VRN-1403",
    state_digest: "digest-polish",
    task_key: "VRN-1403",
    part_key: "R2",
    title: "Проверить верхнюю карточку действий",
    summary: "Карточка должна отображаться целиком без обрезания сверху.",
    rationale: ["Проверена высота ленты и отступ сверху"],
    proposed_action: { task_key: "VRN-1403" },
    foil: "Убедитесь, что кнопки Принять и Отклонить доступны.",
    status: "pending",
    created_at: "2026-12-29T10:01:00Z",
    updated_at: "2026-12-29T10:01:00Z",
    ...overrides,
  };
}

describe("parseOperatorMessage & Dev mode badge formatting", () => {
  it("strips canonical Developer Mode prefix and extracts hint while preserving user text", () => {
    const parsed = parseOperatorMessage(`${DEV_PREFIX}Покажи логи воркера VRN-1403`);
    expect(parsed.developerMode).toBe(true);
    expect(parsed.text).toBe("Покажи логи воркера VRN-1403");
    expect(parsed.developerHint).toContain("отвечай технически точно");
  });

  it("supports short RU/EN developer prefixes and leaves regular messages untouched", () => {
    expect(parseOperatorMessage("[Developer Mode] check sql")).toEqual({
      text: "check sql",
      developerMode: true,
      developerHint: null,
    });
    expect(parseOperatorMessage("[Режим разработчика: коротко]\nСтатус")).toEqual({
      text: "Статус",
      developerMode: true,
      developerHint: "коротко",
    });
    expect(parseOperatorMessage("[VRN-1403] Обычный запрос пользователя")).toEqual({
      text: "[VRN-1403] Обычный запрос пользователя",
      developerMode: false,
      developerHint: null,
    });
    expect(parseOperatorMessage("")).toEqual({
      text: "",
      developerMode: false,
      developerHint: null,
    });
  });

  it("renders Dev badge and hides raw prefix on operator message, keeping regular messages unchanged", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const devEntry: ChiefChatEntry = {
      id: "op-dev-1",
      role: "operator",
      text: `${DEV_PREFIX}Проверь миграции SQL`,
      timestamp: "2026-12-29T10:02:00Z",
    };
    const devHtml = renderToStaticMarkup(
      <AgentChatMessageItem
        entry={devEntry}
        turnCards={[]}
        enabled
        busyAction={null}
        onDecideCard={noop}
      />,
    );
    const devVisibleText = devHtml.replace(/<[^>]+>/g, " ");
    expect(devHtml).toContain('data-agent-chat-entry="operator"');
    expect(devHtml).toContain('data-agent-chat-dev-mode="true"');
    expect(devHtml).toContain('data-agent-chat-dev-badge="true"');
    expect(devHtml).toContain("desk-flow-enter");
    expect(devHtml).toContain("motion-reduce:animate-none");
    expect(devHtml).toContain("shrink-0");
    expect(devVisibleText).toContain("Dev");
    expect(devVisibleText).toContain("Проверь миграции SQL");
    expect(devVisibleText).not.toContain("[Режим разработчика");

    const regularEntry: ChiefChatEntry = {
      id: "op-reg-1",
      role: "operator",
      text: "Обычное сообщение пользователя",
      timestamp: "2026-12-29T10:03:00Z",
    };
    const regularHtml = renderToStaticMarkup(
      <AgentChatMessageItem
        entry={regularEntry}
        turnCards={[]}
        enabled
        busyAction={null}
        onDecideCard={noop}
      />,
    );
    expect(regularHtml).toContain('data-agent-chat-entry="operator"');
    expect(regularHtml).not.toContain("data-agent-chat-dev-badge");
    expect(regularHtml).not.toContain("data-agent-chat-dev-mode");
    expect(regularHtml).toContain("Обычное сообщение пользователя");
  });
});

describe("AgentChatHeaderBar & AgentChatOverlayView layout polish", () => {
  it("prevents top action card clipping and preserves all card buttons and data attributes", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const session = makeSession();
    const html = renderToStaticMarkup(
      <TooltipProvider>
        <AgentChatOverlayView
          chiefStatus={makeChiefStatus(session)}
          sessions={[session]}
          selectedSessionId={null}
          onSelectSession={noop}
          cards={[makeCard({ id: 101 })]}
          cardsStateDigest="digest-polish"
          chatEntries={[
            {
              id: "op-1",
              role: "operator",
              text: `${DEV_PREFIX}Запусти проверку`,
              timestamp: "2026-12-29T10:02:00Z",
            },
          ]}
          runners={[]}
          chiefProfile="claude"
          onChangeChiefProfile={noop}
          enabled
          busyAction={null}
          onWake={noop}
          onResetSession={noop}
          onDecideCard={noop}
          onMinimize={noop}
          onClose={noop}
        />
      </TooltipProvider>,
    );

    expect(html).toMatch(
      /data-agent-chat-scroll="true"[^>]*overflow-y-auto overflow-x-hidden[^>]*pt-8 pb-6/,
    );
    expect(html).toMatch(
      /data-agent-chat-standalone-card="101"[^>]*min-w-0 max-w-full shrink-0 desk-flow-enter motion-reduce:animate-none/,
    );
    expect(html).toContain('data-action-card="101"');
    expect(html).toContain('data-action-card-accept="101"');
    expect(html).toContain('data-action-card-reject="101"');
    expect(html).toContain('data-agent-chat-dev-badge="true"');
    expect(html).toContain('data-agent-chat-toggle-sessions="true"');
    expect(html).toContain('data-agent-chat-new-session="true"');
    expect(html).toContain('data-agent-chat-cards-filter="true"');
    expect(html).toContain('data-chat-layout-toggle="true"');
    expect(html).toContain('data-chat-minimize="true"');
  });

  it("animates sessions rail panel and strips Developer Mode prefix from derived session titles", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const dom = new JSDOM(
      "<!doctype html><html><body><div id='root'></div></body></html>",
      { url: "http://127.0.0.1:8791/" },
    );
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
    const container = dom.window.document.getElementById(
      "root",
    ) as HTMLDivElement;
    const root = createRoot(container);

    try {
      const session = makeSession({ id: 22 });
      await React.act(async () => {
        root.render(
          <TooltipProvider>
            <AgentChatOverlayView
              chiefStatus={makeChiefStatus(session)}
              sessions={[session]}
              selectedSessionId={null}
              onSelectSession={noop}
              cards={[]}
              chatEntries={[
                {
                  id: "op-dev-session",
                  role: "operator",
                  text: `${DEV_PREFIX}Диагностика воркеров`,
                  timestamp: "2026-12-29T10:02:00Z",
                },
              ]}
              runners={[]}
              chiefProfile="claude"
              onChangeChiefProfile={noop}
              enabled
              busyAction={null}
              onWake={noop}
              onResetSession={noop}
              onDecideCard={noop}
              onClose={noop}
            />
          </TooltipProvider>,
        );
      });

      expect(
        container.querySelector('[data-agent-chat-sessions-panel="true"]'),
      ).toBeNull();

      const toggleBtn = container.querySelector<HTMLButtonElement>(
        '[data-agent-chat-toggle-sessions="true"]',
      );
      expect(toggleBtn).not.toBeNull();

      await React.act(async () => {
        toggleBtn?.click();
      });

      const sessionsPanel = container.querySelector(
        '[data-agent-chat-sessions-panel="true"]',
      );
      expect(sessionsPanel).not.toBeNull();
      expect(sessionsPanel?.className).toContain("desk-flow-enter");
      expect(sessionsPanel?.className).toContain("motion-reduce:animate-none");

      const sessionItem = container.querySelector(
        '[data-agent-chat-session="22"]',
      );
      expect(sessionItem?.textContent).toContain("Диагностика воркеров");
      expect(sessionItem?.textContent).not.toContain("[Режим разработчика");
    } finally {
      await React.act(async () => {
        root.unmount();
      });
      dom.window.HTMLElement.prototype.scrollIntoView = origScrollIntoView;
      restore();
      dom.window.close();
    }
  });

  it("renders AgentChatHeaderBar standalone with all action buttons and data attributes", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const html = renderToStaticMarkup(
      <TooltipProvider>
        <AgentChatHeaderBar
          viewedSession={makeSession()}
          chiefSettings={makeChiefStatus().settings}
          selectedSessionId={null}
          sessionsCount={3}
          sessionsOpen={false}
          onToggleSessions={noop}
          onlyCards={false}
          onToggleOnlyCards={noop}
          pendingCardsCount={2}
          showIntake={false}
          canShowIntake
          onToggleIntake={noop}
          chatLayout="drawer"
          onToggleChatLayout={noop}
          isViewingHistory={false}
          isRunning={false}
          isBusy={false}
          enabled
          onStartNewSession={noop}
          onMinimize={noop}
          onClose={noop}
        />
      </TooltipProvider>,
    );
    expect(html).toContain('data-agent-chat-toggle-sessions="true"');
    expect(html).toContain('data-agent-chat-new-session="true"');
    expect(html).toContain('data-agent-chat-cards-filter="true"');
    expect(html).toContain('data-agent-chat-toggle-intake="true"');
    expect(html).toContain('data-chat-layout-toggle="true"');
    expect(html).toContain('data-chat-minimize="true"');
  });
});
