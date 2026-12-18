import * as React from "react";
import { Check, Pencil, X } from "lucide-react";
import { cn } from "@/lib/cn";

/**
 * Dice UI Editable — inline click-to-edit field with subtle hover affordance,
 * explicit Save/Cancel icon controls, keyboard shortcuts, and blur-safe commit.
 */
export function Editable({
  value,
  onSave,
  placeholder = "Добавить текст…",
  className,
  ariaLabel = "Редактировать текст",
}: {
  value: string;
  onSave: (next: string) => void;
  placeholder?: string;
  className?: string;
  ariaLabel?: string;
}) {
  const [editing, setEditing] = React.useState(false);
  const [draft, setDraft] = React.useState(value);
  const inputRef = React.useRef<HTMLInputElement>(null);
  const skipBlurCommitRef = React.useRef(false);

  React.useEffect(() => {
    if (!editing) {
      setDraft(value);
    }
  }, [value, editing]);

  React.useEffect(() => {
    if (editing && inputRef.current) {
      const el = inputRef.current;
      el.focus();
      const len = el.value.length;
      el.setSelectionRange(len, len);
    }
  }, [editing]);

  const commit = React.useCallback(() => {
    if (skipBlurCommitRef.current) {
      skipBlurCommitRef.current = false;
      return;
    }
    const trimmed = draft.trim();
    if (trimmed && trimmed !== value) {
      onSave(trimmed);
    } else {
      setDraft(value);
    }
    setEditing(false);
  }, [draft, onSave, value]);

  const cancel = React.useCallback(() => {
    skipBlurCommitRef.current = true;
    setDraft(value);
    setEditing(false);
  }, [value]);

  if (editing) {
    return (
      <EditableEditor
        draft={draft}
        onChange={setDraft}
        inputRef={inputRef}
        commit={commit}
        cancel={cancel}
        placeholder={placeholder}
        ariaLabel={ariaLabel}
        className={className}
      />
    );
  }

  return (
    <div data-slot="editable" className="w-full">
      <button
        type="button"
        data-slot="editable-preview"
        aria-label={ariaLabel}
        onClick={() => {
          skipBlurCommitRef.current = false;
          setDraft(value);
          setEditing(true);
        }}
        className={cn(
          "group/edit inline-flex w-full items-start justify-between gap-2 rounded-lg border border-transparent px-1.5 py-1 text-left text-[12px] leading-relaxed text-foreground-secondary",
          "transition-[background-color,border-color,color] duration-150 hover:border-border-subtle hover:bg-surface-subtle/75 hover:text-foreground",
          "focus-visible:border-border-strong focus-visible:bg-surface-subtle/75 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)] cursor-text",
          !value && "text-muted-foreground/80 italic",
          className,
        )}
      >
        <span data-slot="editable-area" className="min-w-0 break-words">
          {value || placeholder}
        </span>
        <Pencil
          aria-hidden="true"
          className="mt-0.5 size-3 shrink-0 text-muted-foreground opacity-0 transition-opacity duration-150 group-hover/edit:opacity-100 group-focus-visible/edit:opacity-100"
        />
      </button>
    </div>
  );
}

function EditableEditor({
  draft,
  onChange,
  inputRef,
  commit,
  cancel,
  placeholder,
  ariaLabel,
  className,
}: {
  draft: string;
  onChange: (next: string) => void;
  inputRef: React.RefObject<HTMLInputElement | null>;
  commit: () => void;
  cancel: () => void;
  placeholder: string;
  ariaLabel: string;
  className?: string;
}) {
  return (
    <div
      data-slot="editable"
      data-editing=""
      onBlur={(e) => {
        if (e.currentTarget.contains(e.relatedTarget as Node | null)) return;
        commit();
      }}
      className={cn(
        "flex w-full items-center gap-1 rounded-lg border border-border-strong bg-surface p-0.5 pl-2",
        "ring-2 ring-[var(--ring)] shadow-[0_1px_2px_oklch(0_0_0/5%)] transition-shadow",
        className,
      )}
    >
      <input
        ref={inputRef}
        data-slot="editable-input"
        value={draft}
        onChange={(e) => onChange(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Enter") {
            e.preventDefault();
            commit();
          } else if (e.key === "Escape") {
            e.preventDefault();
            cancel();
          }
        }}
        placeholder={placeholder}
        aria-label={ariaLabel}
        className="h-6 min-w-0 flex-1 bg-transparent text-[12px] leading-snug text-foreground placeholder:text-muted-foreground/70 outline-none"
      />
      <div className="flex shrink-0 items-center gap-0.5">
        <button
          type="button"
          data-slot="editable-submit"
          onMouseDown={(e) => e.preventDefault()}
          onClick={commit}
          aria-label="Сохранить"
          title="Сохранить (Enter)"
          className="inline-flex size-6 items-center justify-center rounded-md text-success-fg transition-colors hover:bg-success-bg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)] cursor-pointer"
        >
          <Check className="size-3.5" />
        </button>
        <button
          type="button"
          data-slot="editable-cancel"
          onMouseDown={(e) => e.preventDefault()}
          onClick={cancel}
          aria-label="Отменить"
          title="Отменить (Esc)"
          className="inline-flex size-6 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-surface-subtle hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)] cursor-pointer"
        >
          <X className="size-3.5" />
        </button>
      </div>
    </div>
  );
}
