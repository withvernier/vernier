import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  MarkdownProse,
  handleMarkdownLinkClick,
  resolveMarkdownLink,
  type MarkdownLinkClickEvent,
} from "@/components/ui/markdown";
import { DeskNavContext, type DeskNavigator } from "@/lib/nav-graph";

function createMockNav() {
  const openedTasks: string[] = [];
  const openedKnowledge: Array<{ docQuery?: string; mode?: "catalog" | "search" | "zones" }> = [];
  const nav: DeskNavigator = {
    openTask: (code) => openedTasks.push(code),
    openTaskThread: () => {},
    openReview: () => {},
    openKnowledge: (opts) => openedKnowledge.push(opts),
  };
  return { nav, openedTasks, openedKnowledge };
}

function createClickEvent() {
  let defaultPrevented = false;
  let propagationStopped = false;
  const event: MarkdownLinkClickEvent = {
    preventDefault: () => {
      defaultPrevented = true;
    },
    stopPropagation: () => {
      propagationStopped = true;
    },
  };
  return {
    event,
    isDefaultPrevented: () => defaultPrevented,
    isPropagationStopped: () => propagationStopped,
  };
}

describe("resolveMarkdownLink", () => {
  it("classifies VRN task links (bare, hash, and URL ending in #VRN-N)", () => {
    expect(resolveMarkdownLink("VRN-426")).toEqual({ kind: "task", code: "VRN-426" });
    expect(resolveMarkdownLink("#VRN-426")).toEqual({ kind: "task", code: "VRN-426" });
    expect(resolveMarkdownLink("vrn-42")).toEqual({ kind: "task", code: "VRN-42" });
    expect(resolveMarkdownLink("http://127.0.0.1:8791/#VRN-426")).toEqual({
      kind: "task",
      code: "VRN-426",
    });
    expect(resolveMarkdownLink("https://vernier.local/desk#vrn-99")).toEqual({
      kind: "task",
      code: "VRN-99",
    });
  });

  it("classifies ADR, OpenSpec, and relative/repo .md links as knowledge docs", () => {
    expect(resolveMarkdownLink("ADR-0021")).toEqual({ kind: "doc", docQuery: "ADR-0021" });
    expect(resolveMarkdownLink("#ADR-0021")).toEqual({ kind: "doc", docQuery: "ADR-0021" });
    expect(resolveMarkdownLink("./ADR-0021.md")).toEqual({ kind: "doc", docQuery: "ADR-0021" });
    expect(resolveMarkdownLink("./ADR-0021-chief.md")).toEqual({
      kind: "doc",
      docQuery: "ADR-0021",
    });
    expect(resolveMarkdownLink("../docs/adr/ADR-0014.md")).toEqual({
      kind: "doc",
      docQuery: "ADR-0014",
    });
    expect(resolveMarkdownLink("openspec/specs/mail/spec.md")).toEqual({
      kind: "doc",
      docQuery: "openspec/specs/mail",
    });
    expect(resolveMarkdownLink("../openspec/specs/mail/spec.md#rules")).toEqual({
      kind: "doc",
      docQuery: "openspec/specs/mail",
    });
    expect(resolveMarkdownLink("../docs/agent.md")).toEqual({
      kind: "doc",
      docQuery: "docs/agent.md",
    });
    expect(resolveMarkdownLink("docs/guide.md#intro")).toEqual({
      kind: "doc",
      docQuery: "docs/guide.md",
    });
  });

  it("classifies external http/https URLs as external without hijacking remote .md links", () => {
    expect(resolveMarkdownLink("https://example.com/docs")).toEqual({
      kind: "external",
      href: "https://example.com/docs",
    });
    expect(resolveMarkdownLink("http://example.org/path")).toEqual({
      kind: "external",
      href: "http://example.org/path",
    });
    expect(resolveMarkdownLink("https://github.com/org/repo/blob/main/README.md")).toEqual({
      kind: "external",
      href: "https://github.com/org/repo/blob/main/README.md",
    });
  });

  it("blocks fragment-only, relative code paths, protocol-relative, and file:// URLs", () => {
    for (const href of [
      "#section-1",
      "internal/desk/http.go",
      "web/src/components/ui/markdown.tsx",
      "macos/VernierApp.swift",
      "./scripts/check.sh",
      "internal/desk/ADR-0021.go",
      "file:///Users/me/repo/internal/desk/http.go",
      "file:///Users/me/repo/README.md",
      "//evil.example/readme.md",
      "",
    ]) {
      expect(resolveMarkdownLink(href).kind).toBe("blocked");
    }
    expect(resolveMarkdownLink(undefined)).toEqual({ kind: "blocked", href: "" });
  });
});

describe("handleMarkdownLinkClick", () => {
  it("prevents default navigation and calls nav.openTask for VRN links", () => {
    const { nav, openedTasks, openedKnowledge } = createMockNav();
    const click = createClickEvent();

    handleMarkdownLinkClick(resolveMarkdownLink("#VRN-426"), click.event, nav);

    expect(click.isDefaultPrevented()).toBe(true);
    expect(click.isPropagationStopped()).toBe(true);
    expect(openedTasks).toEqual(["VRN-426"]);
    expect(openedKnowledge).toEqual([]);
  });

  it("prevents default navigation and calls nav.openKnowledge for ADR, OpenSpec, and .md links", () => {
    const { nav, openedTasks, openedKnowledge } = createMockNav();

    for (const [href, expected] of [
      ["./ADR-0021.md", "ADR-0021"],
      ["openspec/specs/mail/spec.md", "openspec/specs/mail"],
      ["../docs/agent.md", "docs/agent.md"],
    ] as const) {
      const click = createClickEvent();
      handleMarkdownLinkClick(resolveMarkdownLink(href), click.event, nav);
      expect(click.isDefaultPrevented()).toBe(true);
      expect(click.isPropagationStopped()).toBe(true);
      expect(openedKnowledge.at(-1)).toEqual({ docQuery: expected });
    }
    expect(openedTasks).toEqual([]);
  });

  it("prevents default navigation without leaving / for relative code paths, fragments, and file://", () => {
    const { nav, openedTasks, openedKnowledge } = createMockNav();

    for (const href of [
      "internal/desk/http.go",
      "web/src/app.tsx",
      "macos/VernierApp.swift",
      "./local-script.sh",
      "#details",
      "file:///Users/me/repo/http.go",
    ]) {
      const click = createClickEvent();
      handleMarkdownLinkClick(resolveMarkdownLink(href), click.event, nav);
      expect(click.isDefaultPrevented()).toBe(true);
      expect(click.isPropagationStopped()).toBe(true);
    }

    // Still prevents default safely when DeskNavContext is null.
    const nullNavClick = createClickEvent();
    handleMarkdownLinkClick(resolveMarkdownLink("internal/desk/http.go"), nullNavClick.event, null);
    expect(nullNavClick.isDefaultPrevented()).toBe(true);
    expect(nullNavClick.isPropagationStopped()).toBe(true);

    expect(openedTasks).toEqual([]);
    expect(openedKnowledge).toEqual([]);
  });

  it("does not prevent default navigation for external http(s) links", () => {
    const { nav, openedTasks, openedKnowledge } = createMockNav();
    const click = createClickEvent();

    handleMarkdownLinkClick(resolveMarkdownLink("https://example.com/guide"), click.event, nav);

    expect(click.isDefaultPrevented()).toBe(false);
    expect(click.isPropagationStopped()).toBe(true);
    expect(openedTasks).toEqual([]);
    expect(openedKnowledge).toEqual([]);
  });
});

describe("MarkdownProse safe link rendering", () => {
  it("renders safe anchors for VRN, ADR/.md, external http(s), and blocked local paths", () => {
    const { nav } = createMockNav();
    const md = [
      "- [VRN-426](VRN-426)",
      "- [ADR-0021](./ADR-0021.md)",
      "- [Spec](openspec/specs/mail/spec.md)",
      "- [Guide](../docs/agent.md)",
      "- [External](https://example.com/docs)",
      "- [Code](internal/desk/http.go)",
      "- [Local](file:///Users/me/http.go)",
      "- [Anchor](#overview)",
    ].join("\n");

    const html = renderToStaticMarkup(
      React.createElement(
        DeskNavContext.Provider,
        { value: nav },
        React.createElement(MarkdownProse, { content: md }),
      ),
    );

    expect(html).toContain('href="#VRN-426"');
    expect(html).toContain('data-flow-link="entity:VRN-426"');
    expect(html).toContain('data-markdown-link-kind="task"');
    // Link text containing VRN-426 / ADR-0021 must not produce a nested <button> inside <a>.
    expect(html).not.toContain("<button");

    expect(html).toContain('href="#doc:ADR-0021"');
    expect(html).toContain('href="#doc:openspec/specs/mail"');
    expect(html).toContain('href="#doc:docs/agent.md"');
    expect(html).toContain('data-markdown-link-kind="doc"');

    expect(html).toContain(
      'href="https://example.com/docs" target="_blank" rel="noopener noreferrer" data-markdown-link-kind="external"',
    );

    expect(html).toContain('href="#" data-markdown-link-kind="blocked" title="internal/desk/http.go"');
    expect(html).toContain('href="#overview" data-markdown-link-kind="blocked"');
    expect(html).not.toContain('href="internal/desk/http.go"');
    expect(html).not.toContain('href="file://');
  });
});
