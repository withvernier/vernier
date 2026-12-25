import * as React from "react";
import { zip } from "es-toolkit";
import type { Root, RootContent } from "hast";
import type { LanguageFn } from "highlight.js";
import { createLowlight } from "lowlight";
import { ChevronDown } from "lucide-react";
import type { DiffLine } from "./code-diff";

const FILE_LANGUAGES: Record<string, string> = {
  go: "go", ts: "typescript", tsx: "typescript", js: "javascript", jsx: "javascript",
  mjs: "javascript", cjs: "javascript",
  py: "python", sh: "bash", bash: "bash", zsh: "bash", rust: "rust", rs: "rust",
  md: "markdown", markdown: "markdown", mdx: "markdown",
  yml: "yaml", yaml: "yaml", json: "json", jsonc: "json",
  html: "xml", svg: "xml", xml: "xml", vue: "xml", css: "css", scss: "scss",
  swift: "swift", kt: "kotlin", java: "java", sql: "sql", c: "c", h: "c", cpp: "cpp",
  rb: "ruby", php: "php", lua: "lua", toml: "ini", ini: "ini", diff: "diff", patch: "diff",
};
const FILE_LOCATIONS: Record<string, string> = { makefile: "makefile", gnumakefile: "makefile", "go.mod": "go" };
const LANGUAGE_ALIASES: Record<string, string> = {
  js: "javascript", jsx: "javascript", mjs: "javascript", cjs: "javascript",
  ts: "typescript", tsx: "typescript", py: "python", sh: "bash", zsh: "bash",
  rs: "rust", html: "xml", svg: "xml", md: "markdown", mdx: "markdown",
  yml: "yaml", jsonc: "json", toml: "ini", patch: "diff",
};
const TOKEN_COLOR: Record<string, string> = {
  keyword: "text-l2-fg", built_in: "text-l2-fg",
  string: "text-success-fg", regexp: "text-success-fg",
  number: "text-warning-fg", literal: "text-warning-fg",
  title: "text-info-fg", type: "text-info-fg",
  attr: "text-c4-fg", attribute: "text-c4-fg",
  name: "text-c4-fg", section: "text-c4-fg",
  comment: "italic text-muted-foreground", quote: "text-muted-foreground",
  addition: "text-success-fg", deletion: "text-danger-fg",
};

const GRAMMAR_LOADERS: Record<string, () => Promise<{ default: LanguageFn }>> = {
  go: () => import("highlight.js/lib/languages/go"),
  typescript: () => import("highlight.js/lib/languages/typescript"),
  javascript: () => import("highlight.js/lib/languages/javascript"),
  python: () => import("highlight.js/lib/languages/python"),
  bash: () => import("highlight.js/lib/languages/bash"),
  rust: () => import("highlight.js/lib/languages/rust"),
  markdown: () => import("highlight.js/lib/languages/markdown"),
  yaml: () => import("highlight.js/lib/languages/yaml"),
  json: () => import("highlight.js/lib/languages/json"),
  xml: () => import("highlight.js/lib/languages/xml"),
  css: () => import("highlight.js/lib/languages/css"),
  scss: () => import("highlight.js/lib/languages/scss"),
  swift: () => import("highlight.js/lib/languages/swift"),
  kotlin: () => import("highlight.js/lib/languages/kotlin"),
  java: () => import("highlight.js/lib/languages/java"),
  sql: () => import("highlight.js/lib/languages/sql"),
  c: () => import("highlight.js/lib/languages/c"),
  cpp: () => import("highlight.js/lib/languages/cpp"),
  ruby: () => import("highlight.js/lib/languages/ruby"),
  php: () => import("highlight.js/lib/languages/php"),
  lua: () => import("highlight.js/lib/languages/lua"),
  ini: () => import("highlight.js/lib/languages/ini"),
  diff: () => import("highlight.js/lib/languages/diff"),
  makefile: () => import("highlight.js/lib/languages/makefile"),
};

export type CodeToken = { value: string; token?: string };

const MAX_HIGHLIGHT_LINE_CACHE = 4096;
const highlightLibrary = createLowlight();
const pendingGrammars = new Map<string, Promise<void>>();
const grammarListeners = new Map<string, Set<() => void>>();
const highlightedLineCache = new Map<string, React.ReactNode>();

export function fileLanguage(name: string): string | undefined {
  const base = (name.split("/").at(-1) ?? "").toLowerCase();
  const ext = base.includes(".") ? base.split(".").at(-1)! : "";
  return Object.hasOwn(FILE_LOCATIONS, base)
    ? FILE_LOCATIONS[base]
    : Object.hasOwn(FILE_LANGUAGES, ext)
      ? FILE_LANGUAGES[ext]
      : undefined;
}

function normalizeLanguage(language?: string): string | undefined {
  if (!language) return undefined;
  const requested = language.toLowerCase();
  return Object.hasOwn(LANGUAGE_ALIASES, requested) ? LANGUAGE_ALIASES[requested] : requested;
}

function collectCodeTokens(nodes: RootContent[], result: CodeToken[], parent?: string) {
  for (const node of nodes) {
    if (node.type === "text") {
      result.push({ value: node.value, token: parent });
    } else if (node.type === "element") {
      const classes = node.properties.className;
      const name = Array.isArray(classes)
        ? classes.find((value) => typeof value === "string" && value.startsWith("hljs-"))
        : undefined;
      const token = typeof name === "string" ? name.slice(5) : undefined;
      collectCodeTokens(node.children, result, token ?? parent);
    }
  }
}

async function registerGrammar(language: string): Promise<boolean> {
  if (highlightLibrary.registered(language)) return true;
  if (!Object.hasOwn(GRAMMAR_LOADERS, language)) return false;
  let load = pendingGrammars.get(language);
  if (!load) {
    load = GRAMMAR_LOADERS[language]().then(({ default: grammar }) => {
      if (!highlightLibrary.registered(language)) highlightLibrary.register(language, grammar);
      for (const listener of grammarListeners.get(language) ?? []) listener();
    });
    pendingGrammars.set(language, load);
  }
  try {
    await load;
  } finally {
    if (pendingGrammars.get(language) === load) pendingGrammars.delete(language);
  }
  return highlightLibrary.registered(language);
}

export async function ensureHighlightLanguage(filePath?: string): Promise<boolean> {
  const grammar = filePath ? fileLanguage(filePath) : undefined;
  return grammar ? registerGrammar(grammar) : false;
}

export function useHighlightLanguage(filePath?: string): boolean {
  const grammar = filePath ? fileLanguage(filePath) : undefined;
  const subscribe = React.useCallback(
    (onStoreChange: () => void) => {
      if (!grammar || highlightLibrary.registered(grammar)) return () => {};
      let set = grammarListeners.get(grammar);
      if (!set) {
        set = new Set();
        grammarListeners.set(grammar, set);
      }
      set.add(onStoreChange);
      return () => {
        set?.delete(onStoreChange);
        if (set?.size === 0) grammarListeners.delete(grammar);
      };
    },
    [grammar],
  );
  const getSnapshot = React.useCallback(
    () => (grammar ? highlightLibrary.registered(grammar) : false),
    [grammar],
  );
  const ready = React.useSyncExternalStore(subscribe, getSnapshot, getSnapshot);
  React.useEffect(() => {
    if (grammar && !highlightLibrary.registered(grammar)) void registerGrammar(grammar);
  }, [grammar]);
  return ready;
}

export async function highlightFileCode(text: string, language?: string): Promise<CodeToken[]> {
  const plain = [{ value: text }];
  const grammar = normalizeLanguage(language);
  if (!grammar || text.length > 128 * 1024) return plain;
  try {
    if (!(await registerGrammar(grammar))) return plain;
    const tokens: CodeToken[] = [];
    collectCodeTokens(highlightLibrary.highlight(grammar, text).children, tokens);
    return tokens;
  } catch {
    return plain;
  }
}

export function renderCodeTokens(tokens: CodeToken[]): React.ReactNode {
  return tokens.map(({ value, token }, index) =>
    token ? (
      <span
        key={index}
        data-code-token={token}
        className={Object.hasOwn(TOKEN_COLOR, token) ? TOKEN_COLOR[token] : undefined}
      >
        {value}
      </span>
    ) : (
      value
    ),
  );
}

export function renderHighlightedCode(text: string, filePath?: string): React.ReactNode {
  if (!text) return "\u00A0";
  if (!text.trimStart() || text.length > 512) return text;
  const grammar = filePath ? fileLanguage(filePath) : undefined;
  if (!grammar || !highlightLibrary.registered(grammar)) return text;

  const cacheKey = `${grammar}\0${text}`;
  const cached = highlightedLineCache.get(cacheKey);
  if (cached !== undefined) return cached;

  try {
    const tokens: CodeToken[] = [];
    collectCodeTokens(highlightLibrary.highlight(grammar, text).children, tokens);
    const rendered = renderCodeTokens(tokens);
    if (highlightedLineCache.size >= MAX_HIGHLIGHT_LINE_CACHE) {
      const oldest = highlightedLineCache.keys().next().value;
      if (oldest !== undefined) highlightedLineCache.delete(oldest);
    }
    highlightedLineCache.set(cacheKey, rendered);
    return rendered;
  } catch {
    return text;
  }
}

export type DiffSyntaxNode = {
  type: string;
  value: string;
  lineNumber: number;
  startIndex: number;
  endIndex: number;
  properties?: { className?: string[]; [key: string]: unknown };
  children?: DiffSyntaxNode[];
};

export type DiffSyntaxLine = {
  value: string;
  lineNumber: number;
  valueLength: number;
  nodeList: { node: DiffSyntaxNode; wrapper?: DiffSyntaxNode }[];
};

function pushSyntaxSegment(
  syntaxFileObject: Record<number, DiffSyntaxLine>,
  lineNumber: number,
  value: string,
  wrapper?: DiffSyntaxNode,
) {
  const len = value.length;
  const existing = syntaxFileObject[lineNumber];
  const startIndex = existing ? existing.valueLength : 0;
  const node: DiffSyntaxNode = { type: "text", value, lineNumber, startIndex, endIndex: startIndex + len - 1 };
  if (existing) {
    existing.value += value;
    existing.valueLength += len;
    existing.nodeList.push({ node, wrapper });
  } else {
    syntaxFileObject[lineNumber] = { value, lineNumber, valueLength: len, nodeList: [{ node, wrapper }] };
  }
}

export function processDiffAST(ast: Root): {
  syntaxFileObject: Record<number, DiffSyntaxLine>;
  syntaxFileLineNumber: number;
} {
  let lineNumber = 1;
  const syntaxFileObject: Record<number, DiffSyntaxLine> = {};
  const walk = (nodes: RootContent[], wrapper?: DiffSyntaxNode) => {
    for (const node of nodes) {
      if (node.type === "text") {
        if (!node.value.includes("\n")) {
          pushSyntaxSegment(syntaxFileObject, lineNumber, node.value, wrapper);
          continue;
        }
        const parts = node.value.split("\n");
        for (let i = 0; i < parts.length; i++) {
          const segment = i === parts.length - 1 ? parts[i] : `${parts[i]}\n`;
          pushSyntaxSegment(syntaxFileObject, i === 0 ? lineNumber : ++lineNumber, segment, wrapper);
        }
      } else if (node.type === "element") {
        const rawClasses = node.properties.className;
        const className = Array.isArray(rawClasses)
          ? rawClasses.filter((v): v is string => typeof v === "string")
          : undefined;
        const nextWrapper: DiffSyntaxNode | undefined = className?.length
          ? { type: "element", value: "", lineNumber, startIndex: 0, endIndex: 0, properties: { className } }
          : wrapper;
        walk(node.children, nextWrapper);
      }
    }
  };
  walk(ast.children);
  return { syntaxFileObject, syntaxFileLineNumber: lineNumber };
}

let maxDiffSyntaxLines = 2000;
const ignoredDiffSyntaxFiles: (string | RegExp)[] = [];

export const diffViewHighlighter = {
  name: "lazy-lowlight",
  type: "class" as const,
  get maxLineToIgnoreSyntax() { return maxDiffSyntaxLines; },
  setMaxLineToIgnoreSyntax(v: number) { maxDiffSyntaxLines = v; },
  get ignoreSyntaxHighlightList() { return ignoredDiffSyntaxFiles; },
  setIgnoreSyntaxHighlightList(v: (string | RegExp)[]) {
    ignoredDiffSyntaxFiles.length = 0;
    ignoredDiffSyntaxFiles.push(...v);
  },
  hasRegisteredCurrentLang(lang: string) {
    const resolved = normalizeLanguage(lang);
    return Boolean(resolved && highlightLibrary.registered(resolved));
  },
  getAST(raw: string, fileName?: string, lang?: string): Root {
    if (fileName && ignoredDiffSyntaxFiles.some((p) => (p instanceof RegExp ? p.test(fileName) : p === fileName))) {
      return undefined as unknown as Root;
    }
    const resolved = normalizeLanguage(lang) ?? (fileName ? fileLanguage(fileName) : undefined);
    if (!resolved || !highlightLibrary.registered(resolved)) return undefined as unknown as Root;
    try { return highlightLibrary.highlight(resolved, raw); } catch { return undefined as unknown as Root; }
  },
  processAST: processDiffAST,
  getHighlighterEngine() { return highlightLibrary; },
};

export interface SplitRow {
  kind: "hunk" | "pair";
  hunkLine?: DiffLine;
  hunkIdx?: number;
  left?: { line: DiffLine; index: number };
  right?: { line: DiffLine; index: number };
}

export type DiffLineSide = "new" | "old";

export function findUnifiedActiveLineIndex(
  visibleLines: readonly DiffLine[],
  lineNumber: number | null | undefined,
  side: DiffLineSide = "new",
): number {
  if (lineNumber == null || lineNumber <= 0) return -1;
  if (side === "old") {
    return visibleLines.findIndex((line) => line.type !== "hunk" && line.oldLine === lineNumber);
  }
  const newIdx = visibleLines.findIndex((line) => line.type !== "hunk" && line.newLine === lineNumber);
  if (newIdx >= 0) return newIdx;
  return visibleLines.findIndex((line) => line.type === "del" && line.oldLine === lineNumber);
}

export function findSplitActiveRowIndex(
  splitRows: readonly SplitRow[],
  lineNumber: number | null | undefined,
  side: DiffLineSide = "new",
): number {
  if (lineNumber == null || lineNumber <= 0) return -1;
  if (side === "old") {
    return splitRows.findIndex((row) => row.kind === "pair" && row.left?.line.oldLine === lineNumber);
  }
  const newIdx = splitRows.findIndex((row) => row.kind === "pair" && row.right?.line.newLine === lineNumber);
  if (newIdx >= 0) return newIdx;
  return splitRows.findIndex(
    (row) => row.kind === "pair" && row.left?.line.type === "del" && row.left.line.oldLine === lineNumber,
  );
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

    const deletions: NonNullable<SplitRow["left"]>[] = [];
    const additions: NonNullable<SplitRow["right"]>[] = [];

    // A deletion after an addition starts a new change block.
    while (i < lines.length && lines[i].type === "del") {
      deletions.push({ line: lines[i], index: i });
      i += 1;
    }
    while (i < lines.length && lines[i].type === "add") {
      additions.push({ line: lines[i], index: i });
      i += 1;
    }

    for (const [left, right] of zip(deletions, additions)) {
      rows.push({ kind: "pair", left, right });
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

const graphemeSegmenter =
  typeof Intl !== "undefined" && typeof Intl.Segmenter === "function"
    ? new Intl.Segmenter(undefined, { granularity: "grapheme" })
    : null;

function splitUnicodeUnits(text: string): string[] {
  if (graphemeSegmenter) {
    return Array.from(graphemeSegmenter.segment(text), (part) => part.segment);
  }
  return Array.from(text);
}

function truncateUnicodeLabel(text: string, maxUnits: number): string {
  const units = splitUnicodeUnits(text);
  if (units.length <= maxUnits) return text;
  return `${units.slice(0, maxUnits - 1).join("")}…`;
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
  if (!cleaned || splitUnicodeUnits(cleaned).length < 2) return { symbol: `L${startLine}`, startLine: null };
  const symbol = truncateUnicodeLabel(cleaned, 26);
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
