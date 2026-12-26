import { describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { resolveManualChunk } from "../../../vite.config";
import { CodeDiffCard, type DiffLine } from "./code-diff";
import { ensureHighlightLanguage, fileLanguage, renderHighlightedCode } from "./code-diff-helpers";

describe("CodeDiffCard @pierre/diffs adapter and lazy highlighting", () => {
  it("resolves languages lazily without eagerly loading highlight.js grammars", async () => {
    expect(fileLanguage("src/example.ts")).toBe("typescript");
    expect(fileLanguage("notes.unknown")).toBeUndefined();
    expect(await ensureHighlightLanguage("src/example.ts")).toBe(true);
    const rendered = renderHighlightedCode('const answer = "yes";', "src/example.ts");
    const html = renderToStaticMarkup(React.createElement("code", null, rendered));
    expect(html).toContain('data-code-token="keyword"');
    expect(html).toContain('data-code-token="string"');
  });

  it("renders @pierre/diffs container in unified and split modes for valid patches", () => {
    const lines: DiffLine[] = [
      { type: "hunk", text: "@@ -1,1 +1,1 @@" },
      { type: "del", oldLine: 1, text: 'const prev = "old";' },
      { type: "add", newLine: 1, text: 'const next = "new";' },
    ];

    for (const mode of ["unified", "split"] as const) {
      const html = renderToStaticMarkup(
        React.createElement(CodeDiffCard, {
          filePath: "src/widget.ts",
          additions: 1,
          deletions: 1,
          lines,
          mode,
        }),
      );
      const doc = JSDOM.fragment(html);
      const view = doc.querySelector('[data-component="pierre-diff-view"]');
      expect(view).toBeTruthy();
      expect(view?.getAttribute("data-diff-mode")).toBe(mode);
      expect(view?.querySelector("diffs-container")).toBeTruthy();
      expect(html).toContain(`data-diff-style="${mode}"`);
      expect(html).toContain("const prev = &quot;old&quot;;");
      expect(html).toContain("const next = &quot;new&quot;;");
    }
  });
});

describe("vite chunk routing for @pierre/diffs and highlighters", () => {
  it("isolates @pierre/diffs and Shiki core in vendor-diff-view while keeping grammars lazy", () => {
    expect(resolveManualChunk("/repo/web/node_modules/@pierre/diffs/dist/index.js")).toBe("vendor-diff-view");
    expect(resolveManualChunk("/repo/web/node_modules/@pierre/diffs/dist/react/index.js")).toBe("vendor-diff-view");
    expect(resolveManualChunk("/repo/web/node_modules/@pierre/theme/dist/index.js")).toBe("vendor-diff-view");
    expect(resolveManualChunk("/repo/web/node_modules/@shikijs/core/dist/index.mjs")).toBe("vendor-diff-view");
    expect(resolveManualChunk("/repo/web/node_modules/@shikijs/langs/dist/typescript.mjs")).toBeUndefined();
    expect(resolveManualChunk("/repo/web/node_modules/@shikijs/themes/dist/github-dark.mjs")).toBeUndefined();
    expect(resolveManualChunk("/repo/web/node_modules/lowlight/lib/index.js")).toBe("vendor-highlight");
    expect(resolveManualChunk("/repo/web/node_modules/highlight.js/lib/core.js")).toBe("vendor-highlight");
    expect(resolveManualChunk("/repo/web/node_modules/highlight.js/lib/languages/typescript.js")).toBeUndefined();
    expect(resolveManualChunk("/repo/web/node_modules/highlight.js/es/languages/go.js")).toBeUndefined();
  });
});
