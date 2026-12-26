import { afterEach, describe, expect, it } from "bun:test";
import { readFileSync } from "node:fs";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { toast } from "sonner";
import { runDecideItems } from "@/api/desk/use-desk-mutations";
import { getGetStateQueryKey } from "@/api/generated/desk";
import {
  BINARY_STALE_TOAST_ID,
  BinaryStaleIndicator,
  DOGFOOD_COMMAND,
  LiveBinaryStaleIndicator,
} from "./binary-stale-banner";

type MinimalNode = {
  nodeType: number;
  nodeName: string;
  tagName: string;
  ownerDocument: Record<string, unknown>;
  parentNode: MinimalNode | null;
  childNodes: MinimalNode[];
  nodeValue?: string;
  style: Record<string, unknown>;
  value: string;
  defaultValue: string;
  checked: boolean;
  disabled: boolean;
  namespaceURI: string;
  firstChild: MinimalNode | null;
  lastChild: MinimalNode | null;
  nextSibling: MinimalNode | null;
  textContent: string;
  appendChild: (child: MinimalNode) => MinimalNode;
  insertBefore: (child: MinimalNode, before: MinimalNode | null) => MinimalNode;
  removeChild: (child: MinimalNode) => MinimalNode;
  setAttribute: (name: string, val: string) => void;
  removeAttribute: (name: string) => void;
  getAttribute: (name: string) => string | null;
  addEventListener: (type: string, fn: (event: unknown) => void) => void;
  removeEventListener: (type: string, fn: (event: unknown) => void) => void;
  dispatchEvent: (event: { type: string; bubbles?: boolean }) => boolean;
};

type ListenerMap = Map<string, Set<(event: unknown) => void>>;

type MinimalNodeWithListeners = MinimalNode & {
  __listeners?: ListenerMap;
};

function dispatchBubblingEvent(
  node: MinimalNodeWithListeners,
  event: { type: string; bubbles?: boolean },
): boolean {
  let stopped = false;
  const synthetic = Object.assign(event, {
    target: node,
    currentTarget: node,
    preventDefault: () => {},
    stopPropagation: () => {
      stopped = true;
    },
  });
  let cursor: MinimalNodeWithListeners | null = node;
  while (cursor) {
    synthetic.currentTarget = cursor;
    const set = cursor.__listeners?.get(event.type);
    if (set) {
      for (const fn of [...set]) fn(synthetic);
    }
    if (stopped || event.bubbles === false) break;
    cursor = cursor.parentNode as MinimalNodeWithListeners | null;
  }
  return true;
}

function createDomNode(
  doc: Record<string, unknown>,
  nodeType: number,
  nodeName: string,
): MinimalNode {
  const attrs = new Map<string, string>();
  const listeners: ListenerMap = new Map();
  const children: MinimalNode[] = [];
  const node: MinimalNodeWithListeners = {
    nodeType,
    nodeName,
    tagName: nodeName,
    ownerDocument: doc,
    parentNode: null,
    childNodes: children,
    style: {},
    value: "",
    defaultValue: "",
    checked: false,
    disabled: false,
    namespaceURI: "http://www.w3.org/1999/xhtml",
    __listeners: listeners,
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
    get textContent(): string {
      return nodeType === 3
        ? String(node.nodeValue ?? "")
        : children.map((c) => c.textContent).join("");
    },
    set textContent(val: string) {
      children.length = 0;
      if (val) {
        const textNode = createDomNode(doc, 3, "#text");
        textNode.nodeValue = val;
        textNode.parentNode = node;
        children.push(textNode);
      }
    },
    appendChild(child) {
      child.parentNode = node;
      children.push(child);
      return child;
    },
    insertBefore(child, before) {
      child.parentNode = node;
      const idx = before ? children.indexOf(before) : -1;
      if (idx >= 0) children.splice(idx, 0, child);
      else children.push(child);
      return child;
    },
    removeChild(child) {
      const idx = children.indexOf(child);
      if (idx >= 0) children.splice(idx, 1);
      child.parentNode = null;
      return child;
    },
    setAttribute(name, val) {
      attrs.set(name, String(val));
    },
    removeAttribute(name) {
      attrs.delete(name);
    },
    getAttribute(name) {
      return attrs.get(name) ?? null;
    },
    addEventListener(type, fn) {
      let set = listeners.get(type);
      if (!set) {
        set = new Set();
        listeners.set(type, set);
      }
      set.add(fn);
    },
    removeEventListener(type, fn) {
      listeners.get(type)?.delete(fn);
    },
    dispatchEvent(event) {
      return dispatchBubblingEvent(node, event);
    },
  };
  return node;
}

function createMinimalDom() {
  const copiedValues: string[] = [];
  let reloadCalls = 0;
  const noop = () => {};
  const doc: Record<string, unknown> = {
    nodeType: 9,
    nodeName: "#document",
    activeElement: null,
    defaultView: null,
  };
  const body = createDomNode(doc, 1, "BODY");
  const win = {
    document: doc,
    navigator: {
      userAgent: "bun-test",
      clipboard: {
        writeText: (val: string) => {
          copiedValues.push(val);
          return Promise.resolve();
        },
      },
    },
    location: {
      reload: () => {
        reloadCalls += 1;
      },
    },
    HTMLElement: Object,
    HTMLIFrameElement: class HTMLIFrameElement {},
    SVGElement: class SVGElement {},
    Element: Object,
    Node: Object,
    Event,
    addEventListener: noop,
    removeEventListener: noop,
    setTimeout: globalThis.setTimeout.bind(globalThis),
    clearTimeout: globalThis.clearTimeout.bind(globalThis),
  };
  Object.assign(doc, {
    defaultView: win,
    documentElement: createDomNode(doc, 1, "HTML"),
    body,
    createElement: (tag: string) => createDomNode(doc, 1, tag.toUpperCase()),
    createElementNS: (_ns: string, tag: string) =>
      createDomNode(doc, 1, tag.toUpperCase()),
    createTextNode: (text: string) => {
      const textNode = createDomNode(doc, 3, "#text");
      textNode.nodeValue = text;
      return textNode;
    },
    createComment: (text: string) => {
      const comment = createDomNode(doc, 8, "#comment");
      comment.nodeValue = text;
      return comment;
    },
    addEventListener: noop,
    removeEventListener: noop,
  });

  const globals: Record<string, unknown> = {
    window: win,
    document: doc,
    navigator: win.navigator,
    IS_REACT_ACT_ENVIRONMENT: true,
    requestAnimationFrame: (cb: FrameRequestCallback) => {
      cb(0);
      return 1;
    },
    cancelAnimationFrame: noop,
  };
  const saved = Object.keys(globals).map(
    (key) => [key, Object.getOwnPropertyDescriptor(globalThis, key)] as const,
  );
  for (const [key, value] of Object.entries(globals)) {
    Object.defineProperty(globalThis, key, { value, writable: true, configurable: true });
  }

  const container = createDomNode(doc, 1, "DIV");
  body.appendChild(container);

  return {
    container: container as unknown as Element,
    rootNode: container,
    copiedValues,
    getReloadCalls: () => reloadCalls,
    cleanup() {
      for (const [key, desc] of saved) {
        if (desc) Object.defineProperty(globalThis, key, desc);
        else Reflect.deleteProperty(globalThis, key);
      }
    },
  };
}

function findNode(
  root: MinimalNode,
  predicate: (node: MinimalNode) => boolean,
): MinimalNode | null {
  if (predicate(root)) return root;
  for (const child of root.childNodes) {
    const found = findNode(child, predicate);
    if (found) return found;
  }
  return null;
}

type CustomToastCall = {
  render: (id: string | number) => React.ReactElement;
  options: Parameters<typeof toast.custom>[1];
};

function stubToast() {
  const customCalls: CustomToastCall[] = [];
  const dismissCalls: Array<string | number | undefined> = [];
  const origCustom = toast.custom;
  const origDismiss = toast.dismiss;

  (toast as { custom: typeof toast.custom }).custom = (jsx, data) => {
    customCalls.push({ render: jsx, options: data });
    return data?.id ?? BINARY_STALE_TOAST_ID;
  };
  (toast as { dismiss: typeof toast.dismiss }).dismiss = (id) => {
    dismissCalls.push(id);
    return id ?? "";
  };

  return {
    customCalls,
    dismissCalls,
    restore() {
      (toast as { custom: typeof toast.custom }).custom = origCustom;
      (toast as { dismiss: typeof toast.dismiss }).dismiss = origDismiss;
    },
  };
}

describe("BinaryStaleIndicator persistent toast", () => {
  const cleanups: Array<() => void> = [];

  afterEach(() => {
    while (cleanups.length > 0) {
      cleanups.pop()?.();
    }
  });

  it("shows persistent toast with duration Infinity when stale=true and renders no DOM pill", async () => {
    const env = createMinimalDom();
    const toastStub = stubToast();
    cleanups.push(env.cleanup, toastStub.restore);

    const root = createRoot(env.container);
    await React.act(async () => {
      root.render(<BinaryStaleIndicator stale={true} reason="main ушёл вперёд на 2 коммита" headSha="aaa1111" />);
    });

    expect(env.rootNode.childNodes).toHaveLength(0);
    expect(toastStub.customCalls).toHaveLength(1);
    const firstOptions = toastStub.customCalls[0]?.options;
    expect(firstOptions?.id).toBe(BINARY_STALE_TOAST_ID);
    expect(firstOptions?.position).toBe("bottom-left");
    expect(firstOptions?.style).toEqual({ right: "auto" });
    expect(firstOptions?.duration).toBe(Number.POSITIVE_INFINITY);

    await React.act(async () => {
      root.unmount();
    });
    expect(toastStub.dismissCalls).toContain(BINARY_STALE_TOAST_ID);
  });

  it("renders make dogfood copy chip, refresh button, and close button inside toast content", async () => {
    const env = createMinimalDom();
    const toastStub = stubToast();
    cleanups.push(env.cleanup, toastStub.restore);

    const hostRoot = createRoot(env.container);
    await React.act(async () => {
      hostRoot.render(<BinaryStaleIndicator stale={true} reason="Бинарник отстаёт от main" headSha="bbb2222" />);
    });
    const renderToast = toastStub.customCalls[0]?.render;
    expect(renderToast).toBeDefined();

    const toastContainer = createDomNode(env.rootNode.ownerDocument, 1, "DIV");
    const toastRoot = createRoot(toastContainer as unknown as Element);
    await React.act(async () => {
      toastRoot.render(renderToast!(BINARY_STALE_TOAST_ID));
    });

    expect(toastContainer.textContent).toContain("Обновите бинарник");
    const toastCard = findNode(toastContainer, (n) => n.getAttribute("data-binary-stale-toast") === "true");
    expect(toastCard?.getAttribute("class")).toContain("items-start");

    const toggleBtn = findNode(toastContainer, (n) => n.getAttribute("data-binary-stale-toggle") === "true");
    expect(toggleBtn).not.toBeNull();
    await React.act(async () => {
      toggleBtn?.dispatchEvent({ type: "click", bubbles: true });
    });

    const popover = findNode(toastContainer, (n) => n.getAttribute("data-binary-stale-popover") === "true");
    const popoverClass = popover?.getAttribute("class") ?? "";
    expect(popoverClass).toContain("left-0");
    expect(popoverClass).not.toContain("right-0");
    expect(toastContainer.textContent).toContain("Бинарник отстаёт от main");
    expect(toastContainer.textContent).toContain(DOGFOOD_COMMAND);
    expect(toastContainer.textContent).toContain("Обновить");

    const copyBtn = findNode(toastContainer, (n) => n.getAttribute("data-slot") === "copy-chip");
    expect(copyBtn).not.toBeNull();
    await React.act(async () => {
      copyBtn?.dispatchEvent({ type: "click", bubbles: true });
    });
    expect(env.copiedValues).toEqual([DOGFOOD_COMMAND]);
    expect(copyBtn?.getAttribute("data-copied")).toBe("true");
    expect(copyBtn?.getAttribute("aria-label")).toBe("Скопировано");

    const refreshBtn = findNode(toastContainer, (n) => n.getAttribute("data-binary-stale-refresh") === "true");
    expect(refreshBtn).not.toBeNull();
    await React.act(async () => {
      refreshBtn?.dispatchEvent({ type: "click", bubbles: true });
    });
    expect(env.getReloadCalls()).toBe(1);

    const closeBtn = findNode(toastContainer, (n) => n.getAttribute("aria-label") === "Закрыть уведомление");
    expect(closeBtn).not.toBeNull();
    await React.act(async () => {
      closeBtn?.dispatchEvent({ type: "click", bubbles: true });
    });
    expect(toastStub.dismissCalls).toContain(BINARY_STALE_TOAST_ID);

    await React.act(async () => {
      toastRoot.unmount();
      hostRoot.unmount();
    });
  });

  it("does not reopen dismissed toast for same headSha and reopens when headSha changes", async () => {
    const env = createMinimalDom();
    const toastStub = stubToast();
    cleanups.push(env.cleanup, toastStub.restore);

    const hostRoot = createRoot(env.container);
    await React.act(async () => {
      hostRoot.render(
        <BinaryStaleIndicator
          stale={true}
          reason="main ушёл вперёд"
          headSha="sha-1"
        />,
      );
    });
    expect(toastStub.customCalls).toHaveLength(1);

    const toastContainer = createDomNode(env.rootNode.ownerDocument, 1, "DIV");
    const toastRoot = createRoot(toastContainer as unknown as Element);
    await React.act(async () => {
      toastRoot.render(toastStub.customCalls[0]!.render(BINARY_STALE_TOAST_ID));
    });

    const closeBtn = findNode(
      toastContainer,
      (n) => n.getAttribute("aria-label") === "Закрыть уведомление",
    );
    await React.act(async () => {
      closeBtn?.dispatchEvent({ type: "click", bubbles: true });
    });
    expect(toastStub.dismissCalls).toContain(BINARY_STALE_TOAST_ID);

    await React.act(async () => {
      hostRoot.render(
        <BinaryStaleIndicator
          stale={true}
          reason="main ушёл вперёд"
          headSha="sha-1"
        />,
      );
    });
    expect(toastStub.customCalls).toHaveLength(1);

    await React.act(async () => {
      hostRoot.render(
        <BinaryStaleIndicator
          stale={true}
          reason="main ушёл вперёд (новый коммит)"
          headSha="sha-2"
        />,
      );
    });
    expect(toastStub.customCalls).toHaveLength(2);

    await React.act(async () => {
      toastRoot.unmount();
      hostRoot.unmount();
    });
  });

  it("dismisses toast automatically on stale -> false and connects via LiveBinaryStaleIndicator", async () => {
    const env = createMinimalDom();
    const toastStub = stubToast();
    cleanups.push(env.cleanup, toastStub.restore);

    const qc = new QueryClient();
    qc.setQueryData(getGetStateQueryKey(), {
      binary_stale: true,
      binary_stale_reason: "main ушёл вперёд на 1 коммит",
    });

    const root = createRoot(env.container);
    await React.act(async () => {
      root.render(
        <QueryClientProvider client={qc}>
          <LiveBinaryStaleIndicator enabled={true} />
        </QueryClientProvider>,
      );
    });
    expect(toastStub.customCalls).toHaveLength(1);
    expect(env.rootNode.childNodes).toHaveLength(0);

    await React.act(async () => {
      root.render(
        <QueryClientProvider client={qc}>
          <LiveBinaryStaleIndicator enabled={false} />
        </QueryClientProvider>,
      );
    });
    expect(toastStub.dismissCalls).toContain(BINARY_STALE_TOAST_ID);

    await React.act(async () => {
      root.unmount();
    });
  });

  it("configures Toaster with expand, gap, visibleToasts, and semantic sonner.css theme bindings", () => {
    const mainSrc = readFileSync(new URL("../main.tsx", import.meta.url), "utf8");
    const globalsCss = readFileSync(new URL("../styles/globals.css", import.meta.url), "utf8");
    const sonnerCss = readFileSync(new URL("../styles/sonner.css", import.meta.url), "utf8");

    expect(mainSrc).toContain("expand");
    expect(mainSrc).toContain("visibleToasts={6}");
    expect(mainSrc).toContain("gap={10}");
    expect(mainSrc).toContain('description: "!text-foreground-secondary"');
    expect(mainSrc).toContain('title: "!text-foreground !font-medium"');
    expect(globalsCss).toContain('@import "./sonner.css";');
    expect(sonnerCss).toContain("[data-description]");
    expect(sonnerCss).toContain("color: var(--foreground-secondary) !important;");
    expect(sonnerCss).toContain("[data-title]");
    expect(sonnerCss).toContain("color: var(--foreground) !important;");
    expect(sonnerCss).toContain("[data-sonner-toast]:has([data-binary-stale-toast])");
    expect(sonnerCss).toContain("height: auto !important;");
    expect(sonnerCss).toContain("overflow: visible !important;");
  });

  it("preserves BINARY_STALE_TOAST_ID when normal Sonner toasts are triggered alongside it", async () => {
    const env = createMinimalDom();
    cleanups.push(env.cleanup, () => toast.dismiss());

    const root = createRoot(env.container);
    await React.act(async () => {
      root.render(
        <BinaryStaleIndicator stale={true} reason="main обновился" headSha="ccc3333" />,
      );
    });

    const transientId = toast.success("Подтверждено в vrn-desk (1)");
    const warningId = toast.warning("Состояние обновилось", {
      description: "Карточка синхронизирована с сервером",
    });

    const activeIds = toast.getToasts().map((t) => t.id);
    expect(activeIds).toContain(BINARY_STALE_TOAST_ID);
    expect(activeIds).toContain(transientId);
    expect(activeIds).toContain(warningId);

    toast.dismiss(transientId);
    toast.dismiss(warningId);
    expect(toast.getToasts().map((t) => t.id)).toContain(BINARY_STALE_TOAST_ID);

    await React.act(async () => {
      root.unmount();
    });
  });

  it("avoids double trailing period in conflict toast description", async () => {
    let calls = 0;
    let refreshes = 0;
    const warnings: Array<{ title: string; description?: string }> = [];
    const ok = await runDecideItems(
      {
        liveReady: true,
        rev: 1,
        defaultRepo: "",
        invalidateAll: () => { refreshes++; },
        setDemoItems: () => {},
        setMergeErrorsByCode: () => {},
        postAction: async () => {
          calls++;
          throw Object.assign(new Error("Карточка изменилась. Обновите страницу и проверьте новую версию.."), { status: 409 });
        },
        postMerge: async () => ({}),
        notify: {
          success: () => {},
          error: () => {},
          warning: (title, opts) => warnings.push({ title, description: opts?.description }),
        },
      },
      [{ id: "1", task: "VRN-1", title: "T", liveRef: { taskId: "t1", letterId: 1 } } as never],
      "approved",
    );
    expect(ok).toBe(false);
    expect(warnings).toHaveLength(1);
    expect(warnings[0]?.description).not.toContain("..");
    expect(warnings[0]?.description).toContain("Проверьте актуальную версию");
    expect(warnings[0]?.description).not.toContain("синхронизирована");
    expect(warnings[0]?.description).not.toContain("Обновите страницу");
    expect(calls).toBe(1);
    expect(refreshes).toBe(1);
  });
});
