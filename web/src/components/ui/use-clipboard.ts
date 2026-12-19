import * as React from "react";
import { toast } from "sonner";
import { t } from "@/lib/i18n";

type ClipboardFailure = "clipboard.denied" | "clipboard.unavailable" | "clipboard.failed";

async function writeText(source: string | (() => string), fallback?: () => boolean): Promise<ClipboardFailure | null> {
  try {
    const text = typeof source === "function" ? source() : source;
    if (typeof navigator === "undefined" || !navigator.clipboard?.writeText) {
      return fallback?.() ? null : "clipboard.unavailable";
    }
    await navigator.clipboard.writeText(text);
    return null;
  } catch (error) {
    const name = error instanceof Error ? error.name : "";
    return name === "NotAllowedError" || name === "SecurityError"
      ? "clipboard.denied"
      : "clipboard.failed";
  }
}

export async function copyWithFeedback(text: string, success?: string, fallback?: () => boolean) {
  const failure = await writeText(text, fallback);
  if (failure) toast.error(t(failure));
  else if (success) toast.success(success);
  return !failure;
}

export function useClipboard(text: string | (() => string) | undefined, timeoutMs = 1400) {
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
    const failure = await writeText(text);
    if (id !== attempt.current) return false;
    if (failure) {
      toast.error(t(failure));
      return false;
    }
    setCopied(true);
    timer.current = window.setTimeout(() => setCopied(false), timeoutMs);
    return true;
  }, [text, timeoutMs]);

  return { copied, copy };
}
