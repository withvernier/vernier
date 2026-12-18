import * as React from "react";
import { Check, Copy } from "lucide-react";

/**
 * Quiet Precision fenced code block header with language label and one-click copy.
 */
export function MarkdownCodeBlock({
  language,
  rawCode,
  children,
}: {
  language?: string;
  rawCode: string;
  children?: React.ReactNode;
}) {
  const [copied, setCopied] = React.useState(false);
  const timerRef = React.useRef<number | null>(null);

  React.useEffect(
    () => () => {
      if (timerRef.current !== null) window.clearTimeout(timerRef.current);
    },
    [],
  );

  const handleCopy = () => {
    const text = rawCode.replace(/\n$/, "");
    if (!text) return;
    navigator.clipboard?.writeText(text);
    setCopied(true);
    if (timerRef.current !== null) window.clearTimeout(timerRef.current);
    timerRef.current = window.setTimeout(() => {
      timerRef.current = null;
      setCopied(false);
    }, 1500);
  };

  return (
    <div
      data-slot="markdown-code-block"
      className="my-2 overflow-hidden rounded-xl border border-border-subtle bg-surface-subtle/55"
    >
      <div className="flex items-center justify-between gap-2 border-b border-border-subtle/80 bg-surface-subtle/75 px-3 py-1 text-[10.5px] text-muted-foreground">
        <span className="font-mono lowercase tracking-tight">
          {language || "text"}
        </span>
        <button
          type="button"
          onClick={handleCopy}
          aria-label="Скопировать код"
          data-markdown-code-copy="true"
          className="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[10.5px] text-muted-foreground transition-colors hover:bg-surface hover:text-foreground cursor-pointer"
        >
          {copied ? (
            <>
              <Check className="size-3 text-success-fg" />
              <span className="text-success-fg">Скопировано</span>
            </>
          ) : (
            <>
              <Copy className="size-3" />
              <span>Копировать</span>
            </>
          )}
        </button>
      </div>
      <pre className="!my-0 !rounded-none !border-0 !bg-transparent overflow-x-auto p-3.5 text-[12px] leading-relaxed">
        {children}
      </pre>
    </div>
  );
}
