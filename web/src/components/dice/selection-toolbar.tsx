import type * as React from "react";

import {
  SelectionActions,
  SelectionComposer,
  SelectionPlanActions,
  SelectionToolbarSurface,
} from "./selection-toolbar-content";
import {
  selectionToolbarPosition,
  useSelectionToolbarState,
} from "./selection-toolbar-state";

export interface SelectionAnnotation {
  id: string;
  quote: string;
  note: string;
  source: string;
  time: string;
}

async function copyText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // Fallback below for restricted clipboard contexts.
  }
  try {
    const textarea = document.createElement("textarea");
    textarea.value = text;
    textarea.style.position = "fixed";
    textarea.style.opacity = "0";
    document.body.appendChild(textarea);
    textarea.select();
    document.execCommand("copy");
    document.body.removeChild(textarea);
    return true;
  } catch {
    return false;
  }
}

/**
 * Dice UI SelectionToolbar — portaled floating selection toolbar anchored above
 * or below highlighted text inside `containerRef`, supporting inline remark
 * composition, quoting into replies, and clipboard copy without clipping.
 */
export function SelectionToolbar({
  containerRef,
  sourceLabel,
  onAnnotate,
  onQuoteReply,
  onVerifyQuote,
  onUseInPlan,
  onDisputeQuote,
}: {
  containerRef: React.RefObject<HTMLElement | null>;
  sourceLabel?: string;
  onAnnotate?: (quote: string, note: string) => void;
  onQuoteReply?: (quote: string) => void;
  onVerifyQuote?: (quote: string) => void;
  onUseInPlan?: (quote: string, target: "plan" | "openspec" | "adr") => void;
  onDisputeQuote?: (quote: string, reason: string) => void;
}) {
  const {
    anchor,
    mode,
    setMode,
    note,
    setNote,
    copied,
    setCopied,
    composing,
    toolbarRef,
    inputRef,
    copyTimerRef,
    clearCopyTimer,
    dismiss,
  } = useSelectionToolbarState(containerRef);

  if (!anchor || typeof document === "undefined") return null;

  const { placement, top, left } = selectionToolbarPosition(
    anchor,
    composing,
    window.innerWidth,
    window.innerHeight,
  );
  const close = () => dismiss(true);

  const handleCopy = () => {
    void copyText(anchor.text).then((ok) => {
      if (!ok) return;
      setCopied(true);
      clearCopyTimer();
      copyTimerRef.current = window.setTimeout(() => {
        dismiss(true);
      }, 750);
    });
  };

  const handleQuote = () => {
    onQuoteReply?.(anchor.text);
    dismiss(true);
  };

  const handleSubmitNote = (e: React.FormEvent) => {
    e.preventDefault();
    const trimmed = note.trim();
    if (!trimmed) return;
    if (mode === "dispute" && onDisputeQuote) {
      onDisputeQuote(anchor.text, trimmed);
    } else {
      onAnnotate?.(anchor.text, trimmed);
    }
    dismiss(true);
  };

  return (
    <SelectionToolbarSurface
      toolbarRef={toolbarRef}
      composing={composing}
      position={{ placement, top, left }}
    >
      {mode === "actions" ? (
        <SelectionActions
          onVerify={
            onVerifyQuote &&
            (() => {
              onVerifyQuote(anchor.text);
              close();
            })
          }
          onUse={onUseInPlan && (() => setMode("use"))}
          onDispute={onDisputeQuote && (() => setMode("dispute"))}
          onAnnotate={onAnnotate && (() => setMode("note"))}
          onQuote={onQuoteReply && handleQuote}
          onCopy={handleCopy}
          copied={copied}
        />
      ) : mode === "use" ? (
        <SelectionPlanActions
          onSelect={(target) => {
            onUseInPlan?.(anchor.text, target);
            close();
          }}
          onDismiss={close}
          onAnnotate={onAnnotate && (() => setMode("note"))}
        />
      ) : (
        <SelectionComposer
          mode={mode}
          sourceLabel={sourceLabel}
          text={anchor.text}
          inputRef={inputRef}
          note={note}
          onChange={setNote}
          onDismiss={close}
          onSubmit={handleSubmitNote}
        />
      )}
    </SelectionToolbarSurface>
  );
}
