import { describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import { renderToStaticMarkup } from "react-dom/server";
import {
  CodeDiffAnnotationsProvider,
  CodeDiffCard,
  DIFF_VIRTUAL_THRESHOLD,
  type DiffLine,
  type DiffLineAnnotation,
} from "./code-diff";
import { buildSplitRows } from "./code-diff-helpers";

describe("pierre diffs adapter", () => {
  for (const mode of ["unified", "split"] as const) {
    it(`renders ${mode} text hunks with their original line numbers and escapes code`, () => {
      const source = '<img src=x onerror="alert(1)">';
      const lines: DiffLine[] = [
        { type: "hunk", text: "@@ -4,2 +7,2 @@ first" },
        { type: "del", oldLine: 4, text: source },
        { type: "add", newLine: 7, text: "replacement" },
        { type: "ctx", oldLine: 5, newLine: 8, text: " context" },
        { type: "hunk", text: "@@ -30 +33,0 @@ deleted" },
        { type: "del", oldLine: 30, text: "deleted at EOF", noNewline: true },
      ];
      const html = renderToStaticMarkup(
        <CodeDiffCard filePath="demo.txt" additions={1} deletions={2} lines={lines} mode={mode} wrap={false} />,
      );
      const doc = JSDOM.fragment(html);
      const view = doc.querySelector('[data-component="pierre-diff-view"]');
      expect(view?.getAttribute("data-diff-mode")).toBe(mode);
      const container = view?.querySelector("diffs-container");
      expect(container).toBeTruthy();
      const tpl = container?.querySelector("template");
      expect(tpl?.getAttribute("shadowrootmode")).toBe("open");
      const shadowDom = JSDOM.fragment(tpl?.innerHTML ?? "");
      expect(shadowDom.querySelector(`[data-diff-style="${mode}"]`)).toBeTruthy();
      expect(Array.from(shadowDom.querySelectorAll("[data-line-old-num]"), (cell) => cell.textContent)).toEqual(["4", "5", "30"]);
      expect(Array.from(shadowDom.querySelectorAll("[data-line-new-num]"), (cell) => cell.textContent)).toEqual(["7", "8"]);
      expect(shadowDom.textContent).toContain(source);
      expect(shadowDom.textContent).toContain("deleted at EOF");
      expect(shadowDom.querySelector("img")).toBeNull();
      expect(doc.querySelectorAll('[data-slot="code-diff-hunk-ribbon"] button')).toHaveLength(2);
    });
  }

  it("preserves empty diffs and file metadata without sending them to the patch parser", () => {
    for (const label of ["", "@@ rename from old.txt @@", "@@ Бинарный файл @@"]) {
      const lines: DiffLine[] = label ? [{ type: "hunk", text: label }] : [];
      const html = renderToStaticMarkup(
        <CodeDiffCard filePath="demo.txt" additions={0} deletions={0} lines={lines} />,
      );
      expect(html).toContain(`data-diff-total-rows="${lines.length}"`);
      expect(html).not.toContain('data-component="pierre-diff-view"');
      if (label) expect(html).toContain(label);
    }
  });
});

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

describe("diff active line", () => {
  for (const virtual of [false, true]) {
    const lines: DiffLine[] = [
      { type: "hunk", text: "@@ -9 +8 @@" },
      { type: "del", oldLine: 9, text: "removed text" },
      { type: "add", newLine: 8, text: "replacement text" },
    ];
    if (virtual) {
      for (let i = 0; i < DIFF_VIRTUAL_THRESHOLD; i++) {
        lines.push({ type: "ctx", oldLine: i + 11, newLine: i + 10, text: "context" });
      }
    }

    for (const mode of ["unified", "split"] as const) {
      it(`highlights the row for a paired deletion in ${mode} mode (virtual=${virtual})`, () => {
        const html = renderToStaticMarkup(
          <CodeDiffCard
            filePath="demo.txt"
            lines={lines}
            additions={1}
            deletions={1}
            mode={mode}
            activeLineNumber={9}
          />,
        );
        const doc = JSDOM.fragment(html);
        expect(doc.querySelector(`[data-diff-virtualized="${virtual}"]`)).toBeTruthy();
        const activeRows = doc.querySelectorAll('tr[data-active-line="true"]');
        expect(activeRows).toHaveLength(1);
        expect(activeRows[0].textContent).toContain("removed text");
        expect(activeRows[0].getAttribute("data-line-num")).toBe(mode === "split" ? "8" : "9");
      });
    }
  }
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
          lines={[
            { type: "hunk", text: "@@ -0,0 +1 @@" },
            { type: "add", text: "const value = 1;", newLine: 1 },
          ]}
          additions={1}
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
