import { describe, expect, it } from "bun:test";
import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { ScrollFade, useScrollFadeCallback } from "@/lib/use-scroll-fade";
import { overrideGlobals } from "./with-window";

const TEST_DIR = dirname(fileURLToPath(import.meta.url));
const SRC_DIR = resolve(TEST_DIR, "../src");

interface FakeScrollNode {
  nodeType: number;
  nodeName: string;
  tagName: string;
  ownerDocument: Record<string, unknown>;
  parentNode: FakeScrollNode | null;
  childNodes: FakeScrollNode[];
  children: FakeScrollNode[];
  readonly firstChild: FakeScrollNode | null;
  readonly lastChild: FakeScrollNode | null;
  readonly nextSibling: FakeScrollNode | null;
  clientHeight: number;
  scrollHeight: number;
  scrollTop: number;
  clientWidth: number;
  scrollWidth: number;
  scrollLeft: number;
  style: {
    getPropertyValue: (name: string) => string;
    setProperty: (name: string, val: string) => void;
  };
  setAttribute: (name: string, val: string) => void;
  removeAttribute: (name: string) => void;
  getAttribute: (name: string) => string | null;
  addEventListener: (type: string, fn: EventListener) => void;
  removeEventListener: (type: string, fn: EventListener) => void;
  dispatchEvent: (event: Event) => boolean;
  listenerCount: (type: string) => number;
  appendChild: (child: FakeScrollNode) => FakeScrollNode;
  insertBefore: (child: FakeScrollNode, before: FakeScrollNode | null) => FakeScrollNode;
  removeChild: (child: FakeScrollNode) => FakeScrollNode;
}

function createFakeDomNode(
  doc: Record<string, unknown>,
  nodeType: number,
  nodeName: string,
): FakeScrollNode {
  const children: FakeScrollNode[] = [];
  const attrs = new Map<string, string>();
  const styleProps = new Map<string, string>();
  const listeners = new Map<string, Set<EventListener>>();

  const node: FakeScrollNode = {
    nodeType,
    nodeName,
    tagName: nodeName,
    ownerDocument: doc,
    parentNode: null,
    childNodes: children,
    get children() {
      return children.filter((c) => c.nodeType === 1);
    },
    clientHeight: 0,
    scrollHeight: 0,
    scrollTop: 0,
    clientWidth: 0,
    scrollWidth: 0,
    scrollLeft: 0,
    style: {
      getPropertyValue: (name: string) => styleProps.get(name) ?? "",
      setProperty: (name: string, val: string) => {
        styleProps.set(name, String(val));
      },
    },
    get firstChild() {
      return children[0] ?? null;
    },
    get lastChild() {
      return children[children.length - 1] ?? null;
    },
    get nextSibling() {
      const siblings = node.parentNode?.childNodes;
      const idx = siblings ? siblings.indexOf(node) : -1;
      return idx >= 0 ? (siblings?.[idx + 1] ?? null) : null;
    },
    appendChild(child: FakeScrollNode) {
      child.parentNode = node;
      children.push(child);
      return child;
    },
    insertBefore(child: FakeScrollNode, before: FakeScrollNode | null) {
      child.parentNode = node;
      const idx = before ? children.indexOf(before) : -1;
      if (idx >= 0) children.splice(idx, 0, child);
      else children.push(child);
      return child;
    },
    removeChild(child: FakeScrollNode) {
      const idx = children.indexOf(child);
      if (idx >= 0) children.splice(idx, 1);
      child.parentNode = null;
      return child;
    },
    setAttribute(name: string, val: string) {
      attrs.set(name, String(val));
    },
    removeAttribute(name: string) {
      attrs.delete(name);
    },
    getAttribute(name: string) {
      return attrs.get(name) ?? null;
    },
    addEventListener(type: string, fn: EventListener) {
      let set = listeners.get(type);
      if (!set) {
        set = new Set();
        listeners.set(type, set);
      }
      set.add(fn);
    },
    removeEventListener(type: string, fn: EventListener) {
      listeners.get(type)?.delete(fn);
    },
    dispatchEvent(event: Event) {
      for (const fn of listeners.get(event.type) ?? []) {
        fn(event);
      }
      return true;
    },
    listenerCount(type: string) {
      return listeners.get(type)?.size ?? 0;
    },
  };
  return node;
}

function createScrollFadeDomEnv() {
  const frames = new Map<number, FrameRequestCallback>();
  let frameSeq = 0;
  let resizeDisconnected = 0;
  let mutationDisconnected = 0;

  class FakeResizeObserver {
    private readonly cb: () => void;
    constructor(cb: () => void) {
      this.cb = cb;
    }
    observe() {}
    unobserve() {}
    disconnect() {
      resizeDisconnected += 1;
    }
    trigger() {
      this.cb();
    }
  }

  class FakeMutationObserver {
    private readonly cb: () => void;
    constructor(cb: () => void) {
      this.cb = cb;
    }
    observe() {}
    disconnect() {
      mutationDisconnected += 1;
    }
    trigger() {
      this.cb();
    }
  }

  const doc: Record<string, unknown> = {
    nodeType: 9,
    nodeName: "#document",
    activeElement: null,
    defaultView: null,
  };
  const noop = () => {};
  const requestAnimationFrame = (cb: FrameRequestCallback) => {
    const id = ++frameSeq;
    frames.set(id, cb);
    return id;
  };
  const cancelAnimationFrame = (id: number) => {
    frames.delete(id);
  };
  const win = {
    document: doc,
    navigator: { userAgent: "bun-test" },
    HTMLElement: Object,
    HTMLIFrameElement: class HTMLIFrameElement {},
    SVGElement: class SVGElement {},
    Element: Object,
    Node: Object,
    Event,
    addEventListener: noop,
    removeEventListener: noop,
    requestAnimationFrame,
    cancelAnimationFrame,
    setTimeout: globalThis.setTimeout.bind(globalThis),
    clearTimeout: globalThis.clearTimeout.bind(globalThis),
  };
  Object.assign(doc, {
    defaultView: win,
    documentElement: createFakeDomNode(doc, 1, "HTML"),
    body: createFakeDomNode(doc, 1, "BODY"),
    createElement: (tag: string) => createFakeDomNode(doc, 1, tag.toUpperCase()),
    createElementNS: (_ns: string, tag: string) => createFakeDomNode(doc, 1, tag.toUpperCase()),
    createTextNode: (text: string) =>
      Object.assign(createFakeDomNode(doc, 3, "#text"), { nodeValue: text }),
    createComment: (text: string) =>
      Object.assign(createFakeDomNode(doc, 8, "#comment"), { nodeValue: text }),
    addEventListener: noop,
    removeEventListener: noop,
  });

  const restore = overrideGlobals({
    window: win,
    document: doc,
    ResizeObserver: FakeResizeObserver,
    MutationObserver: FakeMutationObserver,
    requestAnimationFrame,
    cancelAnimationFrame,
    IS_REACT_ACT_ENVIRONMENT: true,
  });

  return {
    container: createFakeDomNode(doc, 1, "DIV") as unknown as Element,
    flushFrames() {
      const batch = [...frames.values()];
      frames.clear();
      for (const fn of batch) fn(0);
    },
    counts() {
      return { resizeDisconnected, mutationDisconnected };
    },
    cleanup: restore,
  };
}

describe("vertical scroll-fade container wiring", () => {
  const TARGETS = [
    {
      path: "features/desk/sliding/desk-connections-rail.tsx",
      marker: 'data-ghost-scroll="true"',
      hookPattern: /useScrollFadeCallback<HTMLDivElement>\(\s*"y",\s*\{\s*fadeSize:\s*28\s*\},\s*scrollRef\s*\)/,
    },
    {
      path: "features/coordinator/chief-live-turn-bubble.tsx",
      marker: "useSmartChatAutoScroll",
      hookPattern: /useScrollFadeCallback<HTMLDivElement>\(\s*"y",\s*options.fadeSize \? \{ fadeSize: options.fadeSize \} : undefined,\s*scrollContainerRef/,
    },
    {
      path: "features/coordinator/chat-settings-drawer.tsx",
      marker: 'data-chat-settings-scroll="true"',
      hookPattern: /useScrollFadeCallback<HTMLDivElement>\(\s*"y",\s*\{\s*fadeSize:\s*24\s*\}\s*\)/,
    },
    {
      path: "features/stream/stream-diff-file-list.tsx",
      marker: 'data-diff-scroll="true"',
      hookPattern: /<ScrollFade[\s\S]*?axis="y"[\s\S]*?data-diff-scroll="true"/,
    },
    {
      path: "features/stream/stream-today.tsx",
      marker: "overflow-y-auto",
      hookPattern: /<ScrollFade[\s\S]*?axis="y"[\s\S]*?overflow-y-auto/,
    },
  ] as const;

  it("imports and binds vertical scroll-fade on all 5 target scroll containers without disabled masks", () => {
    for (const target of TARGETS) {
      const src = readFileSync(resolve(SRC_DIR, target.path), "utf8");
      expect(src).toContain('@/lib/use-scroll-fade"');
      expect(src).toContain(target.marker);
      expect(src).toMatch(target.hookPattern);
      expect(src).not.toMatch(/<ScrollFade[^>]*\bdisabled\b/);
    }
  });

  it("binds the shared scroll handler and fade mask to the active chat feed", () => {
    const src = readFileSync(resolve(SRC_DIR, "features/coordinator/agent-chat-overlay.tsx"), "utf8");
    expect(src).toMatch(/useSmartChatAutoScroll\(\{\s*fadeSize: 26,/);
    expect(src).toContain('ref={ctl.scrollFadeRef} onScroll={ctl.handleScroll} data-agent-chat-scroll="true"');
    expect(src).toMatch(/data-agent-chat-scroll="true"[^>]+overflow-y-auto/);
  });

  it("defines vertical fade mask selectors in globals.css for start, end, and both edges", () => {
    const css = readFileSync(resolve(SRC_DIR, "styles/globals.css"), "utf8");
    expect(css).toContain('[data-scroll-fade="y"]');
    expect(css).toContain('[data-scroll-fade="y"][data-fade-start="true"][data-fade-end="false"]');
    expect(css).toContain('[data-scroll-fade="y"][data-fade-start="false"][data-fade-end="true"]');
    expect(css).toContain('[data-scroll-fade="y"][data-fade-start="true"][data-fade-end="true"]');
  });
});

describe("useScrollFadeCallback and ScrollFade runtime behavior", () => {
  it("sets data-scroll-fade='y', preserves externalRef, updates fade attributes across scroll states, and cleans up", async () => {
    const env = createScrollFadeDomEnv();
    const root = createRoot(env.container);
    const externalRef: React.RefObject<HTMLDivElement | null> = { current: null };

    function Harness() {
      const fadeRef = useScrollFadeCallback<HTMLDivElement>("y", { fadeSize: 28 }, externalRef);
      return React.createElement("div", { ref: fadeRef, "data-ghost-scroll": "true" });
    }

    try {
      await React.act(async () => {
        root.render(React.createElement(Harness));
      });

      const node = externalRef.current as unknown as FakeScrollNode | null;
      expect(node).not.toBeNull();
      if (!node) throw new Error("scroll node was not bound to externalRef");

      expect(node.getAttribute("data-scroll-fade")).toBe("y");
      expect(node.listenerCount("scroll")).toBe(1);

      // No overflow: both fades off.
      node.clientHeight = 300;
      node.scrollHeight = 280;
      node.scrollTop = 0;
      env.flushFrames();
      expect(node.getAttribute("data-fade-start")).toBe("false");
      expect(node.getAttribute("data-fade-end")).toBe("false");

      // Overflow at top: only bottom fade active.
      node.scrollHeight = 800;
      node.scrollTop = 0;
      node.dispatchEvent(new Event("scroll"));
      env.flushFrames();
      expect(node.style.getPropertyValue("--scroll-fade-size")).toBe("28px");
      expect(node.getAttribute("data-fade-start")).toBe("false");
      expect(node.getAttribute("data-fade-end")).toBe("true");

      // Middle of scroll: both top and bottom fades active.
      node.scrollTop = 120;
      node.dispatchEvent(new Event("scroll"));
      env.flushFrames();
      expect(node.getAttribute("data-fade-start")).toBe("true");
      expect(node.getAttribute("data-fade-end")).toBe("true");

      // Bottom of scroll: only top fade active.
      node.scrollTop = 500;
      node.dispatchEvent(new Event("scroll"));
      env.flushFrames();
      expect(node.getAttribute("data-fade-start")).toBe("true");
      expect(node.getAttribute("data-fade-end")).toBe("false");

      // Compact container clamps fade size to 22% of clientHeight.
      node.clientHeight = 80;
      node.scrollHeight = 400;
      node.scrollTop = 40;
      node.dispatchEvent(new Event("scroll"));
      env.flushFrames();
      expect(node.style.getPropertyValue("--scroll-fade-size")).toBe("17px");

      await React.act(async () => {
        root.unmount();
      });

      expect(node.listenerCount("scroll")).toBe(0);
      expect(env.counts().resizeDisconnected).toBeGreaterThanOrEqual(1);
      expect(env.counts().mutationDisconnected).toBeGreaterThanOrEqual(1);
    } finally {
      env.cleanup();
    }
  });

  it("renders ScrollFade with active vertical masks by default and suppresses masks when disabled", async () => {
    const env = createScrollFadeDomEnv();
    const root = createRoot(env.container);

    try {
      await React.act(async () => {
        root.render(
          React.createElement(ScrollFade, {
            axis: "y",
            fadeSize: 26,
            "data-diff-scroll": "true",
          } as React.ComponentProps<typeof ScrollFade>),
        );
      });

      const scrollEl = (env.container as unknown as FakeScrollNode).children[0];
      expect(scrollEl.getAttribute("data-scroll-fade")).toBe("y");

      scrollEl.clientHeight = 320;
      scrollEl.scrollHeight = 900;
      scrollEl.scrollTop = 0;
      env.flushFrames();
      expect(scrollEl.style.getPropertyValue("--scroll-fade-size")).toBe("26px");
      expect(scrollEl.getAttribute("data-fade-start")).toBe("false");
      expect(scrollEl.getAttribute("data-fade-end")).toBe("true");

      await React.act(async () => {
        root.render(
          React.createElement(ScrollFade, {
            axis: "y",
            fadeSize: 26,
            disabled: true,
            "data-diff-scroll": "true",
          } as React.ComponentProps<typeof ScrollFade>),
        );
      });

      expect(scrollEl.getAttribute("data-fade-start")).toBe("false");
      expect(scrollEl.getAttribute("data-fade-end")).toBe("false");

      await React.act(async () => {
        root.unmount();
      });
    } finally {
      env.cleanup();
    }
  });
});
