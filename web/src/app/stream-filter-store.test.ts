import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { getGetCoordinatorStatusQueryKey } from "@/api/generated/desk";
import {
  getStreamFilterState,
  INITIAL_STREAM_FILTERS,
  resetStreamFilters,
  setStreamLevels,
  setStreamQuery,
  setStreamRisks,
  setStreamScope,
  streamFilterStore,
  useStreamFilterStore,
} from "./stream-filter-store";
import { THEME_PRESETS } from "./theme";
import { useDeferredRealityGraph } from "./use-app-workspace";
import {
  DeskNotificationsBridge,
  deskNotificationsStore,
  useDeskNotifyEnabled,
} from "./use-desk-notifications";
import { DeskSpotlightBridge } from "./use-desk-palette";

afterEach(() => {
  resetStreamFilters();
  deskNotificationsStore.getState().reset();
});

async function withDom<T>(fn: (container: HTMLElement) => Promise<T>): Promise<T> {
  const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", {
    url: "http://localhost/",
  });
  const g = globalThis as Record<string, unknown>;
  const prev = {
    window: g.window,
    document: g.document,
    navigator: g.navigator,
    HTMLElement: g.HTMLElement,
    Node: g.Node,
    IS_REACT_ACT_ENVIRONMENT: g.IS_REACT_ACT_ENVIRONMENT,
  };
  g.window = dom.window;
  g.document = dom.window.document;
  g.navigator = dom.window.navigator;
  g.HTMLElement = dom.window.HTMLElement;
  g.Node = dom.window.Node;
  g.IS_REACT_ACT_ENVIRONMENT = true;
  const container = dom.window.document.getElementById("root") as HTMLElement;
  try {
    return await fn(container);
  } finally {
    g.window = prev.window;
    g.document = prev.document;
    g.navigator = prev.navigator;
    g.HTMLElement = prev.HTMLElement;
    g.Node = prev.Node;
    g.IS_REACT_ACT_ENVIRONMENT = prev.IS_REACT_ACT_ENVIRONMENT;
    dom.window.close();
  }
}

describe("streamFilterStore", () => {
  it("supports direct and functional updaters with no-op deduplication", () => {
    const initial = getStreamFilterState();
    expect({
      scope: initial.scope,
      query: initial.query,
      levels: initial.levels,
      risks: initial.risks,
    }).toEqual(INITIAL_STREAM_FILTERS);

    const queries: string[] = [];
    const scopes: string[] = [];
    const levelCounts: number[] = [];
    const riskCounts: number[] = [];

    const unsubQuery = streamFilterStore.subscribe(
      (s) => s.query,
      (q) => queries.push(q),
    );
    const unsubScope = streamFilterStore.subscribe(
      (s) => s.scope,
      (sc) => scopes.push(sc),
    );
    const unsubLevels = streamFilterStore.subscribe(
      (s) => s.levels,
      (lv) => levelCounts.push(lv.length),
    );
    const unsubRisks = streamFilterStore.subscribe(
      (s) => s.risks,
      (rk) => riskCounts.push(rk.length),
    );

    setStreamQuery("");
    setStreamScope("active");
    setStreamLevels([]);
    setStreamRisks([]);
    expect(queries).toEqual([]);
    expect(scopes).toEqual([]);
    expect(levelCounts).toEqual([]);
    expect(riskCounts).toEqual([]);

    setStreamQuery("vrn");
    setStreamQuery("vrn");
    setStreamQuery((cur) => `${cur}-1219`);
    expect(getStreamFilterState().query).toBe("vrn-1219");
    expect(queries).toEqual(["vrn", "vrn-1219"]);
    expect(scopes).toEqual([]);
    expect(levelCounts).toEqual([]);
    expect(riskCounts).toEqual([]);

    setStreamLevels(["L1", "L2"]);
    setStreamLevels(["L1", "L2"]);
    expect(levelCounts).toEqual([2]);

    setStreamRisks(["high"]);
    setStreamRisks(["high"]);
    expect(riskCounts).toEqual([1]);

    setStreamScope("pending");
    setStreamScope("pending");
    expect(scopes).toEqual(["pending"]);

    resetStreamFilters();
    const afterReset = getStreamFilterState();
    expect({
      scope: afterReset.scope,
      query: afterReset.query,
      levels: afterReset.levels,
      risks: afterReset.risks,
    }).toEqual(INITIAL_STREAM_FILTERS);
    // Reset is a no-op when already at defaults
    resetStreamFilters();
    expect(queries).toEqual(["vrn", "vrn-1219", ""]);
    expect(scopes).toEqual(["pending", "active"]);
    expect(levelCounts).toEqual([2, 0]);
    expect(riskCounts).toEqual([1, 0]);

    unsubQuery();
    unsubScope();
    unsubLevels();
    unsubRisks();
  });

  it("renders SSR initial snapshot via useStreamFilterStore", () => {
    function Probe() {
      const scope = useStreamFilterStore((s) => s.scope);
      const query = useStreamFilterStore((s) => s.query);
      const isPending = useStreamFilterStore((s) => s.scope === "pending");
      return React.createElement(
        "span",
        null,
        `${scope}|${query}|${String(isPending)}`,
      );
    }

    expect(renderToStaticMarkup(React.createElement(Probe))).toBe(
      "<span>active||false</span>",
    );
  });

  it("isolates filter updates from root shell, header, and unrelated overlay subscribers", async () => {
    await withDom(async (container) => {
      let shellRenders = 0;
      let headerRenders = 0;
      let overlayRenders = 0;
      let canvasRenders = 0;

      function HeaderSibling() {
        headerRenders += 1;
        return React.createElement("header", null, "hdr");
      }

      function OverlaySibling() {
        overlayRenders += 1;
        const isPending = useStreamFilterStore((s) => s.scope === "pending");
        return React.createElement("aside", null, String(isPending));
      }

      function CanvasConsumer() {
        canvasRenders += 1;
        const scope = useStreamFilterStore((s) => s.scope);
        const query = useStreamFilterStore((s) => s.query);
        const levels = useStreamFilterStore((s) => s.levels);
        const risks = useStreamFilterStore((s) => s.risks);
        return React.createElement(
          "section",
          null,
          `${scope}:${query}:${levels.join(",")}:${risks.join(",")}`,
        );
      }

      function AppShell() {
        shellRenders += 1;
        return React.createElement(
          "div",
          null,
          React.createElement(HeaderSibling),
          React.createElement(CanvasConsumer),
          React.createElement(OverlaySibling),
        );
      }

      const root = createRoot(container);
      await React.act(async () => {
        root.render(React.createElement(AppShell));
      });
      expect([shellRenders, headerRenders, overlayRenders, canvasRenders]).toEqual([
        1, 1, 1, 1,
      ]);

      // Typing characters in stream search only re-renders CanvasConsumer
      await React.act(async () => {
        setStreamQuery("a");
      });
      await React.act(async () => {
        setStreamQuery("ab");
      });
      await React.act(async () => {
        setStreamLevels(["L1"]);
        setStreamRisks(["high"]);
      });
      expect(shellRenders).toBe(1);
      expect(headerRenders).toBe(1);
      expect(overlayRenders).toBe(1);
      expect(canvasRenders).toBe(4);
      expect(container.textContent).toContain("active:ab:L1:high");

      // Switching active -> all does not wake OverlaySibling (subscribed only to scope === "pending")
      await React.act(async () => {
        setStreamScope("all");
      });
      expect(shellRenders).toBe(1);
      expect(headerRenders).toBe(1);
      expect(overlayRenders).toBe(1);
      expect(canvasRenders).toBe(5);

      // Switching all -> pending wakes OverlaySibling without touching AppShell or HeaderSibling
      await React.act(async () => {
        setStreamScope("pending");
      });
      expect(shellRenders).toBe(1);
      expect(headerRenders).toBe(1);
      expect(overlayRenders).toBe(2);
      expect(canvasRenders).toBe(6);

      await React.act(async () => {
        root.unmount();
      });
    });
  });
});

describe("leaf coordinator bridges and deferred reality graph", () => {
  it("mounts DeskNotificationsBridge and DeskSpotlightBridge as null-rendering leaves isolated from parent", async () => {
    await withDom(async (container) => {
      const qc = new QueryClient({
        defaultOptions: { queries: { retry: false, staleTime: Number.POSITIVE_INFINITY } },
      });
      qc.setQueryData(getGetCoordinatorStatusQueryKey(), {
        mode: "suggest",
        active_count: 0,
      });
      const noop = () => {};
      const entitiesRef = { current: [] };
      const emptyArray: never[] = [];
      let shellRenders = 0;
      let headerNotifyRenders = 0;

      function NotifyBell() {
        headerNotifyRenders += 1;
        const enabled = useDeskNotifyEnabled();
        return React.createElement("button", { type: "button" }, String(enabled));
      }

      function AppShell() {
        shellRenders += 1;
        return React.createElement(
          "div",
          { "data-shell": "true" },
          React.createElement(NotifyBell),
          React.createElement(DeskNotificationsBridge, {
            dataMode: "live",
            displayProject: "vernier",
            activeBranch: "main",
            notificationsReady: false,
            inboxItems: emptyArray,
            entities: emptyArray,
            entitiesRef,
            isNativeMacApp: false,
            nativeNotifyEnabled: false,
            setKitOpen: noop,
            setActiveOverlay: noop,
            openPrimaryEntity: noop,
            openStreamSheet: noop,
          }),
          React.createElement(DeskSpotlightBridge, {
            openFile: noop,
            entities: emptyArray,
            c4Nodes: emptyArray,
            docs: emptyArray,
            dataMode: "live",
            dark: false,
            themePreference: "system",
            activeThemePreset: THEME_PRESETS[0],
            setActiveOverlay: noop,
            setNewTaskOpen: noop,
            setDataMode: noop,
            setThemePreference: noop,
            toggleTheme: noop,
            setKitOpen: noop,
            openStreamSheet: noop,
            openPrimaryEntity: noop,
            stackC4Sheet: noop,
            stackDocSheet: noop,
          }),
        );
      }

      const root = createRoot(container);
      await React.act(async () => {
        root.render(
          React.createElement(
            QueryClientProvider,
            { client: qc },
            React.createElement(AppShell),
          ),
        );
      });

      // Leaf bridges produce no extra DOM elements beyond the bell button
      expect(container.querySelectorAll('[data-shell="true"] > *').length).toBe(1);
      expect(shellRenders).toBe(1);

      // Coordinator status cache updates never bubble into AppShell
      await React.act(async () => {
        qc.setQueryData(getGetCoordinatorStatusQueryKey(), {
          mode: "armed",
          active_count: 2,
        });
      });
      expect(shellRenders).toBe(1);

      // Native notification state updates propagate to NotifyBell without re-rendering AppShell
      const bellBefore = headerNotifyRenders;
      await React.act(async () => {
        deskNotificationsStore.getState().setNativeState(true, true);
      });
      expect(shellRenders).toBe(1);
      expect(headerNotifyRenders).toBe(bellBefore + 1);
      expect(container.querySelector("button")?.textContent).toBe("true");

      await React.act(async () => {
        root.unmount();
      });
    });
  });

  it("builds RealityGraph via useDeferredValue and keeps reference stable for unchanged inputs", async () => {
    await withDom(async (container) => {
      const graphs: Array<ReturnType<typeof useDeferredRealityGraph>> = [];
      const emptyDocs: never[] = [];
      const emptyGraphInputs = { reflexion: null, checklists: {}, claims: [] };

      function GraphProbe({
        entities,
        tick,
      }: {
        entities: Parameters<typeof useDeferredRealityGraph>[0];
        tick: number;
      }) {
        const graph = useDeferredRealityGraph(entities, emptyDocs, emptyGraphInputs);
        graphs.push(graph);
        return React.createElement("span", null, `${tick}:${graph.c4Nodes.length}`);
      }

      const root = createRoot(container);
      const initialEntities: Parameters<typeof useDeferredRealityGraph>[0] = [];
      await React.act(async () => {
        root.render(
          React.createElement(GraphProbe, { entities: initialEntities, tick: 1 }),
        );
      });
      expect(graphs.length).toBeGreaterThanOrEqual(1);
      const firstGraph = graphs[graphs.length - 1];

      // Unrelated re-render with identical inputs reuses the memoized RealityGraph
      await React.act(async () => {
        root.render(
          React.createElement(GraphProbe, { entities: initialEntities, tick: 2 }),
        );
      });
      expect(graphs[graphs.length - 1]).toBe(firstGraph);
      expect(container.textContent).toBe(`2:${firstGraph.c4Nodes.length}`);

      await React.act(async () => {
        root.unmount();
      });
    });
  });
});
