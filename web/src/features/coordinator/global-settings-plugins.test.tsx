import * as bunTest from "bun:test";
import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot, type Root } from "react-dom/client";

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

import {
  LOCAL_DEFAULT_CAPABILITIES,
  resetCapabilitiesAndUserForTests,
  setCurrentUserSnapshot,
  setServerCapabilitiesSnapshot,
} from "@/api/desk/capabilities";
import { TooltipProvider } from "@/components/ui/tooltip";
import {
  ensureLocaleLoaded,
  getLocale,
  type Locale,
  setLocale,
  t,
} from "@/lib/i18n";
import { overrideGlobals } from "../../../test/with-window";
import {
  canShowPluginsSettingsTab,
  GlobalSettingsDialog,
} from "./global-settings-dialog";
import { coordinatorUIStore } from "./ui-store";

const INITIAL_LOCALE = getLocale();

interface DialogHarness {
  dom: JSDOM;
  qc: QueryClient;
  unmount: () => Promise<void>;
}

async function mountGlobalSettingsDialog(opts: {
  isLive: boolean;
  fetchImpl?: typeof fetch;
}): Promise<DialogHarness> {
  const dom = new JSDOM("<!doctype html><html><body></body></html>", {
    url: "http://127.0.0.1:8791/",
  });
  const globals: Record<string, unknown> = {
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
    HTMLInputElement: dom.window.HTMLInputElement,
    HTMLSelectElement: dom.window.HTMLSelectElement,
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
  };
  if (opts.fetchImpl) {
    globals.fetch = opts.fetchImpl;
  }
  const restore = overrideGlobals(globals);

  const container = dom.window.document.createElement("div");
  dom.window.document.body.appendChild(container);
  const root: Root = createRoot(container);
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });

  await React.act(async () => {
    root.render(
      <QueryClientProvider client={qc}>
        <TooltipProvider>
          <GlobalSettingsDialog isLive={opts.isLive} />
        </TooltipProvider>
      </QueryClientProvider>,
    );
    await Promise.resolve();
  });

  return {
    dom,
    qc,
    unmount: async () => {
      await React.act(async () => {
        root.unmount();
      });
      qc.clear();
      restore();
      dom.window.close();
    },
  };
}

afterEach(() => {
  coordinatorUIStore.getState().reset();
  resetCapabilitiesAndUserForTests();
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

describe("GlobalSettingsDialog plugins tab RBAC & ui-store", () => {
  it("evaluates canShowPluginsSettingsTab for local, remote admin, and remote non-admin", () => {
    expect(canShowPluginsSettingsTab({ mode: "local", can_admin: true })).toBe(true);
    expect(canShowPluginsSettingsTab({ mode: "local", can_admin: false })).toBe(true);
    expect(canShowPluginsSettingsTab({ mode: "remote", can_admin: true })).toBe(true);
    expect(canShowPluginsSettingsTab({ mode: "remote", can_admin: false })).toBe(false);
    expect(
      canShowPluginsSettingsTab({ mode: "local", can_admin: false }, "remote"),
    ).toBe(false);
    expect(
      canShowPluginsSettingsTab({ mode: "local", can_admin: true }, "remote"),
    ).toBe(true);
  });

  it("supports 'plugins' section in coordinatorUIStore", () => {
    coordinatorUIStore.getState().openSettings("plugins");
    expect(coordinatorUIStore.getState().settingsOpen).toBe(true);
    expect(coordinatorUIStore.getState().settingsSection).toBe("plugins");

    coordinatorUIStore.getState().setSettingsSection("journal");
    expect(coordinatorUIStore.getState().settingsSection).toBe("journal");

    coordinatorUIStore.getState().setSettingsSection("plugins");
    expect(coordinatorUIStore.getState().settingsSection).toBe("plugins");

    coordinatorUIStore.getState().reset();
    expect(coordinatorUIStore.getState().settingsOpen).toBe(false);
    expect(coordinatorUIStore.getState().settingsSection).toBe("settings");
  });

  it("renders Plugins as the 4th tab locally and mounts SettingsPluginsSection on click", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    coordinatorUIStore.getState().openSettings("settings");

    const harness = await mountGlobalSettingsDialog({ isLive: false });
    try {
      const tabs = Array.from(
        harness.dom.window.document.querySelectorAll<HTMLButtonElement>(
          "[data-global-settings-tab]",
        ),
      );
      expect(tabs.map((el) => el.getAttribute("data-global-settings-tab"))).toEqual([
        "settings",
        "runners",
        "journal",
        "plugins",
      ]);
      const pluginsTab = tabs[3];
      expect(pluginsTab?.textContent).toBe("Плагины");
      expect(pluginsTab?.getAttribute("aria-selected")).toBe("false");

      await React.act(async () => {
        pluginsTab?.click();
      });

      expect(coordinatorUIStore.getState().settingsSection).toBe("plugins");
      expect(pluginsTab?.getAttribute("aria-selected")).toBe("true");
      expect(
        harness.dom.window.document.querySelector('[data-global-settings-panel="plugins"]'),
      ).not.toBeNull();
      expect(
        harness.dom.window.document.querySelector('[data-settings-plugins-section="true"]'),
      ).not.toBeNull();
    } finally {
      await harness.unmount();
    }
  });

  it("loads plugins from /api/plugins when opened live on the plugins tab", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const requestedUrls: string[] = [];
    const fetchMock = (async (input: RequestInfo | URL) => {
      const url = String(input);
      requestedUrls.push(url);
      if (url.includes("/api/plugins")) {
        return Response.json({
          plugins: [
            {
              id: "vernier.research",
              display_name: "Vernier Research",
              description: "Поиск arXiv и OpenAlex.",
              version: "1.0.0",
              origin: "official",
              state: "idle",
              enabled: true,
              capabilities: ["research.search"],
              config_schema: { fields: [] },
              config: {},
              secrets: {},
            },
          ],
        });
      }
      return Response.json({});
    }) as typeof fetch;

    coordinatorUIStore.getState().openSettings("plugins");
    const harness = await mountGlobalSettingsDialog({
      isLive: true,
      fetchImpl: fetchMock,
    });
    try {
      await React.act(async () => {
        await Promise.resolve();
        await Promise.resolve();
      });
      expect(requestedUrls.some((u) => u.includes("/api/plugins"))).toBe(true);
      const panel = harness.dom.window.document.querySelector(
        '[data-global-settings-panel="plugins"]',
      );
      expect(panel?.textContent).toContain("Vernier Research");
    } finally {
      await harness.unmount();
    }
  });

  it("shows Plugins tab in remote mode when can_admin is true", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    setServerCapabilitiesSnapshot({
      ...LOCAL_DEFAULT_CAPABILITIES,
      mode: "remote",
      local_workspace_tools: false,
      can_admin: true,
      auth_required: true,
    });
    coordinatorUIStore.getState().openSettings("plugins");

    const harness = await mountGlobalSettingsDialog({ isLive: false });
    try {
      const pluginsTab = harness.dom.window.document.querySelector<HTMLButtonElement>(
        '[data-global-settings-tab="plugins"]',
      );
      expect(pluginsTab).not.toBeNull();
      expect(pluginsTab?.textContent).toBe("Plugins");
      expect(pluginsTab?.getAttribute("aria-selected")).toBe("true");
      expect(
        harness.dom.window.document.querySelector('[data-settings-plugins-section="true"]'),
      ).not.toBeNull();
    } finally {
      await harness.unmount();
    }
  });

  it("hides Plugins tab in remote mode when can_admin is false and falls back to settings", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    setServerCapabilitiesSnapshot({
      ...LOCAL_DEFAULT_CAPABILITIES,
      mode: "remote",
      local_workspace_tools: false,
      can_admin: false,
      auth_required: true,
    });
    coordinatorUIStore.getState().openSettings("plugins");

    const harness = await mountGlobalSettingsDialog({ isLive: false });
    try {
      const tabs = Array.from(
        harness.dom.window.document.querySelectorAll<HTMLButtonElement>(
          "[data-global-settings-tab]",
        ),
      );
      expect(tabs.map((el) => el.getAttribute("data-global-settings-tab"))).toEqual([
        "settings",
        "runners",
        "journal",
      ]);
      expect(
        harness.dom.window.document.querySelector('[data-global-settings-tab="plugins"]'),
      ).toBeNull();
      expect(
        harness.dom.window.document.querySelector('[data-global-settings-panel="plugins"]'),
      ).toBeNull();
      expect(
        harness.dom.window.document.querySelector('[data-settings-plugins-section="true"]'),
      ).toBeNull();
      expect(
        harness.dom.window.document.querySelector('[data-global-settings-panel="settings"]'),
      ).not.toBeNull();
      expect(coordinatorUIStore.getState().settingsSection).toBe("settings");
    } finally {
      await harness.unmount();
    }
  });

  it("falls back to settings if capabilities drop can_admin while on plugins tab", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    setServerCapabilitiesSnapshot({
      ...LOCAL_DEFAULT_CAPABILITIES,
      mode: "remote",
      can_admin: true,
    });
    coordinatorUIStore.getState().openSettings("plugins");

    const harness = await mountGlobalSettingsDialog({ isLive: false });
    try {
      expect(
        harness.dom.window.document.querySelector('[data-global-settings-panel="plugins"]'),
      ).not.toBeNull();

      await React.act(async () => {
        setServerCapabilitiesSnapshot({
          ...LOCAL_DEFAULT_CAPABILITIES,
          mode: "remote",
          can_admin: false,
        });
        setCurrentUserSnapshot({
          authenticated: true,
          actor_id: "member-1",
          display_name: "Member",
          role: "member",
          mode: "remote",
        });
      });

      expect(
        harness.dom.window.document.querySelector('[data-global-settings-tab="plugins"]'),
      ).toBeNull();
      expect(
        harness.dom.window.document.querySelector('[data-global-settings-panel="plugins"]'),
      ).toBeNull();
      expect(coordinatorUIStore.getState().settingsSection).toBe("settings");
    } finally {
      await harness.unmount();
    }
  });

  it("localizes coordinator.chatSettingsTabPlugins across all 9 locales", async () => {
    const expected: Record<Locale, string> = {
      en: "Plugins",
      ru: "Плагины",
      de: "Plugins",
      es: "Plugins",
      fr: "Plugins",
      ja: "プラグイン",
      ko: "플러그인",
      "pt-BR": "Plugins",
      "zh-CN": "插件",
    };

    for (const [locale, label] of Object.entries(expected) as Array<[Locale, string]>) {
      await ensureLocaleLoaded(locale);
      expect(t("coordinator.chatSettingsTabPlugins", undefined, locale)).toBe(label);
    }
  });
});
