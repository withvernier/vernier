import { afterEach, describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { DeskOverlayStage } from "@/features/desk/desk-overlay-stage";
import { GraphOverlay } from "@/features/desk/graph-overlay";
import { GraphOverlayLegendFooter } from "@/features/desk/graph-overlay-controls";
import { getLocale, setLocale } from "@/lib/i18n";
import { buildRealityGraph } from "@/lib/reality-graph";

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

function overrideGlobals(values: Record<string, unknown>): () => void {
  const prev = new Map<string, PropertyDescriptor | undefined>();
  for (const [key, val] of Object.entries(values)) {
    prev.set(key, Object.getOwnPropertyDescriptor(globalThis, key));
    Object.defineProperty(globalThis, key, { value: val, configurable: true, writable: true });
  }
  return () => {
    for (const [key, desc] of prev.entries()) {
      if (desc) Object.defineProperty(globalThis, key, desc);
      else Reflect.deleteProperty(globalThis, key);
    }
  };
}

function createDomEnv() {
  const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", {
    url: "http://127.0.0.1:8791/",
  });
  const raf = (cb: FrameRequestCallback) => setTimeout(() => cb(Date.now()), 0) as unknown as number;
  const caf = (id: number) => clearTimeout(id);
  dom.window.requestAnimationFrame = raf;
  dom.window.cancelAnimationFrame = caf;
  const htmlProto = dom.window.HTMLElement.prototype as unknown as Record<string, unknown>;
  if (typeof htmlProto.attachEvent !== "function") htmlProto.attachEvent = () => {};
  if (typeof htmlProto.detachEvent !== "function") htmlProto.detachEvent = () => {};
  const restore = overrideGlobals({
    window: dom.window,
    document: dom.window.document,
    navigator: dom.window.navigator,
    HTMLElement: dom.window.HTMLElement,
    SVGElement: dom.window.SVGElement,
    Node: dom.window.Node,
    Element: dom.window.Element,
    Event: dom.window.Event,
    MouseEvent: dom.window.MouseEvent,
    KeyboardEvent: dom.window.KeyboardEvent,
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
  return {
    dom,
    container: dom.window.document.getElementById("root")!,
    cleanup() {
      restore();
      dom.window.close();
    },
  };
}

function buildArchOnlyDocs(): KnowledgeDoc[] {
  return [
    {
      id: "c4-doc",
      category: "c4",
      code: "C4",
      title: "Architecture",
      status: "live",
      updated: "2026-12-21",
      summary: "Architecture components",
      c4Nodes: [
        {
          id: "ui",
          label: "Desk UI",
          tech: "React",
          layer: "client",
          container: "web",
          codePaths: ["web/src/app.tsx"],
          capabilities: ["mail"],
        },
        {
          id: "api",
          label: "Desk API",
          tech: "Go",
          layer: "core",
          container: "server",
          codePaths: ["internal/desk/server.go"],
          capabilities: [],
        },
      ],
      relations: [{ from: "ui", to: "api", label: "HTTP" }],
    },
    {
      id: "adr-0001",
      category: "adr",
      code: "ADR-0001",
      title: "UI contract",
      status: "accepted",
      updated: "2026-12-21",
      summary: "Governs UI",
      filePath: "docs/adr/ADR-0001.md",
      affectsC4: ["ui"],
      capabilities: ["mail"],
    },
    {
      id: "spec-mail",
      category: "spec",
      code: "openspec/specs/mail/spec.md",
      title: "Mail",
      status: "live",
      updated: "2026-12-21",
      summary: "Mail spec",
    },
  ];
}

describe("GraphOverlay interactions, honest states, legend sync, and staged Escape", () => {
  it("keeps GraphOverlay open when clicking empty canvas, while outer backdrop click closes it", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const graph = buildRealityGraph({ entities: [], docs: buildArchOnlyDocs() });
    const env = createDomEnv();
    let root: ReturnType<typeof createRoot> | null = null;
    let closeCount = 0;

    try {
      root = createRoot(env.container);
      await React.act(async () => {
        root!.render(
          <DeskOverlayStage
            mode={{ kind: "graph" }}
            onClose={() => { closeCount += 1; }}
            onSwitchMode={() => {}}
            sheets={[{ id: "stream:root", kind: "stream" }]}
            focusedSheetId="stream:root"
            entities={[]}
            docs={buildArchOnlyDocs()}
            isLive={false}
            isInboxZero={true}
            realityGraph={graph}
            onFocusSheet={() => {}}
            onCloseSheet={() => {}}
            onReorderSheet={() => {}}
            onSelectGraphNode={() => {}}
            onOpenEntityFromOverlay={() => {}}
            onOpenDocFromOverlay={() => {}}
            onSwitchToThreads={() => {}}
            onRefresh={() => {}}
          />,
        );
      });
      await React.act(async () => {
        await new Promise((r) => setTimeout(r, 30));
      });

      const canvas = env.container.querySelector('[data-graph-canvas="true"]') as HTMLElement | null;
      const backdrop = env.container.querySelector('[data-desk-overlay="graph"]') as HTMLElement | null;
      expect(canvas).not.toBeNull();
      expect(backdrop).not.toBeNull();
      expect(canvas!.className).toContain("rounded-2xl");
      expect(canvas!.className).toContain("bg-dot-grid");
      expect(canvas!.className).toContain("coss-panel");

      await React.act(async () => {
        canvas!.dispatchEvent(new env.dom.window.MouseEvent("click", { bubbles: true }));
      });
      expect(closeCount).toBe(0);

      await React.act(async () => {
        backdrop!.dispatchEvent(new env.dom.window.MouseEvent("click", { bubbles: true }));
      });
      expect(closeCount).toBe(1);
    } finally {
      if (root) await React.act(async () => { root!.unmount(); });
      env.cleanup();
    }
  });

  it("shows honest empty banner when Working-Set has no seeds instead of false all-nodes badge", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const graph = buildRealityGraph({ entities: [], docs: buildArchOnlyDocs() });
    const env = createDomEnv();
    let root: ReturnType<typeof createRoot> | null = null;

    try {
      root = createRoot(env.container);
      await React.act(async () => {
        root!.render(
          <GraphOverlay
            open
            embedded
            graph={graph}
            sheets={[]}
            focusedSheetId=""
            onClose={() => {}}
            onSelectNode={() => {}}
          />,
        );
      });

      const wsToggle = env.container.querySelector('[data-working-set-toggle="true"]') as HTMLButtonElement | null;
      expect(wsToggle).not.toBeNull();

      await React.act(async () => {
        wsToggle!.click();
      });

      const emptyBanner = env.container.querySelector('[data-graph-working-set-empty="true"]');
      expect(emptyBanner).not.toBeNull();
      expect(emptyBanner!.textContent).toContain("No active task or selected node");
      expect(env.container.textContent).not.toContain("All nodes in working set");
      expect(env.container.querySelector('[data-working-set-no-seeds-badge="true"]')).not.toBeNull();

      const showAllBtn = env.container.querySelector('[data-graph-working-set-show-all="true"]') as HTMLButtonElement | null;
      expect(showAllBtn).not.toBeNull();
      await React.act(async () => {
        showAllBtn!.click();
      });

      expect(env.container.querySelector('[data-graph-working-set-empty="true"]')).toBeNull();
      expect(env.container.querySelectorAll("[data-graph-node]").length).toBeGreaterThan(0);
    } finally {
      if (root) await React.act(async () => { root!.unmount(); });
      env.cleanup();
    }
  });

  it("shows honest EmptyState when Kind Lens filters graph down to 0 nodes and resets on click", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const c4AndAdrDocs = buildArchOnlyDocs().filter((d) => d.category !== "spec");
    const graph = buildRealityGraph({ entities: [], docs: c4AndAdrDocs });
    const env = createDomEnv();
    let root: ReturnType<typeof createRoot> | null = null;

    try {
      root = createRoot(env.container);
      await React.act(async () => {
        root!.render(
          <GraphOverlay
            open
            embedded
            graph={graph}
            sheets={[]}
            focusedSheetId=""
            onClose={() => {}}
            onSelectNode={() => {}}
          />,
        );
      });

      const kindTrigger = env.container.querySelector('[data-kind-lens-trigger="true"]') as HTMLButtonElement | null;
      expect(kindTrigger).not.toBeNull();
      await React.act(async () => {
        kindTrigger!.click();
      });

      const deliveryPreset = env.container.querySelector('[data-kind-preset="delivery"]') as HTMLButtonElement | null;
      expect(deliveryPreset).not.toBeNull();
      await React.act(async () => {
        deliveryPreset!.click();
      });

      const emptyState = env.container.querySelector('[data-graph-empty="true"]');
      expect(emptyState).not.toBeNull();
      expect(emptyState!.getAttribute("data-graph-empty-reason")).toBe("filtered");
      expect(emptyState!.textContent).toContain("No nodes match current filters");

      const resetBtn = env.container.querySelector('[data-graph-reset-filters="true"]') as HTMLButtonElement | null;
      expect(resetBtn).not.toBeNull();
      await React.act(async () => {
        resetBtn!.click();
      });

      expect(env.container.querySelector('[data-graph-empty="true"]')).toBeNull();
      expect(env.container.querySelectorAll("[data-graph-node]").length).toBeGreaterThan(0);
    } finally {
      if (root) await React.act(async () => { root!.unmount(); });
      env.cleanup();
    }
  });

  it("handles staged Escape: first Esc clears Route Probe or ADR Spotlight, second Esc closes overlay", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const graph = buildRealityGraph({ entities: [], docs: buildArchOnlyDocs() });
    const env = createDomEnv();
    let root: ReturnType<typeof createRoot> | null = null;
    let closeCount = 0;

    try {
      root = createRoot(env.container);
      await React.act(async () => {
        root!.render(
          <GraphOverlay
            open
            embedded
            graph={graph}
            sheets={[]}
            focusedSheetId=""
            onClose={() => { closeCount += 1; }}
            onSelectNode={() => {}}
          />,
        );
      });

      // Open both Route Probe and ADR Spotlight
      const routeBtn = env.container.querySelector('[data-route-probe-toggle="true"]') as HTMLButtonElement;
      const adrBtn = env.container.querySelector('[data-graph-adr-coverage="true"]') as HTMLButtonElement;
      await React.act(async () => {
        routeBtn.click();
        adrBtn.click();
      });
      expect(routeBtn.getAttribute("aria-pressed")).toBe("true");
      expect(env.container.querySelector('[data-graph-adr-spotlight="true"]')).not.toBeNull();

      // 1st Escape dismisses Route Probe only
      await React.act(async () => {
        env.dom.window.dispatchEvent(new env.dom.window.KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
      });
      expect(closeCount).toBe(0);
      expect(routeBtn.getAttribute("aria-pressed")).toBe("false");
      expect(env.container.querySelector('[data-graph-adr-spotlight="true"]')).not.toBeNull();

      // 2nd Escape dismisses ADR Spotlight only
      await React.act(async () => {
        env.dom.window.dispatchEvent(new env.dom.window.KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
      });
      expect(closeCount).toBe(0);
      expect(env.container.querySelector('[data-graph-adr-spotlight="true"]')).toBeNull();

      // 3rd Escape closes the graph overlay
      await React.act(async () => {
        env.dom.window.dispatchEvent(new env.dom.window.KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
      });
      expect(closeCount).toBe(1);
    } finally {
      if (root) await React.act(async () => { root!.unmount(); });
      env.cleanup();
    }
  });

  it("synchronizes legend colors with canvas trail (--foreground), route probe (--info-fg), and L1..L4 tasks", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const html = renderToStaticMarkup(
      React.createElement(GraphOverlayLegendFooter, { embedded: false, viewMode: "horizon" }),
    );
    expect(html).toContain('data-legend-trail="true"');
    expect(html).toContain("bg-foreground/80");
    expect(html).toContain('data-legend-route="true"');
    expect(html).toContain("bg-info-fg");
    expect(html).toContain("Route A→B");
    expect(html).toContain('data-legend-task="true"');
    expect(html).toContain("bg-l1-bar");
    expect(html).toContain("bg-l2-bar");
    expect(html).toContain("bg-l3-bar");
    expect(html).toContain("bg-l4-bar");
  });

  it("provides Kind Lens popover with hidden count, / search hotkey with Esc clear, floating HUD, and SVG arrow markers", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const graph = buildRealityGraph({ entities: [], docs: buildArchOnlyDocs() });
    const env = createDomEnv();
    let root: ReturnType<typeof createRoot> | null = null;
    let closeCount = 0;

    try {
      root = createRoot(env.container);
      await React.act(async () => {
        root!.render(
          <GraphOverlay
            open
            embedded
            graph={graph}
            sheets={[]}
            focusedSheetId=""
            onClose={() => { closeCount += 1; }}
            onSelectNode={() => {}}
          />,
        );
      });

      // SVG directional markers present in canvas defs and referenced by edge paths
      const markers = env.container.querySelectorAll("svg defs marker");
      expect(markers.length).toBeGreaterThanOrEqual(8);
      const arrowPaths = env.container.querySelectorAll('svg path[marker-end^="url(#graph-arrow-"]');
      expect(arrowPaths.length).toBeGreaterThan(0);

      // Floating HUD with Zoom + Fit + Collapsible Legend inside canvas
      const hud = env.container.querySelector('[data-graph-floating-hud="true"]');
      expect(hud).not.toBeNull();
      const zoomInBtn = env.container.querySelector('[data-graph-zoom-in="true"]') as HTMLButtonElement;
      const zoomResetBtn = env.container.querySelector('[data-graph-zoom-reset="true"]') as HTMLButtonElement;
      expect(zoomResetBtn.textContent).toBe("100%");
      await React.act(async () => { zoomInBtn.click(); });
      expect(zoomResetBtn.textContent).toBe("115%");
      await React.act(async () => { zoomResetBtn.click(); });
      expect(zoomResetBtn.textContent).toBe("100%");

      // Legend toggle expands and collapses floating legend card
      const legendToggle = env.container.querySelector('[data-graph-legend-toggle="true"]') as HTMLButtonElement;
      expect(env.container.querySelector('[data-graph-legend-panel="true"]')).toBeNull();
      await React.act(async () => { legendToggle.click(); });
      expect(env.container.querySelector('[data-graph-legend-panel="true"]')).not.toBeNull();
      await React.act(async () => { legendToggle.click(); });
      expect(env.container.querySelector('[data-graph-legend-panel="true"]')).toBeNull();

      // Kind Lens popover opens, hides a kind, updates hidden count badge, and Esc closes popover first
      const kindTrigger = env.container.querySelector('[data-kind-lens-trigger="true"]') as HTMLButtonElement;
      await React.act(async () => { kindTrigger.click(); });
      expect(env.container.querySelector('[data-kind-lens-popover="true"]')).not.toBeNull();
      const adrChip = env.container.querySelector('[data-kind-chip="adr"]') as HTMLButtonElement;
      await React.act(async () => { adrChip.click(); });
      const hiddenBadge = env.container.querySelector('[data-kind-lens-hidden-count="1"]');
      expect(hiddenBadge).not.toBeNull();

      await React.act(async () => {
        env.dom.window.dispatchEvent(new env.dom.window.KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
      });
      expect(closeCount).toBe(0);
      expect(env.container.querySelector('[data-kind-lens-popover="true"]')).toBeNull();

      // "/" hotkey focuses search input, highlights matches, and Esc clears search without closing overlay
      const searchInput = env.container.querySelector('[data-graph-search-input="true"]') as HTMLInputElement;
      expect(searchInput).not.toBeNull();
      await React.act(async () => {
        env.dom.window.dispatchEvent(new env.dom.window.KeyboardEvent("keydown", { key: "/", bubbles: true, cancelable: true }));
      });
      expect(env.dom.window.document.activeElement).toBe(searchInput);

      const nativeSetter = Object.getOwnPropertyDescriptor(env.dom.window.HTMLInputElement.prototype, "value")?.set;
      await React.act(async () => {
        nativeSetter?.call(searchInput, "Desk API");
        searchInput.dispatchEvent(new env.dom.window.Event("input", { bubbles: true }));
      });
      expect(env.container.querySelectorAll('[data-search-match="true"]').length).toBeGreaterThanOrEqual(1);
      expect(env.container.querySelector('[data-graph-search-count="true"]')).not.toBeNull();

      await React.act(async () => {
        env.dom.window.dispatchEvent(new env.dom.window.KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
      });
      expect(closeCount).toBe(0);
      expect(searchInput.value).toBe("");

      // Ctrl+wheel zooms smoothly inside 0.35..1.8 range
      const scrollEl = env.container.querySelector('[data-graph-canvas-scroll="true"]') as HTMLElement;
      expect(scrollEl).not.toBeNull();
      await React.act(async () => {
        scrollEl.dispatchEvent(
          new env.dom.window.WheelEvent("wheel", { deltaY: -120, ctrlKey: true, bubbles: true, cancelable: true }),
        );
      });
      const zoomedPct = Number.parseInt(zoomResetBtn.textContent ?? "100", 10);
      expect(zoomedPct).toBeGreaterThan(100);
      expect(zoomedPct).toBeLessThanOrEqual(180);
    } finally {
      if (root) await React.act(async () => { root!.unmount(); });
      env.cleanup();
    }
  });

  it("opens right GraphNodeInspector on single click with BFS, Working Set pin, code excerpt, open sheet, and Esc dismiss", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const graph = buildRealityGraph({ entities: [], docs: buildArchOnlyDocs() });
    const env = createDomEnv();
    let root: ReturnType<typeof createRoot> | null = null;
    let closeCount = 0;
    const openedNodes: string[] = [];

    try {
      root = createRoot(env.container);
      await React.act(async () => {
        root!.render(
          <GraphOverlay
            open
            embedded
            graph={graph}
            sheets={[]}
            focusedSheetId=""
            onClose={() => { closeCount += 1; }}
            onSelectNode={(node) => { openedNodes.push(node.id); }}
          />,
        );
      });

      const uiNodeBtn = env.container.querySelector('[data-graph-node="c4:ui"]') as HTMLButtonElement;
      expect(uiNodeBtn).not.toBeNull();

      // Single click selects node in right inspector without closing graph
      await React.act(async () => { uiNodeBtn.click(); });
      expect(closeCount).toBe(0);
      expect(openedNodes).toEqual([]);
      const inspector = env.container.querySelector('[data-graph-node-inspector="true"]');
      expect(inspector).not.toBeNull();
      expect(inspector!.getAttribute("data-inspected-node")).toBe("c4:ui");

      // Set BFS center activates reachability bar and active BFS pill
      const bfsBtn = env.container.querySelector('[data-inspector-bfs-center="true"]') as HTMLButtonElement;
      await React.act(async () => { bfsBtn.click(); });
      expect(env.container.querySelector('[data-bfs-reach="true"]')).not.toBeNull();
      expect(env.container.querySelector('[data-bfs-active-pill="true"]')).not.toBeNull();

      // Pin to Working Set activates Working Set without closing overlay
      const pinWsBtn = env.container.querySelector('[data-inspector-pin-working-set="true"]') as HTMLButtonElement;
      await React.act(async () => { pinWsBtn.click(); });
      expect(closeCount).toBe(0);
      expect(pinWsBtn.getAttribute("aria-pressed")).toBe("true");
      const wsToggle = env.container.querySelector('[data-working-set-toggle="true"]');
      expect(wsToggle?.getAttribute("aria-pressed")).toBe("true");

      // Pin code excerpt inside inspector
      const pinCodeBtn = env.container.querySelector('[data-inspector-pin-code="web/src/app.tsx"]') as HTMLButtonElement;
      expect(pinCodeBtn).not.toBeNull();
      await React.act(async () => { pinCodeBtn.click(); });
      expect(env.container.querySelector('[data-c4-pinned-code="web/src/app.tsx"]')).not.toBeNull();

      // First Esc closes inspector before closing graph overlay
      await React.act(async () => {
        env.dom.window.dispatchEvent(new env.dom.window.KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
      });
      expect(closeCount).toBe(0);
      expect(env.container.querySelector('[data-graph-node-inspector="true"]')).toBeNull();

      // Re-open inspector and click "Open sheet" -> calls onSelectNode and closes overlay
      await React.act(async () => { uiNodeBtn.click(); });
      const openSheetBtn = env.container.querySelector('[data-inspector-open-sheet="true"]') as HTMLButtonElement;
      await React.act(async () => { openSheetBtn.click(); });
      expect(openedNodes).toEqual(["c4:ui"]);
      expect(closeCount).toBe(1);
    } finally {
      if (root) await React.act(async () => { root!.unmount(); });
      env.cleanup();
    }
  });

  it("omits manual Work/Architecture lens toggle from GraphOverlay header while keeping mode tabs, Kind Lens, and Working Set", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const graph = buildRealityGraph({ entities: [], docs: buildArchOnlyDocs() });
    const env = createDomEnv();
    let root: ReturnType<typeof createRoot> | null = null;

    try {
      root = createRoot(env.container);
      await React.act(async () => {
        root!.render(
          <GraphOverlay
            open
            embedded
            graph={graph}
            sheets={[]}
            focusedSheetId=""
            lens="work"
            onLensChange={() => {}}
            onClose={() => {}}
            onSelectNode={() => {}}
          />,
        );
      });

      expect(env.container.querySelector('[role="group"][aria-label="Перспектива графа"]')).toBeNull();
      expect(env.container.querySelector('[role="group"][aria-label="Graph lens"]')).toBeNull();
      const headerButtons = Array.from(env.container.querySelectorAll("header button")).map((b) => b.textContent?.trim());
      expect(headerButtons).not.toContain("Работа");
      expect(headerButtons).not.toContain("Архитектура");
      expect(headerButtons).toContain("Горизонт");
      expect(headerButtons).toContain("Слои");
      expect(headerButtons).toContain("HTTP");
      expect(env.container.querySelector('[data-working-set-toggle="true"]')).not.toBeNull();
      expect(env.container.querySelector('[data-kind-lens-trigger="true"]')).not.toBeNull();
    } finally {
      if (root) await React.act(async () => { root!.unmount(); });
      env.cleanup();
    }
  });
});
