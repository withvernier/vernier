import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  CodeDiffCard,
  DIFF_VIRTUAL_THRESHOLD,
  type DiffLine,
  type InlineComment,
} from "@/components/ui/code-diff";
import { buildSplitRows } from "@/components/ui/code-diff-helpers";
import { buildVirtualDiffSlice, DIFF_ROW_ESTIMATE_PX } from "@/components/ui/code-diff-rows";

function makeSyntheticDiff(lineCount: number): {
  lines: DiffLine[];
  additions: number;
  deletions: number;
} {
  const lines: DiffLine[] = [];
  let oldLine = 1;
  let newLine = 1;
  let additions = 0;
  let deletions = 0;

  for (let i = 0; i < lineCount; i++) {
    if (i % 500 === 0) {
      lines.push({
        type: "hunk",
        text: `@@ -${oldLine},20 +${newLine},20 @@ func section_${i}()`,
      });
      continue;
    }
    const mod = i % 4;
    if (mod === 1) {
      lines.push({
        type: "del",
        oldLine: oldLine++,
        text: `const oldValue_${i} = ${i};`,
      });
      deletions++;
    } else if (mod === 2) {
      lines.push({
        type: "add",
        newLine: newLine++,
        text: `const newValue_${i} = ${i + 1};`,
      });
      additions++;
    } else {
      lines.push({
        type: "ctx",
        oldLine: oldLine++,
        newLine: newLine++,
        text: `return handleLine(${i});`,
      });
    }
  }

  return { lines, additions, deletions };
}

function makeComment(
  filePath: string,
  lineIndex: number,
  lineNumber: number,
  overrides: Partial<InlineComment> = {},
): InlineComment {
  return {
    id: `c-${lineIndex}`,
    filePath,
    lineKey: `${filePath}:${lineIndex}`,
    lineNumber,
    commitSha: "abcdef1234567890",
    author: "Reviewer",
    time: "12:30",
    text: `Inline remark at index ${lineIndex}`,
    ...overrides,
  };
}

describe("CodeDiffCard virtualization", () => {
  it("renders small diffs (20 lines) directly without virtualization overhead", () => {
    const filePath = "internal/desk/small.go";
    const { lines, additions, deletions } = makeSyntheticDiff(20);
    const html = renderToStaticMarkup(
      <CodeDiffCard
        filePath={filePath}
        additions={additions}
        deletions={deletions}
        lines={lines}
        activeLineNumber={2}
      />,
    );

    expect(html).toContain('data-diff-virtualized="false"');
    expect(html).toContain('data-diff-total-rows="20"');
    expect(html).not.toContain('data-diff-virtualized="true"');
    expect(html).not.toContain("data-diff-virtual-row");
    expect(html).not.toContain("data-diff-virtual-spacer");
    expect(html).toContain("section_0");
    expect(html).toContain("handleLine");
    expect(html).toContain("19");
    expect(html).toContain('data-active-line="true"');

    const renderedLineRows = html.match(/data-line-num="\d+"/g)?.length ?? 0;
    const renderedHunkRows = html.match(/data-hunk-idx="\d+"/g)?.length ?? 0;
    expect(renderedLineRows + renderedHunkRows).toBe(20);
  });

  it("activates virtualization strictly above DIFF_VIRTUAL_THRESHOLD (120 rows)", () => {
    const atThreshold = makeSyntheticDiff(DIFF_VIRTUAL_THRESHOLD);
    const htmlAt = renderToStaticMarkup(
      <CodeDiffCard
        filePath="web/src/at-threshold.ts"
        additions={atThreshold.additions}
        deletions={atThreshold.deletions}
        lines={atThreshold.lines}
      />,
    );
    expect(htmlAt).toContain('data-diff-virtualized="false"');
    expect(htmlAt).toContain(`data-diff-total-rows="${DIFF_VIRTUAL_THRESHOLD}"`);

    const aboveThreshold = makeSyntheticDiff(DIFF_VIRTUAL_THRESHOLD + 1);
    const htmlAbove = renderToStaticMarkup(
      <CodeDiffCard
        filePath="web/src/above-threshold.ts"
        additions={aboveThreshold.additions}
        deletions={aboveThreshold.deletions}
        lines={aboveThreshold.lines}
      />,
    );
    expect(htmlAbove).toContain('data-diff-virtualized="true"');
    expect(htmlAbove).toContain(`data-diff-total-rows="${DIFF_VIRTUAL_THRESHOLD + 1}"`);
  });

  it("virtualizes large unified diffs (2,040 lines) with bounded DOM rows and inline comments", () => {
    const filePath = "internal/desk/large_unified.go";
    const { lines, additions, deletions } = makeSyntheticDiff(2040);
    const draftComment = makeComment(filePath, 2, lines[2].newLine ?? 1, {
      id: "draft-2",
      text: "Check error handling on large unified diff",
    });
    const persistedComment = makeComment(filePath, 5, lines[5].oldLine ?? 3, {
      id: "srv-5",
      readOnly: true,
      text: "Persisted audit comment on unified diff",
    });

    const html = renderToStaticMarkup(
      <CodeDiffCard
        filePath={filePath}
        additions={additions}
        deletions={deletions}
        lines={lines}
        mode="unified"
        comments={[draftComment, persistedComment]}
        onAddComment={() => {}}
        onDeleteComment={() => {}}
      />,
    );

    expect(html).toContain('data-diff-virtualized="true"');
    expect(html).toContain('data-diff-total-rows="2040"');
    expect(html).toContain('data-diff-virtual-spacer="bottom"');
    expect(html).toContain("max-h-[70vh]");
    expect(html).toContain("overflow-auto");
    expect(html).toContain('data-slot="code-diff-hunk-ribbon"');

    // Bounded rendered DOM window: non-empty and far fewer than 2,040 rows.
    const virtualRows = html.match(/data-diff-virtual-row="\d+"/g)?.length ?? 0;
    expect(virtualRows).toBeGreaterThanOrEqual(25);
    expect(virtualRows).toBeLessThanOrEqual(100);
    expect(html).toContain("newValue_2");
    expect(html).not.toContain("newValue_2038");

    // Inline comment threads and delete controls remain intact inside virtualized rows.
    expect(html).toContain("Check error handling on large unified diff");
    expect(html).toContain("Persisted audit comment on unified diff");
    expect(html).toContain("abcdef1");
    expect(html.match(/aria-label="Удалить замечание"/g)?.length).toBe(1);
    expect(html).toContain('title="Оставить замечание к строке"');
  });

  it("virtualizes large split diffs (2,040+ split rows) with bounded DOM rows and inline comments", () => {
    const filePath = "internal/desk/large_split.go";
    // 2,800 unified lines produce > 2,000 paired split rows.
    const { lines, additions, deletions } = makeSyntheticDiff(2800);
    const expectedSplitCount = buildSplitRows(lines).length;
    expect(expectedSplitCount).toBeGreaterThan(2000);

    const splitComment = makeComment(filePath, 2, lines[2].newLine ?? 1, {
      id: "split-c-2",
      text: "Inline comment preserved in split virtualized mode",
    });

    const html = renderToStaticMarkup(
      <CodeDiffCard
        filePath={filePath}
        additions={additions}
        deletions={deletions}
        lines={lines}
        mode="split"
        comments={[splitComment]}
        onAddComment={() => {}}
        onDeleteComment={() => {}}
      />,
    );

    expect(html).toContain('data-diff-virtualized="true"');
    expect(html).toContain(`data-diff-total-rows="${expectedSplitCount}"`);
    expect(html).toContain('data-diff-virtual-spacer="bottom"');

    const virtualRows = html.match(/data-diff-virtual-row="\d+"/g)?.length ?? 0;
    expect(virtualRows).toBeGreaterThanOrEqual(25);
    expect(virtualRows).toBeLessThanOrEqual(100);
    expect(html).toContain("oldValue_1");
    expect(html).toContain("newValue_2");
    expect(html).not.toContain("newValue_2798");
    expect(html).toContain("Inline comment preserved in split virtualized mode");
    expect(html.match(/aria-label="Удалить замечание"/g)?.length).toBe(1);
  });

  it("supports external scrollContainerRef without nested max-h-[70vh] container", () => {
    const scrollRef = React.createRef<HTMLDivElement | null>();
    const { lines, additions, deletions } = makeSyntheticDiff(500);

    const html = renderToStaticMarkup(
      <CodeDiffCard
        filePath="web/src/external-scroll.tsx"
        additions={additions}
        deletions={deletions}
        lines={lines}
        scrollContainerRef={scrollRef}
      />,
    );

    expect(html).toContain('data-diff-virtualized="true"');
    expect(html).toContain('data-diff-total-rows="500"');
    expect(html).not.toContain("max-h-[70vh]");
    const virtualRows = html.match(/data-diff-virtual-row="\d+"/g)?.length ?? 0;
    expect(virtualRows).toBeGreaterThanOrEqual(25);
    expect(virtualRows).toBeLessThanOrEqual(100);
  });

  it("computes bounded SSR fallback slice and spacer heights when getVirtualItems() is empty", () => {
    const emptyFallback = buildVirtualDiffSlice([], 2000, 0, 0, (i) => `k-${i}`, -1);
    expect(emptyFallback.useFallback).toBe(true);
    expect(emptyFallback.items.length).toBe(60);
    expect(emptyFallback.items[0].index).toBe(0);
    expect(emptyFallback.items[59].index).toBe(59);
    expect(emptyFallback.paddingTop).toBe(0);
    expect(emptyFallback.paddingBottom).toBe((2000 - 60) * DIFF_ROW_ESTIMATE_PX);

    const centeredFallback = buildVirtualDiffSlice([], 2000, 0, 0, (i) => `k-${i}`, 1200);
    expect(centeredFallback.useFallback).toBe(true);
    expect(centeredFallback.items.length).toBe(60);
    expect(centeredFallback.items[0].index).toBe(1190);
    expect(centeredFallback.paddingTop).toBe(1190 * DIFF_ROW_ESTIMATE_PX);
    expect(centeredFallback.paddingBottom).toBe((2000 - 1250) * DIFF_ROW_ESTIMATE_PX);

    const liveSlice = buildVirtualDiffSlice(
      [
        { index: 10, key: "k-10", start: 420, end: 442 },
        { index: 11, key: "k-11", start: 442, end: 464 },
      ],
      2000,
      44000,
      200,
      (i) => `k-${i}`,
      -1,
    );
    expect(liveSlice.useFallback).toBe(false);
    expect(liveSlice.paddingTop).toBe(220);
    expect(liveSlice.paddingBottom).toBe(44000 - 264);
  });
});
