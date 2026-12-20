import type * as React from "react";
import {
  Check,
  Copy,
  FilePlus2,
  MessageSquarePlus,
  Quote,
  SearchCheck,
  Send,
  ShieldAlert,
  X,
} from "lucide-react";
import { Popover, PopoverPortal } from "@/components/ui/popover";
import { cn } from "@/lib/cn";

import type {
  SelectionMode,
  SelectionPlanTarget,
} from "./selection-toolbar-state";

export function SelectionActions({
  onVerify,
  onUse,
  onDispute,
  onAnnotate,
  onQuote,
  onCopy,
  copied,
}: {
  onVerify?: () => void;
  onUse?: () => void;
  onDispute?: () => void;
  onAnnotate?: () => void;
  onQuote?: () => void;
  onCopy: () => void;
  copied: boolean;
}) {
  const hasPrimaryActions = Boolean(
    onVerify || onUse || onDispute || onAnnotate || onQuote,
  );
  return (
    <div
      data-slot="selection-toolbar-actions"
      className="flex flex-nowrap items-center gap-0.5 p-1"
    >
      {onVerify && (
        <button
          type="button"
          data-slot="selection-toolbar-action"
          onClick={onVerify}
          className="inline-flex h-7 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg px-2.5 text-[12px] font-medium transition-colors hover:bg-canvas/12 active:scale-[0.98] dark:hover:bg-surface-hover cursor-pointer"
        >
          <SearchCheck className="size-3.5 shrink-0" />
          <span>Проверить</span>
        </button>
      )}

      {onUse && (
        <button
          type="button"
          data-slot="selection-toolbar-action"
          onClick={onUse}
          className="inline-flex h-7 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg px-2.5 text-[12px] font-medium transition-colors hover:bg-canvas/12 active:scale-[0.98] dark:hover:bg-surface-hover cursor-pointer"
        >
          <FilePlus2 className="size-3.5 shrink-0" />
          <span>В план…</span>
        </button>
      )}

      {onDispute ? (
        <button
          type="button"
          data-slot="selection-toolbar-action"
          onClick={onDispute}
          className="inline-flex h-7 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg px-2.5 text-[12px] font-medium transition-colors hover:bg-canvas/12 active:scale-[0.98] dark:hover:bg-surface-hover cursor-pointer"
        >
          <ShieldAlert className="size-3.5 shrink-0" />
          <span>Оспорить</span>
        </button>
      ) : onAnnotate ? (
        <button
          type="button"
          data-slot="selection-toolbar-action"
          onClick={onAnnotate}
          className="inline-flex h-7 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg px-2.5 text-[12px] font-medium transition-colors hover:bg-canvas/12 active:scale-[0.98] dark:hover:bg-surface-hover cursor-pointer"
        >
          <MessageSquarePlus className="size-3.5 shrink-0" />
          <span>Замечание</span>
        </button>
      ) : null}

      {onQuote && (
        <button
          type="button"
          data-slot="selection-toolbar-action"
          onClick={onQuote}
          className="inline-flex h-7 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg px-2.5 text-[12px] font-medium transition-colors hover:bg-canvas/12 active:scale-[0.98] dark:hover:bg-surface-hover cursor-pointer"
        >
          <Quote className="size-3.5 shrink-0" />
          <span>Ответить</span>
        </button>
      )}

      {hasPrimaryActions && (
        <span
          aria-hidden="true"
          data-slot="selection-toolbar-separator"
          className="mx-0.5 h-4 w-px shrink-0 bg-canvas/16 dark:bg-border-strong"
        />
      )}

      <button
        type="button"
        data-slot="selection-toolbar-copy"
        onClick={onCopy}
        title="Скопировать фрагмент"
        aria-label="Копировать"
        className={cn(
          "inline-flex h-7 shrink-0 items-center justify-center rounded-lg px-2 text-[12px] font-medium transition-colors hover:bg-canvas/12 active:scale-[0.98] dark:hover:bg-surface-hover cursor-pointer",
          copied && "text-success-fg",
        )}
      >
        {copied ? (
          <Check className="size-3.5 shrink-0" />
        ) : (
          <Copy className="size-3.5 shrink-0" />
        )}
      </button>
    </div>
  );
}

export function SelectionPlanActions({
  onSelect,
  onDismiss,
  onAnnotate,
}: {
  onSelect: (target: SelectionPlanTarget) => void;
  onDismiss: () => void;
  onAnnotate?: () => void;
}) {
  return (
    <div className="w-[244px] p-2 space-y-1">
      <div className="flex items-center justify-between px-2 py-1">
        <span className="text-[10px] font-semibold uppercase tracking-[0.08em] opacity-65">
          Использовать в…
        </span>
        <button
          type="button"
          onClick={onDismiss}
          aria-label="Закрыть"
          className="rounded p-0.5 opacity-65 hover:opacity-100 cursor-pointer"
        >
          <X className="size-3" />
        </button>
      </div>
      {(
        [
          { id: "plan", label: "Черновик плана / критерий" },
          { id: "openspec", label: "Предложение OpenSpec" },
          { id: "adr", label: "Архитектурное решение (ADR)" },
        ] as const
      ).map((dest) => (
        <button
          key={dest.id}
          type="button"
          onClick={() => onSelect(dest.id)}
          className="flex w-full items-center justify-between rounded-lg px-2.5 py-1.5 text-left text-[12px] font-medium hover:bg-canvas/12 dark:hover:bg-surface-hover cursor-pointer"
        >
          <span>{dest.label}</span>
        </button>
      ))}
      {onAnnotate && (
        <button
          type="button"
          onClick={onAnnotate}
          className="flex w-full items-center justify-between border-t border-canvas/12 dark:border-border pt-1.5 mt-1 px-2.5 py-1.5 text-left text-[12px] opacity-85 hover:opacity-100 hover:bg-canvas/10 rounded-lg cursor-pointer"
        >
          <span>Замечание с комментарием…</span>
        </button>
      )}
    </div>
  );
}

export function SelectionComposer({
  mode,
  sourceLabel,
  text,
  inputRef,
  note,
  onChange,
  onDismiss,
  onSubmit,
}: {
  mode: Extract<SelectionMode, "note" | "dispute">;
  sourceLabel?: string;
  text: string;
  inputRef: React.RefObject<HTMLInputElement | null>;
  note: string;
  onChange: (note: string) => void;
  onDismiss: () => void;
  onSubmit: (event: React.FormEvent) => void;
}) {
  return (
    <form
      data-slot="selection-toolbar-composer"
      onSubmit={onSubmit}
      className="w-[336px] max-w-[calc(100vw-24px)] space-y-2.5 p-3"
    >
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0 flex-1">
          <div className="text-[10px] font-semibold uppercase tracking-[0.08em] opacity-65">
            {mode === "dispute" ? "Оспорить утверждение" : "Замечание"}
            {sourceLabel ? ` · ${sourceLabel}` : ""}
          </div>
          <p className="mt-1 line-clamp-2 border-l-2 border-current/30 pl-2 text-[11.5px] leading-snug opacity-85">
            «{text}»
          </p>
        </div>
        <button
          type="button"
          onClick={onDismiss}
          aria-label="Закрыть"
          className="inline-flex size-6 shrink-0 items-center justify-center rounded-md opacity-65 transition-opacity hover:bg-canvas/10 hover:opacity-100 dark:hover:bg-surface-hover cursor-pointer"
        >
          <X className="size-3.5" />
        </button>
      </div>

      <div className="flex items-center gap-1.5">
        <input
          ref={inputRef}
          autoFocus
          value={note}
          onChange={(e) => onChange(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Escape") {
              e.preventDefault();
              e.stopPropagation();
              onDismiss();
            }
          }}
          placeholder={
            mode === "dispute"
              ? "На основании чего не сходится…"
              : "Что поправить в этом месте…"
          }
          aria-label="Текст заметки"
          className={cn(
            "h-8 min-w-0 flex-1 rounded-lg border border-canvas/18 bg-canvas/10 px-2.5 text-[12.5px] text-inherit placeholder:text-current/50 outline-none transition-colors",
            "focus:border-canvas/45 focus:bg-canvas/14",
            "dark:border-border dark:bg-canvas dark:focus:border-border-strong dark:focus:bg-canvas",
          )}
        />
        <button
          type="submit"
          disabled={!note.trim()}
          aria-label="Сохранить"
          title="Сохранить (Enter)"
          className={cn(
            "inline-flex h-8 shrink-0 items-center gap-1.5 rounded-lg bg-canvas px-2.5 text-[12px] font-medium text-foreground transition-opacity hover:opacity-90 disabled:opacity-40 cursor-pointer disabled:cursor-not-allowed",
            "dark:bg-primary dark:text-primary-foreground",
          )}
        >
          <Send className="size-3 shrink-0" />
          <span>Сохранить</span>
        </button>
      </div>
    </form>
  );
}

export function SelectionToolbarSurface({
  toolbarRef,
  composing,
  position,
  children,
}: {
  toolbarRef: React.RefObject<HTMLDivElement | null>;
  composing: boolean;
  position: { placement: "top" | "bottom"; top: number; left: number };
  children: React.ReactNode;
}) {
  const { placement, top, left } = position;
  return (
    <Popover open modal={false}>
      <PopoverPortal>
        <div
          ref={toolbarRef}
          role="toolbar"
          aria-label="Действия с выделенным текстом"
          data-slot="selection-toolbar"
          data-placement={placement}
          data-state={composing ? "composing" : "open"}
          style={{ top, left }}
          onMouseDown={(e) => {
            if (!composing) e.preventDefault();
          }}
          className={cn(
            "fixed z-50 -translate-x-1/2",
            placement === "top" ? "-translate-y-full" : "translate-y-0",
            "rounded-xl border border-canvas/12 bg-foreground/95 text-canvas backdrop-blur-xl",
            "shadow-[0_16px_40px_-10px_oklch(0_0_0/38%),0_4px_12px_-2px_oklch(0_0_0/22%),inset_0_1px_0_oklch(1_0_0/14%)]",
            "dark:border-border-strong dark:bg-surface-subtle/96 dark:text-foreground",
            "dark:shadow-[0_18px_44px_-10px_oklch(0_0_0/75%),0_4px_12px_-2px_oklch(0_0_0/45%),inset_0_1px_0_oklch(1_0_0/10%)]",
            "transition-[opacity,transform] duration-150 ease-out starting:opacity-0 starting:scale-95",
          )}
        >
          {children}
        </div>
      </PopoverPortal>
    </Popover>
  );
}
