import * as React from "react";
import { toast } from "sonner";
import { t } from "@/lib/i18n";

export function useClipboard(text: string | undefined, timeoutMs = 1400) {
  const [copied, setCopied] = React.useState(false);
  const attempt = React.useRef(0);
  const timer = React.useRef<number | undefined>(undefined);

  // Pending writes cannot be cancelled. Only the current text and click can publish feedback.
  React.useLayoutEffect(() => {
    setCopied(false);
    return () => {
      attempt.current++;
      window.clearTimeout(timer.current);
    };
  }, [text]);

  const copy = React.useCallback(async () => {
    if (!text) return false;
    const id = ++attempt.current;
    window.clearTimeout(timer.current);
    setCopied(false);
    try {
      if (!navigator.clipboard?.writeText) throw new Error(t("state.error"));
      await navigator.clipboard.writeText(text);
    } catch (error) {
      if (id === attempt.current) {
        toast.error(t("common.copy"), {
          description: error instanceof Error ? error.message : t("state.error"),
        });
      }
      return false;
    }
    if (id !== attempt.current) return false;
    setCopied(true);
    timer.current = window.setTimeout(() => setCopied(false), timeoutMs);
    return true;
  }, [text, timeoutMs]);

  return { copied, copy };
}
