import { type FileDiffMetadata, parsePatchFiles } from "@pierre/diffs";
import { FileDiff } from "@pierre/diffs/react";
import * as React from "react";
import { cn } from "@/lib/cn";
import type { CodeDiffCardProps, DiffLine } from "./code-diff";
import {
  buildSplitRows,
  CodeDiffCurtain,
  CodeDiffHunkRibbon,
  extractHunks,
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
const MAX_SOURCE_LINE = 10_000;

const PIERRE_DIFF_UNSAFE_CSS = `
:host, [data-diffs] {
  --diffs-font-size: 12px;
  --diffs-line-height: 1.65;
  --diffs-bg: var(--surface);
  --diffs-addition-color-override: var(--diff-add-bg);
  --diffs-deletion-color-override: var(--diff-del-bg);
}
`;

function sanitizePatchPath(filePath: string): string {
  const cleaned = filePath.replace(/[\r\n\t]/g, "").replace(/^\/+/, "");
  return cleaned || "file";
}

function serializeTextPatch(filePath: string, lines: readonly DiffLine[]): string | null {
  const safePath = sanitizePatchPath(filePath);
  const patch = [`diff --git a/${safePath} b/${safePath}`, `--- a/${safePath}`, `+++ b/${safePath}`];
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

function supportsPierreDiffs(): boolean {
  return (
    typeof window === "undefined" ||
    (typeof SVGElement !== "undefined" &&
      typeof HTMLElement !== "undefined" &&
      "attachShadow" in HTMLElement.prototype)
  );
}

function createPierreFileDiff(filePath: string, lines: readonly DiffLine[]): FileDiffMetadata | null {
  if (!supportsPierreDiffs()) return null;
  const patch = serializeTextPatch(filePath, lines);
  if (!patch) return null;
  try {
    const parsed = parsePatchFiles(patch);
    const file = parsed[0]?.files[0];
    if (!file || file.hunks.length === 0) return null;
    return file;
  } catch {
    return null;
  }
}

function escapeHtml(text: string): string {
  return text
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;");
}

function buildSsrPrerenderedHtml(lines: readonly DiffLine[], mode: "unified" | "split"): string {
  const rows: string[] = [];
  for (const line of lines) {
    if (line.type === "hunk") {
      rows.push(`<div data-hunk-separator="">${escapeHtml(line.text)}</div>`);
      continue;
    }
    const oldAttr = line.oldLine != null ? ` data-line-old-num="${line.oldLine}"` : "";
    const newAttr = line.newLine != null ? ` data-line-new-num="${line.newLine}"` : "";
    const oldCell = line.oldLine != null ? `<span data-column-number="old"${oldAttr}>${line.oldLine}</span>` : "";
    const newCell = line.newLine != null ? `<span data-column-number="new"${newAttr}>${line.newLine}</span>` : "";
    rows.push(
      `<div data-line="" data-line-type="${line.type}">${oldCell}${newCell}<span data-line-content="">${escapeHtml(line.text)}</span></div>`,
    );
  }
  return `<pre data-diffs="" data-diff-style="${mode}"><code>${rows.join("")}</code></pre>`;
}

function subscribeToTheme(onChange: () => void) {
  if (typeof document === "undefined" || typeof MutationObserver === "undefined") {
    return () => {};
  }
  const observer = new MutationObserver(onChange);
  observer.observe(document.documentElement, { attributes: true, attributeFilter: ["class"] });
  return () => observer.disconnect();
}

const getTheme = () =>
  typeof document !== "undefined" && document.documentElement.classList.contains("dark")
    ? ("dark" as const)
    : ("light" as const);
const getServerTheme = () => "light" as const;

function LibraryDiffView({
  fileDiff,
  lines,
  mode,
  wrap,
}: {
  fileDiff: FileDiffMetadata;
  lines: readonly DiffLine[];
  mode: "unified" | "split";
  wrap: boolean;
}) {
  const theme = React.useSyncExternalStore(subscribeToTheme, getTheme, getServerTheme);
  const options = React.useMemo(
    () => ({
      diffStyle: mode,
      overflow: wrap ? ("wrap" as const) : ("scroll" as const),
      themeType: theme,
      disableFileHeader: true,
      diffIndicators: "classic" as const,
      hunkSeparators: "line-info" as const,
      unsafeCSS: PIERRE_DIFF_UNSAFE_CSS,
    }),
    [mode, wrap, theme],
  );
  const prerenderedHTML = React.useMemo(
    () => (typeof window === "undefined" ? buildSsrPrerenderedHtml(lines, mode) : undefined),
    [lines, mode],
  );

  return (
    <div data-component="pierre-diff-view" data-diff-mode={mode}>
      <FileDiff
        fileDiff={fileDiff}
        options={options}
        prerenderedHTML={prerenderedHTML}
        disableWorkerPool
      />
    </div>
  );
}

function findLibraryHunkRow(root: HTMLElement, firstLine: DiffLine) {
  const container = root.querySelector("diffs-container");
  const shadow = container?.shadowRoot;
  if (!shadow) return null;
  const lineNumber = firstLine.type === "del" ? firstLine.oldLine : firstLine.newLine;
  if (lineNumber == null) return null;
  return shadow.querySelector<HTMLElement>(`[data-line="${lineNumber}"], [data-column-number="${lineNumber}"]`);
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
  pierreDiff: FileDiffMetadata | null;
};

function DiffBody({ totalRows, virtual, pierreDiff, ...props }: DiffBodyProps) {
  if (virtual) return <VirtualizedDiffTable {...props} />;

  const { activeMode, activeWrap, visibleLines } = props;
  return (
    <div data-diff-virtualized="false" data-diff-total-rows={totalRows} className="w-full overflow-x-auto font-mono text-[12px] leading-[1.65]">
      {pierreDiff ? (
        <LibraryDiffView fileDiff={pierreDiff} lines={visibleLines} mode={activeMode} wrap={activeWrap} />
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
  const pierreDiff = React.useMemo(
    () => virtual || showCurtain || requiresReviewRows ? null : createPierreFileDiff(filePath, visibleLines),
    [virtual, showCurtain, requiresReviewRows, filePath, visibleLines],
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
      const row = pierreDiff && visibleLines[lineIndex + 1]
        ? findLibraryHunkRow(root, visibleLines[lineIndex + 1])
        : root.querySelector(`tr[data-hunk-idx="${lineIndex}"]`);
      row?.scrollIntoView({ behavior: "smooth", block: "start" });
    });
  }, [pierreDiff, mode, splitRows, virtual, visibleLines]);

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
          totalRows={totalRows} virtual={virtual} pierreDiff={pierreDiff}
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
