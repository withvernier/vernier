import * as React from "react";
import { cn } from "@/lib/cn";
import { CodeDiffHeader } from "./code-diff-header";
import { CodeDiffViewAdapter } from "./code-diff-view-adapter";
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
  onOpenInEditor?: (filePath: string, line?: number) => void;
  openInEditorLabel?: string;
  openLineInEditorLabel?: (line: number) => string;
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
  onOpenInEditor, openInEditorLabel, openLineInEditorLabel,
}: CodeDiffCardProps) {
  const resolvedLineAnnotations = useResolvedLineAnnotations(filePath, lineAnnotations);
  const [looking, setLooking] = React.useState(false);
  const { onKeyDown, ...hover } = useQuickLookTrigger(() => setLooking(true));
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
  const submitComment = React.useCallback(
    (lineKey: string, lineNumber: number, text: string) => {
      if (!text || !onAddComment) return;
      onAddComment(lineKey, lineNumber, text);
      setDraftLineKey(null);
    },
    [onAddComment],
  );
  const handleOpenFileInEditor = React.useCallback(
    (e: React.MouseEvent) => {
      e.stopPropagation();
      onOpenInEditor?.(filePath);
    },
    [onOpenInEditor, filePath],
  );
  const handleOpenLineInEditor = React.useMemo(
    () => (onOpenInEditor ? (lineNumber: number) => onOpenInEditor(filePath, lineNumber) : undefined),
    [onOpenInEditor, filePath],
  );
  const commentsByLine = React.useMemo(() => groupCommentsByLine(comments), [comments]);
  const commentHandlers = {
    commentsByLine, draftLineKey, onToggleDraftLine: setDraftLineKey,
    onSubmitComment: submitComment, onDeleteComment, canAddComment: Boolean(onAddComment),
    onOpenLineInEditor: handleOpenLineInEditor,
    openLineInEditorLabel,
  };

  return (
    <div {...(preview ? {} : hover)} data-slot="code-diff-card" data-viewed={viewed ? "true" : undefined} className={cn("rounded-xl border bg-surface coss-panel transition-[border-color,opacity] duration-150", viewed ? "border-border-subtle opacity-80 hover:opacity-100" : "border-border")}>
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
        onToggleCollapse={toggleCollapse} onToggleViewed={onToggleViewed}
        onOpenInEditor={onOpenInEditor ? handleOpenFileInEditor : undefined}
        openInEditorLabel={openInEditorLabel}
        onCopy={onCopy}
        onToggleMode={(e) => { e.stopPropagation(); const next = activeMode === "unified" ? "split" : "unified"; if (onModeChange) onModeChange(next); else setLocalMode(next); }}
        onToggleWrap={(e) => { e.stopPropagation(); const next = !activeWrap; if (onWrapChange) onWrapChange(next); else setLocalWrap(next); }}
      />
      {!collapsed && (
        <CodeDiffViewAdapter
          filePath={filePath} lines={lines} mode={activeMode} wrap={activeWrap}
          handlers={commentHandlers} commentsCount={comments.length}
          activeLineNumber={activeLineNumber} focusLineSeq={focusLineSeq}
          lineAnnotations={resolvedLineAnnotations}
          scrollContainerRef={scrollContainerRef} maxHeightClassName={maxHeightClassName}
          previewLines={showCurtain ? CURTAIN_PREVIEW_LINES : undefined}
          onExpandCurtain={expandCurtain}
        />
      )}
    </div>
  );
});
