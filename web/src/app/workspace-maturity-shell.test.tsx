import * as bunTest from "bun:test";
import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";

// @base-ui/utils caches `typeof document !== "undefined"` at module evaluation time,
// which freezes useIsoLayoutEffect as a noop when earlier SSR tests load @base-ui first.
const bunMock = (
  bunTest as unknown as {
    mock?: {
      module: (specifier: string, factory: () => Record<string, unknown>) => void;
    };
  }
).mock;
const runLayoutEffect = React.useLayoutEffect;
bunMock?.module("@base-ui/utils/useIsoLayoutEffect", () => ({
  useIsoLayoutEffect: (
    effect: React.EffectCallback,
    deps?: React.DependencyList,
  ) => {
    if (typeof document !== "undefined") {
      runLayoutEffect(effect, deps);
    }
  },
}));

import type { StateSnapshot } from "@/api/generated/model";
import { TooltipProvider } from "@/components/ui/tooltip";
import { GlobalSettingsDialog } from "@/features/coordinator/global-settings-dialog";
import { coordinatorUIStore } from "@/features/coordinator/ui-store";
import {
  DeskStreamRuntimeContext,
  StreamSheet,
} from "@/features/desk/stream-sheet";
import { getLocale, setLocale } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { overrideGlobals } from "../../test/with-window";
import { DeskCommands } from "./desk-commands";
import { STORAGE_SHOW_ALL_ENGINEERING_PANELS } from "./use-app-workspace";
import {
  computeWorkspaceMaturity,
  setShowAllPanelsPreference,
  type WorkspaceMaturityState,
} from "./workspace-maturity";

const INITIAL_LOCALE = getLocale();
const noop = () => {};

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
  setShowAllPanelsPreference(false);
  coordinatorUIStore.getState().reset();
});

function renderDeskCommandsWithMaturity(
  workspaceMaturity?: WorkspaceMaturityState,
) {
  const qc = new QueryClient();
  return renderToStaticMarkup(
    <QueryClientProvider client={qc}>
      <TooltipProvider>
        <DeskCommands
          activeOverlay={null}
          closeOverlay={noop}
          toggleOverlay={noop}
          openOverlay={noop}
          activeRunsCount={0}
          dark={false}
          notifyEnabled={false}
          toggleNotifications={async () => {}}
          setShortcutsOpen={noop}
          workspaceMaturity={workspaceMaturity}
        />
      </TooltipProvider>
    </QueryClientProvider>,
  );
}

function makePendingEntity(code = "VRN-42", number = 42): StreamEntity {
  return {
    id: code,
    code,
    number,
    title: "Small Day-1 task",
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "low risk",
    origin: "internal",
    isPending: true,
    state: "review",
    unread: false,
    time: "1m",
    author: "agent",
    summary: "Ready for review",
    branch: "feat/day1",
    part: "R1",
    parentTaskId: null,
    paths: ["web/src/app/app-workspace.tsx"],
    unblocks: [],
    openspecFiles: [],
    parts: [
      {
        key: "R1",
        text: "Implement change",
        body: "",
        state: "review",
        paths: ["web/src/app/app-workspace.tsx"],
        requiredChecks: [],
      },
    ],
    runs: [],
    inputChecks: [],
    history: [],
    letters: [],
    timeline: [],
    markdownBody: "",
    hasConversation: true,
    hasDiff: true,
  };
}

function makeGreenBatchSnapshot(): StateSnapshot {
  return {
    data: {
      rev: 50,
      tasks: [
        {
          id: "task-42",
          number: 42,
          title: "Small Day-1 task",
          branch: "feat/day1",
          parts: [{ key: "R1", state: "review", request: 701 }],
          history: [
            {
              id: 701,
              key: "R1",
              decision: "",
              result_risk: { tier: "low", source: "plan" },
            },
          ],
        },
      ],
      letters: [],
    },
    risks: {
      "review:701": { tier: "low", source: "plan" },
    },
  } as unknown as StateSnapshot;
}

function renderStreamSheetHtml(options: {
  showBatchControls?: boolean;
  showExternalSignals?: boolean;
  runtimeShowBatchControls?: boolean;
}) {
  const qc = new QueryClient();
  const entity = makePendingEntity();
  const snapshot = makeGreenBatchSnapshot();
  const sheet = (
    <StreamSheet
      entities={[entity]}
      sheets={[{ id: "stream:root", kind: "stream" }]}
      focusedSheetId="stream:root"
      scope="all"
      query=""
      levels={[]}
      risks={[]}
      canClose={false}
      isLive={true}
      showBatchControls={options.showBatchControls}
      showExternalSignals={options.showExternalSignals}
      snapshotOverride={snapshot}
      onScopeChange={noop}
      onQueryChange={noop}
      onLevelsChange={noop}
      onRisksChange={noop}
      onOpenEntity={noop}
      onStackEntity={noop}
      onCloseSheet={noop}
    />
  );

  return renderToStaticMarkup(
    <QueryClientProvider client={qc}>
      <TooltipProvider>
        {options.runtimeShowBatchControls !== undefined ? (
          <DeskStreamRuntimeContext.Provider
            value={{ showBatchControls: options.runtimeShowBatchControls }}
          >
            {sheet}
          </DeskStreamRuntimeContext.Provider>
        ) : (
          sheet
        )}
      </TooltipProvider>
    </QueryClientProvider>,
  );
}

describe("Workspace maturity shell wiring (VRN-1238 R1)", () => {
  it("hides Territory and Pulse in DeskCommands for day1_pair while keeping Стол, Чат, Автономность, and Утилиты", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const day1 = computeWorkspaceMaturity({
      mode: "local",
      specDocsCount: 0,
      activeRunsCount: 1,
      externalSignalsCount: 0,
      showAllPanels: false,
    });
    expect(day1.layer).toBe("day1_pair");
    expect(day1.showTerritorySpecs).toBe(false);

    const html = renderDeskCommandsWithMaturity(day1);
    expect(html).toContain('data-workspace-maturity-layer="day1_pair"');
    expect(html).not.toContain('data-topbar-compass-territory="true"');
    expect(html).not.toContain('data-desk-knowledge-trigger="true"');
    expect(html).not.toContain('data-desk-graph-trigger="true"');
    expect(html).not.toContain('data-desk-today-trigger="true"');

    expect(html).toContain('data-desk-desk-trigger="true"');
    expect(html).toContain('data-desk-chat-trigger="true"');
    expect(html).toContain('data-control-level-switcher="true"');
    expect(html).toContain('data-desk-utilities-trigger="true"');
  });

  it("renders full 3-level compass in DeskCommands for team_specs and when showAllPanels is enabled", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const teamSpecs = computeWorkspaceMaturity({ specDocsCount: 2 });
    expect(teamSpecs.layer).toBe("team_specs");

    const teamHtml = renderDeskCommandsWithMaturity(teamSpecs);
    expect(teamHtml).toContain('data-workspace-maturity-layer="team_specs"');
    expect(teamHtml).toContain('data-topbar-compass-territory="true"');
    expect(teamHtml).toContain('data-desk-today-trigger="true"');
    expect(teamHtml).toContain('data-desk-desk-trigger="true"');
    expect(teamHtml).toContain('data-desk-knowledge-trigger="true"');
    expect(teamHtml).toContain('data-desk-graph-trigger="true"');

    const day1ShowAll = computeWorkspaceMaturity({
      mode: "local",
      showAllPanels: true,
    });
    expect(day1ShowAll.layer).toBe("day1_pair");
    expect(day1ShowAll.showTerritorySpecs).toBe(true);

    const showAllHtml = renderDeskCommandsWithMaturity(day1ShowAll);
    expect(showAllHtml).toContain('data-workspace-maturity-layer="day1_pair"');
    expect(showAllHtml).toContain('data-topbar-compass-territory="true"');
    expect(showAllHtml).toContain('data-desk-today-trigger="true"');
    expect(showAllHtml).toContain('data-desk-knowledge-trigger="true"');
    expect(showAllHtml).toContain('data-desk-graph-trigger="true"');
  });

  it("omits batch controls in StreamSheet when showBatchControls is false via prop or runtime context", () => {
    setLocale("ru", { persist: false, notifyBridge: false });

    const withBatchHtml = renderStreamSheetHtml({ showBatchControls: true });
    expect(withBatchHtml).toContain('data-stream-batch-controls="visible"');
    expect(withBatchHtml).toContain('data-select-green-trigger="true"');

    const hiddenByPropHtml = renderStreamSheetHtml({
      showBatchControls: false,
      showExternalSignals: false,
    });
    expect(hiddenByPropHtml).toContain('data-stream-batch-controls="hidden"');
    expect(hiddenByPropHtml).not.toContain('data-select-green-trigger="true"');
    expect(hiddenByPropHtml).not.toContain('data-stream-batch-inline="true"');
    expect(hiddenByPropHtml).not.toContain('data-stream-batch-bar="true"');
    expect(hiddenByPropHtml).not.toContain('data-batch-approve-dock="true"');
    expect(hiddenByPropHtml).not.toContain('data-batch-green-checkbox=');
    expect(hiddenByPropHtml).not.toContain('data-stream-external-empty="true"');

    const hiddenByRuntimeHtml = renderStreamSheetHtml({
      runtimeShowBatchControls: false,
    });
    expect(hiddenByRuntimeHtml).toContain('data-stream-batch-controls="hidden"');
    expect(hiddenByRuntimeHtml).not.toContain('data-select-green-trigger="true"');
  });

  it("renders show-all-engineering-panels switch in GlobalSettingsDialog and invokes onToggleShowAllEngineeringPanels", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const dom = new JSDOM("<!doctype html><html><body></body></html>", {
      url: "http://localhost/",
    });
    const restore = overrideGlobals({
      IS_REACT_ACT_ENVIRONMENT: true,
      window: dom.window,
      document: dom.window.document,
      navigator: dom.window.navigator,
      Window: dom.window.Window,
      Document: dom.window.Document,
      Element: dom.window.Element,
      HTMLElement: dom.window.HTMLElement,
      HTMLButtonElement: dom.window.HTMLButtonElement,
      HTMLDivElement: dom.window.HTMLDivElement,
      SVGElement: dom.window.SVGElement,
      ShadowRoot: dom.window.ShadowRoot,
      DocumentFragment: dom.window.DocumentFragment,
      MutationObserver: dom.window.MutationObserver,
      Node: dom.window.Node,
      Event: dom.window.Event,
      CustomEvent: dom.window.CustomEvent,
      MouseEvent: dom.window.MouseEvent,
      KeyboardEvent: dom.window.KeyboardEvent,
      FocusEvent: dom.window.FocusEvent,
      localStorage: dom.window.localStorage,
      getComputedStyle: dom.window.getComputedStyle.bind(dom.window),
      ResizeObserver: class ResizeObserver {
        observe() {}
        unobserve() {}
        disconnect() {}
      },
      requestAnimationFrame: (cb: FrameRequestCallback) => {
        cb(0);
        return 0;
      },
      cancelAnimationFrame: () => {},
    });

    const container = dom.window.document.createElement("div");
    dom.window.document.body.appendChild(container);
    const root = createRoot(container);
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    const toggled: boolean[] = [];

    try {
      coordinatorUIStore.getState().openSettings("settings");

      await act(async () => {
        root.render(
          <QueryClientProvider client={qc}>
            <TooltipProvider>
              <GlobalSettingsDialog
                isLive={false}
                showAllEngineeringPanels={false}
                onToggleShowAllEngineeringPanels={(next) => toggled.push(next)}
              />
            </TooltipProvider>
          </QueryClientProvider>,
        );
      });

      const toggleEl = dom.window.document.querySelector(
        '[data-setting-show-all-panels="true"]',
      ) as HTMLButtonElement | null;
      expect(toggleEl).not.toBeNull();
      expect(toggleEl?.getAttribute("aria-checked")).toBe("false");
      expect(dom.window.document.body.textContent).toContain(
        "Показывать все инженерные панели",
      );

      await act(async () => {
        toggleEl?.click();
      });
      expect(toggled).toEqual([true]);

      // Verify localStorage fallback works cleanly when props are omitted.
      await act(async () => {
        root.render(
          <QueryClientProvider client={qc}>
            <TooltipProvider>
              <GlobalSettingsDialog isLive={false} />
            </TooltipProvider>
          </QueryClientProvider>,
        );
      });
      const fallbackToggle = dom.window.document.querySelector(
        '[data-setting-show-all-panels="true"]',
      ) as HTMLButtonElement | null;
      expect(fallbackToggle).not.toBeNull();
      await act(async () => {
        fallbackToggle?.click();
      });
      expect(
        dom.window.localStorage.getItem(STORAGE_SHOW_ALL_ENGINEERING_PANELS),
      ).toBe("true");
    } finally {
      await act(async () => {
        root.unmount();
      });
      dom.window.close();
      restore();
    }
  });
});
