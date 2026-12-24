import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import {
  CodeDiffAnnotationsProvider,
  CodeDiffCard,
  DIFF_VIRTUAL_THRESHOLD,
  type DiffLine,
  type DiffLineAnnotation,
} from "./code-diff";
import { buildSplitRows } from "./code-diff-helpers";

it("pairs split changes in order within each change block", () => {
  const lines: DiffLine[] = [
    { type: "hunk", text: "@@ -1,4 +1,3 @@" },
    { type: "del", text: "first deletion" },
    { type: "del", text: "second deletion" },
    { type: "add", text: "replacement" },
    { type: "del", text: "next change block" },
    { type: "ctx", text: "context" },
    { type: "add", text: "before next hunk" },
    { type: "hunk", text: "@@ -8 +7,2 @@" },
    { type: "del", text: "old content" },
    { type: "add", text: "new content" },
    { type: "add", text: "extra content" },
  ];

  expect(buildSplitRows(lines).map((row) =>
    row.kind === "hunk" ? row.hunkIdx : [row.left?.index, row.right?.index],
  )).toEqual([
    0,
    [1, 3],
    [2, undefined],
    [4, undefined],
    [5, 5],
    [undefined, 6],
    7,
    [8, 9],
    [undefined, 10],
  ]);
});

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

describe("diff lineAnnotations", () => {
  const annotations = new Map<number, DiffLineAnnotation[]>([
    [
      2,
      [
        {
          id: "mut-survived-1",
          label: "mutant survived",
          detail: "< -> <=",
          tone: "danger",
          status: "survived",
          kind: "rel_op",
          original: "<",
          mutated: "<=",
        },
      ],
    ],
    [
      3,
      [
        {
          id: "mut-timeout-1",
          label: "mutant timeout",
          detail: "true -> false",
          tone: "warning",
          status: "timeout",
          kind: "bool_lit",
          original: "true",
          mutated: "false",
        },
      ],
    ],
  ]);

  for (const virtual of [false, true]) {
    const padding = virtual
      ? Array.from({ length: DIFF_VIRTUAL_THRESHOLD }, (_, idx) => ({
          type: "ctx" as const,
          oldLine: idx + 10,
          newLine: idx + 10,
          text: `const pad${idx} = ${idx};`,
        }))
      : [];
    const lines = [
      { type: "hunk" as const, text: "@@ -1,3 +1,3 @@" },
      { type: "del" as const, oldLine: 2, text: "if (a < b) {" },
      { type: "add" as const, newLine: 2, text: "if (a < limit) {" },
      { type: "add" as const, newLine: 3, text: "  return true;" },
      ...padding,
    ];

    for (const mode of ["unified", "split"] as const) {
      it(`renders adaptive OKLCH badges for matching new lines in ${mode} mode (virtual=${virtual})`, () => {
        const html = renderToStaticMarkup(
          <CodeDiffCard
            filePath="gate/gate.go"
            lines={lines}
            additions={2}
            deletions={1}
            mode={mode}
            lineAnnotations={annotations}
          />,
        );

        expect(html).toContain('data-has-line-annotation="true"');
        expect(html).toContain('data-diff-line-annotation="danger"');
        expect(html).toContain('data-diff-line-annotation="warning"');
        expect(html).toContain("var(--danger-border)");
        expect(html).toContain("var(--warning-border)");
        expect(html).toContain("mutant survived");
        expect(html).toContain("&lt; -&gt; &lt;=");
        expect(html).toContain("mutant timeout");
        expect(html).toContain("true -&gt; false");
        // Deleted line 2 has no newLine so survived badge renders exactly once.
        expect(html.match(/data-diff-annotation-status="survived"/g)?.length).toBe(1);
      });
    }
  }

  it("reads file annotations from CodeDiffAnnotationsProvider when lineAnnotations prop is omitted", () => {
    const byFile = new Map<string, ReadonlyMap<number, readonly DiffLineAnnotation[]>>([
      ["gate/gate.go", annotations],
    ]);
    const html = renderToStaticMarkup(
      <CodeDiffAnnotationsProvider value={byFile}>
        <CodeDiffCard
          filePath="./gate/gate.go"
          lines={[{ type: "add", newLine: 2, text: "if (a < limit) {" }]}
          additions={1}
          deletions={0}
        />
      </CodeDiffAnnotationsProvider>,
    );
    expect(html).toContain('data-diff-line-annotation="danger"');
    expect(html).toContain("mutant survived");
  });
});
