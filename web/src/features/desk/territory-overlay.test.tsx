import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import type { KnowledgeSpecDocument } from "@/api/generated/model";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { DeskOverlayStage, type DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import {
  nextTerritoryLens,
  resolveOverlayModeFromTerritory,
  resolveTerritoryStateFromMode,
  TERRITORY_LENSES,
  territoryModeKey,
  TerritoryOverlay,
  type TerritoryOverlayMode,
} from "@/features/desk/territory-overlay";
import { getLocale, setLocale } from "@/lib/i18n";
import { buildRealityGraph } from "@/lib/reality-graph";
import type { StreamEntity } from "@/lib/stream-items";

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

const SAMPLE_DOCS: KnowledgeDoc[] = [
  {
    id: "c4-doc",
    category: "c4",
    code: "C4",
    title: "Architecture",
    status: "live",
    updated: "2026-12-26",
    summary: "C4 component architecture",
    c4Nodes: [
      {
        id: "ui-desk",
        label: "Desk UI",
        tech: "React",
        layer: "client",
        container: "web",
        codePaths: ["web/src/features/desk/territory-overlay.tsx"],
        capabilities: ["desk-workbench"],
      },
      {
        id: "api-server",
        label: "Desk API",
        tech: "Go",
        layer: "core",
        container: "server",
        codePaths: ["internal/desk/server.go"],
        capabilities: [],
      },
    ],
    relations: [{ from: "ui-desk", to: "api-server", label: "HTTP" }],
  },
  {
    id: "adr-0015",
    category: "adr",
    code: "ADR-0015",
    title: "Entry-agnostic Sliding Desk",
    status: "accepted",
    updated: "2026-12-26",
    summary: "Governs Desk UI",
    filePath: "docs/adr/ADR-0015.md",
    affectsC4: ["ui-desk"],
    capabilities: ["desk-workbench"],
  },
  {
    id: "spec-desk",
    category: "spec",
    code: "openspec/specs/desk-workbench/spec.md",
    title: "desk-workbench",
    status: "live",
    updated: "2026-12-26",
    summary: "Sliding Desk workbench spec",
  },
];

const SAMPLE_SPECS: KnowledgeSpecDocument[] = [
  {
    name: "desk-workbench",
    path: "openspec/specs/desk-workbench/spec.md",
    body: "# desk-workbench",
    requirements: [],
    invariants: [
      {
        id: "INV-007",
        title: "Nine-locale i18n parity and WCAG AA+ OKLCH themes",
        spec: "desk-workbench",
        line: 283,
        has_property: true,
        properties: ["All 9 locales maintain key parity without hardcoded colors."],
        tests: ["web/test/i18n.test.ts"],
      },
    ],
  },
];

const SAMPLE_ENTITIES: StreamEntity[] = [
  {
    id: "VRN-1232",
    code: "VRN-1232",
    number: 1232,
    title: "Unified Territory overlay",
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    isPending: false,
    state: "in_progress",
    unread: false,
    time: "now",
    author: "agent",
    summary: "Merge Knowledge and Graph overlays",
    branch: "coord/vrn-1232-r1",
    parentTaskId: null,
    paths: ["web/src/features/desk/territory-overlay.tsx"],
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
  },
];

function dispatchKey(win: JSDOM["window"], key: string, target?: EventTarget) {
  const code = key.length === 1 && /[a-z]/i.test(key) ? `Key${key.toUpperCase()}` : key;
  (target ?? win.document.body).dispatchEvent(
    new win.KeyboardEvent("keydown", { key, code, bubbles: true, cancelable: true }),
  );
}

describe("TerritoryOverlay pure state helpers", () => {
  it("maps DeskOverlayMode to TerritoryViewState and back consistently", () => {
    expect(TERRITORY_LENSES).toEqual(["work", "architecture", "waves", "contracts"]);
    expect(territoryModeKey({ kind: "graph" })).toBe("graph");
    expect(territoryModeKey({ kind: "knowledge", tab: "rag" })).toBe("knowledge:rag");

    expect(resolveTerritoryStateFromMode({ kind: "graph" })).toEqual({
      lens: "work",
      archView: "layers",
      contractsView: "http",
    });
    expect(resolveTerritoryStateFromMode({ kind: "knowledge", tab: "catalog" })).toEqual({
      lens: "architecture",
      archView: "catalog",
      contractsView: "http",
    });
    expect(resolveTerritoryStateFromMode({ kind: "knowledge", tab: "search" })).toEqual({
      lens: "architecture",
      archView: "catalog",
      contractsView: "http",
    });
    expect(resolveTerritoryStateFromMode({ kind: "knowledge", tab: "rag" })).toEqual({
      lens: "contracts",
      archView: "catalog",
      contractsView: "rag",
    });
    expect(resolveTerritoryStateFromMode({ kind: "knowledge", tab: "zones" })).toEqual({
      lens: "contracts",
      archView: "catalog",
      contractsView: "zones",
    });

    expect(resolveOverlayModeFromTerritory({ lens: "work", archView: "layers", contractsView: "http" })).toEqual({
      kind: "graph",
    });
    expect(resolveOverlayModeFromTerritory({ lens: "architecture", archView: "layers", contractsView: "http" })).toEqual({
      kind: "graph",
    });
    expect(resolveOverlayModeFromTerritory({ lens: "architecture", archView: "catalog", contractsView: "http" })).toEqual({
      kind: "knowledge",
      tab: "catalog",
    });
    expect(resolveOverlayModeFromTerritory({ lens: "waves", archView: "catalog", contractsView: "http" })).toEqual({
      kind: "graph",
    });
    expect(resolveOverlayModeFromTerritory({ lens: "contracts", archView: "layers", contractsView: "http" })).toEqual({
      kind: "graph",
    });
    expect(resolveOverlayModeFromTerritory({ lens: "contracts", archView: "layers", contractsView: "rag" })).toEqual({
      kind: "knowledge",
      tab: "rag",
    });
    expect(resolveOverlayModeFromTerritory({ lens: "contracts", archView: "layers", contractsView: "zones" })).toEqual({
      kind: "knowledge",
      tab: "zones",
    });

    expect(nextTerritoryLens("work")).toBe("architecture");
    expect(nextTerritoryLens("architecture")).toBe("waves");
    expect(nextTerritoryLens("waves")).toBe("contracts");
    expect(nextTerritoryLens("contracts")).toBe("work");
  });
});

describe("TerritoryOverlay unified lenses, sub-views, hotkeys, and DeskOverlayStage sync", () => {
  it("switches across all 4 lenses and sub-views with a single header and mode sync", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const graph = buildRealityGraph({ entities: SAMPLE_ENTITIES, docs: SAMPLE_DOCS });
    const env = createDomEnv();
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const switchedModes: TerritoryOverlayMode[] = [];
    let root: ReturnType<typeof createRoot> | null = null;

    try {
      root = createRoot(env.container);
      await React.act(async () => {
        root!.render(
          <QueryClientProvider client={qc}>
            <TerritoryOverlay
              open
              embedded
              mode={{ kind: "graph" }}
              graph={graph}
              sheets={[{ id: "stream:root", kind: "stream" }]}
              focusedSheetId="stream:root"
              entities={SAMPLE_ENTITIES}
              docs={SAMPLE_DOCS}
              specs={SAMPLE_SPECS}
              isLive={false}
              onClose={() => {}}
              onSwitchMode={(next) => { switchedModes.push(next); }}
              onSelectNode={() => {}}
              onOpenEntity={() => {}}
              onOpenDoc={() => {}}
            />
          </QueryClientProvider>,
        );
      });

      const dialog = env.container.querySelector('[data-territory-overlay="true"]')!;
      expect(dialog).not.toBeNull();
      expect(dialog.getAttribute("data-territory-active-lens")).toBe("work");
      expect(dialog.getAttribute("data-territory-active-subview")).toBe("horizon");
      expect(env.container.querySelectorAll("header").length).toBe(1);
      expect(env.container.querySelector('[data-territory-subbar]')).toBeNull();
      expect(env.container.querySelector('[data-graph-canvas="true"]')).not.toBeNull();

      const lensLabels = Array.from(env.container.querySelectorAll("[data-territory-lens]")).map((el) =>
        el.textContent?.trim(),
      );
      expect(lensLabels).toEqual([
        "Рабочий срез",
        "Архитектура / Каталог / INV",
        "Волны",
        "Контракты и Знания",
      ]);

      // Lens 2: Architecture -> Layers then Catalog + INV
      await React.act(async () => {
        (env.container.querySelector('[data-territory-lens="architecture"]') as HTMLButtonElement).click();
      });
      expect(dialog.getAttribute("data-territory-active-lens")).toBe("architecture");
      expect(dialog.getAttribute("data-territory-active-subview")).toBe("layers");
      expect(env.container.querySelector('[data-territory-subbar="architecture"]')).not.toBeNull();
      expect(env.container.querySelector('[data-graph-canvas="true"]')).not.toBeNull();

      await React.act(async () => {
        (env.container.querySelector('[data-territory-subview="catalog"]') as HTMLButtonElement).click();
      });
      expect(dialog.getAttribute("data-territory-active-subview")).toBe("catalog");
      expect(env.container.querySelectorAll("header").length).toBe(1);
      expect(env.container.querySelector('[data-knowledge-invariants="true"]')).not.toBeNull();
      expect(env.container.textContent).toContain("INV-007");
      expect(switchedModes.at(-1)).toEqual({ kind: "knowledge", tab: "catalog" });

      // Lens 3: Waves (preserves architecture sub-view when returning later)
      await React.act(async () => {
        (env.container.querySelector('[data-territory-lens="waves"]') as HTMLButtonElement).click();
      });
      expect(dialog.getAttribute("data-territory-active-lens")).toBe("waves");
      expect(dialog.getAttribute("data-territory-active-subview")).toBe("waves");
      expect(env.container.querySelector('[data-territory-subbar]')).toBeNull();

      await React.act(async () => {
        (env.container.querySelector('[data-territory-lens="architecture"]') as HTMLButtonElement).click();
      });
      expect(dialog.getAttribute("data-territory-active-subview")).toBe("catalog");

      // Lens 4: Contracts & Knowledge -> HTTP, RAG, Zones
      await React.act(async () => {
        (env.container.querySelector('[data-territory-lens="contracts"]') as HTMLButtonElement).click();
      });
      expect(dialog.getAttribute("data-territory-active-lens")).toBe("contracts");
      expect(dialog.getAttribute("data-territory-active-subview")).toBe("http");
      expect(env.container.querySelector('[data-territory-subbar="contracts"]')).not.toBeNull();
      expect(env.container.querySelector('[data-territory-http-panel="true"]')).not.toBeNull();

      await React.act(async () => {
        (env.container.querySelector('[data-territory-subview="rag"]') as HTMLButtonElement).click();
      });
      expect(dialog.getAttribute("data-territory-active-subview")).toBe("rag");
      expect(env.container.querySelector('[data-knowledge-index-panel="true"]')).not.toBeNull();
      expect(switchedModes.at(-1)).toEqual({ kind: "knowledge", tab: "rag" });

      await React.act(async () => {
        (env.container.querySelector('[data-territory-subview="zones"]') as HTMLButtonElement).click();
      });
      expect(dialog.getAttribute("data-territory-active-subview")).toBe("zones");
      expect(switchedModes.at(-1)).toEqual({ kind: "knowledge", tab: "zones" });
    } finally {
      if (root) await React.act(async () => { root!.unmount(); });
      qc.clear();
      env.cleanup();
    }
  });

  it("handles V lens cycling, B/G hotkeys, tablist arrow navigation, and staged Escape", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const graph = buildRealityGraph({ entities: [], docs: SAMPLE_DOCS });
    const env = createDomEnv();
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    let closeCount = 0;
    let root: ReturnType<typeof createRoot> | null = null;

    try {
      root = createRoot(env.container);
      await React.act(async () => {
        root!.render(
          <QueryClientProvider client={qc}>
            <TerritoryOverlay
              open
              mode={{ kind: "graph" }}
              graph={graph}
              sheets={[]}
              focusedSheetId=""
              entities={[]}
              docs={SAMPLE_DOCS}
              specs={SAMPLE_SPECS}
              isLive={false}
              onClose={() => { closeCount += 1; }}
              onSelectNode={() => {}}
              onOpenEntity={() => {}}
              onOpenDoc={() => {}}
            />
          </QueryClientProvider>,
        );
      });

      const dialog = env.container.querySelector('[data-territory-overlay="true"]')!;
      expect(dialog.getAttribute("data-territory-active-lens")).toBe("work");

      // V cycles all 4 lenses without interference from GraphOverlay's disabled V handler
      await React.act(async () => { dispatchKey(env.dom.window, "v"); });
      expect(dialog.getAttribute("data-territory-active-lens")).toBe("architecture");
      await React.act(async () => { dispatchKey(env.dom.window, "v"); });
      expect(dialog.getAttribute("data-territory-active-lens")).toBe("waves");
      expect(env.container.querySelector('[data-graph-waves-empty="true"]')).not.toBeNull();
      await React.act(async () => { dispatchKey(env.dom.window, "v"); });
      expect(dialog.getAttribute("data-territory-active-lens")).toBe("contracts");
      await React.act(async () => { dispatchKey(env.dom.window, "v"); });
      expect(dialog.getAttribute("data-territory-active-lens")).toBe("work");

      // ArrowRight / End / Home keyboard navigation on tablist
      const tablist = env.container.querySelector('[data-territory-lens-tabs="true"]') as HTMLElement;
      await React.act(async () => { dispatchKey(env.dom.window, "ArrowRight", tablist); });
      expect(dialog.getAttribute("data-territory-active-lens")).toBe("architecture");
      await React.act(async () => { dispatchKey(env.dom.window, "End", tablist); });
      expect(dialog.getAttribute("data-territory-active-lens")).toBe("contracts");
      await React.act(async () => { dispatchKey(env.dom.window, "Home", tablist); });
      expect(dialog.getAttribute("data-territory-active-lens")).toBe("work");

      // B switches to architecture/catalog, and pressing B again closes standalone overlay
      await React.act(async () => { dispatchKey(env.dom.window, "b"); });
      expect(dialog.getAttribute("data-territory-active-lens")).toBe("architecture");
      expect(dialog.getAttribute("data-territory-active-subview")).toBe("catalog");
      expect(closeCount).toBe(0);

      // Typing V inside search input does not switch lenses
      const searchInput = env.container.querySelector("[data-knowledge-catalog-search]") as HTMLInputElement;
      searchInput.focus();
      await React.act(async () => { dispatchKey(env.dom.window, "v", searchInput); });
      expect(dialog.getAttribute("data-territory-active-lens")).toBe("architecture");
      searchInput.blur();

      // G returns to work lens without closing
      await React.act(async () => { dispatchKey(env.dom.window, "g"); });
      expect(dialog.getAttribute("data-territory-active-lens")).toBe("work");
      expect(closeCount).toBe(0);

      // Staged Escape in graph lens: first closes node inspector, second closes overlay
      const uiNodeBtn = env.container.querySelector('[data-graph-node="c4:ui-desk"]') as HTMLButtonElement;
      await React.act(async () => { uiNodeBtn.click(); });
      expect(env.container.querySelector('[data-graph-node-inspector="true"]')).not.toBeNull();

      await React.act(async () => { dispatchKey(env.dom.window, "Escape"); });
      expect(closeCount).toBe(0);
      expect(env.container.querySelector('[data-graph-node-inspector="true"]')).toBeNull();

      // Switch to catalog via B, then second B closes standalone overlay
      await React.act(async () => { dispatchKey(env.dom.window, "b"); });
      await React.act(async () => { dispatchKey(env.dom.window, "b"); });
      expect(closeCount).toBe(1);

      // Escape in non-graph lens (architecture/catalog) closes standalone overlay
      await React.act(async () => { dispatchKey(env.dom.window, "Escape"); });
      expect(closeCount).toBe(2);
    } finally {
      if (root) await React.act(async () => { root!.unmount(); });
      qc.clear();
      env.cleanup();
    }
  });

  it("keeps a single mounted TerritoryOverlay inside DeskOverlayStage across B/G switches and ADR spotlight jumps", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const graph = buildRealityGraph({ entities: [], docs: SAMPLE_DOCS });
    const env = createDomEnv();
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const openedDocs: string[] = [];
    let closeCount = 0;
    let setStageMode: ((next: DeskOverlayMode) => void) | null = null;
    let root: ReturnType<typeof createRoot> | null = null;

    function StageHarness() {
      const [mode, setMode] = React.useState<DeskOverlayMode>({ kind: "graph" });
      setStageMode = setMode;
      return (
        <QueryClientProvider client={qc}>
          <DeskOverlayStage
            mode={mode}
            onClose={() => { closeCount += 1; }}
            onSwitchMode={setMode}
            sheets={[{ id: "stream:root", kind: "stream" }]}
            focusedSheetId="stream:root"
            entities={[]}
            docs={SAMPLE_DOCS}
            isLive={false}
            isInboxZero={true}
            realityGraph={graph}
            onFocusSheet={() => {}}
            onCloseSheet={() => {}}
            onReorderSheet={() => {}}
            onSelectGraphNode={() => {}}
            onOpenEntityFromOverlay={() => {}}
            onOpenDocFromOverlay={(q) => { openedDocs.push(q); }}
            onSwitchToThreads={() => {}}
            onRefresh={() => {}}
          />
        </QueryClientProvider>
      );
    }

    try {
      root = createRoot(env.container);
      await React.act(async () => { root!.render(<StageHarness />); });
      await React.act(async () => { await new Promise((r) => setTimeout(r, 30)); });

      const initialDialog = env.container.querySelector('[data-territory-overlay="true"]');
      expect(initialDialog).not.toBeNull();
      expect(initialDialog!.getAttribute("data-territory-active-lens")).toBe("work");

      // ADR Coverage spotlight in work lens jumps to architecture/layers
      const adrBtn = env.container.querySelector('[data-graph-adr-coverage="true"]') as HTMLButtonElement;
      await React.act(async () => { adrBtn.click(); });
      expect(initialDialog!.getAttribute("data-territory-active-lens")).toBe("architecture");
      expect(initialDialog!.getAttribute("data-territory-active-subview")).toBe("layers");
      expect(env.container.querySelector('[data-graph-adr-spotlight="true"]')).not.toBeNull();

      // External B switch (mode -> knowledge:catalog) keeps the exact same dialog DOM node mounted
      await React.act(async () => { setStageMode?.({ kind: "knowledge", tab: "catalog" }); });
      expect(env.container.querySelector('[data-territory-overlay="true"]')).toBe(initialDialog);
      expect(initialDialog!.getAttribute("data-territory-active-lens")).toBe("architecture");
      expect(initialDialog!.getAttribute("data-territory-active-subview")).toBe("catalog");

      // External G switch (mode -> graph) returns to work lens on the same mounted overlay
      await React.act(async () => { setStageMode?.({ kind: "graph" }); });
      expect(env.container.querySelector('[data-territory-overlay="true"]')).toBe(initialDialog);
      expect(initialDialog!.getAttribute("data-territory-active-lens")).toBe("work");

      // Clicking sub-views and overlay surface does not close; clicking backdrop closes
      await React.act(async () => {
        initialDialog!.dispatchEvent(new env.dom.window.MouseEvent("click", { bubbles: true }));
      });
      expect(closeCount).toBe(0);

      const backdrop = env.container.querySelector('[data-desk-overlay="graph"]') as HTMLElement;
      await React.act(async () => {
        backdrop.dispatchEvent(new env.dom.window.MouseEvent("click", { bubbles: true }));
      });
      expect(closeCount).toBe(1);
      expect(openedDocs).toEqual([]);
    } finally {
      if (root) await React.act(async () => { root!.unmount(); });
      qc.clear();
      env.cleanup();
    }
  });

  it("renders localized Territory copy without Russian fallback in non-RU locales", () => {
    const graph = buildRealityGraph({ entities: [], docs: SAMPLE_DOCS });
    const qc = new QueryClient();
    setLocale("ja", { persist: false, notifyBridge: false });
    const html = renderToStaticMarkup(
      <QueryClientProvider client={qc}>
        <TerritoryOverlay
          open
          embedded
          mode={{ kind: "graph" }}
          graph={graph}
          sheets={[]}
          focusedSheetId=""
          entities={[]}
          docs={SAMPLE_DOCS}
          isLive={false}
          onClose={() => {}}
          onSelectNode={() => {}}
          onOpenEntity={() => {}}
          onOpenDoc={() => {}}
        />
      </QueryClientProvider>,
    );
    expect(html).toContain("テリトリー");
    expect(html).toContain("作業スライス");
    expect(html).toContain("契約とナレッジ");
    expect(html).not.toContain("Рабочий срез");
  });
});
