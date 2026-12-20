import { afterEach, beforeEach, describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { MermaidConfig } from "mermaid";
import { MarkdownProse } from "@/components/ui/markdown";
import {
  MermaidBlock,
  buildMermaidConfig,
  clearMermaidCache,
  renderMermaidToSafeSvg,
  sanitizeCssText,
  sanitizeMermaidSvg,
  type MermaidRuntime,
} from "@/components/ui/mermaid-block";
import { overrideGlobals } from "./with-window";

const jsdom = new JSDOM("<!doctype html><html><body></body></html>");
let restoreDom: (() => void) | null = null;

beforeEach(() => {
  const { window } = jsdom;
  restoreDom = overrideGlobals({
    window,
    document: window.document,
    DOMParser: window.DOMParser,
    XMLSerializer: window.XMLSerializer,
  });
});

afterEach(() => {
  restoreDom?.();
  restoreDom = null;
  clearMermaidCache();
});

describe("Mermaid configuration & strict CSP security", () => {
  it("enforces securityLevel=strict, htmlLabels=false, startOnLoad=false, and suppressErrorRendering in both themes", () => {
    const light = buildMermaidConfig("light");
    const dark = buildMermaidConfig("dark");

    for (const cfg of [light, dark]) {
      expect(cfg.startOnLoad).toBe(false);
      expect(cfg.securityLevel).toBe("strict");
      expect(cfg.htmlLabels).toBe(false);
      expect(cfg.suppressErrorRendering).toBe(true);
      expect(cfg.flowchart?.htmlLabels).toBe(false);
      expect(cfg.theme).toBe("base");
      expect(cfg.secure).toContain("securityLevel");
      expect(cfg.secure).toContain("htmlLabels");
      expect(cfg.secure).toContain("suppressErrorRendering");
    }

    expect(light.themeVariables?.darkMode).toBe(false);
    expect(dark.themeVariables?.darkMode).toBe(true);
    expect(light.themeVariables?.background).not.toBe(dark.themeVariables?.background);
    expect(light.themeVariables?.primaryColor).not.toBe(dark.themeVariables?.primaryColor);
    expect(light.themeVariables?.textColor).not.toBe(dark.themeVariables?.textColor);
  });

  it("sanitizes unsafe SVG elements, event handlers, external URLs, and CSS imports while preserving valid diagram markup", () => {
    const malicious = [
      '<div>prefix</div>',
      '<svg id="m1" onload="alert(1)" viewBox="0 0 100 50">',
      '<style>@import url("https://evil.example/a.css"); .edge { marker-end: url(#arrow-1); background: url(https://evil.example/x.png); }</style>',
      '<defs><marker id="arrow-1"><path d="M0,0 L10,5 L0,10 z"/></marker></defs>',
      '<script>alert("xss")</script>',
      '<foreignObject width="50" height="20"><body xmlns="http://www.w3.org/1999/xhtml"><img src="x" onerror="alert(2)"/></body></foreignObject>',
      '<a href="javascript:alert(3)" xlink:href="https://phish.example"><rect width="40" height="20" onclick="steal()"/></a>',
      '<use href="#arrow-1" xlink:href="#arrow-1"/>',
      '<g style="fill: url(#grad1); background-image: url(data:image/svg+xml,abc);"><text>Safe&nbsp;Label</text></g>',
      '</svg>',
      '<script>trailing()</script>',
    ].join("");

    const safe = sanitizeMermaidSvg(malicious);

    expect(safe.startsWith("<svg")).toBe(true);
    expect(safe.endsWith("</svg>")).toBe(true);
    expect(safe).toContain('xmlns="http://www.w3.org/2000/svg"');
    expect(safe).toContain('xmlns:xlink="http://www.w3.org/1999/xlink"');
    expect(safe).not.toContain("<script");
    expect(safe).not.toContain("<foreignObject");
    expect(safe).not.toContain("onload=");
    expect(safe).not.toContain("onclick=");
    expect(safe).not.toContain("onerror=");
    expect(safe).not.toContain("javascript:");
    expect(safe).not.toContain("https://evil.example");
    expect(safe).not.toContain("https://phish.example");
    expect(safe).not.toContain("data:image");
    expect(safe).not.toContain("@import");
    expect(safe).not.toContain("&nbsp;");
    expect(safe).toContain("&#160;");
    expect(safe).toContain("url(#arrow-1)");
    expect(safe).toContain("url(#grad1)");
    expect(safe).toContain('href="#arrow-1"');
    expect(safe).toContain("<text>Safe&#160;Label</text>");
  });

  it("sanitizes CSS text against external url(), @import, and legacy IE expressions", () => {
    const cleaned = sanitizeCssText(
      '@import url("https://cdn.example/font.css"); .a { fill: url(#grad-a); background: url("https://evil.example/bg.png"); width: expression(alert(1)); }',
    );
    expect(cleaned).toContain("url(#grad-a)");
    expect(cleaned).not.toContain("@import");
    expect(cleaned).not.toContain("https://evil.example");
    expect(cleaned).not.toContain("expression(");
  });

  it("rejects non-SVG output from renderer", () => {
    expect(() => sanitizeMermaidSvg("<div>not svg</div>")).toThrow();
  });

  it("strips external <use> hrefs and emits XML-valid SVG parseable without parsererror", () => {
    const svg = [
      '<svg viewBox="0 0 120 40">',
      '<style>.edge > path { stroke: #333; background: url(https://evil.example/bg.png); }</style>',
      '<use href="https://evil.example/sprite.svg#icon" xlink:href="javascript:alert(1)"/>',
      '<use href="#local-marker"/>',
      '<text>A &amp; B</text>',
      "</svg>",
    ].join("");
    const safe = sanitizeMermaidSvg(svg);
    expect(safe).not.toContain("https://evil.example");
    expect(safe).not.toContain("javascript:");
    expect(safe).toContain('href="#local-marker"');
    const parsed = new DOMParser().parseFromString(safe, "image/svg+xml");
    expect(parsed.querySelector("parsererror")).toBeNull();
    expect(parsed.documentElement?.localName.toLowerCase()).toBe("svg");
  });
});

describe("renderMermaidToSafeSvg pipeline", () => {
  it("lazy-loads mermaid, applies strict light/dark config, and sanitizes returned SVG", async () => {
    const configs: MermaidConfig[] = [];
    const calls: Array<{ id: string; text: string }> = [];

    const mockRuntime: MermaidRuntime = {
      initialize(cfg) {
        configs.push(cfg);
      },
      async render(id, text) {
        calls.push({ id, text });
        return {
          svg: `<svg id="${id}" onclick="boom()"><g><text>${text}</text></g><script>bad()</script></svg>`,
        };
      },
    };

    const loader = async () => mockRuntime;

    const lightSvg = await renderMermaidToSafeSvg("flowchart LR\n  A --> B", "light", loader);
    const darkSvg = await renderMermaidToSafeSvg("flowchart LR\n  A --> B", "dark", loader);

    expect(calls).toHaveLength(2);
    expect(configs).toHaveLength(2);
    expect(configs[0]?.securityLevel).toBe("strict");
    expect(configs[0]?.htmlLabels).toBe(false);
    expect(configs[0]?.themeVariables?.darkMode).toBe(false);
    expect(configs[1]?.themeVariables?.darkMode).toBe(true);

    expect(lightSvg).toContain("<svg");
    expect(lightSvg).not.toContain("<script");
    expect(lightSvg).not.toContain("onclick=");
    expect(darkSvg).toContain("<svg");
    expect(darkSvg).not.toContain("<script");
  });

  it("propagates syntax errors cleanly and rejects empty blocks", async () => {
    const failingRuntime: MermaidRuntime = {
      initialize() {},
      async render() {
        throw new Error("Syntax error in text\nParse error on line 2");
      },
    };

    let syntaxErr: unknown = null;
    try {
      await renderMermaidToSafeSvg("flowchart LR\n  A ---> ???", "light", async () => failingRuntime);
    } catch (err) {
      syntaxErr = err;
    }
    expect(syntaxErr).toBeInstanceOf(Error);
    expect((syntaxErr as Error).message).toContain("Syntax error in text");

    let emptyErr: unknown = null;
    try {
      await renderMermaidToSafeSvg("   \n  ", "light", async () => failingRuntime);
    } catch (err) {
      emptyErr = err;
    }
    expect(emptyErr).toBeInstanceOf(Error);
    expect((emptyErr as Error).message).toContain("Пустой блок Mermaid");
  });
});

describe("MarkdownProse & MermaidBlock rendering", () => {
  it("renders fenced language-mermaid blocks with MermaidBlock controls while leaving other code blocks intact", () => {
    const md = [
      "# Архитектура",
      "",
      "```mermaid",
      "flowchart LR",
      "  A[Почта] --> B[Desk]",
      "```",
      "",
      "```ts",
      "const x = 1;",
      "```",
    ].join("\n");

    const html = renderToStaticMarkup(React.createElement(MarkdownProse, { content: md }));

    expect(html).toContain('data-slot="mermaid-block"');
    expect(html).toContain('data-mermaid-toggle="diagram"');
    expect(html).toContain('data-mermaid-toggle="code"');
    expect(html).toContain("Диаграмма");
    expect(html).toContain("Код");
    expect(html).toContain("Копировать");
    expect(html).toContain('class="language-ts"');
    expect(html).not.toContain('class="language-mermaid"');
  });

  it("keeps vrn-plan blocks working alongside mermaid blocks in the same Markdown document", () => {
    const md = [
      "```mermaid",
      "sequenceDiagram",
      "  A->>B: ping",
      "```",
      "",
      "```vrn-plan",
      '[{"text":"Шаг 1","paths":["web/src/components/ui/markdown.tsx"]}]',
      "```",
    ].join("\n");

    const html = renderToStaticMarkup(React.createElement(MarkdownProse, { content: md }));

    expect(html).toContain('data-slot="mermaid-block"');
    expect(html).toContain('data-slot="vrn-plan-draft"');
  });

  it("renders Code mode and syntax-error fallback with raw source cleanly in light and dark themes", () => {
    const codeHtml = renderToStaticMarkup(
      React.createElement(MermaidBlock, {
        code: "flowchart TD\n  A --> B\n",
        initialView: "code",
        theme: "dark",
      }),
    );
    expect(codeHtml).toContain('data-mermaid-view="code"');
    expect(codeHtml).toContain('data-mermaid-theme="dark"');
    expect(codeHtml).toContain('data-slot="mermaid-code"');
    expect(codeHtml).toContain("flowchart TD");

    const errorHtml = renderToStaticMarkup(
      React.createElement(MermaidBlock, {
        code: "flowchart LR\n  A ===> ???",
        initialError: "Syntax error on line 2",
        theme: "light",
      }),
    );
    expect(errorHtml).toContain('data-mermaid-state="error"');
    expect(errorHtml).toContain('data-slot="mermaid-fallback"');
    expect(errorHtml).toContain("Ошибка синтаксиса");
    expect(errorHtml).toContain("Не удалось отрисовать диаграмму Mermaid");
    expect(errorHtml).toContain("Syntax error on line 2");
    expect(errorHtml).toContain("A ===&gt; ???");
  });
});
