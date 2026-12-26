import { DiffFile, DiffModeEnum, DiffView } from "@git-diff-view/react";
import "@git-diff-view/react/styles/diff-view.css";
import * as React from "react";
import { cn } from "@/lib/cn";
import type { CodeDiffCardProps, DiffLine } from "./code-diff";
import {
  buildSplitRows,
  CodeDiffCurtain,
  CodeDiffHunkRibbon,
  diffViewHighlighter,
  extractHunks,
  fileLanguage,
  useHighlightLanguage,
} from "./code-diff-helpers";
import { type DiffCommentHandlers, SplitDiffRows, UnifiedDiffRows } from "./code-diff-rows";
import {
  DIFF_VIRTUAL_THRESHOLD,
  DiffColumns,
  findLineRowIndex,
  VirtualizedDiffTable,
  type VirtualizedDiffTableProps,
} from "./code-diff-virtual-table";

const HUNK_HEADER = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@(?:[^\r\n]*)$/;
const PATCH_PREFIX = { ctx: " ", add: "+", del: "-" };
// DiffFile fills gaps up to the largest file line number even when only a patch is provided.
const MAX_SOURCE_LINE = 10_000;

function serializeTextPatch(lines: readonly DiffLine[]): string | null {
  const patch = ["--- a/file", "+++ b/file"];
  let ends: [number, number] = [0, 0];
  let next: [number, number] = [0, 0];
  let isChange = false;

  for (const line of lines) {
    if (line.type === "hunk") {
      const match = HUNK_HEADER.exec(line.text);
      if (!match || next[0] !== ends[0] || next[1] !== ends[1]) return null;

      const counts = [Number(match[2] ?? 1), Number(match[4] ?? 1)];
      const starts = [Number(match[1]), Number(match[3])];
      if (counts[0] === 0 && counts[1] === 0) return null;
      for (const side of [0, 1] as const) {
        const start = starts[side];
        const count = counts[side];
        // An empty range denotes the gap after its start line.
        const first = start + Number(count === 0);
        if (first < 1 || first < ends[side] || first + count > MAX_SOURCE_LINE + 1) return null;
        next[side] = first;
        ends[side] = first + count;
      }
      patch.push(line.text);
      continue;
    }

    if (/[\r\n]/.test(line.text)) return null;
    if (line.type !== "add") {
      if (next[0] >= ends[0] || line.oldLine !== next[0]) return null;
      next[0]++;
    }
    if (line.type !== "del") {
      if (next[1] >= ends[1] || line.newLine !== next[1]) return null;
      next[1]++;
    }

    isChange ||= line.type !== "ctx";
    patch.push(PATCH_PREFIX[line.type] + line.text);
    if (line.noNewline) patch.push("\\ No newline at end of file");
  }

  return isChange && next[0] === ends[0] && next[1] === ends[1] ? patch.join("\n") + "\n" : null;
}

function createDiffFile(filePath: string, lines: DiffLine[], highlightReady: boolean): DiffFile | null {
  const patch = serializeTextPatch(lines);
  if (!patch) return null;

  const fileLang = fileLanguage(filePath) ?? "";
  const file = DiffFile.createInstance({
    oldFile: { fileName: filePath, fileLang },
    newFile: { fileName: filePath, fileLang },
    hunks: [patch],
  });
  // DiffView clones the instance. The source instance does not need a reserved DOM ID.
  file.clearId();
  file.initRaw();
  // Patch-only inputs can compose identical files, which DiffView doesn't display reliably.
  if (file.getExpandEnabled()) return null;
  if (highlightReady) {
    file.initSyntax({ registerHighlighter: diffViewHighlighter });
  }
  file.buildSplitDiffLines();
  file.buildUnifiedDiffLines();
  return file;
}

function subscribeToTheme(onChange: () => void) {
  const observer = new MutationObserver(onChange);
  observer.observe(document.documentElement, { attributes: true, attributeFilter: ["class"] });
  return () => observer.disconnect();
}

const getTheme = () => document.documentElement.classList.contains("dark") ? "dark" : "light";
const getServerTheme = () => "light" as const;

const patchColors = {
  "--diff-border--": "var(--border-subtle)",
  "--diff-add-content--": "var(--diff-add-bg)",
  "--diff-del-content--": "var(--diff-del-bg)",
  "--diff-add-lineNumber--": "var(--diff-add-gutter)",
  "--diff-del-lineNumber--": "var(--diff-del-gutter)",
  "--diff-plain-content--": "var(--surface)",
  "--diff-plain-lineNumber--": "var(--surface-subtle)",
  "--diff-plain-lineNumber-color--": "var(--muted-foreground)",
  "--diff-empty-content--": "var(--surface-subtle)",
} as React.CSSProperties;

function LibraryDiffView({
  file,
  mode,
  wrap,
  highlightReady,
}: {
  file: DiffFile;
  mode: "unified" | "split";
  wrap: boolean;
  highlightReady: boolean;
}) {
  const theme = React.useSyncExternalStore(subscribeToTheme, getTheme, getServerTheme);
  return (
    <DiffView
      diffFile={file}
      diffViewMode={mode === "unified" ? DiffModeEnum.Unified : DiffModeEnum.SplitGitHub}
      diffViewWrap={wrap}
      diffViewTheme={theme}
      diffViewHighlight={highlightReady}
      registerHighlighter={diffViewHighlighter}
      diffViewFontSize={12}
      style={patchColors}
    />
  );
}

function findLibraryHunkRow(root: HTMLElement, firstLine: DiffLine, mode: "unified" | "split") {
  const side = firstLine.type === "del" ? "old" : "new";
  const lineNumber = side === "old" ? firstLine.oldLine : firstLine.newLine;
  const selector = mode === "unified"
    ? `[data-line-${side}-num="${lineNumber}"]`
    : `td[data-side="${side}"] [data-line-num="${lineNumber}"], table[data-mode="${side}"] [data-line-num="${lineNumber}"]`;
  return root.querySelector(selector)?.closest("tr");
}

type AdapterProps = Pick<
  CodeDiffCardProps,
  "filePath" | "lines" | "activeLineNumber" | "focusLineSeq" | "lineAnnotations" |
  "scrollContainerRef" | "maxHeightClassName"
> & {
  mode: "unified" | "split";
  wrap: boolean;
  handlers: DiffCommentHandlers;
  commentsCount: number;
  previewLines?: number;
  onExpandCurtain: () => void;
};

type DiffBodyProps = VirtualizedDiffTableProps & {
  totalRows: number;
  virtual: boolean;
  diffFile: DiffFile | null;
  highlightReady: boolean;
};

function DiffBody({ totalRows, virtual, diffFile, highlightReady, ...props }: DiffBodyProps) {
  if (virtual) return <VirtualizedDiffTable {...props} />;

  const { activeMode, activeWrap } = props;
  return (
    <div data-diff-virtualized="false" data-diff-total-rows={totalRows} className="w-full overflow-x-auto font-mono text-[12px] leading-[1.65]">
      {diffFile ? (
        <LibraryDiffView file={diffFile} mode={activeMode} wrap={activeWrap} highlightReady={highlightReady} />
      ) : (
        <table className={cn("w-full border-collapse", activeWrap && "table-fixed")}>
          <DiffColumns mode={activeMode} wrap={activeWrap} />
          <tbody>
            {activeMode === "unified" ? <UnifiedDiffRows {...props} /> : <SplitDiffRows {...props} />}
          </tbody>
        </table>
      )}
    </div>
  );
}

export function CodeDiffViewAdapter({
  filePath, lines, mode, wrap, handlers, commentsCount, activeLineNumber, focusLineSeq,
  lineAnnotations, scrollContainerRef, maxHeightClassName, previewLines, onExpandCurtain,
}: AdapterProps) {
  const bodyRef = React.useRef<HTMLDivElement>(null);
  const curtainSentinelRef = React.useRef<HTMLDivElement>(null);
  const scrollToIndexRef = React.useRef<((index: number, align?: "start" | "center") => void) | null>(null);
  const pendingHunkRef = React.useRef<number | null>(null);
  const showCurtain = previewLines !== undefined;
  const visibleLines = React.useMemo(
    () => previewLines === undefined ? lines : lines.slice(0, previewLines),
    [lines, previewLines],
  );
  const hunks = React.useMemo(() => extractHunks(lines), [lines]);
  const splitRows = React.useMemo(() => mode === "split" ? buildSplitRows(visibleLines) : [], [mode, visibleLines]);
  const totalRows = mode === "unified" ? visibleLines.length : splitRows.length;
  const virtual = totalRows > DIFF_VIRTUAL_THRESHOLD;
  const targetRow = React.useMemo(
    () => findLineRowIndex(mode, visibleLines, splitRows, activeLineNumber),
    [mode, visibleLines, splitRows, activeLineNumber],
  );
  // Review rows keep the existing comment keys, accessible controls and active-line markers.
  const requiresReviewRows = handlers.canAddComment || commentsCount > 0 ||
    Boolean(handlers.onOpenLineInEditor) || Boolean(lineAnnotations?.size) || targetRow >= 0;
  const highlightReady = useHighlightLanguage(filePath);
  const diffFile = React.useMemo(
    () => virtual || showCurtain || requiresReviewRows ? null : createDiffFile(filePath, visibleLines, highlightReady),
    [virtual, showCurtain, requiresReviewRows, filePath, visibleLines, highlightReady],
  );

  const scrollToHunk = React.useCallback((lineIndex: number) => {
    if (virtual && scrollToIndexRef.current) {
      const rowIndex = mode === "unified"
        ? lineIndex
        : splitRows.findIndex((row) => row.kind === "hunk" && row.hunkIdx === lineIndex);
      if (rowIndex >= 0) scrollToIndexRef.current(rowIndex, "start");
      return;
    }
    window.requestAnimationFrame(() => {
      const root = bodyRef.current;
      if (!root) return;
      const row = diffFile && visibleLines[lineIndex + 1]
        ? findLibraryHunkRow(root, visibleLines[lineIndex + 1], mode)
        : root.querySelector(`tr[data-hunk-idx="${lineIndex}"]`);
      row?.scrollIntoView({ behavior: "smooth", block: "start" });
    });
  }, [diffFile, mode, splitRows, virtual, visibleLines]);

  function jumpToHunk(lineIndex: number) {
    if (showCurtain) {
      pendingHunkRef.current = lineIndex;
      onExpandCurtain();
    } else {
      scrollToHunk(lineIndex);
    }
  }

  React.useEffect(() => {
    if (pendingHunkRef.current === null || showCurtain) return;
    const lineIndex = pendingHunkRef.current;
    pendingHunkRef.current = null;
    scrollToHunk(lineIndex);
  }, [showCurtain, scrollToHunk]);

  React.useEffect(() => {
    if (activeLineNumber == null || activeLineNumber <= 0) return;
    if (showCurtain && targetRow < 0) { onExpandCurtain(); return; }
    if (virtual && targetRow >= 0 && scrollToIndexRef.current) {
      scrollToIndexRef.current(targetRow, "center");
      return;
    }
    bodyRef.current?.querySelector('tr[data-active-line="true"]')
      ?.scrollIntoView({ behavior: "smooth", block: "center" });
  }, [activeLineNumber, focusLineSeq, onExpandCurtain, showCurtain, targetRow, virtual]);

  return (
    <>
      {hunks.length >= 2 && <CodeDiffHunkRibbon hunks={hunks} onJumpToHunk={jumpToHunk} />}
      <div ref={bodyRef} className="relative w-full overflow-hidden rounded-b-xl">
        <DiffBody
          totalRows={totalRows} virtual={virtual} diffFile={diffFile} highlightReady={highlightReady}
          filePath={filePath} activeMode={mode} activeWrap={wrap}
          codeCellWrap={wrap ? "whitespace-pre-wrap break-words" : "whitespace-pre"}
          visibleLines={visibleLines} splitRows={splitRows} handlers={handlers}
          commentsCount={commentsCount} activeLineNumber={activeLineNumber}
          initialTargetIndex={targetRow} scrollContainerRef={scrollContainerRef}
          maxHeightClassName={maxHeightClassName} scrollToIndexRef={scrollToIndexRef}
          lineAnnotations={lineAnnotations}
        />
        <CodeDiffCurtain
          showCurtain={showCurtain} hiddenLineCount={lines.length - visibleLines.length}
          onExpandCurtain={onExpandCurtain} sentinelRef={curtainSentinelRef}
        />
      </div>
    </>
  );
}
