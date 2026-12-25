import * as React from "react";
import {
  Check, ChevronDown, ChevronRight, CodeXml, Columns2, Copy, FileCode2, MessageSquare, Rows2, WrapText,
} from "lucide-react";
import { cn } from "@/lib/cn";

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

export interface CodeDiffHeaderProps {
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
  onOpenInEditor?: (e: React.MouseEvent) => void;
  openInEditorLabel?: string;
  onCopy: (e: React.MouseEvent) => void;
}

export function CodeDiffHeader(p: CodeDiffHeaderProps) {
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
        {p.onOpenInEditor && (
          <button
            type="button"
            onClick={p.onOpenInEditor}
            data-diff-open-editor={p.filePath}
            className="inline-flex size-6 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-surface hover:text-foreground cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)]"
            title={p.openInEditorLabel ?? "Open in editor"}
            aria-label={p.openInEditorLabel ?? "Open in editor"}
          >
            <CodeXml className="size-3.5" aria-hidden="true" />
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
