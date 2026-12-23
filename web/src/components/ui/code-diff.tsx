import * as React from "react";
import { cn } from "@/lib/cn";
import { CodeDiffHeader } from "./code-diff-header";
import {
  buildSplitRows, CodeDiffCurtain, CodeDiffHunkRibbon, extractHunks, type SplitRow,
} from "./code-diff-helpers";
import {
  SplitDiffRows, UnifiedDiffRows, type DiffCommentHandlers,
} from "./code-diff-rows";
import {
  DIFF_VIRTUAL_THRESHOLD, DiffColumns, findLineRowIndex, VirtualizedDiffTable,
} from "./code-diff-virtual-table";
import { QuickLookDialog, useQuickLookTrigger } from "./file-preview";
import { useClipboard } from "./use-clipboard";

export { DiffstatBlocks } from "./code-diff-header";
export { DIFF_VIRTUAL_THRESHOLD } from "./code-diff-virtual-table";

export interface DiffLine {
  type: "ctx" | "add" | "del" | "hunk";
  oldLine?: number;
  newLine?: number;
  text: string;
  noNewline?: boolean;
}

export type DiffLineAnnotationTone = "danger" | "warning" | "info";

export interface DiffLineAnnotation {
  id: string;
  label: string;
  detail?: string;
  tone: DiffLineAnnotationTone;
  status?: string;
  kind?: string;
  original?: string;
  mutated?: string;
}

export type DiffLineAnnotationsByFile = ReadonlyMap<
  string,
  ReadonlyMap<number, readonly DiffLineAnnotation[]>
>;

const CodeDiffAnnotationsContext = React.createContext<DiffLineAnnotationsByFile | null>(null);

export function CodeDiffAnnotationsProvider({
  value,
  children,
}: {
  value: DiffLineAnnotationsByFile | null;
  children: React.ReactNode;
}) {
  return (
    <CodeDiffAnnotationsContext.Provider value={value}>
      {children}
    </CodeDiffAnnotationsContext.Provider>
  );
}

function normalizeAnnotationPath(raw: string): string {
  return raw
    .trim()
    .replace(/\\/g, "/")
    .replace(/^(\.\/)+/, "")
    .replace(/^\/+/, "");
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

const CURTAIN_PREVIEW_LINES = 48;

function isLineHiddenByCurtain(
  lines: readonly DiffLine[],
  activeLineNumber: number | null | undefined,
): boolean {
  if (
    activeLineNumber == null ||
    activeLineNumber <= 0 ||
    lines.length <= CURTAIN_PREVIEW_LINES
  ) {
    return false;
  }
  const byNew = lines.findIndex(
    (line) => line.type !== "hunk" && line.newLine === activeLineNumber,
  );
  const idx =
    byNew >= 0
      ? byNew
      : lines.findIndex(
          (line) => line.type !== "hunk" && line.oldLine === activeLineNumber,
        );
  return idx >= CURTAIN_PREVIEW_LINES;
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
    if (showCurtain && targetLineRowIdx < 0) { onExpandCurtain(); return; }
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
  lineAnnotations?: ReadonlyMap<number, readonly DiffLineAnnotation[]>;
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

function useResolvedLineAnnotations(
  filePath: string,
  lineAnnotations?: ReadonlyMap<number, readonly DiffLineAnnotation[]>,
) {
  const contextAnnotationsByFile = React.useContext(CodeDiffAnnotationsContext);
  return React.useMemo(
    () => lineAnnotations ?? contextAnnotationsByFile?.get(normalizeAnnotationPath(filePath)),
    [lineAnnotations, contextAnnotationsByFile, filePath],
  );
}

function useCodeDiffCurtain({
  filePath,
  lines,
  isGenerated,
  additions,
  deletions,
  collapsed,
  activeLineNumber,
}: {
  filePath: string;
  lines: DiffLine[];
  isGenerated: boolean;
  additions: number;
  deletions: number;
  collapsed: boolean;
  activeLineNumber?: number | null;
}) {
  const shouldCurtainByDefault =
    (isGenerated || (additions === 0 && deletions > 120) || (deletions === 0 && additions > 300)) &&
    lines.length > 60;
  const activeLineHiddenByCurtain = React.useMemo(
    () => isLineHiddenByCurtain(lines, activeLineNumber),
    [lines, activeLineNumber],
  );
  const [curtainExpanded, setCurtainExpanded] = React.useState<boolean>(
    () => !shouldCurtainByDefault || activeLineHiddenByCurtain,
  );

  React.useEffect(() => setCurtainExpanded(!shouldCurtainByDefault), [filePath, shouldCurtainByDefault]);
  React.useEffect(() => {
    if (activeLineHiddenByCurtain) setCurtainExpanded(true);
  }, [activeLineHiddenByCurtain]);

  const expandCurtain = React.useCallback(() => setCurtainExpanded(true), []);
  const showCurtain =
    !collapsed &&
    shouldCurtainByDefault &&
    !curtainExpanded &&
    !activeLineHiddenByCurtain &&
    lines.length > CURTAIN_PREVIEW_LINES;
  return { showCurtain, expandCurtain };
}

export const CodeDiffCard = React.memo(function CodeDiffCard({
  filePath, additions, deletions, lines, isGenerated = false, badge, preview,
  mode = "unified", wrap = true, viewed = false, onToggleViewed,
  collapsed: controlledCollapsed, onToggleCollapsed, comments = [],
  onAddComment, onDeleteComment, onModeChange, onWrapChange, showControls = false,
  scrollContainerRef, maxHeightClassName, activeLineNumber, focusLineSeq, lineAnnotations,
}: CodeDiffCardProps) {
  const resolvedLineAnnotations = useResolvedLineAnnotations(filePath, lineAnnotations);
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

  React.useEffect(() => setLocalMode(mode), [mode]);
  React.useEffect(() => setLocalWrap(wrap), [wrap]);

  const activeMode = onModeChange ? mode : localMode;
  const activeWrap = onWrapChange ? wrap : localWrap;
  const collapsed = controlledCollapsed ?? localCollapsed;
  const toggleCollapse = onToggleCollapsed ?? (() => setLocalCollapsed((v) => !v));
  const { showCurtain, expandCurtain } = useCodeDiffCurtain({
    filePath, lines, isGenerated, additions, deletions, collapsed, activeLineNumber,
  });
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
          lines={lines} mode={activeMode} wrap={activeWrap} showControls maxHeightClassName="max-h-[65dvh]"
          lineAnnotations={resolvedLineAnnotations} />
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
              scrollToIndexRef={scrollToIndexRef} lineAnnotations={resolvedLineAnnotations}
            />
          ) : (
            <div data-diff-virtualized="false" data-diff-total-rows={totalRows} className="w-full overflow-x-auto font-mono text-[12px] leading-[1.65]">
              <table className={cn("w-full border-collapse", activeWrap && "table-fixed")}>
                <DiffColumns mode={activeMode} wrap={activeWrap} />
                <tbody>
                  {activeMode === "unified" ? (
                    <UnifiedDiffRows filePath={filePath} visibleLines={visibleLines} codeCellWrap={codeCellWrap} handlers={commentHandlers} activeLineNumber={activeLineNumber} lineAnnotations={resolvedLineAnnotations} />
                  ) : (
                    <SplitDiffRows filePath={filePath} splitRows={splitRows} codeCellWrap={codeCellWrap} handlers={commentHandlers} activeLineNumber={activeLineNumber} lineAnnotations={resolvedLineAnnotations} />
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
