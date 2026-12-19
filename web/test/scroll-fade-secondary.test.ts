import { describe, expect, it } from "bun:test";
import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { ScrollFade, useScrollFadeCallback } from "@/lib/use-scroll-fade";
import { overrideGlobals } from "./with-window";

const TEST_DIR = dirname(fileURLToPath(import.meta.url));

interface ScrollFadeTarget {
  relPath: string;
  expectedContainers: number;
  fadeSize: number;
  mode: "component" | "hook";
}

const SECONDARY_SCROLL_TARGETS: readonly ScrollFadeTarget[] = [
  {
    relPath: "src/features/desk/knowledge-sheet-sections.tsx",
    expectedContainers: 2,
    fadeSize: 24,
    mode: "component",
  },
  {
    relPath: "src/features/desk/http-registry.tsx",
    expectedContainers: 1,
    fadeSize: 24,
    mode: "hook",
  },
  {
    relPath: "src/features/desk/causal-waves-inspector.tsx",
    expectedContainers: 1,
    fadeSize: 24,
    mode: "hook",
  },
  {
    relPath: "src/features/desk/batch-merge-dialog.tsx",
    expectedContainers: 2,
    fadeSize: 18,
    mode: "component",
  },
  {
    relPath: "src/app/workspace-branch-control.tsx",
    expectedContainers: 1,
    fadeSize: 16,
    mode: "component",
  },
  {
    relPath: "src/app/theme-menu.tsx",
    expectedContainers: 1,
    fadeSize: 16,
    mode: "component",
  },
  {
    relPath: "src/features/desk/sliding/desk-decision-dialogs.tsx",
    expectedContainers: 1,
    fadeSize: 16,
    mode: "component",
  },
  {
    relPath: "src/features/desk/sliding/desk-pane-actions.tsx",
    expectedContainers: 1,
    fadeSize: 16,
    mode: "component",
  },
];

interface FakeNode extends Record<string, unknown> {
  clientHeight: number;
  scrollHeight: number;
  scrollTop: number;
  clientWidth: number;
  scrollWidth: number;
  scrollLeft: number;
  children: FakeNode[];
  childNodes: FakeNode[];
  style: {
    getPropertyValue: (prop: string) => string;
    setProperty: (prop: string, value: string) => void;
  };
  getAttribute: (name: string) => string | null;
  setAttribute: (name: string, val: string) => void;
  fireEvent: (type: string) => void;
}

function createFakeDomNode(
  doc: Record<string, unknown>,
  attrs: WeakMap<object, Map<string, string>>,
  nodeType: number,
  nodeName: string,
): FakeNode {
  const childNodes: FakeNode[] = [];
  const styleVars = new Map<string, string>();
  const listeners = new Map<string, Set<() => void>>();
  const node: FakeNode = {
    nodeType,
    nodeName,
    tagName: nodeName,
    ownerDocument: doc,
    parentNode: null,
    childNodes,
    clientHeight: 200,
    scrollHeight: 600,
    scrollTop: 0,
    clientWidth: 300,
    scrollWidth: 300,
    scrollLeft: 0,
    namespaceURI: "http://www.w3.org/1999/xhtml",
    style: {
      getPropertyValue: (prop: string) => styleVars.get(prop) ?? "",
      setProperty: (prop: string, value: string) => {
        styleVars.set(prop, value);
      },
    },
    get children() {
      return childNodes.filter((c) => c.nodeType === 1);
    },
    get firstChild() {
      return childNodes[0] ?? null;
    },
    get lastChild() {
      return childNodes[childNodes.length - 1] ?? null;
    },
    get nextSibling() {
      const siblings = (node.parentNode as { childNodes?: FakeNode[] } | null)?.childNodes;
      const idx = siblings ? siblings.indexOf(node) : -1;
      return idx >= 0 ? (siblings?.[idx + 1] ?? null) : null;
    },
    appendChild(child: FakeNode) {
      child.parentNode = node;
      childNodes.push(child);
      return child;
    },
    insertBefore(child: FakeNode, before: FakeNode | null) {
      child.parentNode = node;
      const idx = before ? childNodes.indexOf(before) : -1;
      if (idx >= 0) childNodes.splice(idx, 0, child);
      else childNodes.push(child);
      return child;
    },
    removeChild(child: FakeNode) {
      const idx = childNodes.indexOf(child);
      if (idx >= 0) childNodes.splice(idx, 1);
      child.parentNode = null;
      return child;
    },
    setAttribute(name: string, val: string) {
      let map = attrs.get(node);
      if (!map) {
        map = new Map();
        attrs.set(node, map);
      }
      map.set(name, String(val));
    },
    removeAttribute(name: string) {
      attrs.get(node)?.delete(name);
    },
    getAttribute(name: string) {
      return attrs.get(node)?.get(name) ?? null;
    },
    addEventListener(type: string, cb: () => void) {
      let set = listeners.get(type);
      if (!set) {
        set = new Set();
        listeners.set(type, set);
      }
      set.add(cb);
    },
    removeEventListener(type: string, cb: () => void) {
      listeners.get(type)?.delete(cb);
    },
    fireEvent(type: string) {
      for (const cb of listeners.get(type) ?? []) cb();
    },
    dispatchEvent: () => true,
  };
  return node;
}

function createScrollFadeDom() {
  const attrs = new WeakMap<object, Map<string, string>>();
  const rafQueue = new Map<number, FrameRequestCallback>();
  let nextRafId = 1;
  const noop = () => {};
  const doc: Record<string, unknown> = {
    nodeType: 9,
    nodeName: "#document",
    activeElement: null,
    defaultView: null,
  };
  const makeNode = (type: number, name: string) =>
    createFakeDomNode(doc, attrs, type, name);

  class FakeObserver {
    observe = noop;
    unobserve = noop;
    disconnect = noop;
  }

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
    requestAnimationFrame: (cb: FrameRequestCallback) => {
      const id = nextRafId++;
      rafQueue.set(id, cb);
      return id;
    },
    cancelAnimationFrame: (id: number) => {
      rafQueue.delete(id);
    },
    setTimeout: globalThis.setTimeout.bind(globalThis),
    clearTimeout: globalThis.clearTimeout.bind(globalThis),
  };

  Object.assign(doc, {
    defaultView: win,
    documentElement: makeNode(1, "HTML"),
    body: makeNode(1, "BODY"),
    createElement: (tag: string) => makeNode(1, tag.toUpperCase()),
    createElementNS: (_ns: string, tag: string) => makeNode(1, tag.toUpperCase()),
    createTextNode: (text: string) =>
      Object.assign(makeNode(3, "#text"), { nodeValue: text }),
    createComment: (text: string) =>
      Object.assign(makeNode(8, "#comment"), { nodeValue: text }),
    addEventListener: noop,
    removeEventListener: noop,
  });

  const cleanup = overrideGlobals({
    window: win,
    document: doc,
    ResizeObserver: FakeObserver,
    MutationObserver: FakeObserver,
    IS_REACT_ACT_ENVIRONMENT: true,
  });

  const flushRaf = () => {
    const callbacks = Array.from(rafQueue.values());
    rafQueue.clear();
    for (const cb of callbacks) cb(16);
  };

  return {
    container: makeNode(1, "DIV"),
    flushRaf,
    cleanup,
  };
}

describe("secondary vertical scroll-fade wiring", () => {
  it("attaches vertical scroll-fade to every overflow-y-auto container in all 8 target files", () => {
    for (const target of SECONDARY_SCROLL_TARGETS) {
      const source = readFileSync(resolve(TEST_DIR, "..", target.relPath), "utf8");
      const overflowMatches = source.match(/overflow-y-auto/g) ?? [];

      expect(overflowMatches.length).toBe(target.expectedContainers);
      expect(source).toContain('@/lib/use-scroll-fade"');

      if (target.mode === "component") {
        const scrollFadeTags = source.match(/<ScrollFade\b/g) ?? [];
        expect(scrollFadeTags.length).toBe(target.expectedContainers);
        expect(source).toContain(`fadeSize={${target.fadeSize}}`);
      } else {
        expect(source).toMatch(/useScrollFade(?:Callback|Ref)<HTMLElement>\(\s*"y"/);
        expect(source).toContain(`fadeSize: ${target.fadeSize}`);
      }
    }
  });

  it("wraps ThemeMenuBody inside ScrollFade rather than placing overflow-y-auto on MenuContent", () => {
    const source = readFileSync(resolve(TEST_DIR, "../src/app/theme-menu.tsx"), "utf8");
    expect(source).not.toMatch(/<MenuContent[^>]*overflow-y-auto/);
    expect(source).toMatch(/<ScrollFade[\s\S]*fadeSize=\{16\}[\s\S]*overflow-y-auto/);
  });

  it("renders ScrollFade cleanly on SSR and updates data-scroll-fade='y' attributes on mount and scroll", async () => {
    const ssrHtml = renderToStaticMarkup(
      React.createElement(
        ScrollFade,
        { fadeSize: 18, className: "max-h-[260px] overflow-y-auto" },
        React.createElement("span", null, "item"),
      ),
    );
    expect(ssrHtml).toContain("overflow-y-auto");
    expect(ssrHtml).toContain("item");

    const env = createScrollFadeDom();
    let root: ReturnType<typeof createRoot> | null = null;
    try {
      root = createRoot(env.container as unknown as Element);
      await React.act(async () => {
        root?.render(
          React.createElement(
            ScrollFade,
            { fadeSize: 24, className: "overflow-y-auto" },
            React.createElement("div", null, "row-1"),
          ),
        );
      });
      env.flushRaf();

      const el = env.container.children[0];
      expect(el).toBeDefined();
      expect(el.getAttribute("data-scroll-fade")).toBe("y");
      expect(el.getAttribute("data-fade-start")).toBe("false");
      expect(el.getAttribute("data-fade-end")).toBe("true");
      expect(el.style.getPropertyValue("--scroll-fade-size")).toBe("24px");

      el.scrollTop = 120;
      el.fireEvent("scroll");
      env.flushRaf();
      expect(el.getAttribute("data-fade-start")).toBe("true");
      expect(el.getAttribute("data-fade-end")).toBe("true");

      el.scrollTop = 400;
      el.fireEvent("scroll");
      env.flushRaf();
      expect(el.getAttribute("data-fade-start")).toBe("true");
      expect(el.getAttribute("data-fade-end")).toBe("false");
    } finally {
      await React.act(async () => {
        root?.unmount();
      });
      env.cleanup();
    }
  });

  it("binds data-scroll-fade='y' through useScrollFadeCallback on semantic aside/section containers", async () => {
    function SemanticScrollPane() {
      const asideRef = useScrollFadeCallback<HTMLElement>("y", { fadeSize: 24 });
      return React.createElement(
        "aside",
        { ref: asideRef, className: "overflow-y-auto" },
        React.createElement("div", null, "wave-item"),
      );
    }

    const env = createScrollFadeDom();
    let root: ReturnType<typeof createRoot> | null = null;
    try {
      root = createRoot(env.container as unknown as Element);
      await React.act(async () => {
        root?.render(React.createElement(SemanticScrollPane));
      });
      env.flushRaf();

      const aside = env.container.children[0];
      expect(aside).toBeDefined();
      expect(aside.tagName).toBe("ASIDE");
      expect(aside.getAttribute("data-scroll-fade")).toBe("y");
      expect(aside.getAttribute("data-fade-start")).toBe("false");
      expect(aside.getAttribute("data-fade-end")).toBe("true");
    } finally {
      await React.act(async () => {
        root?.unmount();
      });
      env.cleanup();
    }
  });
});
