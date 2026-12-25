import { afterEach, describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot, type Root } from "react-dom/client";
import {
  FLOW_SETTLE_DELTA_PX,
  createFlowFrameScheduler,
  isFlowSceneGeometryStable,
} from "@/features/desk/flow/flow-frame-scheduler";
import type { ComputedWire, FlowScene } from "@/features/desk/flow/flow-types";
import { useDeskFlowUpdates } from "@/features/desk/flow/use-desk-flow-updates";
import type { DeskFlowDom } from "@/features/desk/flow/use-desk-flow-dom";
import { ScrollFade, useScrollFadeCallback } from "@/lib/use-scroll-fade";

function createTestDomEnv() {
  const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>");
  const { window } = dom;
  const saved = new Map<string, PropertyDescriptor | undefined>();
  const setGlobal = (name: string, value: unknown) => {
    if (!saved.has(name)) {
      saved.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    }
    Object.defineProperty(globalThis, name, {
      configurable: true,
      writable: true,
      value,
    });
  };

  let rafSeq = 0;
  const frames = new Map<number, FrameRequestCallback>();
  let resizeCreated = 0;
  let resizeDisconnected = 0;
  let mutationCreated = 0;
  let mutationDisconnected = 0;

  class MockResizeObserver {
    constructor(readonly cb: ResizeObserverCallback) {
      resizeCreated += 1;
    }
    observe() {}
    unobserve() {}
    disconnect() {
      resizeDisconnected += 1;
    }
  }

  class MockMutationObserver {
    constructor(readonly cb: MutationCallback) {
      mutationCreated += 1;
    }
    observe() {}
    disconnect() {
      mutationDisconnected += 1;
    }
    takeRecords() {
      return [];
    }
  }

  const requestAnimationFrame = (cb: FrameRequestCallback) => {
    const id = ++rafSeq;
    frames.set(id, cb);
    return id;
  };
  const cancelAnimationFrame = (id: number) => {
    frames.delete(id);
  };

  Object.defineProperty(window, "requestAnimationFrame", {
    configurable: true,
    writable: true,
    value: requestAnimationFrame,
  });
  Object.defineProperty(window, "cancelAnimationFrame", {
    configurable: true,
    writable: true,
    value: cancelAnimationFrame,
  });

  setGlobal("window", window);
  setGlobal("document", window.document);
  setGlobal("HTMLElement", window.HTMLElement);
  setGlobal("Element", window.Element);
  setGlobal("Node", window.Node);
  setGlobal("Event", window.Event);
  setGlobal("navigator", window.navigator);
  setGlobal("ResizeObserver", MockResizeObserver);
  setGlobal("MutationObserver", MockMutationObserver);
  setGlobal("requestAnimationFrame", requestAnimationFrame);
  setGlobal("cancelAnimationFrame", cancelAnimationFrame);
  setGlobal("IS_REACT_ACT_ENVIRONMENT", true);

  const container = window.document.getElementById("root") as HTMLDivElement;
  const root: Root = createRoot(container);

  return {
    window,
    document: window.document,
    container,
    root,
    frames,
    flushFrames(now = 16) {
      const batch = [...frames.values()];
      frames.clear();
      for (const fn of batch) fn(now);
    },
    counts() {
      return {
        resizeCreated,
        resizeDisconnected,
        mutationCreated,
        mutationDisconnected,
      };
    },
    async cleanup() {
      await React.act(async () => {
        root.unmount();
      });
      for (const [name, desc] of saved.entries()) {
        if (desc) Object.defineProperty(globalThis, name, desc);
        else Reflect.deleteProperty(globalThis, name);
      }
      dom.window.close();
    },
  };
}

function setScrollMetrics(
  el: HTMLElement,
  metrics: Partial<{
    clientHeight: number;
    scrollHeight: number;
    scrollTop: number;
    clientWidth: number;
    scrollWidth: number;
    scrollLeft: number;
  }>,
) {
  for (const [key, val] of Object.entries(metrics)) {
    Object.defineProperty(el, key, {
      configurable: true,
      writable: true,
      value: val,
    });
  }
}

let activeEnv: ReturnType<typeof createTestDomEnv> | null = null;

afterEach(async () => {
  if (activeEnv) {
    await activeEnv.cleanup();
    activeEnv = null;
  }
});

describe("useScrollFadeCallback zero-re-render binding", () => {
  it("mounts in a single render (no useState double-render) and binds observers once", async () => {
    const env = (activeEnv = createTestDomEnv());
    let renderCount = 0;
    const externalRef: React.MutableRefObject<HTMLDivElement | null> = {
      current: null,
    };

    function Harness() {
      renderCount += 1;
      const ref = useScrollFadeCallback<HTMLDivElement>(
        "y",
        { fadeSize: 28 },
        externalRef,
      );
      return React.createElement("div", { ref, "data-scroll-host": "true" });
    }

    await React.act(async () => {
      env.root.render(React.createElement(Harness));
    });

    expect(renderCount).toBe(1);
    expect(externalRef.current).not.toBeNull();
    expect(externalRef.current?.getAttribute("data-scroll-fade")).toBe("y");
    expect(env.counts()).toEqual({
      resizeCreated: 1,
      resizeDisconnected: 0,
      mutationCreated: 1,
      mutationDisconnected: 0,
    });

    const node = externalRef.current as HTMLDivElement;
    setScrollMetrics(node, { clientHeight: 200, scrollHeight: 600, scrollTop: 0 });
    env.flushFrames();
    expect(node.getAttribute("data-fade-start")).toBe("false");
    expect(node.getAttribute("data-fade-end")).toBe("true");
    expect(node.style.getPropertyValue("--scroll-fade-size")).toBe("28px");

    await React.act(async () => {
      env.root.unmount();
    });

    expect(externalRef.current).toBeNull();
    expect(env.counts().resizeDisconnected).toBe(1);
    expect(env.counts().mutationDisconnected).toBe(1);
  });

  it("renders ScrollFade once on mount without extra state commit", async () => {
    const env = (activeEnv = createTestDomEnv());
    let commits = 0;

    await React.act(async () => {
      env.root.render(
        React.createElement(
          React.Profiler,
          {
            id: "scroll-fade",
            onRender: () => {
              commits += 1;
            },
          },
          React.createElement(ScrollFade, { axis: "y", fadeSize: 24 }, "hello"),
        ),
      );
    });

    expect(commits).toBe(1);
    const el = env.container.firstElementChild as HTMLElement | null;
    expect(el?.getAttribute("data-scroll-fade")).toBe("y");
  });

  it("re-binds cleanly when keyed DOM node swaps or options change without extra renders", async () => {
    const env = (activeEnv = createTestDomEnv());
    let renderCount = 0;
    const externalRef: React.MutableRefObject<HTMLDivElement | null> = {
      current: null,
    };

    function SwapHarness({
      nodeKey,
      axis = "y",
      disabled = false,
    }: {
      nodeKey: string;
      axis?: "x" | "y";
      disabled?: boolean;
    }) {
      renderCount += 1;
      const ref = useScrollFadeCallback<HTMLDivElement>(
        axis,
        { fadeSize: 20, disabled },
        externalRef,
      );
      return React.createElement("div", {
        key: nodeKey,
        ref,
        "data-node-key": nodeKey,
      });
    }

    await React.act(async () => {
      env.root.render(React.createElement(SwapHarness, { nodeKey: "a" }));
    });
    const firstNode = externalRef.current;
    expect(renderCount).toBe(1);
    expect(env.counts().resizeCreated).toBe(1);
    expect(env.counts().resizeDisconnected).toBe(0);

    // Swap keyed DOM node: old observers disconnect, new ones bind, still 1 render per update.
    await React.act(async () => {
      env.root.render(React.createElement(SwapHarness, { nodeKey: "b" }));
    });
    const secondNode = externalRef.current;
    expect(renderCount).toBe(2);
    expect(secondNode).not.toBe(firstNode);
    expect(secondNode?.getAttribute("data-scroll-fade")).toBe("y");
    expect(env.counts().resizeCreated).toBe(2);
    expect(env.counts().resizeDisconnected).toBe(1);
    expect(env.counts().mutationDisconnected).toBe(1);

    // Toggle disabled -> clears fade attributes & disconnects observers.
    await React.act(async () => {
      env.root.render(
        React.createElement(SwapHarness, { nodeKey: "b", disabled: true }),
      );
    });
    expect(renderCount).toBe(3);
    expect(secondNode?.getAttribute("data-fade-start")).toBe("false");
    expect(secondNode?.getAttribute("data-fade-end")).toBe("false");
    expect(env.counts().resizeDisconnected).toBe(2);

    // Re-enable with horizontal axis -> re-binds for axis="x".
    await React.act(async () => {
      env.root.render(
        React.createElement(SwapHarness, {
          nodeKey: "b",
          axis: "x",
          disabled: false,
        }),
      );
    });
    expect(renderCount).toBe(4);
    expect(secondNode?.getAttribute("data-scroll-fade")).toBe("x");
    setScrollMetrics(secondNode as HTMLDivElement, {
      clientWidth: 160,
      scrollWidth: 400,
      scrollLeft: 40,
    });
    env.flushFrames();
    expect(secondNode?.getAttribute("data-fade-start")).toBe("true");
    expect(secondNode?.getAttribute("data-fade-end")).toBe("true");
  });
});

function makeWire(x1: number, x2: number, state: ComputedWire["state"] = "idle"): ComputedWire {
  return {
    id: "w1",
    domKey: "w1::gutter",
    kind: "sheet-sibling",
    tone: "neutral",
    state,
    dashed: false,
    isArch: false,
    spanCount: 1,
    geomOpacity: 1,
    staggerIndex: 0,
    srcPortId: "p1",
    tgtPortId: "p2",
    d: `M ${x1} 40 C ${x1 + 20} 40, ${x2 - 20} 40, ${x2} 40`,
    x1,
    y1: 40,
    x2,
    y2: 40,
    sourceSheetIdx: 0,
    targetSheetIdx: 1,
  };
}

function makeScene(x1: number, x2 = 300, state: ComputedWire["state"] = "idle"): FlowScene {
  return {
    width: 1000,
    height: 600,
    maskRects: [{ x: x1 - 100, y: 16, width: 100, height: 400, rx: 15 }],
    wires: [makeWire(x1, x2, state)],
    ports: [
      { id: "p1", x: x1, y: 40, tone: "neutral", state, isGhost: false, geomOpacity: 1 },
      { id: "p2", x: x2, y: 40, tone: "neutral", state, isGhost: false, geomOpacity: 1 },
    ],
    fingerprint: `scene:${x1.toFixed(2)}:${x2.toFixed(2)}:${state}`,
  };
}

describe("DeskFlowLines settle early-exit & document.hidden pause", () => {
  it("classifies geometry stability using the 0.5px delta threshold", () => {
    const base = makeScene(200);
    expect(FLOW_SETTLE_DELTA_PX).toBe(0.5);
    expect(isFlowSceneGeometryStable(base, makeScene(200.49))).toBe(true);
    expect(isFlowSceneGeometryStable(base, makeScene(200.5))).toBe(false);
    expect(isFlowSceneGeometryStable(base, makeScene(200, 300, "illuminated"))).toBe(false);
  });

  it("stops a 720ms settle loop early after 2 consecutive frames with delta < 0.5px", () => {
    let now = 0;
    let nextId = 0;
    const frames = new Map<number, FrameRequestCallback>();
    let current = makeScene(100);
    let appliedCount = 0;

    const scheduler = createFlowFrameScheduler({
      clock: {
        now: () => now,
        request: (cb) => {
          frames.set(++nextId, cb);
          return nextId;
        },
        cancel: (id) => {
          frames.delete(id);
        },
      },
      readScene: () => current,
      applyScene: () => {
        appliedCount += 1;
      },
      lastSettleStartRef: { current: 0 },
      isHidden: () => false,
    });

    const step = (time: number, nextX: number) => {
      expect(frames.size).toBe(1);
      const [id, cb] = [...frames][0];
      frames.delete(id);
      current = makeScene(nextX);
      now = time;
      cb(time);
    };

    scheduler.scheduleSettle(720);
    // Moving frames during transition (0..176ms):
    step(40, 140);
    step(80, 175);
    step(120, 195);
    step(160, 200); // anchor becomes 200 (delta = 5 >= 0.5)
    // Slow drift that exceeds 0.5px from anchor resets stability:
    step(176, 200.3); // stableFrames = 1 (delta from 200 is 0.3 < 0.5)
    step(192, 200.6); // delta from anchor 200 is 0.6 >= 0.5 -> resets, anchor = 200.6
    expect(frames.size).toBe(1);
    // Now settles with < 0.5px jitter for 2 consecutive frames:
    step(208, 200.8); // stableFrames = 1 (delta from 200.6 is 0.2 < 0.5)
    expect(frames.size).toBe(1);
    step(224, 200.5); // stableFrames = 2 (delta from 200.6 is 0.1 < 0.5) -> early exit!
    expect(frames.size).toBe(0);
    expect(appliedCount).toBe(8);
  });

  it("pauses rAF scheduling while hidden and resumes when visible again", () => {
    let now = 0;
    let nextId = 0;
    let hidden = false;
    const frames = new Map<number, FrameRequestCallback>();
    let appliedCount = 0;
    const current = makeScene(200);

    const scheduler = createFlowFrameScheduler({
      clock: {
        now: () => now,
        request: (cb) => {
          frames.set(++nextId, cb);
          return nextId;
        },
        cancel: (id) => {
          frames.delete(id);
        },
      },
      readScene: () => current,
      applyScene: () => {
        appliedCount += 1;
      },
      lastSettleStartRef: { current: 0 },
      isHidden: () => hidden,
    });

    scheduler.scheduleSettle(720);
    expect(frames.size).toBe(1);

    // Tab becomes hidden: pending frame cancelled, further schedule calls are deferred.
    hidden = true;
    scheduler.pause();
    expect(frames.size).toBe(0);

    scheduler.scheduleSettle(240);
    scheduler.scheduleSingle();
    scheduler.syncNow();
    expect(frames.size).toBe(0);
    expect(appliedCount).toBe(0);

    // Tab becomes visible again: resumes with a scheduled frame.
    hidden = false;
    now = 100;
    scheduler.resume();
    expect(frames.size).toBe(1);

    const [id, cb] = [...frames][0];
    frames.delete(id);
    now = 116;
    cb(116);
    expect(appliedCount).toBe(1);
  });

  it("pauses and resumes DeskFlowLines on document visibilitychange events", async () => {
    const env = (activeEnv = createTestDomEnv());
    let hidden = false;
    Object.defineProperty(env.document, "hidden", {
      configurable: true,
      get: () => hidden,
    });

    const containerEl = env.document.createElement("div");
    const trackEl = env.document.createElement("div");
    containerEl.getBoundingClientRect = () =>
      ({ left: 0, top: 0, width: 800, height: 500, right: 800, bottom: 500 }) as DOMRect;
    trackEl.getBoundingClientRect = () =>
      ({ left: 0, top: 0, width: 800, height: 500, right: 800, bottom: 500 }) as DOMRect;

    const containerRef = { current: containerEl };
    const trackRef = { current: trackEl };
    const applyCalls: FlowScene[] = [];
    const domStub = {
      reducedMotionRef: { current: false },
      wireHandlesRef: { current: new Map() },
      portHandlesRef: { current: new Map() },
      exitingHandlesRef: { current: new Map() },
      prevWireModesRef: { current: new Map() },
      hasInitialSceneRef: { current: false },
      maskRectNodesRef: { current: [] },
      lastMaskKeyRef: { current: "" },
      lastSizeRef: { current: { w: -1, h: -1 } },
      cleanupGhost: () => {},
      applySceneToDom: (scene: FlowScene) => {
        applyCalls.push(scene);
      },
    } as unknown as DeskFlowDom;

    function FlowHarness() {
      useDeskFlowUpdates(
        {
          containerRef,
          trackRef,
          sheets: [{ id: "stream", kind: "stream" }],
          focusedSheetId: "stream",
          hoveredTargetId: null,
          ghostAnchorSheetId: null,
        },
        domStub,
      );
      return null;
    }

    await React.act(async () => {
      env.root.render(React.createElement(FlowHarness));
    });

    expect(env.frames.size).toBe(1);

    // Hide document -> cancels queued settle rAF immediately.
    hidden = true;
    env.document.dispatchEvent(new env.window.Event("visibilitychange"));
    expect(env.frames.size).toBe(0);

    // Show document -> resumes settle rAF and applies scene on next frame.
    hidden = false;
    env.document.dispatchEvent(new env.window.Event("visibilitychange"));
    expect(env.frames.size).toBe(1);

    env.flushFrames(32);
    expect(applyCalls.length).toBe(1);
  });
});
