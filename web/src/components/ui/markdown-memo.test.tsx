import { afterEach, beforeEach, describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot, type Root } from "react-dom/client";
import { MarkdownProse } from "@/components/ui/markdown";
import { DeskNavContext, type DeskNavigator } from "@/lib/nav-graph";

let dom: JSDOM | null = null;
let container: HTMLDivElement | null = null;
let root: Root | null = null;
const savedGlobals = new Map<string, PropertyDescriptor | undefined>();

function setGlobal(name: string, value: unknown) {
  if (!savedGlobals.has(name)) {
    savedGlobals.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
  }
  Object.defineProperty(globalThis, name, {
    configurable: true,
    writable: true,
    value,
  });
}

beforeEach(() => {
  dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>");
  const { window } = dom;
  setGlobal("window", window);
  setGlobal("document", window.document);
  setGlobal("HTMLElement", window.HTMLElement);
  setGlobal("Element", window.Element);
  setGlobal("Node", window.Node);
  setGlobal("navigator", window.navigator);
  setGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  container = window.document.getElementById("root") as HTMLDivElement;
  root = createRoot(container);
});

afterEach(async () => {
  if (root) {
    await React.act(async () => {
      root?.unmount();
    });
    root = null;
  }
  container = null;
  for (const [name, desc] of savedGlobals.entries()) {
    if (desc) Object.defineProperty(globalThis, name, desc);
    else Reflect.deleteProperty(globalThis, name);
  }
  savedGlobals.clear();
  dom?.window.close();
  dom = null;
});

function createNavSpy() {
  const openedTasks: string[] = [];
  const nav: DeskNavigator = {
    openTask: (code) => openedTasks.push(code),
    openTaskThread: () => {},
    openReview: () => {},
    openKnowledge: () => {},
  };
  return { nav, openedTasks };
}

const SAMPLE_MD = [
  "Paragraph mentioning VRN-101 and `VRN-102`.",
  "",
  "- List item with VRN-103",
  "",
  "> Quote with VRN-104",
  "",
  "| Col VRN-105 | Value |",
  "| --- | ---: |",
  "| Row VRN-106 | 42 |",
].join("\n");

describe("MarkdownProse render stability and memoization", () => {
  it("preserves DOM node identity across re-renders when className or flags change", async () => {
    const { nav } = createNavSpy();

    await React.act(async () => {
      root?.render(
        React.createElement(
          DeskNavContext.Provider,
          { value: nav },
          React.createElement(MarkdownProse, {
            content: SAMPLE_MD,
            className: "tone-a",
            allowOneClickPlanDraft: false,
          }),
        ),
      );
    });

    const pBefore = container?.querySelector("p");
    const liBefore = container?.querySelector("li");
    const tableBefore = container?.querySelector("table");
    const thBefore = container?.querySelector("th");
    const tdBefore = container?.querySelector("td");
    const bqBefore = container?.querySelector("blockquote");

    expect(pBefore).not.toBeNull();
    expect(liBefore).not.toBeNull();
    expect(tableBefore).not.toBeNull();
    expect(thBefore).not.toBeNull();
    expect(tdBefore).not.toBeNull();
    expect(bqBefore).not.toBeNull();

    await React.act(async () => {
      root?.render(
        React.createElement(
          DeskNavContext.Provider,
          { value: nav },
          React.createElement(MarkdownProse, {
            content: SAMPLE_MD,
            className: "tone-b",
            allowOneClickPlanDraft: true,
          }),
        ),
      );
    });

    expect(container?.querySelector("p")).toBe(pBefore);
    expect(container?.querySelector("li")).toBe(liBefore);
    expect(container?.querySelector("table")).toBe(tableBefore);
    expect(container?.querySelector("th")).toBe(thBefore);
    expect(container?.querySelector("td")).toBe(tdBefore);
    expect(container?.querySelector("blockquote")).toBe(bqBefore);
  });

  it("propagates updated DeskNavContext via MarkdownRenderContext without remounting DOM nodes", async () => {
    const nav1 = createNavSpy();
    const nav2 = createNavSpy();

    await React.act(async () => {
      root?.render(
        React.createElement(
          DeskNavContext.Provider,
          { value: nav1.nav },
          React.createElement(MarkdownProse, { content: SAMPLE_MD }),
        ),
      );
    });

    const pBefore = container?.querySelector("p");
    const liBefore = container?.querySelector("li");
    const tdBefore = container?.querySelector("td");
    const bqBefore = container?.querySelector("blockquote");

    const ref101Before = container?.querySelector(
      'button[data-flow-link="entity:VRN-101"]',
    ) as HTMLButtonElement | null;
    expect(ref101Before).not.toBeNull();

    await React.act(async () => {
      ref101Before?.click();
    });
    expect(nav1.openedTasks).toEqual(["VRN-101"]);

    await React.act(async () => {
      root?.render(
        React.createElement(
          DeskNavContext.Provider,
          { value: nav2.nav },
          React.createElement(MarkdownProse, { content: SAMPLE_MD }),
        ),
      );
    });

    expect(container?.querySelector("p")).toBe(pBefore);
    expect(container?.querySelector("li")).toBe(liBefore);
    expect(container?.querySelector("td")).toBe(tdBefore);
    expect(container?.querySelector("blockquote")).toBe(bqBefore);

    for (const code of ["VRN-101", "VRN-102", "VRN-103", "VRN-104", "VRN-105", "VRN-106"]) {
      const btn = container?.querySelector(
        `button[data-flow-link="entity:${code}"]`,
      ) as HTMLButtonElement | null;
      expect(btn).not.toBeNull();
      await React.act(async () => {
        btn?.click();
      });
    }

    expect(nav1.openedTasks).toEqual(["VRN-101"]);
    expect(nav2.openedTasks).toEqual([
      "VRN-101",
      "VRN-102",
      "VRN-103",
      "VRN-104",
      "VRN-105",
      "VRN-106",
    ]);
  });

  it("skips MarkdownProse and ReactMarkdown subtree renders when parent state or className changes", async () => {
    const { nav } = createNavSpy();
    let codeRenderCount = 0;
    let triggerParentUpdate: (() => void) | null = null;
    let setProseClass: ((next: string) => void) | null = null;
    let setProseContent: ((next: string) => void) | null = null;

    const filePreview = {
      link: ({ children }: { children?: React.ReactNode }) =>
        React.createElement("span", null, children),
      code: ({ text }: { text: string }) => {
        codeRenderCount += 1;
        return React.createElement("code", { "data-code-preview": "true" }, text);
      },
    };

    function Parent() {
      const [tick, setTick] = React.useState(0);
      const [cls, setCls] = React.useState("tone-a");
      const [md, setMd] = React.useState("```ts\nconst x = 1;\n```");
      triggerParentUpdate = () => setTick((t) => t + 1);
      setProseClass = setCls;
      setProseContent = setMd;
      return React.createElement(
        "section",
        { "data-tick": String(tick) },
        React.createElement(MarkdownProse, {
          content: md,
          className: cls,
          filePreview,
        }),
      );
    }

    await React.act(async () => {
      root?.render(
        React.createElement(
          DeskNavContext.Provider,
          { value: nav },
          React.createElement(Parent),
        ),
      );
    });

    expect(codeRenderCount).toBe(1);

    // Unrelated parent state updates: React.memo on MarkdownProse bails out.
    await React.act(async () => {
      triggerParentUpdate?.();
    });
    await React.act(async () => {
      triggerParentUpdate?.();
    });
    expect(container?.querySelector("section")?.getAttribute("data-tick")).toBe("2");
    expect(codeRenderCount).toBe(1);

    // className update re-renders MarkdownProse wrapper, but MemoizedReactMarkdown skips re-parsing.
    await React.act(async () => {
      setProseClass?.("tone-b");
    });
    expect(container?.querySelector('[data-slot="markdown-prose"]')?.className).toContain("tone-b");
    expect(codeRenderCount).toBe(1);

    // Content update does re-parse and re-render the code block.
    await React.act(async () => {
      setProseContent?.("```ts\nconst x = 2;\n```");
    });
    expect(codeRenderCount).toBe(2);
    expect(container?.querySelector('[data-code-preview="true"]')?.textContent).toContain("const x = 2;");
  });

  it("keeps filePreview image fallback stable across re-renders", async () => {
    const { nav } = createNavSpy();
    const filePreview = {
      link: ({ children }: { children?: React.ReactNode }) =>
        React.createElement("span", { "data-fp-link": "true" }, children),
      code: ({ text }: { text: string }) =>
        React.createElement("pre", { "data-fp-code": "true" }, text),
    };

    await React.act(async () => {
      root?.render(
        React.createElement(
          DeskNavContext.Provider,
          { value: nav },
          React.createElement(MarkdownProse, {
            content: "![Diagram alt](diagram.png)\n\nHello world",
            filePreview,
            className: "v1",
          }),
        ),
      );
    });

    expect(container?.querySelector("img")).toBeNull();
    const pBefore = container?.querySelector("p");
    const spanBefore = pBefore?.querySelector("span");
    expect(spanBefore?.textContent).toBe("Diagram alt");

    await React.act(async () => {
      root?.render(
        React.createElement(
          DeskNavContext.Provider,
          { value: nav },
          React.createElement(MarkdownProse, {
            content: "![Diagram alt](diagram.png)\n\nHello world",
            filePreview,
            className: "v2",
          }),
        ),
      );
    });

    expect(container?.querySelector("p")).toBe(pBefore);
    expect(container?.querySelector("p span")).toBe(spanBefore);
  });
});
