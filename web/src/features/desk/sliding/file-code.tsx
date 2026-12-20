import * as React from "react";
import {
  fileLanguage,
  highlightFileCode,
  renderCodeTokens,
  type CodeToken,
} from "@/components/ui/code-diff-helpers";
import { cn } from "@/lib/cn";

export { fileLanguage, highlightFileCode };

function tokensByLine(tokens: CodeToken[]) {
  const lines: CodeToken[][] = [[]];
  for (const { value, token } of tokens) {
    for (const [index, segment] of value.split("\n").entries()) {
      if (index > 0) lines.push([]);
      if (segment) lines[lines.length - 1].push({ value: segment, token });
    }
  }
  return lines;
}

export function FileCode({ text, language, line, embedded = false }: {
  text: string; language?: string; line?: number; embedded?: boolean;
}) {
  const anchor = React.useRef<HTMLSpanElement>(null);
  const [highlighted, setHighlighted] = React.useState<{ text: string; language?: string; tokens: CodeToken[] }>();
  React.useEffect(() => {
    let current = true;
    if (language) void highlightFileCode(text, language).then(tokens => {
      if (current) setHighlighted({ text, language, tokens });
    });
    return () => { current = false; };
  }, [text, language]);
  React.useEffect(() => {
    if (!line) return;
    const frame = requestAnimationFrame(() => {
      const row = anchor.current;
      const scroller = row?.closest<HTMLElement>("[data-file-scroll]");
      if (!row || !scroller) return;
      const target = row.getBoundingClientRect();
      const bounds = scroller.getBoundingClientRect();
      if (target.top < bounds.top || target.bottom > bounds.bottom) {
        scroller.scrollTop += target.top - bounds.top - (bounds.height - target.height) / 2;
      }
    });
    return () => cancelAnimationFrame(frame);
  }, [text, line]);

  const tokens = highlighted?.text === text && highlighted.language === language ? highlighted.tokens : [{ value: text }];
  const code = line ? tokensByLine(tokens).map((parts, index) => <React.Fragment key={index}>
    {index > 0 && "\n"}
    {index + 1 === line
      ? <span ref={anchor} data-file-line={line} className="rounded bg-surface-hover">{renderCodeTokens(parts)}</span>
      : renderCodeTokens(parts)}
  </React.Fragment>) : renderCodeTokens(tokens);
  if (embedded) return <code data-file-code={language || "text"}>{code}</code>;
  return <pre data-file-code={language || "text"}
    className={cn("m-0 p-4 font-mono text-xs leading-relaxed", language ? "overflow-x-auto" : "whitespace-pre-wrap break-words")}>
    <code>{code}</code>
  </pre>;
}
