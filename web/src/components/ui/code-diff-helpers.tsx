import * as React from "react";
import { ChevronDown } from "lucide-react";
import type { DiffLine } from "./code-diff";

const KEYWORDS = new Set([
  "package",
  "import",
  "from",
  "export",
  "default",
  "func",
  "function",
  "const",
  "let",
  "var",
  "return",
  "if",
  "else",
  "for",
  "range",
  "switch",
  "case",
  "break",
  "continue",
  "defer",
  "go",
  "select",
  "type",
  "interface",
  "struct",
  "class",
  "extends",
  "implements",
  "async",
  "await",
  "try",
  "catch",
  "throw",
  "new",
  "nil",
  "null",
  "undefined",
  "true",
  "false",
  "error",
  "string",
  "bool",
  "int",
]);

export function renderHighlightedCode(text: string): React.ReactNode {
  if (!text) return "\u00A0";

  const trimmed = text.trimStart();
  if (!trimmed) return text;
  if (
    trimmed.startsWith("//") ||
    trimmed.startsWith("/*") ||
    trimmed.startsWith("*") ||
    trimmed.startsWith("# ")
  ) {
    return <span className="italic text-muted-foreground">{text}</span>;
  }

  // Avoid creating dozens of <span> nodes on minified or ultra-long lines
  if (text.length > 220) return text;

  const tokens = text.split(
    /(\/\/.*$|"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|`(?:\\.|[^`\\])*`|\b[A-Za-z_][A-Za-z0-9_]*\b|\b\d+(?:\.\d+)?\b)/g,
  );

  // Coalesce consecutive plain strings to minimize DOM Text/Fragment nodes
  const out: React.ReactNode[] = [];
  let plainBuf = "";
  const flushPlain = () => {
    if (plainBuf) {
      out.push(plainBuf);
      plainBuf = "";
    }
  };

  for (let i = 0; i < tokens.length; i++) {
    const tok = tokens[i];
    if (!tok) continue;
    if (tok.startsWith("//")) {
      flushPlain();
      out.push(
        <span key={i} className="italic text-muted-foreground">
          {tok}
        </span>,
      );
    } else if (
      (tok.startsWith('"') && tok.endsWith('"')) ||
      (tok.startsWith("'") && tok.endsWith("'")) ||
      (tok.startsWith("`") && tok.endsWith("`"))
    ) {
      flushPlain();
      out.push(
        <span key={i} className="text-info-fg">
          {tok}
        </span>,
      );
    } else if (KEYWORDS.has(tok)) {
      flushPlain();
      out.push(
        <span key={i} className="font-medium text-l2-fg">
          {tok}
        </span>,
      );
    } else if (/^\d+(?:\.\d+)?$/.test(tok)) {
      flushPlain();
      out.push(
        <span key={i} className="text-warning-fg">
          {tok}
        </span>,
      );
    } else {
      plainBuf += tok;
    }
  }
  flushPlain();
  return out.length === 1 ? out[0] : out;
}

export interface SplitRow {
  kind: "hunk" | "pair";
  hunkLine?: DiffLine;
  hunkIdx?: number;
  left?: { line: DiffLine; index: number };
  right?: { line: DiffLine; index: number };
}

export function buildSplitRows(lines: DiffLine[]): SplitRow[] {
  const rows: SplitRow[] = [];
  let i = 0;

  while (i < lines.length) {
    const cur = lines[i];
    if (cur.type === "hunk") {
      rows.push({ kind: "hunk", hunkLine: cur, hunkIdx: i });
      i += 1;
      continue;
    }

    if (cur.type === "ctx") {
      rows.push({
        kind: "pair",
        left: { line: cur, index: i },
        right: { line: cur, index: i },
      });
      i += 1;
      continue;
    }

    const dels: { line: DiffLine; index: number }[] = [];
    const adds: { line: DiffLine; index: number }[] = [];

    while (i < lines.length && lines[i].type === "del") {
      dels.push({ line: lines[i], index: i });
      i += 1;
    }
    while (i < lines.length && lines[i].type === "add") {
      adds.push({ line: lines[i], index: i });
      i += 1;
    }

    const count = Math.max(dels.length, adds.length);
    for (let k = 0; k < count; k++) {
      rows.push({
        kind: "pair",
        left: dels[k],
        right: adds[k],
      });
    }
  }

  return rows;
}

export interface DiffHunkInfo {
  lineIndex: number;
  label: string;
  additions: number;
  deletions: number;
}

function pluralLinesRu(n: number): string {
  const abs = Math.abs(n) % 100;
  const last = abs % 10;
  if (abs >= 11 && abs <= 14) return "строк";
  if (last === 1) return "строка";
  if (last >= 2 && last <= 4) return "строки";
  return "строк";
}

function parseHunkHeader(header: string): { symbol: string; startLine: string | null } {
  const m = header.match(/^@@\s+-\d+(?:,\d+)?\s+\+(\d+)(?:,\d+)?\s+@@\s*(.*)$/);
  if (!m) {
    return {
      symbol: header.replace(/^@@\s*|\s*@@$/g, "").trim() || "фрагмент",
      startLine: null,
    };
  }
  const startLine = m[1];
  const ctx = (m[2] ?? "").trim();
  if (!ctx) return { symbol: `L${startLine}`, startLine: null };
  const cleaned = ctx
    .replace(
      /^(?:export\s+)?(?:default\s+)?(?:async\s+)?(?:function\s+|func\s+(?:\([^)]*\)\s*)?|const\s+|let\s+|var\s+|type\s+|interface\s+|class\s+|pub\s+fn\s+|fn\s+|def\s+)/,
      "",
    )
    .replace(/[({:=].*$/, "")
    .trim();
  if (!cleaned || cleaned.length < 2) return { symbol: `L${startLine}`, startLine: null };
  const symbol = cleaned.length > 26 ? `${cleaned.slice(0, 25)}…` : cleaned;
  return { symbol, startLine };
}

export function extractHunks(lines: DiffLine[]): DiffHunkInfo[] {
  const raw: {
    lineIndex: number;
    symbol: string;
    startLine: string | null;
    additions: number;
    deletions: number;
  }[] = [];
  let current: (typeof raw)[number] | null = null;
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (line.type === "hunk") {
      const parsed = parseHunkHeader(line.text);
      current = {
        lineIndex: i,
        symbol: parsed.symbol,
        startLine: parsed.startLine,
        additions: 0,
        deletions: 0,
      };
      raw.push(current);
    } else if (current) {
      if (line.type === "add") current.additions++;
      else if (line.type === "del") current.deletions++;
    }
  }
  const counts = new Map<string, number>();
  for (const h of raw) {
    counts.set(h.symbol, (counts.get(h.symbol) ?? 0) + 1);
  }
  return raw.map((h) => ({
    lineIndex: h.lineIndex,
    label:
      (counts.get(h.symbol) ?? 0) > 1 && h.startLine
        ? `${h.symbol}:${h.startLine}`
        : h.symbol,
    additions: h.additions,
    deletions: h.deletions,
  }));
}

export function CodeDiffHunkRibbon({
  hunks,
  onJumpToHunk,
}: {
  hunks: DiffHunkInfo[];
  onJumpToHunk: (lineIndex: number) => void;
}) {
  return (
    <div
      data-slot="code-diff-hunk-ribbon"
      className="flex items-center gap-1 overflow-x-auto no-scrollbar border-b border-border-subtle bg-surface-subtle/30 px-3 py-1"
    >
      {hunks.map((hunk) => (
        <button
          key={hunk.lineIndex}
          type="button"
          onClick={() => onJumpToHunk(hunk.lineIndex)}
          title={`Перейти к фрагменту ${hunk.label}`}
          className="inline-flex shrink-0 items-center gap-1 rounded-md border border-transparent bg-surface/80 px-1.5 py-0.5 font-mono text-[10.5px] leading-tight text-muted-foreground transition-colors hover:border-border hover:bg-surface hover:text-foreground cursor-pointer"
        >
          <span className="max-w-[160px] truncate text-foreground-secondary">
            {hunk.label}
          </span>
          {hunk.additions > 0 && (
            <span className="text-[9.5px] tabular-nums text-success-fg">
              +{hunk.additions}
            </span>
          )}
          {hunk.deletions > 0 && (
            <span className="text-[9.5px] tabular-nums text-danger-fg">
              −{hunk.deletions}
            </span>
          )}
        </button>
      ))}
    </div>
  );
}

export const DIFF_CURTAIN_MASK_IMAGE =
  "linear-gradient(to bottom, black calc(100% - 56px), transparent 100%)";

const useIsomorphicLayoutEffect =
  typeof window !== "undefined" ? React.useLayoutEffect : React.useEffect;

function applyCurtainMask(el: HTMLElement, maskImage: string): () => void {
  const prevMask = el.style.getPropertyValue("mask-image");
  const prevWebkitMask = el.style.getPropertyValue("-webkit-mask-image");
  el.style.setProperty("mask-image", maskImage);
  el.style.setProperty("-webkit-mask-image", maskImage);
  el.setAttribute("data-diff-curtain-masked", "true");
  return () => {
    if (prevMask) el.style.setProperty("mask-image", prevMask);
    else el.style.removeProperty("mask-image");
    if (prevWebkitMask) el.style.setProperty("-webkit-mask-image", prevWebkitMask);
    else el.style.removeProperty("-webkit-mask-image");
    el.removeAttribute("data-diff-curtain-masked");
  };
}

export function CodeDiffCurtain({
  showCurtain,
  hiddenLineCount,
  onExpandCurtain,
  sentinelRef,
}: {
  showCurtain: boolean;
  hiddenLineCount: number;
  onExpandCurtain: () => void;
  sentinelRef: React.RefObject<HTMLDivElement | null>;
}) {
  const expandBtnRef = React.useRef<HTMLButtonElement | null>(null);

  useIsomorphicLayoutEffect(() => {
    if (!showCurtain) return;
    const prev = expandBtnRef.current?.previousElementSibling as HTMLElement | null;
    if (!prev || typeof prev.style?.setProperty !== "function") return;
    return applyCurtainMask(prev, DIFF_CURTAIN_MASK_IMAGE);
  }, [showCurtain]);

  if (showCurtain) {
    return (
      <button
        ref={expandBtnRef}
        type="button"
        data-slot="code-diff-curtain-expand"
        data-curtain-fade="mask-image"
        onClick={onExpandCurtain}
        className="relative flex w-full items-center justify-center gap-1.5 border-t border-border-subtle bg-surface-subtle/35 px-3 py-2 font-sans text-[11.5px] font-medium text-muted-foreground transition-colors hover:bg-surface-subtle/75 hover:text-foreground cursor-pointer"
      >
        <ChevronDown className="size-3.5 shrink-0 opacity-75" />
        <span className="truncate">
          Показать целиком · ещё {hiddenLineCount} {pluralLinesRu(hiddenLineCount)}
        </span>
      </button>
    );
  }
  if (hiddenLineCount > 0) {
    return (
      <div
        ref={sentinelRef}
        data-slot="code-diff-scroll-sentinel"
        className="h-1 w-full"
        aria-hidden="true"
      />
    );
  }
  return null;
}
