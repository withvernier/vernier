import { afterEach, describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { getLocale, setLocale } from "@/lib/i18n";
import type { ConnectionCardItem } from "./desk-connection-card";
import {
  ARCH_GROUP_COLLAPSED_LIMIT,
  DeskConnectionsRail,
} from "./desk-connections-rail";
import type { SlidingDeskProps } from "./desk-props";
import type { SlidingDeskState } from "./use-sliding-desk";

const INITIAL_LOCALE = getLocale();
const noop = () => {};

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

function makeCard(overrides: Partial<ConnectionCardItem> = {}): ConnectionCardItem {
  return {
    id: "ghost-c4-1",
    badge: "C4 · desk",
    title: "Компонент рабочей области",
    subtitle: "web/src/features/desk",
    group: "architecture",
    tone: "c4",
    nodeKind: "c4_component",
    onOpen: noop,
    ...overrides,
  };
}

function makeRailHarness(
  allItems: ConnectionCardItem[],
  anchorCode = "VRN-1246",
): { props: SlidingDeskProps; state: SlidingDeskState } {
  const props = {
    sheets: [{ id: `entity:${anchorCode}`, kind: "entity", code: anchorCode }],
    onHoverLinkSheet: noop,
    onOpenZones: noop,
  } as unknown as SlidingDeskProps;
  const state = {
    showArchivedConnections: false,
    setShowArchivedConnections: noop,
    ghostColRef: { current: null },
    flowSyncRef: { current: null },
    overlayOpen: false,
    showGhostColumn: true,
    trackWidth: 1200,
    ghostContext: {
      key: `task:${anchorCode}:all`,
      anchorSheetId: `entity:${anchorCode}`,
      heading: `Связано с ${anchorCode}`,
      allItems,
      items: allItems,
      archived: { count: 0, items: [] },
    },
  } as unknown as SlidingDeskState;
  return { props, state };
}

function mountWithJsdom() {
  const dom = new JSDOM(
    '<!doctype html><html><body><div id="root"></div></body></html>',
    { url: "http://localhost/" },
  );
  const keys = [
    "window",
    "document",
    "HTMLElement",
    "Element",
    "Node",
    "Event",
    "CustomEvent",
    "MouseEvent",
    "navigator",
  ] as const;
  const prev = new Map<string, PropertyDescriptor | undefined>();
  const prevActEnv = (globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT;
  (globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT = true;
  for (const key of keys) {
    prev.set(key, Object.getOwnPropertyDescriptor(globalThis, key));
    Object.defineProperty(globalThis, key, {
      configurable: true,
      writable: true,
      value: (dom.window as unknown as Record<string, unknown>)[key],
    });
  }
  const container = dom.window.document.getElementById("root")!;
  const root = createRoot(container);
  const cleanup = async () => {
    await React.act(async () => {
      root.unmount();
    });
    if (prevActEnv === undefined) {
      delete (globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT;
    } else {
      (globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT = prevActEnv;
    }
    for (const key of keys) {
      const desc = prev.get(key);
      if (desc) Object.defineProperty(globalThis, key, desc);
      else delete (globalThis as Record<string, unknown>)[key];
    }
    dom.window.close();
  };
  return { dom, container, root, cleanup };
}

function makeArchCards(count: number): ConnectionCardItem[] {
  return Array.from({ length: count }, (_, i) =>
    makeCard({
      id: `ghost-c4-${i + 1}`,
      badge: `C4 · mod-${i + 1}`,
      title: `Архитектурный модуль ${i + 1}`,
      subtitle: `web/src/mod-${i + 1}`,
      group: "architecture",
      tone: "c4",
      nodeKind: "c4_component",
    }),
  );
}

function makeConflictCards(count: number): ConnectionCardItem[] {
  return Array.from({ length: count }, (_, i) =>
    makeCard({
      id: `ghost-conflict-${i + 1}`,
      badge: `VRN-${900 + i}`,
      title: `Параллельная задача ${i + 1}`,
      relationLabel: `параллельная правка: web/src/file-${i + 1}.tsx`,
      group: "conflict",
      tone: "danger",
      nodeKind: "task",
    }),
  );
}

describe("DeskConnectionsRail group collapse (VRN-1246 R1)", () => {
  it("always renders all conflict cards at the top without collapsing while folding architecture after 4 items", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const conflicts = makeConflictCards(6);
    const archCards = makeArchCards(7);
    const { props, state } = makeRailHarness([...conflicts, ...archCards]);

    const html = renderToStaticMarkup(
      React.createElement(DeskConnectionsRail, { props, state }),
    );

    for (const conflict of conflicts) {
      expect(html).toContain(`data-flow-ghost-id="${conflict.id}"`);
    }
    expect(html.indexOf("ghost-conflict-6")).toBeLessThan(
      html.indexOf("ghost-c4-1"),
    );

    for (let i = 1; i <= ARCH_GROUP_COLLAPSED_LIMIT; i++) {
      expect(html).toContain(`data-flow-ghost-id="ghost-c4-${i}"`);
    }
    expect(html).not.toContain('data-flow-ghost-id="ghost-c4-5"');
    expect(html).not.toContain('data-flow-ghost-id="ghost-c4-7"');
    expect(html).toContain('data-connections-expand-group="true"');
    expect(html).toContain("Показать ещё 3");
    expect(html).not.toContain('data-connections-group="conflict"');
  });

  it("omits expand button when architecture group has 4 or fewer cards", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const archCards = makeArchCards(ARCH_GROUP_COLLAPSED_LIMIT);
    const { props, state } = makeRailHarness(archCards);

    const html = renderToStaticMarkup(
      React.createElement(DeskConnectionsRail, { props, state }),
    );

    for (const card of archCards) {
      expect(html).toContain(`data-flow-ghost-id="${card.id}"`);
    }
    expect(html).not.toContain('data-connections-expand-group="true"');
  });

  it("expands and collapses architecture group on click in RU locale", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const archCards = makeArchCards(7);
    const { props, state } = makeRailHarness(archCards);
    const env = mountWithJsdom();

    try {
      await React.act(async () => {
        env.root.render(React.createElement(DeskConnectionsRail, { props, state }));
      });

      const getToggle = () =>
        env.container.querySelector<HTMLButtonElement>(
          '[data-connections-expand-group="true"]',
        );

      expect(env.container.querySelectorAll('[data-flow-ghost-id^="ghost-c4-"]').length).toBe(4);
      const toggleBefore = getToggle();
      expect(toggleBefore).not.toBeNull();
      expect(toggleBefore?.getAttribute("aria-expanded")).toBe("false");
      expect(toggleBefore?.textContent).toContain("Показать ещё 3");

      await React.act(async () => {
        toggleBefore?.click();
      });

      expect(env.container.querySelectorAll('[data-flow-ghost-id^="ghost-c4-"]').length).toBe(7);
      const toggleExpanded = getToggle();
      expect(toggleExpanded?.getAttribute("aria-expanded")).toBe("true");
      expect(toggleExpanded?.textContent).toContain("Свернуть");

      await React.act(async () => {
        toggleExpanded?.click();
      });

      expect(env.container.querySelectorAll('[data-flow-ghost-id^="ghost-c4-"]').length).toBe(4);
      expect(getToggle()?.getAttribute("aria-expanded")).toBe("false");
      expect(getToggle()?.textContent).toContain("Показать ещё 3");
    } finally {
      await env.cleanup();
    }
  });

  it("renders EN labels (Show N more / Collapse) and toggles cleanly in EN locale", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const archCards = makeArchCards(6);
    const { props, state } = makeRailHarness(archCards);
    const env = mountWithJsdom();

    try {
      await React.act(async () => {
        env.root.render(React.createElement(DeskConnectionsRail, { props, state }));
      });

      const getToggle = () =>
        env.container.querySelector<HTMLButtonElement>(
          '[data-connections-expand-group="true"]',
        );

      expect(getToggle()?.textContent).toContain("Show 2 more");
      expect(env.container.querySelector('[data-flow-ghost-id="ghost-c4-5"]')).toBeNull();

      await React.act(async () => {
        getToggle()?.click();
      });

      expect(env.container.querySelector('[data-flow-ghost-id="ghost-c4-5"]')).not.toBeNull();
      expect(env.container.querySelector('[data-flow-ghost-id="ghost-c4-6"]')).not.toBeNull();
      expect(getToggle()?.textContent).toContain("Collapse");
    } finally {
      await env.cleanup();
    }
  });

  it("renders localized expand and collapse labels in Tier-2 locales (de, ja)", async () => {
    const cases = [
      { locale: "de" as const, count: 7, expandLabel: "3 weitere anzeigen", collapseLabel: "Einklappen" },
      { locale: "ja" as const, count: 6, expandLabel: "さらに 2 件を表示", collapseLabel: "折りたたむ" },
    ];

    for (const c of cases) {
      setLocale(c.locale, { persist: false, notifyBridge: false });
      const archCards = makeArchCards(c.count);
      const { props, state } = makeRailHarness(archCards);
      const env = mountWithJsdom();

      try {
        await React.act(async () => {
          env.root.render(React.createElement(DeskConnectionsRail, { props, state }));
        });

        const getToggle = () =>
          env.container.querySelector<HTMLButtonElement>(
            '[data-connections-expand-group="true"]',
          );

        expect(getToggle()?.textContent).toContain(c.expandLabel);
        expect(env.container.querySelectorAll('[data-flow-ghost-id^="ghost-c4-"]').length).toBe(
          ARCH_GROUP_COLLAPSED_LIMIT,
        );

        await React.act(async () => {
          getToggle()?.click();
        });

        expect(env.container.querySelectorAll('[data-flow-ghost-id^="ghost-c4-"]').length).toBe(
          c.count,
        );
        expect(getToggle()?.textContent).toContain(c.collapseLabel);
      } finally {
        await env.cleanup();
      }
    }
  });
});
