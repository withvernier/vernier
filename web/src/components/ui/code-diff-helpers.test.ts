import { describe, expect, it } from "bun:test";
import type { Root } from "hast";
import { JSDOM } from "jsdom";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  createLazyLowlightPlugin,
  LAZY_LOWLIGHT_VIRTUAL_ID,
  resolveManualChunk,
} from "../../../vite.config";
import { CodeDiffCard, type DiffLine } from "./code-diff";
import {
  diffViewHighlighter,
  ensureHighlightLanguage,
  processDiffAST,
} from "./code-diff-helpers";

describe("processDiffAST", () => {
  it("converts single-line HAST tokens into indexed SyntaxLine segments", () => {
    const ast: Root = {
      type: "root",
      children: [
        {
          type: "element",
          tagName: "span",
          properties: { className: ["hljs-keyword"] },
          children: [{ type: "text", value: "const" }],
        },
        { type: "text", value: " x = " },
        {
          type: "element",
          tagName: "span",
          properties: { className: ["hljs-number"] },
          children: [{ type: "text", value: "42" }],
        },
      ],
    };

    const { syntaxFileObject, syntaxFileLineNumber } = processDiffAST(ast);
    expect(syntaxFileLineNumber).toBe(1);
    expect(syntaxFileObject[1].value).toBe("const x = 42");
    expect(syntaxFileObject[1].valueLength).toBe(12);
    expect(syntaxFileObject[1].nodeList.map((entry) => ({
      value: entry.node.value,
      start: entry.node.startIndex,
      end: entry.node.endIndex,
      classes: entry.wrapper?.properties?.className,
    }))).toEqual([
      { value: "const", start: 0, end: 4, classes: ["hljs-keyword"] },
      { value: " x = ", start: 5, end: 9, classes: undefined },
      { value: "42", start: 10, end: 11, classes: ["hljs-number"] },
    ]);
  });

  it("splits multiline tokens across lines while preserving wrapper classes and trailing newlines", () => {
    const ast: Root = {
      type: "root",
      children: [
        {
          type: "element",
          tagName: "span",
          properties: { className: ["hljs-comment"] },
          children: [{ type: "text", value: "/* line 1\nline 2 */\n" }],
        },
      ],
    };

    const { syntaxFileObject, syntaxFileLineNumber } = processDiffAST(ast);
    expect(syntaxFileLineNumber).toBe(3);
    expect(syntaxFileObject[1].value).toBe("/* line 1\n");
    expect(syntaxFileObject[2].value).toBe("line 2 */\n");
    expect(syntaxFileObject[3].value).toBe("");
    expect(syntaxFileObject[1].nodeList[0].wrapper?.properties?.className).toEqual(["hljs-comment"]);
    expect(syntaxFileObject[2].nodeList[0].wrapper?.properties?.className).toEqual(["hljs-comment"]);
  });

  it("handles an empty AST without failing", () => {
    expect(processDiffAST({ type: "root", children: [] })).toEqual({
      syntaxFileObject: {},
      syntaxFileLineNumber: 1,
    });
  });
});

describe("diffViewHighlighter", () => {
  it("stays lazy without eagerly registering all 190+ highlight.js grammars", () => {
    expect(diffViewHighlighter.name).toBe("lazy-lowlight");
    expect(diffViewHighlighter.type).toBe("class");
    expect(diffViewHighlighter.getHighlighterEngine().listLanguages().length).toBeLessThan(50);
    expect(diffViewHighlighter.hasRegisteredCurrentLang("unknown-lang")).toBe(false);
    expect(diffViewHighlighter.getAST("plain text", "notes.unknown", "unknown")).toBeUndefined();
  });

  it("highlights registered languages, supports aliases, and respects ignore lists", async () => {
    expect(await ensureHighlightLanguage("src/example.ts")).toBe(true);
    expect(diffViewHighlighter.hasRegisteredCurrentLang("typescript")).toBe(true);
    expect(diffViewHighlighter.hasRegisteredCurrentLang("tsx")).toBe(true);

    const ast = diffViewHighlighter.getAST('const answer = "yes";\n', "src/example.ts", "ts");
    expect(ast?.type).toBe("root");
    const processed = diffViewHighlighter.processAST(ast);
    expect(processed.syntaxFileLineNumber).toBe(2);
    expect(processed.syntaxFileObject[1].value).toBe('const answer = "yes";\n');
    expect(
      processed.syntaxFileObject[1].nodeList.some((n) =>
        n.wrapper?.properties?.className?.includes("hljs-keyword"),
      ),
    ).toBe(true);

    const prevMax = diffViewHighlighter.maxLineToIgnoreSyntax;
    const prevIgnore = [...diffViewHighlighter.ignoreSyntaxHighlightList];
    try {
      diffViewHighlighter.setMaxLineToIgnoreSyntax(500);
      expect(diffViewHighlighter.maxLineToIgnoreSyntax).toBe(500);
      diffViewHighlighter.setIgnoreSyntaxHighlightList([/\.generated\.ts$/, "skip.ts"]);
      expect(diffViewHighlighter.getAST("const a = 1;", "api.generated.ts", "typescript")).toBeUndefined();
      expect(diffViewHighlighter.getAST("const a = 1;", "skip.ts", "typescript")).toBeUndefined();
    } finally {
      diffViewHighlighter.setMaxLineToIgnoreSyntax(prevMax);
      diffViewHighlighter.setIgnoreSyntaxHighlightList(prevIgnore);
    }
  });

  it("wires lazy-lowlight into CodeDiffCard DiffView for loaded languages and stays plain for unknown ones", async () => {
    expect(await ensureHighlightLanguage("src/widget.ts")).toBe(true);
    const lines: DiffLine[] = [
      { type: "hunk", text: "@@ -1,1 +1,1 @@" },
      { type: "del", oldLine: 1, text: 'const prev = "old";' },
      { type: "add", newLine: 1, text: 'const next = "new";' },
    ];

    for (const mode of ["unified", "split"] as const) {
      const tsHtml = renderToStaticMarkup(
        React.createElement(CodeDiffCard, {
          filePath: "src/widget.ts",
          additions: 1,
          deletions: 1,
          lines,
          mode,
        }),
      );
      const tsDoc = JSDOM.fragment(tsHtml);
      const view = tsDoc.querySelector('[data-component="git-diff-view"]');
      expect(view?.getAttribute("data-highlighter")).toBe("lazy-lowlight");
      expect(tsHtml).toContain("hljs-keyword");
      expect(tsHtml).toContain("hljs-string");
    }

    const txtHtml = renderToStaticMarkup(
      React.createElement(CodeDiffCard, {
        filePath: "notes.txt",
        additions: 1,
        deletions: 1,
        lines,
        mode: "unified",
      }),
    );
    const txtDoc = JSDOM.fragment(txtHtml);
    const txtView = txtDoc.querySelector('[data-component="git-diff-view"]');
    expect(txtView).toBeTruthy();
    expect(txtView?.getAttribute("data-highlighter")).toBe("");
    expect(txtHtml).not.toContain("hljs-keyword");
  });
});

describe("vite lazy lowlight plugin and chunk routing", () => {
  it("aliases @git-diff-view/lowlight to the lightweight lazy shim", () => {
    const plugin = createLazyLowlightPlugin();
    const resolveId = typeof plugin.resolveId === "function" ? plugin.resolveId : plugin.resolveId?.handler;
    const load = typeof plugin.load === "function" ? plugin.load : plugin.load?.handler;
    expect(resolveId?.call({} as never, "@git-diff-view/lowlight", undefined, { attributes: {}, isEntry: false })).toBe(
      LAZY_LOWLIGHT_VIRTUAL_ID,
    );
    expect(resolveId?.call({} as never, "lowlight", undefined, { attributes: {}, isEntry: false })).toBeNull();

    const code = load?.call({} as never, LAZY_LOWLIGHT_VIRTUAL_ID);
    expect(typeof code).toBe("string");
    expect(code).toContain("diffViewHighlighter");
    expect(code).toContain("processDiffAST");
    expect(code).toContain("export const highlighter");
    expect(code).not.toContain("lowlight/lib/all");
  });

  it("isolates @git-diff-view vendor packages in vendor-diff-view and keeps highlight.js grammars lazy", () => {
    expect(resolveManualChunk("/repo/web/node_modules/@git-diff-view/react/dist/esm/index.mjs")).toBe("vendor-diff-view");
    expect(resolveManualChunk("/repo/web/node_modules/@git-diff-view/core/dist/esm/index.mjs")).toBe("vendor-diff-view");
    expect(resolveManualChunk("/repo/web/node_modules/fast-diff/diff.js")).toBe("vendor-diff-view");
    expect(resolveManualChunk("/repo/web/node_modules/reactivity-store/dist/esm/index.mjs")).toBe("vendor-diff-view");
    expect(resolveManualChunk("/repo/web/node_modules/lowlight/lib/index.js")).toBe("vendor-highlight");
    expect(resolveManualChunk("/repo/web/node_modules/highlight.js/lib/core.js")).toBe("vendor-highlight");
    expect(resolveManualChunk("/repo/web/node_modules/highlight.js/lib/languages/typescript.js")).toBeUndefined();
    expect(resolveManualChunk("/repo/web/node_modules/highlight.js/es/languages/go.js")).toBeUndefined();
  });
});
