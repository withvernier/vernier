import * as React from "react";
import type { RootContent } from "hast";
import { createLowlight } from "lowlight";
import type { LanguageFn } from "highlight.js";
import { cn } from "@/lib/cn";

const languages: Record<string, string> = {
  go: "go", ts: "typescript", tsx: "typescript", js: "javascript", jsx: "javascript",
  mjs: "javascript", cjs: "javascript",
  py: "python", sh: "bash", bash: "bash", zsh: "bash", rust: "rust", rs: "rust",
  md: "markdown", markdown: "markdown", mdx: "markdown",
  yml: "yaml", yaml: "yaml", json: "json", jsonc: "json",
  html: "xml", svg: "xml", xml: "xml", vue: "xml", css: "css", scss: "scss",
  swift: "swift", kt: "kotlin", java: "java", sql: "sql", c: "c", h: "c", cpp: "cpp",
  rb: "ruby", php: "php", lua: "lua", toml: "ini", ini: "ini", diff: "diff", patch: "diff",
};
const locations: Record<string, string> = { makefile: "makefile", gnumakefile: "makefile", "go.mod": "go" };
const tokenColor: Record<string, string> = {
  keyword: "text-violet-700 dark:text-violet-300", built_in: "text-violet-700 dark:text-violet-300",
  string: "text-emerald-700 dark:text-emerald-300", regexp: "text-emerald-700 dark:text-emerald-300",
  number: "text-amber-700 dark:text-amber-300", literal: "text-amber-700 dark:text-amber-300",
  title: "text-blue-700 dark:text-blue-300", type: "text-blue-700 dark:text-blue-300",
  attr: "text-sky-700 dark:text-sky-300", attribute: "text-sky-700 dark:text-sky-300",
  name: "text-sky-700 dark:text-sky-300", section: "text-sky-700 dark:text-sky-300",
  comment: "italic text-muted-foreground", quote: "text-muted-foreground",
  addition: "text-emerald-700 dark:text-emerald-300", deletion: "text-red-700 dark:text-red-300",
};

type Token = { value: string; token?: string };

export function fileLanguage(name: string) {
  const base = (name.split("/").at(-1) ?? "").toLowerCase();
  const ext = base.includes(".") ? base.split(".").at(-1)! : "";
  return Object.hasOwn(locations, base) ? locations[base] : Object.hasOwn(languages, ext) ? languages[ext] : undefined;
}

function codeTokens(nodes: RootContent[], result: Token[], parent?: string) {
  for (const node of nodes) {
    if (node.type === "text") {
      result.push({ value: node.value, token: parent });
    } else if (node.type === "element") {
      const classes = node.properties.className;
      const name = Array.isArray(classes) ? classes.find(value => typeof value === "string" && value.startsWith("hljs-")) : undefined;
      const token = typeof name === "string" ? name.slice(5) : undefined;
      codeTokens(node.children, result, token ?? parent);
    }
  }
}

const grammarLoaders: Record<string, () => Promise<{ default: LanguageFn }>> = {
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

const aliases: Record<string, string> = { js: "javascript", ts: "typescript", py: "python", sh: "bash", html: "xml", md: "markdown", yml: "yaml" };
const highlightLibrary = createLowlight();
const pending = new Map<string, Promise<void>>();

async function registerGrammar(language: string) {
  if (highlightLibrary.registered(language)) return;
  if (!Object.hasOwn(grammarLoaders, language)) return;
  const load = pending.get(language) ?? grammarLoaders[language]().then(({ default: grammar }) => {
    highlightLibrary.register(language, grammar);
  });
  pending.set(language, load);
  try {
    await load;
  } finally {
    pending.delete(language);
  }
}

export async function highlightFileCode(text: string, language?: string): Promise<Token[]> {
  const plain = [{ value: text }];
  if (!language || text.length > 128 * 1024) return plain;
  try {
    const requested = language.toLowerCase();
    const grammar = Object.hasOwn(aliases, requested) ? aliases[requested] : requested;
    await registerGrammar(grammar);
    if (!highlightLibrary.registered(grammar)) return plain;
    const tokens: Token[] = [];
    codeTokens(highlightLibrary.highlight(grammar, text).children, tokens);
    return tokens;
  } catch {
    return plain;
  }
}

function tokensByLine(tokens: Token[]) {
  const lines: Token[][] = [[]];
  for (const { value, token } of tokens) {
    for (const [index, segment] of value.split("\n").entries()) {
      if (index > 0) lines.push([]);
      if (segment) lines[lines.length - 1].push({ value: segment, token });
    }
  }
  return lines;
}

function renderTokens(tokens: Token[]) {
  return tokens.map(({ value, token }, index) => token
    ? <span key={index} data-code-token={token} className={Object.hasOwn(tokenColor, token) ? tokenColor[token] : undefined}>{value}</span>
    : value);
}

export function FileCode({ text, language, line, embedded = false }: {
  text: string; language?: string; line?: number; embedded?: boolean;
}) {
  const anchor = React.useRef<HTMLSpanElement>(null);
  const [highlighted, setHighlighted] = React.useState<{ text: string; language?: string; tokens: Token[] }>();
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
      ? <span ref={anchor} data-file-line={line} className="rounded bg-surface-hover">{renderTokens(parts)}</span>
      : renderTokens(parts)}
  </React.Fragment>) : renderTokens(tokens);
  if (embedded) return <code data-file-code={language || "text"}>{code}</code>;
  return <pre data-file-code={language || "text"}
    className={cn("m-0 p-4 font-mono text-xs leading-relaxed", language ? "overflow-x-auto" : "whitespace-pre-wrap break-words")}>
    <code>{code}</code>
  </pre>;
}
