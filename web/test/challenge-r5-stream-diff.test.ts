import { describe, expect, it } from "bun:test";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { JSDOM } from "jsdom";
import { CodeDiffCard } from "@/components/ui/code-diff";
import type { MockDiffFile } from "@/data/mock-desk-types";
import {
  buildDiffCommentsByFile,
  collectEntityDiffTargets,
  matchFocusTarget,
  type UnifiedRemark,
} from "@/features/stream/stream-diff-comments";
import {
  buildRawDiffFiles,
  computeEffectivePlanCheck,
  parsePatchToLines,
} from "@/features/stream/stream-diff-data";
import { StreamDiffPane } from "@/features/stream/stream-diff-pane";
import type { StreamEntity } from "@/lib/stream-items";
import { classifyAndSortDiffFiles } from "@/lib/vernier-insights";
import { overrideGlobals } from "./with-window";

const SHA_A = "a".repeat(40);
const SHA_B = "b".repeat(40);
const SHA_A_PREFIX_B = "aaaaaaa" + "b".repeat(33);

function makeNumberedText(lineCount: number): string {
  return Array.from({ length: lineCount }, (_, i) => `line${i + 1}`).join("\n");
}

function makePreloadedData(files: MockDiffFile[]) {
  return {
    activePart: null,
    rawDiffFiles: files,
    serverPlanCheck: undefined,
    annotatedFiles: classifyAndSortDiffFiles(files, null, []),
    diffFiles: files,
    effectivePlanCheck: null,
    planOutsideCount: 0,
    scenarios: [],
    isGitDiffLoading: false,
    isPlanDiffFetching: false,
  };
}

function makeMinimalEntity(): StreamEntity {
  return {
    code: "VRN-1010",
    paths: [],
    parts: [],
    history: [],
    openspecFiles: [],
  } as unknown as StreamEntity;
}

describe("challenge-r5 stream diff data (B1, B2, B3, B14, B20, B26)", () => {
  it("B1: marks missing trailing LF on the corresponding side while preserving +1/-1 counters", () => {
    const eofMarker = "\\ No newline at end of file\n";
    const addLf = parsePatchToLines(`@@ -1 +1 @@\n-x\n${eofMarker}+x\n`);
    const delLf = parsePatchToLines(`@@ -1 +1 @@\n-x\n+x\n${eofMarker}`);
    const control = parsePatchToLines(`@@ -1 +1 @@\n-x\n${eofMarker}+y\n`);

    expect(addLf.additions).toBe(1);
    expect(addLf.deletions).toBe(1);
    expect(delLf.additions).toBe(1);
    expect(delLf.deletions).toBe(1);
    expect(addLf.lines[1]).toEqual({ type: "del", oldLine: 1, text: "x", noNewline: true });
    expect(addLf.lines[2]).toEqual({ type: "add", newLine: 1, text: "x" });
    expect(delLf.lines[1]).toEqual({ type: "del", oldLine: 1, text: "x" });
    expect(delLf.lines[2]).toEqual({ type: "add", newLine: 1, text: "x", noNewline: true });
    expect(addLf).not.toEqual(delLf);
    expect(addLf).not.toEqual(control);
    expect(delLf).not.toEqual(control);
  });

  it("B2: does not create a phantom trailing empty line for OpenSpec documents ending with LF", () => {
    const doc = (body: string) =>
      buildRawDiffFiles({
        entityCode: "VRN-1010",
        isLive: true,
        demoDiffFixtures: null,
        openspecFiles: [{ path: "openspec/proposal.md", body }],
      })[0];

    for (const [body, expectedLines] of [
      ["x\n", ["x"]],
      ["x", ["x"]],
      ["", []],
      ["x\n\n", ["x", ""]],
      ["x\r\n", ["x"]],
    ] as const) {
      const card = doc(body);
      expect(card.additions).toBe(expectedLines.length);
      expect(card.lines.filter((l) => l.type === "add").map((l) => l.text)).toEqual([...expectedLines]);
    }
    expect(doc("").lines[0].text).toContain("+0,0");
  });

  it("B3: preserves total OpenSpec line count and shows explicit truncation notice beyond 140 lines", () => {
    const doc = (lineCount: number) =>
      buildRawDiffFiles({
        entityCode: "VRN-1010",
        isLive: true,
        demoDiffFixtures: null,
        openspecFiles: [{ path: "openspec/spec.md", body: makeNumberedText(lineCount) }],
      })[0];

    const d139 = doc(139);
    expect(d139.additions).toBe(139);
    expect(d139.lines[0].text).toContain("+1,139");
    expect(d139.lines.at(-1)).toEqual({ type: "add", newLine: 139, text: "line139" });

    const d140 = doc(140);
    expect(d140.additions).toBe(140);
    expect(d140.lines[0].text).toContain("+1,140");
    expect(d140.lines.at(-1)).toEqual({ type: "add", newLine: 140, text: "line140" });

    const d141 = doc(141);
    expect(d141.additions).toBe(141);
    expect(d141.lines[0].text).toContain("+1,141");
    expect(d141.lines.filter((l) => l.type === "add")).toHaveLength(140);
    expect(d141.lines.at(-1)?.type).toBe("hunk");
    expect(d141.lines.at(-1)?.text).toContain("скрыто ещё 1");
    expect(d141.lines.at(-1)?.text).toContain("141");
  });

  it("B14: preserves mode-change and rename direction metadata before the first hunk", () => {
    const buildGitFile = (patch: string, status: string, path = "src/a.txt") =>
      buildRawDiffFiles({
        entityCode: "VRN-1010",
        isLive: true,
        demoDiffFixtures: null,
        openspecFiles: [],
        gitDiff: { repo: "demo", head: SHA_A, files: [{ path, status, additions: 0, deletions: 0, patch }] },
      })[0];

    const modeAdd = buildGitFile("diff --git a/src/a.txt b/src/a.txt\nold mode 100644\nnew mode 100755\n", "modified");
    const modeDel = buildGitFile("diff --git a/src/a.txt b/src/a.txt\nold mode 100755\nnew mode 100644\n", "modified");
    expect(modeAdd.lines[0].text).toContain("100644");
    expect(modeAdd.lines[0].text).toContain("100755");
    expect(modeDel.lines[0].text).toContain("100755");
    expect(modeDel.lines[0].text).toContain("100644");
    expect(modeAdd.lines[0].text).not.toBe(modeDel.lines[0].text);

    const renameFirst = buildGitFile(
      "diff --git a/first.txt b/new.txt\nsimilarity index 100%\nrename from first.txt\nrename to new.txt\n",
      "renamed",
      "new.txt",
    );
    const renameSecond = buildGitFile(
      "diff --git a/second.txt b/new.txt\nsimilarity index 100%\nrename from second.txt\nrename to new.txt\n",
      "renamed",
      "new.txt",
    );
    expect(renameFirst.lines[0].text).toContain("first.txt");
    expect(renameSecond.lines[0].text).toContain("second.txt");
    expect(renameFirst.lines[0].text).not.toBe(renameSecond.lines[0].text);

    const modeWithText = parsePatchToLines(
      ["diff --git a/s.sh b/s.sh", "old mode 100644", "new mode 100755", "--- a/s.sh", "+++ b/s.sh", "@@ -1 +1 @@", "-old", "+new"].join("\n"),
    );
    expect(modeWithText.additions).toBe(1);
    expect(modeWithText.deletions).toBe(1);
    expect(modeWithText.lines[0].text).toContain("100644");
    expect(modeWithText.lines[1]).toEqual({ type: "hunk", text: "@@ -1 +1 @@" });
    expect(modeWithText.lines[2]).toEqual({ type: "del", oldLine: 1, text: "old" });
    expect(modeWithText.lines[3]).toEqual({ type: "add", newLine: 1, text: "new" });
  });

  it("B20: does not count reference OpenSpec files as commit changes or plan drift on empty Git diff", () => {
    for (const includeDoc of [false, true]) {
      const rawDiffFiles = buildRawDiffFiles({
        gitDiff: { repo: "demo", head: SHA_A, files: [] },
        entityCode: "VRN-111",
        isLive: true,
        demoDiffFixtures: null,
        openspecFiles: includeDoc ? [{ path: "o.md", body: "x" }] : [],
      });
      expect(rawDiffFiles).toEqual([]);
      const result = computeEffectivePlanCheck({
        activeTarget: { head: SHA_A, kind: "history", id: "h", label: "P1" },
        entityPaths: ["src/"],
        rawDiffFiles,
      });
      expect({ changed: result?.changed ?? 0, outside: result?.outside ?? [] }).toEqual({ changed: 0, outside: [] });
    }

    const fallbackFiles = buildRawDiffFiles({
      entityCode: "VRN-111",
      isLive: true,
      demoDiffFixtures: null,
      openspecFiles: [{ path: "o.md", body: "x" }],
    });
    expect(fallbackFiles).toHaveLength(1);
    expect(
      computeEffectivePlanCheck({
        activeTarget: { head: SHA_A, kind: "history", id: "h", label: "P1" },
        entityPaths: ["src/"],
        rawDiffFiles: fallbackFiles,
      }),
    ).toBeNull();
  });

  it("B26: aligns binary file hunk caption with status or uses neutral caption for unknown status", () => {
    const buildBinary = (status: string, patch = "") =>
      buildRawDiffFiles({
        entityCode: "VRN-1010",
        isLive: true,
        demoDiffFixtures: null,
        openspecFiles: [],
        gitDiff: {
          repo: "demo",
          head: SHA_A,
          files: [{ path: "assets/data.bin", status, additions: 0, deletions: 0, binary: true, patch }],
        },
      })[0];

    for (const [status, tag, text] of [
      ["added", "новый", "@@ Бинарный файл (добавлен) @@"],
      ["deleted", "удалён", "@@ Бинарный файл (удалён) @@"],
      ["modified", "изменён", "@@ Бинарный файл (изменён) @@"],
      ["renamed", "переим.", "@@ Бинарный файл (переименован) @@"],
      ["binary", "binary", "@@ Бинарный файл @@"],
    ] as const) {
      const card = buildBinary(status);
      expect(card.tag).toBe(tag);
      expect(card.lines).toEqual([{ type: "hunk", text }]);
    }
  });
});

describe("challenge-r5 stream diff comments and target matching (B4, B5, B6, B30)", () => {
  const sampleDiff: MockDiffFile = {
    filePath: "src/a.txt",
    tag: "изменён",
    ...parsePatchToLines("@@ -1,2 +1 @@\n-x\n y\n"),
  };

  it("B4: binds draft comments only to matching commit revision and keeps them when switching back", () => {
    const draftA: UnifiedRemark = {
      id: "draft-a", source: "code", anchor: "src/a.txt:1", filePath: "src/a.txt", lineNum: 1, note: "ABC", commitSha: SHA_A,
    };
    const draftB: UnifiedRemark = {
      id: "draft-b", source: "code", anchor: "src/a.txt:1", filePath: "src/a.txt", lineNum: 1, note: "DEF", commitSha: SHA_B,
    };
    const entity = { history: [] } as unknown as StreamEntity;

    const onB = buildDiffCommentsByFile([draftA, draftB], entity, { id: "h2", label: "P2", kind: "history", head: SHA_B }, [sampleDiff]);
    expect(onB["src/a.txt"]?.map((c) => c.text)).toEqual(["DEF"]);

    const onA = buildDiffCommentsByFile([draftA, draftB], entity, { id: "h1", label: "P1", kind: "history", head: SHA_A }, [sampleDiff]);
    expect(onA["src/a.txt"]?.map((c) => c.text)).toEqual(["ABC"]);

    const onSamePrefix = buildDiffCommentsByFile([draftA], entity, { id: "h3", label: "P3", kind: "history", head: SHA_A_PREFIX_B }, [sampleDiff]);
    expect(onSamePrefix["src/a.txt"]).toBeUndefined();
  });

  it("B5: compares full SHAs for persisted history comments instead of truncating to 7 chars", () => {
    const entity = {
      history: [
        {
          id: 10, key: "P1", decision: "return", at: "12:00", reason: "", commitSha: SHA_A_PREFIX_B,
          diffComments: [{ id: 1, filePath: "src/a.txt", lineNumber: 1, body: "Other commit", author: "Вы" }],
        },
        {
          id: 11, key: "P2", decision: "return", at: "12:05", reason: "", commitSha: SHA_A,
          diffComments: [{ id: 2, filePath: "src/a.txt", lineNumber: 1, body: "Exact commit", author: "Вы" }],
        },
      ],
    } as unknown as StreamEntity;

    const onA = buildDiffCommentsByFile([], entity, { id: "ta", label: "A", kind: "history", head: SHA_A }, [sampleDiff]);
    expect(onA["src/a.txt"]?.map((c) => c.id)).toEqual(["srv-2"]);

    const onPrefixB = buildDiffCommentsByFile([], entity, { id: "tab", label: "AB", kind: "history", head: SHA_A_PREFIX_B }, [sampleDiff]);
    expect(onPrefixB["src/a.txt"]?.map((c) => c.id)).toEqual(["srv-1"]);

    const onShort = buildDiffCommentsByFile([], entity, { id: "ts", label: "short", kind: "history", head: "aaaaaaa" }, [sampleDiff]);
    expect(onShort["src/a.txt"]?.map((c) => c.id)).toEqual(["srv-1", "srv-2"]);
  });

  it("B6: validates comment lineKey against hunk headers and drifted line numbers", () => {
    const entity = { history: [] } as unknown as StreamEntity;
    const target = { id: "t", label: "P1", kind: "history" as const, head: SHA_A };

    const onHunk = buildDiffCommentsByFile(
      [{ id: "c-hunk", source: "code", anchor: "src/a.txt:1", filePath: "src/a.txt", lineNum: 1, lineKey: "src/a.txt:0", commitSha: SHA_A, note: "ABC" }],
      entity, target, [sampleDiff],
    );
    expect(onHunk["src/a.txt"]?.[0].lineKey).toBe("src/a.txt:2");
    const cardHtml = renderToStaticMarkup(
      React.createElement(CodeDiffCard, {
        filePath: sampleDiff.filePath, additions: sampleDiff.additions, deletions: sampleDiff.deletions,
        lines: sampleDiff.lines, comments: onHunk["src/a.txt"],
      }),
    );
    expect(cardHtml).toContain("ABC");

    const insertedDiff: MockDiffFile = {
      filePath: "src/a.txt", tag: "изменён", ...parsePatchToLines("@@ -1,2 +1,3 @@\n+x\n y\n z\n"),
    };
    const onDrift = buildDiffCommentsByFile(
      [{ id: "c-drift", source: "code", anchor: "src/a.txt:2", filePath: "src/a.txt", lineNum: 2, lineKey: "src/a.txt:1", commitSha: SHA_A, note: "Line 2" }],
      entity, target, [insertedDiff],
    );
    expect(onDrift["src/a.txt"]?.[0].lineKey).toBe("src/a.txt:2");

    const onMissing = buildDiffCommentsByFile(
      [{ id: "c-miss", source: "code", anchor: "src/a.txt:99", filePath: "src/a.txt", lineNum: 99, lineKey: "src/a.txt:1", commitSha: SHA_A, note: "Detached" }],
      entity, target, [insertedDiff],
    );
    expect(onMissing["src/a.txt"]?.[0].lineKey).toBe("n-99");
  });

  it("B30: honors explicit partKey when multiple history targets share the same head SHA", () => {
    const entity = {
      history: [
        { id: 1, key: "P1", repo: "a", commitSha: SHA_A, baseSha: SHA_B },
        { id: 2, key: "P2", repo: "a", commitSha: SHA_A, baseSha: SHA_B },
      ],
    } as unknown as StreamEntity;
    const targets = collectEntityDiffTargets(entity);
    expect(targets).toHaveLength(2);
    expect(matchFocusTarget(targets, { partKey: "P2", commitSha: SHA_A })?.id).toBe("hist:2:P2");
    expect(matchFocusTarget(targets, { partKey: "P1", commitSha: SHA_A })?.id).toBe("hist:1:P1");
    expect(matchFocusTarget(targets, { partKey: "P2" })?.id).toBe("hist:2:P2");
  });
});

describe("challenge-r5 hidden line reveal via StreamDiffPane and CodeDiffCard (B22)", () => {
  function makeLargeAddedFile(lineCount = 305): MockDiffFile {
    const patchBody = makeNumberedText(lineCount).split("\n").map((l) => `+${l}`).join("\n");
    return buildRawDiffFiles({
      entityCode: "VRN-1010",
      isLive: true,
      demoDiffFixtures: null,
      openspecFiles: [],
      gitDiff: {
        repo: "demo",
        head: SHA_A,
        files: [{ path: "src/big.ts", status: "added", additions: lineCount, deletions: 0, patch: `@@ -0,0 +1,${lineCount} @@\n${patchBody}\n` }],
      },
    })[0];
  }

  it("B22 (SSR): expands curtain for hidden target line L305 and highlights L1 when focused", () => {
    const big = makeLargeAddedFile(305);
    const preloadedData = makePreloadedData([big]);
    const renderPane = (lineNum: number) =>
      renderToStaticMarkup(
        React.createElement(StreamDiffPane, {
          isLive: false, remarks: [], entity: makeMinimalEntity(),
          focusTarget: { filePath: big.filePath, lineNum, seq: 1 },
          preloadedData, onAddCodeRemark: () => {}, onDeleteRemark: () => {},
        }),
      );

    const htmlL305 = renderPane(305);
    expect(htmlL305).not.toContain("code-diff-curtain-expand");
    expect(htmlL305).toContain('data-diff-virtualized="true"');
    expect(htmlL305).toContain('data-diff-total-rows="306"');

    const htmlL1 = renderPane(1);
    expect(htmlL1).toContain('data-line-num="1"');
    expect(htmlL1).toContain('data-active-line="true"');
  });

  it("B22 (DOM): dynamically expands curtain and scrolls virtual table to hidden L305", async () => {
    const big = makeLargeAddedFile(305);
    const preloadedData = makePreloadedData([big]);
    const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", { url: "http://127.0.0.1:8791/" });
    dom.window.HTMLElement.prototype.scrollIntoView = () => {};
    dom.window.HTMLElement.prototype.scrollTo = function scrollToStub(this: HTMLElement, arg1?: ScrollToOptions | number, arg2?: number) {
      if (typeof arg1 === "object" && arg1 !== null) {
        if (typeof arg1.top === "number") this.scrollTop = arg1.top;
      } else if (typeof arg2 === "number") {
        this.scrollTop = arg2;
      }
      this.dispatchEvent(new dom.window.Event("scroll"));
    };
    const raf = (cb: FrameRequestCallback) => { cb(0); return 1; };
    dom.window.requestAnimationFrame = raf;
    dom.window.cancelAnimationFrame = () => {};
    const restore = overrideGlobals({
      IS_REACT_ACT_ENVIRONMENT: true,
      window: dom.window, document: dom.window.document, navigator: dom.window.navigator,
      HTMLElement: dom.window.HTMLElement, Node: dom.window.Node, Element: dom.window.Element,
      Event: dom.window.Event, CustomEvent: dom.window.CustomEvent, MouseEvent: dom.window.MouseEvent,
      MutationObserver: dom.window.MutationObserver,
      ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
      requestAnimationFrame: raf, cancelAnimationFrame: () => {},
    });

    const container = dom.window.document.getElementById("root") as HTMLDivElement;
    const root = createRoot(container);
    const entity = makeMinimalEntity();
    try {
      await React.act(async () => {
        root.render(React.createElement(StreamDiffPane, {
          isLive: false, remarks: [], entity, preloadedData, onAddCodeRemark: () => {}, onDeleteRemark: () => {},
        }));
      });
      expect(container.querySelector('[data-slot="code-diff-curtain-expand"]')).not.toBeNull();
      expect(container.querySelector('tr[data-line-num="305"]')).toBeNull();

      await React.act(async () => {
        root.render(React.createElement(StreamDiffPane, {
          isLive: false, remarks: [], entity, preloadedData,
          focusTarget: { filePath: big.filePath, lineNum: 305, seq: 1 },
          onAddCodeRemark: () => {}, onDeleteRemark: () => {},
        }));
      });
      expect(container.querySelector('[data-slot="code-diff-curtain-expand"]')).toBeNull();
      expect(container.querySelector('[data-diff-virtualized="true"]')).not.toBeNull();
      const row305 = container.querySelector('tr[data-line-num="305"]');
      expect(row305).not.toBeNull();
      expect(row305?.getAttribute("data-active-line")).toBe("true");
    } finally {
      await React.act(async () => { root.unmount(); });
      restore();
      dom.window.close();
    }
  });
});
