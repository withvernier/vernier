import { QuickLookDialog, useQuickLookTrigger } from "./file-preview";
import { useClipboard } from "./use-clipboard";
import * as React from "react";
import { useVirtualizer } from "@tanstack/react-virtual";
import {
  Check, ChevronDown, ChevronRight, Columns2, Copy, FileCode2, MessageSquare, Rows2, WrapText,
} from "lucide-react";
import { cn } from "@/lib/cn";
import {
  buildSplitRows, CodeDiffCurtain, CodeDiffHunkRibbon, extractHunks, type SplitRow,
} from "./code-diff-helpers";
import {
  buildVirtualDiffSlice, DIFF_ROW_ESTIMATE_PX, SplitDiffRowContent, SplitDiffRows,
  UnifiedDiffRowContent, UnifiedDiffRows, VirtualDiffSpacer, type DiffCommentHandlers,
} from "./code-diff-rows";

export interface DiffLine {
  type: "ctx" | "add" | "del" | "hunk";
  oldLine?: number;
  newLine?: number;
  text: string;
}

export interface InlineComment {
  id: string;
  filePath: string;
  lineKey: string;
  lineNumber: number;
  commitSha?: string;
  readOnly?: boolean;
  author: string;
  time: string;
  text: string;
}

export const DIFF_VIRTUAL_THRESHOLD = 120;
const DIFF_VIRTUAL_OVERSCAN = 25;
const CURTAIN_PREVIEW_LINES = 48;
const useIsomorphicLayoutEffect =
  typeof window !== "undefined" ? React.useLayoutEffect : React.useEffect;

function splitFilePath(filePath: string): { dir: string; name: string } {
  const idx = filePath.lastIndexOf("/");
  return idx === -1 ? { dir: "", name: filePath } : { dir: filePath.slice(0, idx + 1), name: filePath.slice(idx + 1) };
}

export function DiffstatBlocks({ additions, deletions }: { additions: number; deletions: number }) {
  const total = additions + deletions;
  const addBlocks =
    total === 0 || additions === 0 ? 0 : deletions === 0 ? 5 : Math.max(1, Math.min(4, Math.round((additions / total) * 5)));
  const delBlocks = total === 0 || deletions === 0 ? 0 : Math.max(1, 5 - addBlocks);
  const neutralBlocks = Math.max(0, 5 - addBlocks - delBlocks);

  return (
    <span data-slot="diffstat-blocks" className="inline-flex shrink-0 items-center gap-[2px]" aria-hidden="true">
      {Array.from({ length: addBlocks }).map((_, i) => (
        <span key={`a-${i}`} className="size-[6px] rounded-[1.5px] bg-success-fg" />
      ))}
      {Array.from({ length: delBlocks }).map((_, i) => (
        <span key={`d-${i}`} className="size-[6px] rounded-[1.5px] bg-danger-fg" />
      ))}
      {Array.from({ length: neutralBlocks }).map((_, i) => (
        <span key={`n-${i}`} className="size-[6px] rounded-[1.5px] bg-border-strong/50" />
      ))}
    </span>
  );
}

function useDiffScrollMargin(
  scrollContainerRef: React.RefObject<HTMLElement | null> | undefined,
  containerRef: React.RefObject<HTMLDivElement | null>,
): number {
  const [scrollMargin, setScrollMargin] = React.useState(0);
  useIsomorphicLayoutEffect(() => {
    if (!scrollContainerRef) {
      setScrollMargin(0);
      return;
    }
    const updateMargin = () => {
      const scrollEl = scrollContainerRef.current;
      const listEl = containerRef.current;
      if (!scrollEl || !listEl) return;
      const delta = listEl.getBoundingClientRect().top - scrollEl.getBoundingClientRect().top + scrollEl.scrollTop;
      const next = Math.max(0, Math.round(delta));
      setScrollMargin((prev) => (prev === next ? prev : next));
    };
    updateMargin();
    if (typeof ResizeObserver === "undefined" || !scrollContainerRef.current) return;
    const ro = new ResizeObserver(updateMargin);
    ro.observe(scrollContainerRef.current);
    if (containerRef.current) ro.observe(containerRef.current);
    return () => ro.disconnect();
  }, [scrollContainerRef, containerRef]);
  return scrollMargin;
}

function findLineRowIndex(
  mode: "unified" | "split",
  visibleLines: DiffLine[],
  splitRows: SplitRow[],
  lineNumber: number | null | undefined,
): number {
  if (lineNumber == null || lineNumber <= 0) return -1;
  if (mode === "unified") {
    return visibleLines.findIndex(
      (line) => line.type !== "hunk" && (line.newLine === lineNumber || line.oldLine === lineNumber),
    );
  }
  return splitRows.findIndex(
    (row) => row.kind === "pair" && (row.right?.line.newLine === lineNumber || row.left?.line.oldLine === lineNumber),
  );
}

interface VirtualizedDiffTableProps {
  filePath: string;
  activeMode: "unified" | "split";
  activeWrap: boolean;
  codeCellWrap: string;
  visibleLines: DiffLine[];
  splitRows: SplitRow[];
  handlers: DiffCommentHandlers;
  commentsCount: number;
  activeLineNumber?: number | null;
  initialTargetIndex: number;
  scrollContainerRef?: React.RefObject<HTMLElement | null>;
  maxHeightClassName?: string;
  scrollToIndexRef: React.MutableRefObject<((index: number, align?: "start" | "center") => void) | null>;
}

// A virtual spacer or hunk can span columns in the first row of a fixed-layout table.
function DiffColumns({ mode, wrap }: { mode: "unified" | "split"; wrap: boolean }) {
  if (mode === "split") {
    const codeWidth = wrap ? undefined : "w-[45%]";
    return (
      <colgroup>
        <col className="w-10" />
        <col className={codeWidth} />
        <col className="w-11" />
        <col className={codeWidth} />
      </colgroup>
    );
  }
  return (
    <colgroup>
      <col className="w-11" />
      <col className="w-10" />
      <col />
    </colgroup>
  );
}

function VirtualizedDiffTable({
  filePath, activeMode, activeWrap, codeCellWrap, visibleLines, splitRows,
  handlers, commentsCount, activeLineNumber, initialTargetIndex,
  scrollContainerRef, maxHeightClassName, scrollToIndexRef,
}: VirtualizedDiffTableProps) {
  const internalScrollRef = React.useRef<HTMLDivElement | null>(null);
  const listContainerRef = React.useRef<HTMLDivElement | null>(null);
  const totalRows = activeMode === "unified" ? visibleLines.length : splitRows.length;
  const scrollMargin = useDiffScrollMargin(scrollContainerRef, listContainerRef);

  const getItemKey = React.useCallback(
    (index: number) => {
      if (activeMode === "unified") return `${filePath}:u:${index}`;
      const row = splitRows[index];
      return row?.kind === "hunk" ? `${filePath}:sh:${row.hunkIdx ?? index}` : `${filePath}:sp:${index}`;
    },
    [activeMode, filePath, splitRows],
  );

  const virtualizer = useVirtualizer({
    count: totalRows,
    getScrollElement: () => (scrollContainerRef ? scrollContainerRef.current : internalScrollRef.current),
    estimateSize: () => DIFF_ROW_ESTIMATE_PX,
    overscan: DIFF_VIRTUAL_OVERSCAN,
    scrollMargin,
    initialRect: { width: 0, height: 660 },
    getItemKey,
  });

  React.useEffect(() => {
    scrollToIndexRef.current = (index: number, align: "start" | "center" = "start") => {
      virtualizer.scrollToIndex(index, { align, behavior: "smooth" });
    };
    return () => { scrollToIndexRef.current = null; };
  }, [virtualizer, scrollToIndexRef]);

  React.useEffect(() => {
    virtualizer.measure();
  }, [virtualizer, handlers.draftLineKey, commentsCount, activeWrap, activeMode]);

  const setContainerRef = React.useCallback(
    (node: HTMLDivElement | null) => {
      listContainerRef.current = node;
      if (!scrollContainerRef) internalScrollRef.current = node;
    },
    [scrollContainerRef],
  );

  const slice = buildVirtualDiffSlice(
    virtualizer.getVirtualItems(), totalRows, virtualizer.getTotalSize(),
    virtualizer.options.scrollMargin, getItemKey, initialTargetIndex,
  );
  const colSpan = activeMode === "unified" ? 3 : 4;

  return (
    <div
      ref={setContainerRef}
      data-diff-virtualized="true"
      data-diff-total-rows={totalRows}
      className={cn(
        "w-full font-mono text-[12px] leading-[1.65]",
        scrollContainerRef ? "overflow-x-auto" : cn("overflow-auto", maxHeightClassName ?? "max-h-[70vh]"),
      )}
    >
      <table className={cn("w-full border-collapse", activeWrap && "table-fixed")}>
        <DiffColumns mode={activeMode} wrap={activeWrap} />
        <VirtualDiffSpacer side="top" colSpan={colSpan} height={slice.paddingTop} />
        {slice.items.map((item) => (
          <tbody
            key={item.key}
            data-index={item.index}
            data-diff-virtual-row={item.index}
            ref={slice.useFallback ? undefined : virtualizer.measureElement}
          >
            {activeMode === "unified" ? (
              <UnifiedDiffRowContent
                filePath={filePath} line={visibleLines[item.index]} index={item.index}
                codeCellWrap={codeCellWrap} handlers={handlers} activeLineNumber={activeLineNumber}
              />
            ) : (
              <SplitDiffRowContent
                filePath={filePath} row={splitRows[item.index]} rowIdx={item.index}
                codeCellWrap={codeCellWrap} handlers={handlers} activeLineNumber={activeLineNumber}
              />
            )}
          </tbody>
        ))}
        <VirtualDiffSpacer side="bottom" colSpan={colSpan} height={slice.paddingBottom} />
      </table>
    </div>
  );
}

interface CodeDiffHeaderProps {
  onPreview?: React.KeyboardEventHandler<HTMLDivElement>;
  filePath: string;
  additions: number;
  deletions: number;
  badge?: React.ReactNode;
  commentsCount: number;
  collapsed: boolean;
  activeMode: "unified" | "split";
  activeWrap: boolean;
  viewed: boolean;
  copied: boolean;
  hasDraft: boolean;
  showModeControl: boolean;
  showWrapControl: boolean;
  onToggleCollapse: () => void;
  onToggleMode: (e: React.MouseEvent) => void;
  onToggleWrap: (e: React.MouseEvent) => void;
  onToggleViewed?: (meta?: { hasDraft: boolean }) => void;
  onCopy: (e: React.MouseEvent) => void;
}

function CodeDiffHeader(p: CodeDiffHeaderProps) {
  const { dir, name } = splitFilePath(p.filePath);
  return (
    <div
      data-slot="code-diff-header"
      onClick={p.onToggleCollapse}
      role="button"
      tabIndex={0}
      aria-expanded={!p.collapsed} aria-keyshortcuts={p.onPreview ? "Space" : undefined}
      title={p.onPreview ? "Quick Look · Space" : undefined}
      onKeyDown={(e) => {
        if (e.currentTarget !== e.target) return;
        if (e.key === "Enter") { e.preventDefault(); p.onToggleCollapse(); }
        else p.onPreview?.(e);
      }}
      className={cn(
        "@container/diffcard sticky top-0 z-10 flex items-center justify-between gap-2 bg-surface/98 backdrop-blur-sm px-3 py-2",
        "cursor-pointer select-none transition-colors hover:bg-surface-subtle/90",
        p.collapsed ? "rounded-xl" : "rounded-t-xl border-b border-border-subtle",
      )}
    >
      <div className="flex min-w-0 flex-1 items-center gap-1.5 overflow-hidden">
        {p.collapsed ? <ChevronRight className="size-3.5 shrink-0 text-muted-foreground" /> : <ChevronDown className="size-3.5 shrink-0 text-muted-foreground" />}
        <FileCode2 className="size-3.5 shrink-0 text-muted-foreground" />
        <span className="min-w-0 truncate font-mono text-[12px] leading-4" title={p.filePath}>
          {dir && <span className="hidden @[520px]/diffcard:inline text-muted-foreground/65">{dir}</span>}
          <span className="font-semibold text-foreground">{name}</span>
        </span>
        {p.badge}
        {p.commentsCount > 0 && (
          <span className="inline-flex shrink-0 items-center gap-1 rounded-full border border-info-border bg-info-bg px-1.5 py-0 font-mono text-[10.5px] leading-4 text-info-fg tabular-nums">
            <MessageSquare className="size-2.5" />
            {p.commentsCount}
          </span>
        )}
      </div>

      <div className="flex shrink-0 items-center gap-1.5">
        <span className="hidden @[600px]/diffcard:inline-flex">
          <DiffstatBlocks additions={p.additions} deletions={p.deletions} />
        </span>
        <span className="font-mono text-[11px] tabular-nums">
          <span className="text-success-fg">+{p.additions}</span>{" "}
          <span className="text-danger-fg">−{p.deletions}</span>
        </span>
        {p.showModeControl && (
          <button
            type="button"
            onClick={p.onToggleMode}
            title={p.activeMode === "unified" ? "Режим Split" : "Режим Unified"}
            aria-label={p.activeMode === "unified" ? "Переключить на Split" : "Переключить на Unified"}
            className="inline-flex size-6 items-center justify-center rounded-md border border-transparent text-muted-foreground transition-colors hover:border-border hover:bg-surface hover:text-foreground cursor-pointer"
          >
            {p.activeMode === "unified" ? <Columns2 className="size-3.5" /> : <Rows2 className="size-3.5" />}
          </button>
        )}
        {p.showWrapControl && (
          <button
            type="button"
            onClick={p.onToggleWrap}
            title={p.activeWrap ? "Отключить перенос строк" : "Переносить длинные строки"}
            aria-pressed={p.activeWrap}
            className={cn(
              "inline-flex size-6 items-center justify-center rounded-md border transition-colors cursor-pointer",
              p.activeWrap ? "border-border bg-surface text-foreground" : "border-transparent text-muted-foreground hover:border-border hover:bg-surface hover:text-foreground",
            )}
          >
            <WrapText className="size-3.5" />
          </button>
        )}
        {p.onToggleViewed && (
          <button
            type="button"
            role="checkbox"
            aria-checked={p.viewed}
            onClick={(e) => { e.stopPropagation(); p.onToggleViewed!({ hasDraft: p.hasDraft }); }}
            className={cn(
              "inline-flex items-center gap-1.5 rounded-md border px-2 py-0.5 text-[11px] font-medium transition-colors cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)]",
              p.viewed ? "border-success-border bg-success-bg text-success-fg" : "border-border bg-surface text-muted-foreground hover:border-border-strong hover:text-foreground",
            )}
          >
            <span className={cn("inline-flex size-3 items-center justify-center rounded-[3px] border transition-colors", p.viewed ? "border-success-fg bg-success-fg text-white dark:text-canvas" : "border-border-strong bg-transparent")}>
              {p.viewed && <Check className="size-2.5 stroke-[3]" />}
            </span>
            <span className="hidden @[420px]/diffcard:inline">{p.viewed ? "Просмотрено" : "Отметить"}</span>
          </button>
        )}
        <button
          type="button"
          onClick={p.onCopy}
          className="inline-flex size-6 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-surface hover:text-foreground cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)]"
          title={p.copied ? "Путь скопирован" : "Скопировать путь"}
          aria-label="Скопировать путь файла"
        >
          {p.copied ? <Check className="size-3.5 text-success-fg" /> : <Copy className="size-3.5" />}
        </button>
      </div>
    </div>
  );
}

interface DiffJumpParams {
  cardRef: React.RefObject<HTMLDivElement | null>;
  scrollToIndexRef: React.MutableRefObject<((index: number, align?: "start" | "center") => void) | null>;
  activeMode: "unified" | "split";
  collapsed: boolean;
  showCurtain: boolean;
  shouldVirtualize: boolean;
  splitRows: SplitRow[];
  activeLineNumber?: number | null;
  focusLineSeq?: number;
  targetLineRowIdx: number;
  onExpandCurtain: () => void;
}

function useCodeDiffNavigation({
  cardRef, scrollToIndexRef, activeMode, collapsed, showCurtain, shouldVirtualize,
  splitRows, activeLineNumber, focusLineSeq, targetLineRowIdx, onExpandCurtain,
}: DiffJumpParams) {
  const pendingHunkRef = React.useRef<number | null>(null);

  const scrollToHunkNow = React.useCallback(
    (lineIndex: number) => {
      if (shouldVirtualize && scrollToIndexRef.current) {
        const idx =
          activeMode === "unified"
            ? lineIndex
            : splitRows.findIndex((row) => row.kind === "hunk" && row.hunkIdx === lineIndex);
        if (idx >= 0) scrollToIndexRef.current(idx, "start");
        return;
      }
      window.requestAnimationFrame(() => {
        const row = cardRef.current?.querySelector<HTMLElement>(`tr[data-hunk-idx="${lineIndex}"]`);
        row?.scrollIntoView({ behavior: "smooth", block: "start" });
      });
    },
    [activeMode, cardRef, scrollToIndexRef, shouldVirtualize, splitRows],
  );

  const jumpToHunk = React.useCallback(
    (lineIndex: number) => {
      if (showCurtain) { pendingHunkRef.current = lineIndex; onExpandCurtain(); return; }
      scrollToHunkNow(lineIndex);
    },
    [onExpandCurtain, showCurtain, scrollToHunkNow],
  );

  React.useEffect(() => {
    if (pendingHunkRef.current === null || showCurtain) return;
    const lineIndex = pendingHunkRef.current;
    pendingHunkRef.current = null;
    scrollToHunkNow(lineIndex);
  }, [showCurtain, scrollToHunkNow]);

  React.useEffect(() => {
    if (collapsed || activeLineNumber == null || activeLineNumber <= 0) return;
    if (showCurtain) { onExpandCurtain(); return; }
    if (shouldVirtualize && targetLineRowIdx >= 0 && scrollToIndexRef.current) {
      scrollToIndexRef.current(targetLineRowIdx, "center");
      return;
    }
    const row = cardRef.current?.querySelector<HTMLElement>(`tr[data-line-num="${activeLineNumber}"]`);
    row?.scrollIntoView({ behavior: "smooth", block: "center" });
  }, [activeLineNumber, focusLineSeq, cardRef, collapsed, onExpandCurtain, scrollToIndexRef, showCurtain, shouldVirtualize, targetLineRowIdx]);

  return jumpToHunk;
}

export interface CodeDiffCardProps {
  preview?: boolean;
  filePath: string;
  additions: number;
  deletions: number;
  lines: DiffLine[];
  isGenerated?: boolean;
  badge?: React.ReactNode;
  mode?: "unified" | "split";
  wrap?: boolean;
  viewed?: boolean;
  onToggleViewed?: (meta?: { hasDraft: boolean }) => void;
  collapsed?: boolean;
  onToggleCollapsed?: () => void;
  comments?: InlineComment[];
  onAddComment?: (lineKey: string, lineNumber: number, text: string) => void;
  onDeleteComment?: (id: string) => void;
  onModeChange?: (mode: "unified" | "split") => void;
  onWrapChange?: (wrap: boolean) => void;
  showControls?: boolean;
  scrollContainerRef?: React.RefObject<HTMLElement | null>;
  maxHeightClassName?: string;
  activeLineNumber?: number | null;
  focusLineSeq?: number;
}

function groupCommentsByLine(comments: InlineComment[]): Map<string, InlineComment[]> {
  const map = new Map<string, InlineComment[]>();
  for (const c of comments) {
    const list = map.get(c.lineKey) ?? [];
    list.push(c);
    map.set(c.lineKey, list);
  }
  return map;
}

function useCopyPath(filePath: string) {
  const { copied, copy } = useClipboard(filePath);
  const onCopy = React.useCallback((e: React.MouseEvent) => {
    e.stopPropagation();
    void copy();
  }, [copy]);
  return { copied, onCopy };
}

export const CodeDiffCard = React.memo(function CodeDiffCard({
  filePath, additions, deletions, lines, isGenerated = false, badge, preview,
  mode = "unified", wrap = true, viewed = false, onToggleViewed,
  collapsed: controlledCollapsed, onToggleCollapsed, comments = [],
  onAddComment, onDeleteComment, onModeChange, onWrapChange, showControls = false,
  scrollContainerRef, maxHeightClassName, activeLineNumber, focusLineSeq,
}: CodeDiffCardProps) {
  const [looking, setLooking] = React.useState(false);
  const { onKeyDown, ...hover } = useQuickLookTrigger(() => setLooking(true));
  const cardRef = React.useRef<HTMLDivElement | null>(null);
  const curtainSentinelRef = React.useRef<HTMLDivElement | null>(null);
  const scrollToIndexRef = React.useRef<((index: number, align?: "start" | "center") => void) | null>(null);
  const { copied, onCopy } = useCopyPath(filePath);
  const [localCollapsed, setLocalCollapsed] = React.useState(false);
  const [localMode, setLocalMode] = React.useState<"unified" | "split">(mode);
  const [localWrap, setLocalWrap] = React.useState<boolean>(wrap);
  const [draftLineKey, setDraftLineKey] = React.useState<string | null>(null);

  const shouldCurtainByDefault =
    (isGenerated || (additions === 0 && deletions > 120) || (deletions === 0 && additions > 300)) && lines.length > 60;
  const [curtainExpanded, setCurtainExpanded] = React.useState<boolean>(!shouldCurtainByDefault);

  React.useEffect(() => setCurtainExpanded(!shouldCurtainByDefault), [filePath, shouldCurtainByDefault]);
  React.useEffect(() => setLocalMode(mode), [mode]);
  React.useEffect(() => setLocalWrap(wrap), [wrap]);

  const activeMode = onModeChange ? mode : localMode;
  const activeWrap = onWrapChange ? wrap : localWrap;
  const collapsed = controlledCollapsed ?? localCollapsed;
  const toggleCollapse = onToggleCollapsed ?? (() => setLocalCollapsed((v) => !v));
  const expandCurtain = React.useCallback(() => setCurtainExpanded(true), []);

  const showCurtain = !collapsed && shouldCurtainByDefault && !curtainExpanded && lines.length > CURTAIN_PREVIEW_LINES;
  const visibleLines = React.useMemo(
    () => (collapsed ? [] : showCurtain ? lines.slice(0, CURTAIN_PREVIEW_LINES) : lines),
    [collapsed, showCurtain, lines],
  );
  const hiddenLineCount = showCurtain ? Math.max(0, lines.length - visibleLines.length) : 0;
  const hunks = React.useMemo(() => extractHunks(lines), [lines]);
  const splitRows = React.useMemo(
    () => (!collapsed && activeMode === "split" ? buildSplitRows(visibleLines) : []),
    [collapsed, activeMode, visibleLines],
  );
  const totalRows = activeMode === "unified" ? visibleLines.length : splitRows.length;
  const shouldVirtualize = totalRows > DIFF_VIRTUAL_THRESHOLD;
  const targetLineRowIdx = React.useMemo(
    () => findLineRowIndex(activeMode, visibleLines, splitRows, activeLineNumber),
    [activeMode, visibleLines, splitRows, activeLineNumber],
  );
  const jumpToHunk = useCodeDiffNavigation({
    cardRef, scrollToIndexRef, activeMode, collapsed, showCurtain, shouldVirtualize,
    splitRows, activeLineNumber, focusLineSeq, targetLineRowIdx, onExpandCurtain: expandCurtain,
  });
  const submitComment = React.useCallback(
    (lineKey: string, lineNumber: number, text: string) => {
      if (!text || !onAddComment) return;
      onAddComment(lineKey, lineNumber, text);
      setDraftLineKey(null);
    },
    [onAddComment],
  );
  const commentsByLine = React.useMemo(() => groupCommentsByLine(comments), [comments]);
  const codeCellWrap = activeWrap ? "whitespace-pre-wrap break-words" : "whitespace-pre";
  const commentHandlers: DiffCommentHandlers = {
    commentsByLine, draftLineKey, onToggleDraftLine: setDraftLineKey,
    onSubmitComment: submitComment, onDeleteComment, canAddComment: Boolean(onAddComment),
  };

  return (
    <div ref={cardRef} {...(preview ? {} : hover)} data-slot="code-diff-card" data-viewed={viewed ? "true" : undefined} className={cn("rounded-xl border bg-surface coss-panel transition-[border-color,opacity] duration-150", viewed ? "border-border-subtle opacity-80 hover:opacity-100" : "border-border")}>
      {looking && <QuickLookDialog title={filePath} onClose={() => setLooking(false)}>
        <CodeDiffCard preview filePath={filePath} additions={additions} deletions={deletions}
          lines={lines} mode={activeMode} wrap={activeWrap} showControls maxHeightClassName="max-h-[65dvh]" />
      </QuickLookDialog>}
      <CodeDiffHeader onPreview={preview ? undefined : onKeyDown}
        filePath={filePath} additions={additions} deletions={deletions} badge={badge}
        commentsCount={comments.length} collapsed={collapsed} activeMode={activeMode}
        activeWrap={activeWrap} viewed={viewed} copied={copied} hasDraft={draftLineKey !== null}
        showModeControl={Boolean(showControls || onModeChange)} showWrapControl={Boolean(showControls || onWrapChange)}
        onToggleCollapse={toggleCollapse} onToggleViewed={onToggleViewed} onCopy={onCopy}
        onToggleMode={(e) => { e.stopPropagation(); const next = activeMode === "unified" ? "split" : "unified"; if (onModeChange) onModeChange(next); else setLocalMode(next); }}
        onToggleWrap={(e) => { e.stopPropagation(); const next = !activeWrap; if (onWrapChange) onWrapChange(next); else setLocalWrap(next); }}
      />
      {!collapsed && hunks.length >= 2 && <CodeDiffHunkRibbon hunks={hunks} onJumpToHunk={jumpToHunk} />}
      {!collapsed && (
        <div className="relative w-full overflow-hidden rounded-b-xl">
          {shouldVirtualize ? (
            <VirtualizedDiffTable
              filePath={filePath} activeMode={activeMode} activeWrap={activeWrap}
              codeCellWrap={codeCellWrap} visibleLines={visibleLines} splitRows={splitRows}
              handlers={commentHandlers} commentsCount={comments.length}
              activeLineNumber={activeLineNumber} initialTargetIndex={targetLineRowIdx}
              scrollContainerRef={scrollContainerRef} maxHeightClassName={maxHeightClassName}
              scrollToIndexRef={scrollToIndexRef}
            />
          ) : (
            <div data-diff-virtualized="false" data-diff-total-rows={totalRows} className="w-full overflow-x-auto font-mono text-[12px] leading-[1.65]">
              <table className={cn("w-full border-collapse", activeWrap && "table-fixed")}>
                <DiffColumns mode={activeMode} wrap={activeWrap} />
                <tbody>
                  {activeMode === "unified" ? (
                    <UnifiedDiffRows filePath={filePath} visibleLines={visibleLines} codeCellWrap={codeCellWrap} handlers={commentHandlers} activeLineNumber={activeLineNumber} />
                  ) : (
                    <SplitDiffRows filePath={filePath} splitRows={splitRows} codeCellWrap={codeCellWrap} handlers={commentHandlers} activeLineNumber={activeLineNumber} />
                  )}
                </tbody>
              </table>
            </div>
          )}
          <CodeDiffCurtain showCurtain={showCurtain} hiddenLineCount={hiddenLineCount} onExpandCurtain={expandCurtain} sentinelRef={curtainSentinelRef} />
        </div>
      )}
    </div>
  );
});
