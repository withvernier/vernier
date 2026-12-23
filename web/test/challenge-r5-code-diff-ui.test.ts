import { describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { CodeDiffCard, DIFF_VIRTUAL_THRESHOLD, type DiffLine } from "@/components/ui/code-diff";
import {
  buildSplitRows,
  CodeDiffHunkRibbon,
  extractHunks,
} from "@/components/ui/code-diff-helpers";
import { SplitDiffRows, UnifiedDiffRows, type DiffCommentHandlers } from "@/components/ui/code-diff-rows";
import { findLineRowIndex } from "@/components/ui/code-diff-virtual-table";
import type { MockDiffFile } from "@/data/mock-desk-types";
import {
  computeDiffFilterCounts,
  filterOrderedDiffFiles,
  type DiffFilterContext,
} from "@/features/desk/sheets/diff-filter-bar";
import {
  isGeneratedNoise,
  normalizeDiffPath,
  orderDiffFiles,
} from "@/features/desk/sheets/diff-flow-order";
import { DiffFlowOutline } from "@/features/desk/sheets/diff-flow-outline";
import { extractFactSheetDiffSets } from "@/features/desk/sheets/run-passport-strip";
import { parsePatchToLines } from "@/features/stream/stream-diff-data";
import { findFocusedDiffFile } from "@/features/stream/stream-diff-file-list";
import { StreamDiffPane } from "@/features/stream/stream-diff-pane";
import { classifyAndSortDiffFiles, isGeneratedDiffPath } from "@/lib/vernier-insights/paths";
import { overrideGlobals } from "./with-window";

const LONE_SURROGATE_RE =
  /(?<![\uD800-\uDBFF])[\uDC00-\uDFFF]|[\uD800-\uDBFF](?![\uDC00-\uDFFF])/;

function makeEmptyHandlers(overrides: Partial<DiffCommentHandlers> = {}): DiffCommentHandlers {
  return {
    commentsByLine: new Map(),
    draftLineKey: null,
    onToggleDraftLine: () => {},
    onSubmitComment: () => {},
    canAddComment: true,
    ...overrides,
  };
}

function makeMockDiffFile(filePath: string, patch = "@@ -1 +1 @@\n-x\n+y\n"): MockDiffFile {
  const parsed = parsePatchToLines(patch);
  return {
    filePath,
    additions: parsed.additions,
    deletions: parsed.deletions,
    tag: "modified",
    lines: parsed.lines,
  };
}

function extractActiveLineNums(html: string): string[] {
  return [...html.matchAll(/data-line-num="(\d+)"[^>]*data-active-line="true"/g)].map((m) => m[1]);
}

describe("challenge-r5 B9: unified and split modes agree on context line comment numbers", () => {
  it("offers identical newLine-based lineNumber in unified and split draft forms after insertions and deletions", () => {
    const filePath = "src/a.txt";
    const inserted = parsePatchToLines("@@ -1,2 +1,3 @@\n+x\n y\n z\n");
    const handlers = makeEmptyHandlers({ draftLineKey: `${filePath}:2` });

    const unifiedHtml = renderToStaticMarkup(
      React.createElement(UnifiedDiffRows, {
        filePath,
        visibleLines: inserted.lines,
        codeCellWrap: "",
        handlers,
      }),
    );
    const splitHtml = renderToStaticMarkup(
      React.createElement(SplitDiffRows, {
        filePath,
        splitRows: buildSplitRows(inserted.lines),
        codeCellWrap: "",
        handlers,
      }),
    );

    expect(unifiedHtml.match(/placeholder="([^"]+)"/)?.[1]).toBe("Замечание к строке 2…");
    expect(splitHtml.match(/placeholder="([^"]+)"/)?.[1]).toBe("Замечание к строке 2…");

    const deleted = parsePatchToLines("@@ -1,3 +1,2 @@\n-x\n y\n z\n");
    const delHandlers = makeEmptyHandlers({ draftLineKey: `${filePath}:2` });
    const delUnified = renderToStaticMarkup(
      React.createElement(UnifiedDiffRows, {
        filePath,
        visibleLines: deleted.lines,
        codeCellWrap: "",
        handlers: delHandlers,
      }),
    );
    const delSplit = renderToStaticMarkup(
      React.createElement(SplitDiffRows, {
        filePath,
        splitRows: buildSplitRows(deleted.lines),
        codeCellWrap: "",
        handlers: delHandlers,
      }),
    );

    expect(delUnified.match(/placeholder="([^"]+)"/)?.[1]).toBe("Замечание к строке 1…");
    expect(delSplit.match(/placeholder="([^"]+)"/)?.[1]).toBe("Замечание к строке 1…");
  });

  it("submits the exact same lineNumber from both unified and split modes on form submit", async () => {
    const filePath = "src/a.txt";
    const inserted = parsePatchToLines("@@ -1,2 +1,3 @@\n+x\n y\n z\n");
    const submitted: Array<{ mode: string; key: string; lineNumber: number; text: string }> = [];

    const dom = new JSDOM("<!doctype html><html><body><table><tbody id='root'></tbody></table></body></html>", {
      url: "http://127.0.0.1/",
    });
    // Prevent autoFocus on InlineCommentForm from firing focusin into React's no-DOM IE fallback.
    dom.window.HTMLElement.prototype.focus = () => {};
    const restore = overrideGlobals({
      IS_REACT_ACT_ENVIRONMENT: true,
      window: dom.window,
      document: dom.window.document,
      navigator: dom.window.navigator,
      HTMLElement: dom.window.HTMLElement,
      HTMLInputElement: dom.window.HTMLInputElement,
      Node: dom.window.Node,
      Element: dom.window.Element,
      Event: dom.window.Event,
    });
    const rootEl = dom.window.document.getElementById("root")!;
    const root = createRoot(rootEl);

    try {
      for (const mode of ["unified", "split"] as const) {
        const handlers = makeEmptyHandlers({
          draftLineKey: `${filePath}:2`,
          onSubmitComment: (key, lineNumber, text) =>
            submitted.push({ mode, key, lineNumber, text }),
        });

        await React.act(async () => {
          root.render(
            mode === "unified"
              ? React.createElement(UnifiedDiffRows, {
                  filePath,
                  visibleLines: inserted.lines,
                  codeCellWrap: "",
                  handlers,
                })
              : React.createElement(SplitDiffRows, {
                  filePath,
                  splitRows: buildSplitRows(inserted.lines),
                  codeCellWrap: "",
                  handlers,
                }),
          );
        });

        const input = rootEl.querySelector("input") as HTMLInputElement;
        const form = rootEl.querySelector("form") as HTMLFormElement;
        expect(input.placeholder).toBe("Замечание к строке 2…");

        const nativeValueSetter = Object.getOwnPropertyDescriptor(
          dom.window.HTMLInputElement.prototype,
          "value",
        )?.set;
        await React.act(async () => {
          nativeValueSetter?.call(input, "Нужна проверка");
          const propsKey = Object.keys(input).find((k) => k.startsWith("__reactProps$"));
          const reactProps = propsKey
            ? (input as unknown as Record<string, { onChange?: (ev: unknown) => void }>)[propsKey]
            : undefined;
          reactProps?.onChange?.({
            target: input,
            currentTarget: input,
            preventDefault: () => {},
            stopPropagation: () => {},
          });
        });
        await React.act(async () => {
          form.dispatchEvent(new dom.window.Event("submit", { bubbles: true, cancelable: true }));
        });
      }

      expect(submitted).toEqual([
        { mode: "unified", key: `${filePath}:2`, lineNumber: 2, text: "Нужна проверка" },
        { mode: "split", key: `${filePath}:2`, lineNumber: 2, text: "Нужна проверка" },
      ]);
    } finally {
      await React.act(async () => {
        root.unmount();
      });
      restore();
      dom.window.close();
    }
  });
});

describe("challenge-r5 B10: active line lookup and single-row highlight after deletions", () => {
  it("resolves newLine first in findLineRowIndex and highlights only one row in both unified and split modes", () => {
    const file = makeMockDiffFile("src/a.txt", "@@ -1,3 +1,2 @@\n-x\n y\n z\n");
    const splitRows = buildSplitRows(file.lines);

    expect(findLineRowIndex("unified", file.lines, splitRows, 2)).toBe(3);
    expect(findLineRowIndex("split", file.lines, splitRows, 2)).toBe(3);
    expect(findLineRowIndex("unified", file.lines, splitRows, 1)).toBe(2);
    expect(findLineRowIndex("split", file.lines, splitRows, 1)).toBe(2);

    // Explicit old side still navigates to oldLine=2 (row index 2, context y).
    expect(findLineRowIndex("unified", file.lines, splitRows, 2, "old")).toBe(2);
    expect(findLineRowIndex("split", file.lines, splitRows, 2, "old")).toBe(2);

    for (const mode of ["unified", "split"] as const) {
      const htmlL2 = renderToStaticMarkup(
        React.createElement(CodeDiffCard, { ...file, mode, activeLineNumber: 2 }),
      );
      expect(extractActiveLineNums(htmlL2)).toEqual(["2"]);

      const htmlL1 = renderToStaticMarkup(
        React.createElement(CodeDiffCard, { ...file, mode, activeLineNumber: 1 }),
      );
      expect(extractActiveLineNums(htmlL1)).toEqual(["1"]);
    }

    // Pure deletion falls back cleanly to oldLine when no newLine exists.
    const pureDel = makeMockDiffFile("src/deleted.txt", "@@ -1,2 +0,0 @@\n-old1\n-old2\n");
    const pureDelSplit = buildSplitRows(pureDel.lines);
    expect(findLineRowIndex("unified", pureDel.lines, pureDelSplit, 2)).toBe(2);
    expect(findLineRowIndex("split", pureDel.lines, pureDelSplit, 2)).toBe(2);
    for (const mode of ["unified", "split"] as const) {
      const html = renderToStaticMarkup(
        React.createElement(CodeDiffCard, { ...pureDel, mode, activeLineNumber: 2 }),
      );
      expect(extractActiveLineNums(html)).toEqual(["2"]);
    }
  });

  it("highlights only the single matching newLine row in virtualized unified and split tables", () => {
    const lines: DiffLine[] = [
      { type: "hunk", text: "@@ -1,140 +1,139 @@" },
      { type: "del", oldLine: 1, text: "removed" },
      ...Array.from({ length: DIFF_VIRTUAL_THRESHOLD + 10 }, (_, idx) => ({
        type: "ctx" as const,
        oldLine: idx + 2,
        newLine: idx + 1,
        text: `line_${idx + 1}`,
      })),
    ];

    for (const mode of ["unified", "split"] as const) {
      const html = renderToStaticMarkup(
        React.createElement(CodeDiffCard, {
          filePath: "src/large.ts",
          additions: 0,
          deletions: 1,
          lines,
          mode,
          activeLineNumber: 2,
        }),
      );
      expect(html).toContain('data-diff-virtualized="true"');
      expect(extractActiveLineNums(html)).toEqual(["2"]);
    }
  });
});

describe("challenge-r5 B24: Unicode-safe hunk label truncation", () => {
  it("never splits surrogate pairs or grapheme clusters in hunk labels and ribbon title attributes", () => {
    const sym24 = `${"a".repeat(24)}😀xyz`;
    const sym23 = `${"a".repeat(23)}😀xyz`;
    const sym25 = `${"a".repeat(25)}😀xyz`;
    const symZwj = `${"a".repeat(24)}👨‍👩‍👧‍👦xyz`;

    for (const sym of [sym24, sym23, sym25, symZwj]) {
      const parsed = parsePatchToLines(`@@ -1 +1 @@ ${sym}\n-x\n+y\n@@ -12 +12 @@ tail\n-a\n+b\n`);
      const hunks = extractHunks(parsed.lines);
      expect(hunks).toHaveLength(2);
      expect(LONE_SURROGATE_RE.test(hunks[0].label)).toBe(false);
      expect(hunks[0].label.endsWith("…")).toBe(true);

      const ribbonHtml = renderToStaticMarkup(
        React.createElement(CodeDiffHunkRibbon, { hunks, onJumpToHunk: () => {} }),
      );
      expect(LONE_SURROGATE_RE.test(ribbonHtml)).toBe(false);
      expect(ribbonHtml).toContain(`title="Перейти к фрагменту ${hunks[0].label}"`);
    }

    const hunks24 = extractHunks(parsePatchToLines(`@@ -1 +1 @@ ${sym24}\n-x\n+y\n`).lines);
    expect(hunks24[0].label).toBe(`${"a".repeat(24)}😀…`);
    const hunksZwj = extractHunks(parsePatchToLines(`@@ -1 +1 @@ ${symZwj}\n-x\n+y\n`).lines);
    expect(hunksZwj[0].label).toBe(`${"a".repeat(24)}👨‍👩‍👧‍👦…`);
  });
});

describe("challenge-r5 B16: literal file paths keep trailing spaces and backslashes distinct", () => {
  it("does not collapse trailing-space or backslash-distinct paths in ordering, focus lookup, or StreamDiffPane", () => {
    expect(normalizeDiffPath("a")).toBe("a");
    expect(normalizeDiffPath("a ")).toBe("a ");
    expect(normalizeDiffPath("a  ")).toBe("a  ");
    expect(normalizeDiffPath("src/a")).toBe("src/a");
    expect(normalizeDiffPath("src\\a")).toBe("src\\a");

    const spaceTwins = [makeMockDiffFile("a"), makeMockDiffFile("a ")];
    const orderedSpace = orderDiffFiles(spaceTwins, "flow");
    expect(orderedSpace.map((item) => item.path)).toEqual(["a", "a "]);
    expect(findFocusedDiffFile(spaceTwins, "a ")?.filePath).toBe("a ");
    expect(findFocusedDiffFile(spaceTwins, "a")?.filePath).toBe("a");

    const slashTwins = [makeMockDiffFile("src/a"), makeMockDiffFile("src\\a")];
    const orderedSlash = orderDiffFiles(slashTwins, "flow");
    expect(orderedSlash.map((item) => item.path).sort()).toEqual(["src/a", "src\\a"]);
    expect(findFocusedDiffFile(slashTwins, "src\\a")?.filePath).toBe("src\\a");
    expect(findFocusedDiffFile(slashTwins, "src/a")?.filePath).toBe("src/a");

    const paneHtml = renderToStaticMarkup(
      React.createElement(StreamDiffPane, {
        isLive: false,
        remarks: [],
        entity: { code: "VRN-1010", paths: [], history: [], openspecFiles: [] } as never,
        focusTarget: { filePath: "a ", lineNum: 1, seq: 1 },
        preloadedData: {
          annotatedFiles: classifyAndSortDiffFiles(spaceTwins, null, []),
          scenarios: [],
        } as never,
        visibleOrderedPaths: orderedSpace.map((item) => item.path),
        onAddCodeRemark: () => {},
        onDeleteRemark: () => {},
      }),
    );
    expect(paneHtml.match(/data-slot="code-diff-card"/g)?.length).toBe(2);
  });
});

describe("challenge-r5 B17: unified generated-file classification across badge, hiding, and code_only filter", () => {
  it("classifies pkg/dbgen/a.go, go.sum, and web/bun.lock identically everywhere", () => {
    const paths = [
      "pkg/dbgen/a.go",
      "go.sum",
      "web/bun.lock",
      "internal/db/queries.sql.go",
      "web/src/api/generated/desk.ts",
      "src/a.ts",
      "README.md",
      "src/a.test.ts",
    ];
    const files = paths.map((p) => makeMockDiffFile(p));
    const classified = classifyAndSortDiffFiles(files, null, []);
    const ordered = orderDiffFiles(files, "flow");

    const badgeByPath = new Map(classified.map((c) => [c.file.filePath, c.isGenerated]));
    const orderByPath = new Map(ordered.map((o) => [o.path, o.isGenerated]));

    for (const p of paths) {
      expect(badgeByPath.get(p)).toBe(isGeneratedDiffPath(p));
      expect(orderByPath.get(p)).toBe(isGeneratedDiffPath(p));
      expect(isGeneratedNoise(p)).toBe(isGeneratedDiffPath(p));
    }

    expect(badgeByPath.get("pkg/dbgen/a.go")).toBe(true);
    expect(badgeByPath.get("go.sum")).toBe(true);
    expect(badgeByPath.get("web/bun.lock")).toBe(true);
    expect(badgeByPath.get("src/a.ts")).toBe(false);

    const ctx: DiffFilterContext = {
      outOfPlanSet: new Set(),
      highRiskOutOfPlanSet: new Set(),
      mutantFileSet: new Set(),
    };
    const codeOnlyPaths = filterOrderedDiffFiles(ordered, "code_only", ctx).map((item) => item.path);
    expect(codeOnlyPaths).not.toContain("pkg/dbgen/a.go");
    expect(codeOnlyPaths).not.toContain("go.sum");
    expect(codeOnlyPaths).not.toContain("web/bun.lock");
    expect(codeOnlyPaths).not.toContain("src/a.test.ts");
    expect(codeOnlyPaths).toContain("src/a.ts");
    expect(computeDiffFilterCounts(ordered, ctx).code_only).toBe(codeOnlyPaths.length);

    const outlineHtml = renderToStaticMarkup(
      React.createElement(DiffFlowOutline, {
        orderedFiles: ordered,
        orderMode: "flow",
        hideGenerated: true,
        outOfPlanSet: new Set<string>(),
        highRiskSet: new Set<string>(),
        onSelectFile: () => {},
        locale: "ru",
      }),
    );
    expect(outlineHtml).not.toContain('data-flow-file="pkg/dbgen/a.go"');
    expect(outlineHtml).not.toContain('data-flow-file="go.sum"');
    expect(outlineHtml).not.toContain('data-flow-file="web/bun.lock"');
    expect(outlineHtml).toContain('data-flow-file="src/a.ts"');
  });
});

describe("challenge-r5 B23: claim path matching enforces token and path boundaries", () => {
  it("does not match root a.ts from src/a.ts while still matching multiple genuinely mentioned files", () => {
    const diffPaths = ["a.ts", "src/a.ts", "src/b.ts"];
    const ordered = orderDiffFiles(diffPaths.map((path) => ({ path })), "flow");
    const baseCtx: DiffFilterContext = {
      outOfPlanSet: new Set(),
      highRiskOutOfPlanSet: new Set(),
      mutantFileSet: new Set(),
    };

    const withFileAndDetail = extractFactSheetDiffSets(
      { claims: [{ file: "src/a.ts", detail: "issue in src/a.ts" }] },
      diffPaths,
    );
    expect(Array.from(withFileAndDetail.claimFiles)).toEqual(["src/a.ts"]);

    const detailOnlyMissingSubpath = extractFactSheetDiffSets(
      { claims: [{ detail: "issue in src/a.ts" }] },
      ["a.ts", "src/b.ts"],
    );
    expect(Array.from(detailOnlyMissingSubpath.claimFiles)).toEqual([]);

    const falseNeighborTokens = extractFactSheetDiffSets(
      { claims: [{ detail: "issue in a.tsx, a.ts.bak, ../a.ts, foo_a.ts and a.ts/sub" }] },
      diffPaths,
    );
    expect(Array.from(falseNeighborTokens.claimFiles)).toEqual([]);

    const multiMention = extractFactSheetDiffSets(
      { claims: [{ detail: "issues in src/a.ts:12 and src/b.ts." }] },
      diffPaths,
    );
    expect(Array.from(multiMention.claimFiles).sort()).toEqual(["src/a.ts", "src/b.ts"]);

    const rootAndSub = extractFactSheetDiffSets(
      { claims: [{ detail: "issues in ./a.ts and src/b.ts" }] },
      diffPaths,
    );
    expect(Array.from(rootAndSub.claimFiles).sort()).toEqual(["a.ts", "src/b.ts"]);

    const factsCtx: DiffFilterContext = {
      ...baseCtx,
      claimFileSet: withFileAndDetail.claimFiles,
      claimMismatchCount: withFileAndDetail.claimMismatchCount,
    };
    expect(computeDiffFilterCounts(ordered, factsCtx).claims).toBe(1);
    expect(filterOrderedDiffFiles(ordered, "claims", factsCtx).map((i) => i.path)).toEqual([
      "src/a.ts",
    ]);
  });
});
