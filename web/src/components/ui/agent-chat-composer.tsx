import * as React from "react";
import { ArrowUp, Square } from "lucide-react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";

export interface AgentChatComposerProps {
  value: string;
  onChange: (next: string) => void;
  onSubmit: () => void;
  onAbort?: () => void;
  running?: boolean;
  disabled?: boolean;
  placeholder?: string;
  leftToolbar?: React.ReactNode;
  hint?: React.ReactNode;
  textareaRef?: React.RefObject<HTMLTextAreaElement | null>;
  className?: string;
  ariaLabel?: string;
}

const MAX_ROWS = 6;
const LINE_HEIGHT_PX = 21;

/**
 * Minimalist Quiet Precision multiline auto-expanding composer for Agent Chat.
 * Enter or Cmd/Ctrl+Enter sends; Shift+Enter inserts a newline.
 */
export function AgentChatComposer({
  value,
  onChange,
  onSubmit,
  onAbort,
  running = false,
  disabled = false,
  placeholder,
  leftToolbar,
  hint,
  textareaRef: externalRef,
  className,
  ariaLabel,
}: AgentChatComposerProps) {
  const t = useT();
  const effectivePlaceholder = placeholder ?? t("composer.defaultPlaceholder");
  const effectiveAriaLabel = ariaLabel ?? t("composer.defaultAriaLabel");
  const internalRef = React.useRef<HTMLTextAreaElement | null>(null);
  const textareaRef = externalRef ?? internalRef;

  React.useLayoutEffect(() => {
    const el = textareaRef.current;
    if (!el) return;
    el.style.height = "auto";
    const maxHeight = MAX_ROWS * LINE_HEIGHT_PX + 16;
    el.style.height = `${Math.min(el.scrollHeight, maxHeight)}px`;
  }, [value, textareaRef]);

  const canSend = !disabled && !running && value.trim().length > 0;

  const handleKeyDown = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.nativeEvent.isComposing) return;
    if (e.key === "Enter" && (!e.shiftKey || e.metaKey || e.ctrlKey)) {
      e.preventDefault();
      if (canSend) onSubmit();
    }
  };

  const handleFormSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    if (canSend) onSubmit();
  };

  return (
    <form
      onSubmit={handleFormSubmit}
      data-slot="agent-chat-composer"
      className={cn(
        "rounded-2xl border border-border-strong/80 bg-surface/95 shadow-[0_8px_24px_-12px_oklch(0_0_0/14%)] transition-colors focus-within:border-foreground/35",
        className,
      )}
    >
      <div className="px-3.5 pt-2.5 pb-1.5">
        <textarea
          ref={textareaRef}
          rows={1}
          value={value}
          disabled={disabled}
          aria-label={effectiveAriaLabel}
          placeholder={effectivePlaceholder}
          data-agent-chat-input="true"
          onChange={(e) => onChange(e.target.value)}
          onKeyDown={handleKeyDown}
          className="block w-full resize-none bg-transparent text-[13.5px] leading-[1.55] text-foreground placeholder:text-muted-foreground/75 outline-none disabled:opacity-55"
        />
      </div>

      <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border-subtle/70 px-3 py-1.5">
        <div className="flex flex-wrap items-center gap-2 min-w-0">
          {leftToolbar}
        </div>

        <div className="flex items-center gap-2 shrink-0 ml-auto">
          {hint ? (
            <span className="hidden sm:inline text-[11px] text-muted-foreground">
              {hint}
            </span>
          ) : (
            <span className="hidden sm:inline font-mono text-[10.5px] text-muted-foreground/75">
              {t("composer.newlineHint")}
            </span>
          )}

          {running && onAbort ? (
            <Button
              type="button"
              variant="destructive"
              size="icon-sm"
              aria-label={t("composer.stopGenerationAria")}
              title={t("composer.stopTurnTitle")}
              data-agent-chat-abort="true"
              onClick={onAbort}
              className="rounded-full"
            >
              <Square className="size-3 fill-current" />
            </Button>
          ) : (
            <Button
              type="submit"
              variant="primary"
              size="icon-sm"
              aria-label={t("composer.sendAria")}
              title={t("composer.sendTitle")}
              data-agent-chat-send="true"
              disabled={!canSend}
              className="rounded-full"
            >
              <ArrowUp className="size-3.5" />
            </Button>
          )}
        </div>
      </div>
    </form>
  );
}
