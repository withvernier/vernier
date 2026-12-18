import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { CodeDiffCard, DIFF_VIRTUAL_THRESHOLD } from "./code-diff";

describe("diff column layout", () => {
  for (const virtual of [false, true]) {
    const lines = [
      { type: "hunk" as const, text: "@@ -1 +1 @@" },
      ...Array.from({ length: virtual ? DIFF_VIRTUAL_THRESHOLD + 1 : 2 }, (_, index) => ({
        type: "ctx" as const,
        text: "const value = resources;",
        oldLine: index + 1,
        newLine: index + 1,
      })),
    ];
    for (const mode of ["unified", "split"] as const) {
      it(`sizes ${mode} gutters independently of the first row (virtual=${virtual})`, () => {
        const html = renderToStaticMarkup(
          <CodeDiffCard filePath="demo.ts" lines={lines} additions={1} deletions={1} mode={mode} wrap />,
        );
        expect(html).toContain(`data-diff-virtualized="${virtual}"`);
        const columns = html.match(/<colgroup>(.*?)<\/colgroup>/)?.[1] ?? "";
        const widths = Array.from(columns.matchAll(/<col(?: class="([^"]+)")?\s*\/?>/g), (match) => match[1]);
        expect(widths).toEqual(mode === "unified" ? ["w-11", "w-10", undefined] : ["w-10", undefined, "w-11", undefined]);
        expect(html).not.toContain("w-[45%]");
      });
    }
  }
});

describe("diff comment controls", () => {
  for (const mode of ["unified", "split"] as const) {
    it(`keeps the ${mode} comment button focusable within its own line`, () => {
      const html = renderToStaticMarkup(
        <CodeDiffCard
          filePath="demo.ts"
          lines={[{ type: "ctx", text: "const value = 1;", oldLine: 1, newLine: 1 }]}
          additions={0}
          deletions={0}
          mode={mode}
          onAddComment={() => {}}
        />,
      );

      expect(html).toMatch(/<tr[^>]*class="[^"]*group\/diff-comment[^"]*">.*<button type="button" aria-expanded="false"[^>]*aria-label="Оставить замечание к строке"/);
      expect(html).toContain("focus-visible:opacity-100");
      expect(html).toContain("group-hover/diff-comment:opacity-100");
      expect(html).toContain("[@media(hover:none)]:group-active/diff-comment:opacity-100");
    });
  }
});
