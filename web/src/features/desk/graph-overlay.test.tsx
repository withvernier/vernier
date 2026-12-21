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
        { id: "ui", label: "Desk UI", tech: "React", layer: "client", container: "web", capabilities: ["mail"] },
        { id: "api", label: "Desk API", tech: "Go", layer: "core", container: "server", capabilities: [] },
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
});
