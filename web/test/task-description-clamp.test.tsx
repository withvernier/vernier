import { describe, expect, it } from "bun:test";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { CodeDiffCard, type DiffLine } from "@/components/ui/code-diff";
import {
  CodeDiffCurtain,
  DIFF_CURTAIN_MASK_IMAGE,
} from "@/components/ui/code-diff-helpers";
import { TaskDescriptionBlock } from "@/features/task-timeline/task-timeline-prose";
import type { StreamEntity } from "@/lib/stream-items";
import { overrideGlobals } from "./with-window";

interface MiniStyle {
  getPropertyValue: (name: string) => string;
  setProperty: (name: string, value: string) => void;
  removeProperty: (name: string) => string;
}

interface MiniNode {
  nodeType: number;
  nodeName: string;
  tagName: string;
  ownerDocument: Record<string, unknown>;
  parentNode: MiniNode | null;
  childNodes: MiniNode[];
  style: MiniStyle;
  className: string;
  nodeValue?: string;
  readonly firstChild: MiniNode | null;
  readonly lastChild: MiniNode | null;
  readonly nextSibling: MiniNode | null;
  readonly previousElementSibling: MiniNode | null;
  textContent: string;
  appendChild: (child: MiniNode) => MiniNode;
  insertBefore: (child: MiniNode, before: MiniNode | null) => MiniNode;
  removeChild: (child: MiniNode) => MiniNode;
  setAttribute: (name: string, val: string) => void;
  removeAttribute: (name: string) => void;
  getAttribute: (name: string) => string | null;
  addEventListener: (type: string, fn: (e: unknown) => void) => void;
  removeEventListener: (type: string, fn: (e: unknown) => void) => void;
  dispatchEvent: (event: Record<string, unknown>) => boolean;
}

function createMiniStyle(): MiniStyle {
  const props = new Map<string, string>();
  return {
    getPropertyValue: (name: string) => props.get(name) ?? "",
    setProperty: (name: string, value: string) => {
      props.set(name, value);
    },
    removeProperty: (name: string) => {
      const prev = props.get(name) ?? "";
      props.delete(name);
      return prev;
    },
  };
}

function createMiniNode(
  doc: Record<string, unknown>,
  nodeType: number,
  nodeName: string,
): MiniNode {
  const children: MiniNode[] = [];
  const attrs = new Map<string, string>();
  const listeners = new Map<string, Set<(e: unknown) => void>>();

  const node: MiniNode = {
    nodeType,
    nodeName,
    tagName: nodeName,
    ownerDocument: doc,
    parentNode: null,
    childNodes: children,
    style: createMiniStyle(),
    get className() {
      return attrs.get("class") ?? "";
    },
    set className(val: string) {
      attrs.set("class", String(val));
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
    get previousElementSibling() {
      const siblings = node.parentNode?.childNodes;
      if (!siblings) return null;
      for (let i = siblings.indexOf(node) - 1; i >= 0; i -= 1) {
        if (siblings[i].nodeType === 1) return siblings[i];
      }
      return null;
    },
    get textContent(): string {
      return nodeType === 3
        ? String(node.nodeValue ?? "")
        : children.map((c) => c.textContent).join("");
    },
    set textContent(val: string) {
      children.length = 0;
      if (val) {
        const text = createMiniNode(doc, 3, "#text");
        text.nodeValue = val;
        text.parentNode = node;
        children.push(text);
      }
    },
    appendChild(child: MiniNode) {
      child.parentNode = node;
      children.push(child);
      return child;
    },
    insertBefore(child: MiniNode, before: MiniNode | null) {
      child.parentNode = node;
      const idx = before ? children.indexOf(before) : -1;
      if (idx >= 0) children.splice(idx, 0, child);
      else children.push(child);
      return child;
    },
    removeChild(child: MiniNode) {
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
    addEventListener(type: string, fn: (e: unknown) => void) {
      let set = listeners.get(type);
      if (!set) {
        set = new Set();
        listeners.set(type, set);
      }
      set.add(fn);
    },
    removeEventListener(type: string, fn: (e: unknown) => void) {
      listeners.get(type)?.delete(fn);
    },
    dispatchEvent(event: Record<string, unknown>) {
      const type = String(event.type ?? "");
      event.target = node;
      let cur: MiniNode | null = node;
      while (cur) {
        event.currentTarget = cur;
        const set =
          cur === node
            ? listeners.get(type)
            : (cur as MiniNode & { _getListeners?: (t: string) => Set<(e: unknown) => void> | undefined })._getListeners?.(type);
        if (set) {
          for (const fn of set) fn(event);
        }
        cur = cur.parentNode;
      }
      return true;
    },
  };
  Object.defineProperty(node, "_getListeners", {
    value: (t: string) => listeners.get(t),
    enumerable: false,
  });
  return node;
}

function createInteractiveDom() {
  const noop = () => {};
  const doc: Record<string, unknown> = {
    nodeType: 9,
    nodeName: "#document",
    activeElement: null,
    defaultView: null,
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
    setTimeout: globalThis.setTimeout.bind(globalThis),
    clearTimeout: globalThis.clearTimeout.bind(globalThis),
  };
  const body = createMiniNode(doc, 1, "BODY");
  Object.assign(doc, {
    defaultView: win,
    documentElement: createMiniNode(doc, 1, "HTML"),
    body,
    createElement: (tag: string) => createMiniNode(doc, 1, tag.toUpperCase()),
    createElementNS: (_ns: string, tag: string) =>
      createMiniNode(doc, 1, tag.toUpperCase()),
    createTextNode: (text: string) => {
      const n = createMiniNode(doc, 3, "#text");
      n.nodeValue = text;
      return n;
    },
    createComment: (text: string) => {
      const n = createMiniNode(doc, 8, "#comment");
      n.nodeValue = text;
      return n;
    },
    addEventListener: noop,
    removeEventListener: noop,
  });
  const container = createMiniNode(doc, 1, "DIV");
  body.appendChild(container);
  const cleanup = overrideGlobals({
    window: win,
    document: doc,
    IS_REACT_ACT_ENVIRONMENT: true,
  });
  return { container, cleanup };
}

function findNode(
  root: MiniNode,
  predicate: (node: MiniNode) => boolean,
): MiniNode | null {
  if (predicate(root)) return root;
  for (const child of root.childNodes) {
    const found = findNode(child, predicate);
    if (found) return found;
  }
  return null;
}

function clickNode(node: MiniNode) {
  node.dispatchEvent({
    type: "click",
    bubbles: true,
    cancelable: true,
    defaultPrevented: false,
    preventDefault() {
      this.defaultPrevented = true;
    },
    stopPropagation() {},
  });
}

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "VRN-565",
    code: "VRN-565",
    number: 565,
    title: "Improve collapsed task description visual fade",
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    isPending: true,
    state: "in_progress",
    unread: false,
    time: "12:00",
    author: "Agent",
    summary: "",
    branch: "feat/vrn-565-r1",
    parentTaskId: null,
    paths: [],
    unblocks: [],
    openspecFiles: [],
    parts: [],
    runs: [],
    inputChecks: [],
    history: [],
    letters: [],
    timeline: [],
    markdownBody: "",
    hasConversation: true,
    hasDiff: false,
    ...overrides,
  };
}

const LONG_DESCRIPTION = [
  "Replace opaque bottom gradient overlay with a theme-agnostic CSS mask fade.",
  "",
  "1. `web/src/features/task-timeline/task-timeline-prose.tsx` handles long task prose clamping.",
  "2. `web/src/components/ui/code-diff-helpers.tsx` renders collapsed diff preview fade.",
  "3. `web/test/task-description-clamp.test.tsx` verifies clamp, toggle, and diff curtain behavior.",
  "4. Ensure long numbered list items with deeply nested paths wrap cleanly across viewports.",
  "5. Keep the expand and collapse control visually grounded and readable in all 12 themes.",
  "6. Preserve zero background mismatch on active and idle desk sheets.",
  "7. Verify clean expand and re-clamp transitions without layout glitches.",
  "8. Maintain higher clamp thresholds so concise task specifications stay completely readable.",
  "9. Apply compact clamp limits when description sits alongside plan review and result cards.",
  "10. Preserve accessible aria-expanded state on the expand and collapse toggle button.",
  "11. Keep inline code spans and wrapped lists aligned within narrow sliding desk sheets.",
  "12. Avoid solid opaque gradients that clash against subtle card surfaces.",
  "13. Keep toggle placement clean and predictable below the clamped prose block.",
].join("\n");

function makeGeneratedDiffLines(count: number): DiffLine[] {
  const lines: DiffLine[] = [
    { type: "hunk", text: "@@ -1,10 +1,10 @@ export const generated = true;" },
  ];
  for (let i = 1; i < count; i += 1) {
    lines.push({
      type: "add",
      newLine: i,
      text: `export const line_${i} = "synthetic_value_${i}";`,
    });
  }
  return lines;
}

describe("TaskDescriptionBlock clamping and mask-image fade", () => {
  it("clamps long descriptions with smooth CSS mask-image fade, centered overlay pill, list wrap classes, and zero from-surface overlay", () => {
    const html = renderToStaticMarkup(
      <TaskDescriptionBlock
        entity={makeEntity()}
        incoming={false}
        sourceBody={LONG_DESCRIPTION}
        cleanTitle="Improve collapsed task description visual fade"
      />,
    );

    expect(html).toContain('data-slot="task-description-content"');
    expect(html).toContain('data-clamped="true"');
    expect(html).toContain("max-h-[300px]");
    expect(html).toContain("overflow-hidden");
    expect(html).toContain(
      "[mask-image:linear-gradient(to_bottom,black_78%,transparent_100%)]",
    );
    expect(html).toContain(
      "[-webkit-mask-image:linear-gradient(to_bottom,black_78%,transparent_100%)]",
    );
    expect(html).toContain(
      "[&amp;_ol]:min-w-0 [&amp;_ul]:min-w-0 [&amp;_li]:min-w-0 [&amp;_li]:break-words",
    );
    expect(html).not.toContain("bg-gradient-to-t");
    expect(html).not.toContain("from-surface");
    expect(html).toContain('data-slot="task-description-toggle-row"');
    expect(html).toContain('data-slot="task-description-toggle"');
    expect(html).toContain("mt-1 flex justify-start");
    expect(html).toContain("Показать полностью");
    expect(html).toContain('aria-expanded="false"');

    const compactHtml = renderToStaticMarkup(
      <TaskDescriptionBlock
        entity={makeEntity()}
        incoming={false}
        sourceBody={LONG_DESCRIPTION}
        cleanTitle="Improve collapsed task description visual fade"
        compactClamp
      />,
    );
    expect(compactHtml).toContain('data-clamped="true"');
    expect(compactHtml).toContain("max-h-[240px]");
    expect(compactHtml).toContain(
      "[mask-image:linear-gradient(to_bottom,black_75%,transparent_100%)]",
    );
  });

  it("expands on toggle click (moving pill below prose) and re-clamps on second click", async () => {
    const env = createInteractiveDom();
    let root: ReturnType<typeof createRoot> | null = null;

    try {
      root = createRoot(env.container as unknown as Element);
      await React.act(async () => {
        root?.render(
          <TaskDescriptionBlock
            entity={makeEntity()}
            incoming={false}
            sourceBody={LONG_DESCRIPTION}
            cleanTitle="Improve collapsed task description visual fade"
          />,
        );
      });

      const content = findNode(
        env.container,
        (n) => n.getAttribute("data-slot") === "task-description-content",
      );
      const toggleRow = findNode(
        env.container,
        (n) => n.getAttribute("data-slot") === "task-description-toggle-row",
      );
      const toggle = findNode(
        env.container,
        (n) => n.getAttribute("data-slot") === "task-description-toggle",
      );
      expect(content).not.toBeNull();
      expect(toggleRow).not.toBeNull();
      expect(toggle).not.toBeNull();

      expect(content?.getAttribute("data-clamped")).toBe("true");
      expect(content?.className).toContain("max-h-[300px]");
      expect(content?.className).toContain("overflow-hidden");
      expect(content?.className).toContain("mask-image");
      expect(toggleRow?.className).toContain("mt-1 flex justify-start");
      expect(toggle?.getAttribute("type")).toBe("button");
      expect(toggle?.textContent).toContain("Показать полностью");
      expect(toggle?.getAttribute("aria-expanded")).toBe("false");

      await React.act(async () => {
        if (toggle) clickNode(toggle);
      });

      expect(content?.getAttribute("data-clamped")).toBe("false");
      expect(content?.className).not.toContain("max-h-[300px]");
      expect(content?.className).not.toContain("overflow-hidden");
      expect(content?.className).not.toContain("mask-image");
      expect(toggleRow?.className).toContain("mt-1 flex justify-start");
      expect(toggle?.textContent).toContain("Свернуть описание");
      expect(toggle?.getAttribute("aria-expanded")).toBe("true");

      await React.act(async () => {
        if (toggle) clickNode(toggle);
      });

      expect(content?.getAttribute("data-clamped")).toBe("true");
      expect(content?.className).toContain("max-h-[300px]");
      expect(content?.className).toContain("overflow-hidden");
      expect(content?.className).toContain("mask-image");
      expect(toggleRow?.className).toContain("mt-1 flex justify-start");
      expect(toggle?.textContent).toContain("Показать полностью");
      expect(toggle?.getAttribute("aria-expanded")).toBe("false");
    } finally {
      try {
        if (root) {
          await React.act(async () => {
            root?.unmount();
          });
        }
      } finally {
        env.cleanup();
      }
    }
  });

  it("renders short descriptions without clamping, mask-image, or toggle button", () => {
    const html = renderToStaticMarkup(
      <TaskDescriptionBlock
        entity={makeEntity()}
        incoming={false}
        sourceBody="Short concise description with two lines.\nNo clamp needed here."
        cleanTitle="Improve collapsed task description visual fade"
      />,
    );

    expect(html).toContain('data-slot="task-description-content"');
    expect(html).toContain('data-clamped="false"');
    expect(html).not.toContain("max-h-[160px]");
    expect(html).not.toContain("mask-image");
    expect(html).not.toContain('data-slot="task-description-toggle"');
    expect(html).not.toContain("Показать полностью");
    expect(html).not.toContain("Свернуть описание");
  });
});

describe("CodeDiffCurtain theme-agnostic mask-image fade", () => {
  it("renders collapsed diff preview without hardcoded from-surface gradient overlay", () => {
    const lines = makeGeneratedDiffLines(80);
    const html = renderToStaticMarkup(
      <CodeDiffCard
        filePath="web/src/api/generated/schema.ts"
        additions={79}
        deletions={0}
        lines={lines}
        isGenerated={true}
      />,
    );

    expect(html).toContain('data-slot="code-diff-curtain-expand"');
    expect(html).toContain('data-curtain-fade="mask-image"');
    expect(html).not.toContain("from-surface");
    expect(html).not.toContain("via-surface/85");
    expect(html).not.toContain("bg-gradient-to-t");
  });

  it("applies CSS mask-image directly onto the clamped diff container and clears it on expand", async () => {
    const env = createInteractiveDom();
    let root: ReturnType<typeof createRoot> | null = null;
    const sentinelRef = React.createRef<HTMLDivElement | null>();

    function Harness({ showCurtain }: { showCurtain: boolean }) {
      return (
        <div>
          <div data-slot="diff-body-preview">preview lines</div>
          <CodeDiffCurtain
            showCurtain={showCurtain}
            hiddenLineCount={32}
            onExpandCurtain={() => {}}
            sentinelRef={sentinelRef}
          />
        </div>
      );
    }

    try {
      root = createRoot(env.container as unknown as Element);
      await React.act(async () => {
        root?.render(<Harness showCurtain={true} />);
      });

      const diffBody = findNode(
        env.container,
        (n) => n.getAttribute("data-slot") === "diff-body-preview",
      );
      expect(diffBody).not.toBeNull();
      expect(diffBody?.getAttribute("data-diff-curtain-masked")).toBe("true");
      expect(diffBody?.style.getPropertyValue("mask-image")).toBe(
        DIFF_CURTAIN_MASK_IMAGE,
      );
      expect(diffBody?.style.getPropertyValue("-webkit-mask-image")).toBe(
        DIFF_CURTAIN_MASK_IMAGE,
      );

      await React.act(async () => {
        root?.render(<Harness showCurtain={false} />);
      });

      expect(diffBody?.getAttribute("data-diff-curtain-masked")).toBeNull();
      expect(diffBody?.style.getPropertyValue("mask-image")).toBe("");
      expect(diffBody?.style.getPropertyValue("-webkit-mask-image")).toBe("");
    } finally {
      try {
        if (root) {
          await React.act(async () => {
            root?.unmount();
          });
        }
      } finally {
        env.cleanup();
      }
    }
  });
});
