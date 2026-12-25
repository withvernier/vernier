import * as React from "react";
import { clamp, compact, uniqBy } from "es-toolkit";
import { CodeXml, Send, Trash2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { cn } from "@/lib/cn";
import type { DiffLine, DiffLineAnnotation, InlineComment } from "./code-diff";
import {
  findSplitActiveRowIndex,
  findUnifiedActiveLineIndex,
  renderHighlightedCode,
  useHighlightLanguage,
  type DiffLineSide,
  type SplitRow,
} from "./code-diff-helpers";

/** Isolated comment input so typing never re-renders the diff table. */
function InlineCommentForm({
  lineNumber,
  onSubmit,
  onCancel,
}: {
  lineNumber: number;
  onSubmit: (text: string) => void;
  onCancel: () => void;
}) {
  const [text, setText] = React.useState("");
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        const trimmed = text.trim();
        if (!trimmed) return;
        onSubmit(trimmed);
      }}
      onKeyDown={(e) => {
        if (e.key === "Escape") {
          e.stopPropagation();
          onCancel();
        }
      }}
      className="flex items-center gap-2 rounded-xl border border-border-strong/80 bg-surface p-2 coss-panel"
    >
      <Input
        autoFocus
        value={text}
        onChange={(e) => setText(e.target.value)}
        placeholder={`Замечание к строке ${lineNumber}…`}
        className="h-8 border-0 bg-transparent shadow-none focus:ring-0 focus-visible:ring-0"
      />
      <Button variant="ghost" size="xs" onClick={onCancel}>
        Отмена
      </Button>
      <Button variant="primary" size="xs" type="submit" disabled={!text.trim()}>
        <Send className="size-3" />
        Добавить
      </Button>
    </form>
  );
}

export interface DiffCommentHandlers {
  commentsByLine: Map<string, InlineComment[]>;
  draftLineKey: string | null;
  onToggleDraftLine: (lineKey: string | null) => void;
  onSubmitComment: (lineKey: string, lineNumber: number, text: string) => void;
  onDeleteComment?: (id: string) => void;
  canAddComment: boolean;
  onOpenLineInEditor?: (lineNumber: number) => void;
  openLineInEditorLabel?: (lineNumber: number) => string;
}

function DiffCommentThreads({
  lineKeys,
  colSpan,
  handlers,
}: {
  lineKeys: { key: string; lineNumber: number }[];
  colSpan: number;
  handlers: DiffCommentHandlers;
}) {
  const matchedComments = lineKeys.flatMap(({ key }) => handlers.commentsByLine.get(key) ?? []);
  const draftingEntry = lineKeys.find((entry) => handlers.draftLineKey === entry.key);

  return (
    <>
      {matchedComments.map((c) => {
        const initials = c.author.trim().slice(0, 1).toUpperCase() || "•";
        return (
          <tr key={c.id} className="bg-canvas/75">
            <td
              colSpan={colSpan}
              className="border-y border-border-subtle px-3.5 py-2.5 font-sans"
            >
              <div className="flex items-start justify-between gap-3 rounded-xl border border-border bg-surface px-3.5 py-2.5 coss-panel">
                <div className="flex min-w-0 items-start gap-2.5">
                  <span
                    className="mt-0.5 inline-flex size-5 shrink-0 items-center justify-center rounded-full border border-border bg-surface-subtle text-[10px] font-semibold text-foreground-secondary"
                    aria-hidden="true"
                  >
                    {initials}
                  </span>
                  <div className="min-w-0 space-y-1">
                    <div className="flex flex-wrap items-center gap-1.5 text-[11.5px]">
                      <span className="font-medium text-foreground">{c.author}</span>
                      <span className="rounded bg-surface-subtle px-1.5 py-0 font-mono text-[10.5px] text-muted-foreground tabular-nums">
                        L{c.lineNumber}
                      </span>
                      {c.commitSha && (
                        <span className="rounded bg-surface-subtle px-1.5 py-0 font-mono text-[10.5px] text-muted-foreground">
                          {c.commitSha.slice(0, 7)}
                        </span>
                      )}
                      <span className="text-muted-foreground">· {c.time}</span>
                    </div>
                    <p className="text-[12.5px] leading-relaxed text-foreground-secondary">
                      {c.text}
                    </p>
                  </div>
                </div>

                {handlers.onDeleteComment && !c.readOnly && (
                  <button
                    type="button"
                    onClick={() => handlers.onDeleteComment!(c.id)}
                    className="inline-flex size-6 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-danger-bg hover:text-danger-fg cursor-pointer outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)]"
                    title="Удалить замечание"
                    aria-label="Удалить замечание"
                  >
                    <Trash2 className="size-3.5" />
                  </button>
                )}
              </div>
            </td>
          </tr>
        );
      })}

      {draftingEntry && (
        <tr className="bg-canvas/75">
          <td
            colSpan={colSpan}
            className="border-y border-border-subtle px-3.5 py-2.5 font-sans"
          >
            <InlineCommentForm
              lineNumber={draftingEntry.lineNumber}
              onSubmit={(text) =>
                handlers.onSubmitComment(draftingEntry.key, draftingEntry.lineNumber, text)
              }
              onCancel={() => handlers.onToggleDraftLine(null)}
            />
          </td>
        </tr>
      )}
    </>
  );
}

function DiffCommentButton({
  lineKey,
  tone = "ctx",
  handlers,
}: {
  lineKey: string;
  tone?: "add" | "del" | "ctx";
  handlers: DiffCommentHandlers;
}) {
  if (!handlers.canAddComment) return null;
  const isDrafting = handlers.draftLineKey === lineKey;
  return (
    <button
      type="button"
      onClick={() => handlers.onToggleDraftLine(isDrafting ? null : lineKey)}
      aria-expanded={isDrafting}
      title="Оставить замечание к строке"
      aria-label="Оставить замечание к строке"
      className={cn(
        "inline-flex size-4 shrink-0 items-center justify-center rounded-[5px] border bg-surface/95 font-mono text-[11px] font-semibold leading-none shadow-[0_1px_2px_oklch(0_0_0/6%)]",
        "transition-[transform,background-color,border-color,color] duration-100 cursor-pointer active:scale-95",
        "focus-visible:pointer-events-auto focus-visible:opacity-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)]",
        tone === "add" &&
          (isDrafting
            ? "border-success-fg/55 bg-success-bg text-success-fg"
            : "border-success-border text-success-fg/85 hover:border-success-fg/55 hover:bg-success-bg hover:text-success-fg"),
        tone === "del" &&
          (isDrafting
            ? "border-danger-fg/55 bg-danger-bg text-danger-fg"
            : "border-danger-border text-danger-fg/85 hover:border-danger-fg/55 hover:bg-danger-bg hover:text-danger-fg"),
        tone === "ctx" &&
          (isDrafting
            ? "border-info-border bg-info-bg text-info-fg"
            : "border-border text-muted-foreground hover:border-border-strong hover:bg-surface hover:text-foreground"),
        !isDrafting &&
          "opacity-0 [@media(hover:hover)]:pointer-events-none group-hover/diff-comment:pointer-events-auto group-hover/diff-comment:opacity-100 [@media(hover:none)]:group-active/diff-comment:opacity-100",
      )}
    >
      +
    </button>
  );
}

function DiffOpenLineButton({
  lineNumber,
  handlers,
}: {
  lineNumber?: number;
  handlers: DiffCommentHandlers;
}) {
  if (!handlers.onOpenLineInEditor || !lineNumber || lineNumber <= 0) return null;
  const label = handlers.openLineInEditorLabel?.(lineNumber) ?? `Open line ${lineNumber} in editor`;
  return (
    <button
      type="button"
      onClick={(e) => {
        e.stopPropagation();
        handlers.onOpenLineInEditor!(lineNumber);
      }}
      data-diff-open-line={lineNumber}
      title={label}
      aria-label={label}
      className={cn(
        "inline-flex size-4 shrink-0 items-center justify-center rounded-[5px] border border-border bg-surface/95 text-muted-foreground shadow-[0_1px_2px_oklch(0_0_0/6%)]",
        "transition-[transform,background-color,border-color,color,opacity] duration-100 cursor-pointer hover:border-border-strong hover:text-foreground active:scale-95",
        "opacity-0 [@media(hover:hover)]:pointer-events-none group-hover/diff-comment:pointer-events-auto group-hover/diff-comment:opacity-100 [@media(hover:none)]:group-active/diff-comment:opacity-100",
        "focus-visible:pointer-events-auto focus-visible:opacity-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)]",
      )}
    >
      <CodeXml className="size-2.5" aria-hidden="true" />
    </button>
  );
}

function DiffLineAnnotationBadges({ annotations }: { annotations?: readonly DiffLineAnnotation[] }) {
  if (!annotations || annotations.length === 0) return null;
  return (
    <span className="ml-2 inline-flex flex-wrap items-center gap-1 align-middle">
      {annotations.map((ann) => (
        <span
          key={ann.id}
          data-diff-line-annotation={ann.tone}
          data-diff-annotation-status={ann.status}
          title={ann.detail ? `${ann.label}: ${ann.detail}` : ann.label}
          className={cn(
            "inline-flex items-center gap-1 rounded border px-1.5 py-0 font-mono text-[10px] font-medium leading-[1.45] select-none",
            ann.tone === "danger" && "border-[var(--danger-border)] bg-[var(--danger-bg)] text-[var(--danger-fg)]",
            ann.tone === "warning" && "border-[var(--warning-border)] bg-[var(--warning-bg)] text-[var(--warning-fg)]",
            ann.tone === "info" && "border-[var(--info-border)] bg-[var(--info-bg)] text-[var(--info-fg)]",
          )}
        >
          <span>{ann.label}</span>
          {ann.detail && <span className="opacity-85">{ann.detail}</span>}
        </span>
      ))}
    </span>
  );
}

export interface UnifiedDiffRowContentProps {
  filePath: string;
  line: DiffLine;
  index: number;
  codeCellWrap: string;
  handlers: DiffCommentHandlers;
  activeLineNumber?: number | null;
  isActiveRow: boolean;
  lineAnnotations?: ReadonlyMap<number, readonly DiffLineAnnotation[]>;
}

export function UnifiedDiffRowContent({
  filePath, line, index, codeCellWrap, handlers, isActiveRow: isActive, lineAnnotations,
}: UnifiedDiffRowContentProps) {
  useHighlightLanguage(filePath);
  const lineKey = `${filePath}:${index}`;
  const lineNum = line.newLine ?? line.oldLine ?? index;

  if (line.type === "hunk") {
    return (
      <tr
        data-hunk-idx={index}
        className={cn(
          "scroll-mt-11 border-y border-border-subtle/70 bg-surface-subtle/55 text-muted-foreground",
          index === 0 && "border-t-0",
        )}
      >
        <td className="select-none border-r border-border-subtle px-2 py-1 text-right text-[10.5px]">···</td>
        <td className="select-none border-r border-border-subtle px-2 py-1 text-right text-[10.5px]">···</td>
        <td className="truncate px-3 py-1 text-[11px]">{line.text}</td>
      </tr>
    );
  }

  const isAdd = line.type === "add";
  const isDel = line.type === "del";
  const rowAnnotations = !isDel && line.newLine != null ? lineAnnotations?.get(line.newLine) : undefined;
  const hasAnnotations = Boolean(rowAnnotations && rowAnnotations.length > 0);
  const hasDangerAnnotation = rowAnnotations?.some((a) => a.tone === "danger") ?? false;

  return (
    <>
      <tr
        data-line-num={lineNum}
        data-active-line={isActive ? "true" : undefined}
        data-has-line-annotation={hasAnnotations ? "true" : undefined}
        className={cn(
          "group/diff-comment scroll-mt-16 transition-colors duration-75",
          isAdd && "bg-[var(--diff-add-bg)]",
          isDel && "bg-[var(--diff-del-bg)]",
          !isAdd && !isDel && "hover:bg-surface-subtle/40",
          hasAnnotations && !isActive && (hasDangerAnnotation ? "ring-1 ring-inset ring-[var(--danger-border)]/70" : "ring-1 ring-inset ring-[var(--warning-border)]/70"),
          isActive && "ring-1 ring-inset ring-info-border bg-info-bg/30",
        )}
      >
        <td
          className={cn(
            "select-none border-r border-border-subtle px-1.5 py-0.5 text-right align-top text-[11px] tabular-nums text-muted-foreground/70",
            isAdd && "bg-[var(--diff-add-gutter)]",
            isDel && "bg-[var(--diff-del-gutter)]",
          )}
        >
          <div className="flex items-center justify-between gap-1">
            <DiffCommentButton lineKey={lineKey} tone={isAdd ? "add" : isDel ? "del" : "ctx"} handlers={handlers} />
            <span className="ml-auto">{line.oldLine ?? ""}</span>
          </div>
        </td>
        <td
          className={cn(
            "select-none border-r border-border-subtle px-2 py-0.5 text-right align-top text-[11px] tabular-nums text-muted-foreground/70",
            isAdd && "bg-[var(--diff-add-gutter)]",
            isDel && "bg-[var(--diff-del-gutter)]",
          )}
        >
          <div className="flex items-center justify-between gap-1">
            {!isDel && <DiffOpenLineButton lineNumber={line.newLine} handlers={handlers} />}
            <span className="ml-auto">{line.newLine ?? ""}</span>
          </div>
        </td>
        <td className={cn("px-3 py-0.5 align-top", codeCellWrap)}>
          <span className={cn("inline-block w-4 select-none font-semibold", isAdd && "text-success-fg", isDel && "text-danger-fg", !isAdd && !isDel && "text-muted-foreground/35")}>
            {isAdd ? "+" : isDel ? "−" : " "}
          </span>
          <span className={cn(isAdd ? "text-foreground" : "text-foreground-secondary")}>
            {renderHighlightedCode(line.text, filePath)}
          </span>
          <DiffLineAnnotationBadges annotations={rowAnnotations} />
        </td>
      </tr>
      <DiffCommentThreads lineKeys={[{ key: lineKey, lineNumber: lineNum }]} colSpan={3} handlers={handlers} />
    </>
  );
}

export function UnifiedDiffRows({
  filePath, visibleLines, codeCellWrap, handlers, activeLineNumber, activeLineSide = "new", lineAnnotations,
}: {
  filePath: string; visibleLines: DiffLine[]; codeCellWrap: string;
  handlers: DiffCommentHandlers; activeLineNumber?: number | null;
  activeLineSide?: DiffLineSide;
  lineAnnotations?: ReadonlyMap<number, readonly DiffLineAnnotation[]>;
}) {
  const activeRowIndex = findUnifiedActiveLineIndex(visibleLines, activeLineNumber, activeLineSide);
  return (
    <>
      {visibleLines.map((line, i) => (
        <UnifiedDiffRowContent
          key={i} filePath={filePath} line={line} index={i} codeCellWrap={codeCellWrap}
          handlers={handlers} isActiveRow={activeRowIndex === i} lineAnnotations={lineAnnotations}
        />
      ))}
    </>
  );
}

export interface SplitDiffRowContentProps {
  filePath: string; row: SplitRow; rowIdx: number; codeCellWrap: string;
  handlers: DiffCommentHandlers; activeLineNumber?: number | null;
  activeLineSide?: DiffLineSide; isActiveRow: boolean;
  lineAnnotations?: ReadonlyMap<number, readonly DiffLineAnnotation[]>;
}

function collectSplitCommentKeys(
  filePath: string, left: SplitRow["left"], right: SplitRow["right"],
): { key: string; lineNumber: number }[] {
  return uniqBy(compact([left, right]), ({ index }) => index).map(({ line, index }) => ({
    key: `${filePath}:${index}`,
    lineNumber: line.newLine ?? line.oldLine ?? index,
  }));
}

function SplitDiffPairRow({
  filePath, row, rowIdx, codeCellWrap, handlers, activeLineSide = "new", isActiveRow: isActive, lineAnnotations,
}: SplitDiffRowContentProps) {
  useHighlightLanguage(filePath);
  const { left, right } = row;
  const isLeftDel = left?.line.type === "del";
  const isRightAdd = right?.line.type === "add";

  const primaryEntry = right ?? left;
  const primaryLineKey = primaryEntry ? `${filePath}:${primaryEntry.index}` : `${filePath}:row-${rowIdx}`;
  const commentKeys = collectSplitCommentKeys(filePath, left, right);
  const rowLineNum =
    activeLineSide === "old"
      ? left?.line.oldLine ?? right?.line.newLine
      : right?.line.newLine ?? left?.line.oldLine;
  const rightAnnotations = right?.line.newLine != null ? lineAnnotations?.get(right.line.newLine) : undefined;
  const hasAnnotations = Boolean(rightAnnotations && rightAnnotations.length > 0);
  const hasDangerAnnotation = rightAnnotations?.some((a) => a.tone === "danger") ?? false;

  return (
    <>
      <tr
        data-line-num={rowLineNum}
        data-active-line={isActive ? "true" : undefined}
        data-has-line-annotation={hasAnnotations ? "true" : undefined}
        className={cn(
          "group/diff-comment",
          hasAnnotations && !isActive && (hasDangerAnnotation ? "ring-1 ring-inset ring-[var(--danger-border)]/70" : "ring-1 ring-inset ring-[var(--warning-border)]/70"),
          isActive && "ring-1 ring-inset ring-info-border",
        )}
      >
        <td
          className={cn(
            "select-none border-r border-border-subtle px-2 py-0.5 text-right align-top text-[11px] tabular-nums text-muted-foreground/70",
            isLeftDel ? "bg-[var(--diff-del-gutter)]" : left ? "bg-surface-subtle/20" : "bg-surface-subtle/35",
          )}
        >
          {left?.line.oldLine ?? ""}
        </td>
        <td
          className={cn(
            "border-r border-border px-3 py-0.5 align-top",
            codeCellWrap,
            isLeftDel ? "bg-[var(--diff-del-bg)] text-foreground-secondary" : left ? "bg-surface text-foreground-secondary" : "bg-surface-subtle/35",
          )}
        >
          {left ? (
            <>
              {isLeftDel && <span className="inline-block w-3.5 select-none font-semibold text-danger-fg">−</span>}
              {renderHighlightedCode(left.line.text, filePath)}
            </>
          ) : "\u00A0"}
        </td>
        <td
          className={cn(
            "select-none border-r border-border-subtle px-1.5 py-0.5 text-right align-top text-[11px] tabular-nums text-muted-foreground/70",
            isRightAdd ? "bg-[var(--diff-add-gutter)]" : right ? "bg-surface-subtle/20" : "bg-surface-subtle/35",
          )}
        >
          <div className="flex items-center justify-between gap-1">
            <DiffCommentButton lineKey={primaryLineKey} tone={isRightAdd ? "add" : isLeftDel ? "del" : "ctx"} handlers={handlers} />
            <DiffOpenLineButton lineNumber={right?.line.newLine} handlers={handlers} />
            <span className="ml-auto">{right?.line.newLine ?? ""}</span>
          </div>
        </td>
        <td
          className={cn(
            "px-3 py-0.5 align-top",
            codeCellWrap,
            isRightAdd ? "bg-[var(--diff-add-bg)] text-foreground" : right ? "bg-surface text-foreground-secondary" : "bg-surface-subtle/35",
          )}
        >
          {right ? (
            <>
              {isRightAdd && <span className="inline-block w-3.5 select-none font-semibold text-success-fg">+</span>}
              {renderHighlightedCode(right.line.text, filePath)}
              <DiffLineAnnotationBadges annotations={rightAnnotations} />
            </>
          ) : "\u00A0"}
        </td>
      </tr>
      <DiffCommentThreads lineKeys={commentKeys} colSpan={4} handlers={handlers} />
    </>
  );
}

export function SplitDiffRowContent(props: SplitDiffRowContentProps) {
  const { row, rowIdx } = props;
  if (row.kind === "hunk" && row.hunkLine) {
    return (
      <tr
        data-hunk-idx={row.hunkIdx ?? rowIdx}
        className={cn(
          "scroll-mt-11 border-y border-border-subtle/70 bg-surface-subtle/55 text-muted-foreground",
          rowIdx === 0 && "border-t-0",
        )}
      >
        <td className="select-none border-r border-border-subtle px-2 py-1 text-right text-[10.5px]">···</td>
        <td colSpan={3} className="truncate px-3 py-1 text-[11px]">{row.hunkLine.text}</td>
      </tr>
    );
  }

  return <SplitDiffPairRow {...props} />;
}

export function SplitDiffRows({
  filePath, splitRows, codeCellWrap, handlers, activeLineNumber, activeLineSide = "new", lineAnnotations,
}: {
  filePath: string; splitRows: SplitRow[]; codeCellWrap: string;
  handlers: DiffCommentHandlers; activeLineNumber?: number | null;
  activeLineSide?: DiffLineSide;
  lineAnnotations?: ReadonlyMap<number, readonly DiffLineAnnotation[]>;
}) {
  const activeRowIndex = findSplitActiveRowIndex(splitRows, activeLineNumber, activeLineSide);
  return (
    <>
      {splitRows.map((row, rowIdx) => (
        <SplitDiffRowContent
          key={row.kind === "hunk" ? `hunk-${row.hunkIdx ?? rowIdx}` : `pair-${rowIdx}`}
          filePath={filePath} row={row} rowIdx={rowIdx} codeCellWrap={codeCellWrap}
          handlers={handlers} activeLineSide={activeLineSide}
          isActiveRow={activeRowIndex === rowIdx} lineAnnotations={lineAnnotations}
        />
      ))}
    </>
  );
}

export const DIFF_ROW_ESTIMATE_PX = 22;
const DIFF_SSR_WINDOW_SIZE = 60;

export function buildVirtualDiffSlice(
  rawItems: { index: number; key: string | number | bigint; start: number; end: number }[],
  totalRows: number,
  totalSize: number,
  offsetMargin: number,
  getItemKey: (index: number) => string | number,
  initialTargetIndex: number,
) {
  if (rawItems.length > 0) {
    const firstStart = Math.max(0, rawItems[0].start - offsetMargin);
    const lastEnd = Math.max(0, rawItems[rawItems.length - 1].end - offsetMargin);
    return {
      items: rawItems.map((vi) => ({
        index: vi.index,
        key: typeof vi.key === "bigint" ? vi.key.toString() : vi.key,
      })),
      paddingTop: firstStart,
      paddingBottom: Math.max(0, totalSize - lastEnd),
      useFallback: false,
    };
  }
  const startIdx =
    initialTargetIndex > 0
      ? clamp(initialTargetIndex - 10, 0, Math.max(0, totalRows - DIFF_SSR_WINDOW_SIZE))
      : 0;
  const endIdx = Math.min(totalRows, startIdx + DIFF_SSR_WINDOW_SIZE);
  const items = Array.from({ length: endIdx - startIdx }, (_, offset) => {
    const idx = startIdx + offset;
    return { index: idx, key: getItemKey(idx) };
  });
  return {
    items,
    paddingTop: startIdx * DIFF_ROW_ESTIMATE_PX,
    paddingBottom: Math.max(0, (totalRows - endIdx) * DIFF_ROW_ESTIMATE_PX),
    useFallback: true,
  };
}

export function VirtualDiffSpacer({
  side,
  colSpan,
  height,
}: {
  side: "top" | "bottom";
  colSpan: number;
  height: number;
}) {
  if (height <= 0) return null;
  return (
    <tbody aria-hidden="true" data-diff-virtual-spacer={side}>
      <tr>
        <td colSpan={colSpan} style={{ height: `${height}px`, padding: 0, border: 0 }} />
      </tr>
    </tbody>
  );
}
