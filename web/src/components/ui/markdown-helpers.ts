import type { Code, Root } from "mdast";
import { toString as mdastToString } from "mdast-util-to-string";
import * as React from "react";
import remarkFrontmatter from "remark-frontmatter";
import remarkGfm from "remark-gfm";
import remarkParse from "remark-parse";
import { unified } from "unified";
import { SKIP, visit } from "unist-util-visit";
import {
  type DeskNavigator,
  isIndexedKnowledgeDocPath,
  parseRepositoryFileTarget,
  type RepositoryFileTarget,
} from "@/lib/nav-graph";
import {
  extractProposalPlanDraft,
  type ProposalPlanBlockMatch,
} from "@/lib/proposal-plan-draft";
import { DEFAULT_TASK_PREFIX, isTaskKey } from "@/lib/task-prefix";

const RESERVED_NON_TASK_PREFIXES = new Set(["ADR", "MAIL"]);
const EXTERNAL_HTTP_RE = /^https?:\/\//i;
const URI_SCHEME_RE = /^[a-z][a-z0-9+.-]*:/i;
const ADR_CODE_RE = /^ADR-\d{3,4}$/i;
const DIRECT_ADR_PATH_RE =
  /^(?:(?:.+\/)?adr\/)?(ADR-\d{3,4})(?:[-_][^/]*)?\.md$/i;
const OPENSPEC_EXACT_RE = /^openspec\/specs\/[a-z0-9-]+(?:\/spec\.md)?$/i;
const OPENSPEC_HREF_RE =
  /(?:^|\/)(openspec\/specs\/[a-z0-9-]+)(?:\/spec\.md)?$/i;
const FOOTNOTE_HREF_RE = /^#user-content-fn(?:ref)?-[^\s#?]+$/i;
const MARKDOWN_DOC_EXT_RE = /\.md$/i;
const ANY_FILE_EXT_RE = /\.[a-z0-9]+$/i;
const KNOWN_ROOT_REPO_FILES_RE = /^(?:gnu)?makefile$/i;
const YAML_MAPPING_KEY_RE =
  /^(?:[\p{L}_][\p{L}\p{M}\p{N}_.-]*|"(?:[^"\\]|\\.)+"|'(?:[^']|'')+'):(?:[ \t]+(.*)|[ \t]*)$/u;
const YAML_EMPTY_VALUE_RE = /^[ \t]*(?:#.*)?$/;

const markdownFrontmatterParser = unified()
  .use(remarkParse)
  .use(remarkGfm)
  .use(remarkFrontmatter, ["yaml"]);
const markdownBodyParser = unified().use(remarkParse).use(remarkGfm);

const SKIP_ENTITY_CONTAINERS = new Set(
  "yaml code link linkReference image imageReference definition html".split(
    " ",
  ),
);
const SKIP_LINK_CONTAINERS = new Set(
  "yaml code inlineCode html definition".split(" "),
);

function nodeOffsetRange(node?: MarkdownCodeNode): [number, number] | null {
  const start = node?.position?.start?.offset;
  const end = node?.position?.end?.offset;
  return typeof start === "number" && typeof end === "number"
    ? [start, end]
    : null;
}

function caseInsensitiveLiteral(text: string): string {
  return Array.from(text, (ch) => {
    const lower = ch.toLowerCase();
    const upper = ch.toUpperCase();
    return lower === upper ? ch : `[${upper}${lower}]`;
  }).join("");
}

const WORD_CHAR_CLASS = "[\\p{L}\\p{M}\\p{N}_]";
const WORD_START = `(?<!${WORD_CHAR_CLASS})`;
const WORD_END = `(?!${WORD_CHAR_CLASS})`;

const INLINE_ENTITY_RE = new RegExp(
  [
    `${WORD_START}[Aa][Dd][Rr]-\\d{3,4}${WORD_END}`,
    `${WORD_START}${caseInsensitiveLiteral(DEFAULT_TASK_PREFIX)}-[1-9][0-9]*${WORD_END}`,
    `${WORD_START}[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*${WORD_END}`,
    `${WORD_START}[Oo][Pp][Ee][Nn][Ss][Pp][Ee][Cc]\\/[Ss][Pp][Ee][Cc][Ss]\\/[A-Za-z0-9-]+(?:\\/[Ss][Pp][Ee][Cc]\\.[Mm][Dd])?(?![\\p{L}\\p{M}\\p{N}/_-]|\\.[\\p{L}\\p{M}\\p{N}_-])`,
  ].join("|"),
  "gu",
);

export type MarkdownLinkTarget =
  | { kind: "file"; id: string }
  | { kind: "task"; code: string }
  | { kind: "doc"; docQuery: string }
  | { kind: "footnote"; href: string }
  | { kind: "external"; href: string }
  | { kind: "blocked"; href: string };

export interface MarkdownLinkClickEvent {
  preventDefault: () => void;
  stopPropagation: () => void;
}

export interface MarkdownCodeNode {
  position?: { start?: { offset?: number }; end?: { offset?: number } };
}

export interface EntityRefDescriptor {
  kind: "task" | "adr" | "spec";
  flowLink: string;
  displayLabel: string;
  target: string;
}

export interface InlineEntityMatch {
  start: number;
  end: number;
  raw: string;
  descriptor: EntityRefDescriptor;
}

export interface ExtractedMarkdownLink {
  href: string;
  label: string;
  target: MarkdownLinkTarget;
  repositoryFile?: RepositoryFileTarget;
  referenceType: "inline" | "reference";
  start?: number;
  end?: number;
}

interface ParsedMarkdownDocument {
  tree: Root;
  source: string;
  bomOffset: number;
  hasValidFrontmatter: boolean;
}

function isValidYamlFrontmatterBody(rawYaml: string): boolean {
  let hasMappingKey = false;
  let blockValueState: "none" | "empty-key" | "zero-indent-seq" = "none";

  for (const rawLine of rawYaml.split("\n")) {
    const line = rawLine.endsWith("\r") ? rawLine.slice(0, -1) : rawLine;
    if (/^[ \t]*$/.test(line) || /^[ \t]*#/.test(line)) continue;

    const keyMatch = YAML_MAPPING_KEY_RE.exec(line);
    if (keyMatch) {
      hasMappingKey = true;
      blockValueState = YAML_EMPTY_VALUE_RE.test(keyMatch[1] ?? "")
        ? "empty-key"
        : "none";
      continue;
    }
    if (hasMappingKey && /^[ \t]+\S/.test(line)) {
      if (blockValueState === "empty-key") blockValueState = "none";
      continue;
    }
    if (blockValueState !== "none" && /^-[ \t]+/.test(line)) {
      blockValueState = "zero-indent-seq";
      continue;
    }
    return false;
  }

  return hasMappingKey;
}

function parseMarkdownDocument(content: string): ParsedMarkdownDocument {
  const bomOffset = content.startsWith("\uFEFF") ? 1 : 0;
  const source = bomOffset ? content.slice(1) : content;
  const tree = markdownFrontmatterParser.parse(source) as Root;
  const first = tree.children[0];
  if (first?.type !== "yaml") {
    return { tree, source, bomOffset, hasValidFrontmatter: false };
  }
  const valid = isValidYamlFrontmatterBody(first.value);
  return {
    tree: valid ? tree : (markdownBodyParser.parse(source) as Root),
    source,
    bomOffset,
    hasValidFrontmatter: valid,
  };
}

export function isMarkdownTaskKey(raw: string): boolean {
  const trimmed = raw.trim();
  if (!trimmed || !isTaskKey(trimmed)) return false;
  const dashIdx = trimmed.indexOf("-");
  if (dashIdx <= 0) return false;
  const prefix = trimmed.slice(0, dashIdx);
  if (RESERVED_NON_TASK_PREFIXES.has(prefix.toUpperCase())) return false;
  return (
    prefix === prefix.toUpperCase() || isTaskKey(trimmed, DEFAULT_TASK_PREFIX)
  );
}

export function classifyEntityRef(raw: string): EntityRefDescriptor | null {
  if (!raw || raw !== raw.trim()) return null;
  if (ADR_CODE_RE.test(raw)) {
    const upper = raw.toUpperCase();
    return {
      kind: "adr",
      flowLink: `doc:${upper.toLowerCase()}`,
      displayLabel: upper,
      target: upper,
    };
  }
  if (OPENSPEC_EXACT_RE.test(raw)) {
    const specSlug = raw
      .replace(/^openspec\/specs\//i, "")
      .replace(/\/spec\.md$/i, "")
      .toLowerCase();
    const docQuery = `openspec/specs/${specSlug}`;
    return {
      kind: "spec",
      flowLink: `doc:${docQuery}`,
      displayLabel: raw,
      target: docQuery,
    };
  }
  if (isMarkdownTaskKey(raw)) {
    const upper = raw.toUpperCase();
    return {
      kind: "task",
      flowLink: `entity:${upper}`,
      displayLabel: upper,
      target: upper,
    };
  }
  return null;
}

export function findInlineEntityRefs(text: string): InlineEntityMatch[] {
  INLINE_ENTITY_RE.lastIndex = 0;
  if (!text || !INLINE_ENTITY_RE.test(text)) return [];
  const { tree, source, bomOffset } = parseMarkdownDocument(text);
  const matches: InlineEntityMatch[] = [];

  visit(tree, (node) => {
    if (SKIP_ENTITY_CONTAINERS.has(node.type) || node.type === "inlineCode") {
      return SKIP;
    }
    if (node.type !== "text") return undefined;
    const range = nodeOffsetRange(node);
    if (!range) return undefined;
    const [start, end] = range;
    INLINE_ENTITY_RE.lastIndex = 0;
    for (const match of source.slice(start, end).matchAll(INLINE_ENTITY_RE)) {
      const raw = match[0];
      const descriptor = classifyEntityRef(raw);
      if (!descriptor) continue;
      const absStart = bomOffset + start + (match.index ?? 0);
      matches.push({
        start: absStart,
        end: absStart + raw.length,
        raw,
        descriptor,
      });
    }
    return undefined;
  });

  return matches;
}

export function extractInlineCodeEntityRefs(
  markdown: string,
): InlineEntityMatch[] {
  if (!markdown || !markdown.includes("`")) return [];
  const { tree, bomOffset } = parseMarkdownDocument(markdown);
  const matches: InlineEntityMatch[] = [];

  visit(tree, (node) => {
    if (SKIP_ENTITY_CONTAINERS.has(node.type)) return SKIP;
    if (node.type !== "inlineCode" || node.value.includes("\n"))
      return undefined;
    const descriptor = classifyEntityRef(node.value);
    const range = nodeOffsetRange(node);
    if (descriptor && range) {
      matches.push({
        start: bomOffset + range[0],
        end: bomOffset + range[1],
        raw: node.value,
        descriptor,
      });
    }
    return undefined;
  });

  return matches;
}

function hasControlOrBackslash(value: string): boolean {
  if (value.includes("\\")) return true;
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i);
    if (code <= 0x1f || code === 0x7f) return true;
  }
  return false;
}

export function normalizeMarkdownDocPath(rawPath: string): string | null {
  if (!rawPath) return null;
  let decoded: string;
  try {
    decoded = decodeURIComponent(rawPath);
  } catch {
    return null;
  }
  if (!decoded || hasControlOrBackslash(decoded)) return null;
  const segments: string[] = [];
  for (const part of decoded.split("/")) {
    if (!part || part === ".") continue;
    if (part === "..") {
      if (segments.length > 0) segments.pop();
      continue;
    }
    segments.push(part);
  }
  return segments.length > 0 ? segments.join("/") : null;
}

export function extractDirectAdrCode(normalizedPath: string): string | null {
  if (ADR_CODE_RE.test(normalizedPath)) return normalizedPath.toUpperCase();
  const direct = DIRECT_ADR_PATH_RE.exec(normalizedPath);
  return direct?.[1] ? direct[1].toUpperCase() : null;
}

export function resolveMarkdownLink(rawHref?: string): MarkdownLinkTarget {
  const trimmed = (rawHref ?? "").trim();
  if (!trimmed) return { kind: "blocked", href: "" };

  const file = /^#vrn-file-([a-f0-9]{64})$/.exec(trimmed);
  if (file) return { kind: "file", id: file[1] };

  const bareOrHash = trimmed.startsWith("#") ? trimmed.slice(1) : trimmed;
  if (isMarkdownTaskKey(bareOrHash)) {
    return { kind: "task", code: bareOrHash.toUpperCase() };
  }

  const hashIndex = trimmed.lastIndexOf("#");
  if (hashIndex > 0) {
    const prefix = trimmed.slice(0, hashIndex);
    const fragment = trimmed.slice(hashIndex + 1);
    const allowedPrefix =
      EXTERNAL_HTTP_RE.test(prefix) ||
      (!URI_SCHEME_RE.test(prefix) && !prefix.startsWith("//"));
    if (allowedPrefix && isMarkdownTaskKey(fragment)) {
      return { kind: "task", code: fragment.toUpperCase() };
    }
  }

  if (EXTERNAL_HTTP_RE.test(trimmed))
    return { kind: "external", href: trimmed };
  if (URI_SCHEME_RE.test(trimmed) || trimmed.startsWith("//")) {
    return { kind: "blocked", href: trimmed };
  }
  if (trimmed.startsWith("#")) {
    if (FOOTNOTE_HREF_RE.test(trimmed))
      return { kind: "footnote", href: trimmed };
    const adrHash = /^#(ADR-\d{3,4})$/i.exec(trimmed);
    return adrHash?.[1]
      ? { kind: "doc", docQuery: adrHash[1].toUpperCase() }
      : { kind: "blocked", href: trimmed };
  }

  const normalizedPath = normalizeMarkdownDocPath(
    trimmed.split(/[?#]/, 1)[0] ?? "",
  );
  if (!normalizedPath) return { kind: "blocked", href: trimmed };

  const hasNonMdExt =
    ANY_FILE_EXT_RE.test(normalizedPath) &&
    !MARKDOWN_DOC_EXT_RE.test(normalizedPath);
  if (!hasNonMdExt) {
    const adrCode = extractDirectAdrCode(normalizedPath);
    if (adrCode) return { kind: "doc", docQuery: adrCode };
    const specMatch = OPENSPEC_HREF_RE.exec(normalizedPath);
    if (specMatch?.[1])
      return { kind: "doc", docQuery: specMatch[1].toLowerCase() };
    if (MARKDOWN_DOC_EXT_RE.test(normalizedPath)) {
      return { kind: "doc", docQuery: normalizedPath };
    }
  }

  return { kind: "blocked", href: trimmed };
}

export function resolveRepositoryFileLink(
  href: string | undefined,
  target: MarkdownLinkTarget,
  hasOpenFile: boolean,
): RepositoryFileTarget | undefined {
  if (!hasOpenFile) return undefined;
  const allowRepoFallback =
    target.kind === "blocked" ||
    (target.kind === "doc" &&
      !ADR_CODE_RE.test(target.docQuery) &&
      !isIndexedKnowledgeDocPath(target.docQuery));
  if (!allowRepoFallback) return undefined;
  const trimmed = (href ?? "").trim();
  const source = parseRepositoryFileTarget(trimmed);
  if (!source) return undefined;
  return /[./]/.test(source.path) ||
    trimmed.startsWith("./") ||
    KNOWN_ROOT_REPO_FILES_RE.test(source.path)
    ? source
    : undefined;
}

export function extractMarkdownLinks(
  markdown: string,
  options?: { includeRepositoryFiles?: boolean },
): ExtractedMarkdownLink[] {
  if (!markdown) return [];
  const includeRepo = options?.includeRepositoryFiles ?? false;
  const { tree, bomOffset } = parseMarkdownDocument(markdown);
  const definitions = new Map<string, string>();
  visit(tree, "definition", (node) => {
    if (!definitions.has(node.identifier)) {
      definitions.set(node.identifier, node.url);
    }
  });

  const links: ExtractedMarkdownLink[] = [];
  visit(tree, (node) => {
    if (SKIP_LINK_CONTAINERS.has(node.type)) return SKIP;
    if (node.type !== "link" && node.type !== "linkReference") return undefined;

    const href =
      node.type === "link" ? node.url : definitions.get(node.identifier);
    if (href === undefined) return SKIP;

    const target = resolveMarkdownLink(href);
    const repositoryFile = includeRepo
      ? resolveRepositoryFileLink(href, target, true)
      : undefined;
    const range = nodeOffsetRange(node);
    links.push({
      href,
      label: mdastToString(node),
      target,
      ...(repositoryFile ? { repositoryFile } : {}),
      referenceType: node.type === "link" ? "inline" : "reference",
      ...(range
        ? { start: bomOffset + range[0], end: bomOffset + range[1] }
        : {}),
    });
    return SKIP;
  });

  return links;
}

export function extractMarkdownPlainText(markdown: string): string {
  if (!markdown) return "";
  return parseMarkdownDocument(markdown)
    .tree.children.filter((c) => c.type !== "yaml" && c.type !== "definition")
    .map((c) => mdastToString(c).trim())
    .filter(Boolean)
    .join("\n");
}

export function handleMarkdownLinkClick(
  target: MarkdownLinkTarget,
  e: MarkdownLinkClickEvent,
  nav: DeskNavigator | null,
): void {
  if (target.kind === "external" || target.kind === "footnote") {
    e.stopPropagation();
    return;
  }
  e.preventDefault();
  e.stopPropagation();
  if (target.kind === "task") nav?.openTask(target.code);
  else if (target.kind === "doc")
    nav?.openKnowledge({ docQuery: target.docQuery });
}

export function stripYamlFrontmatter(content: string): string {
  const source = content.startsWith("\uFEFF") ? content.slice(1) : content;
  if (!/^---[ \t]*\r?\n/.test(source)) return content;
  const { tree, hasValidFrontmatter } = parseMarkdownDocument(content);
  const first = tree.children[0];
  const range =
    hasValidFrontmatter && first?.type === "yaml"
      ? nodeOffsetRange(first)
      : null;
  return range ? source.slice(range[1]).replace(/^(?:\r?\n)+/, "") : content;
}

export function resolveTableCellStyle(
  style?: React.CSSProperties,
  align?: string,
): React.CSSProperties | undefined {
  const normalizedAlign =
    align === "left" || align === "center" || align === "right"
      ? align
      : undefined;
  const textAlign = style?.textAlign ?? normalizedAlign;
  if (!style && !textAlign) return undefined;
  return textAlign ? { ...style, textAlign } : style;
}

export function extractReactNodeText(node: React.ReactNode): string {
  if (node == null || typeof node === "boolean") return "";
  if (typeof node === "string" || typeof node === "number") return String(node);
  if (Array.isArray(node)) return node.map(extractReactNodeText).join("");
  if (React.isValidElement<{ children?: React.ReactNode }>(node)) {
    return extractReactNodeText(node.props.children);
  }
  return "";
}

function backtickVrnPlanRange(
  node: Code,
  source: string,
): [number, number] | null {
  if (node.lang !== "vrn-plan") return null;
  const range = nodeOffsetRange(node);
  return range && source.slice(range[0], range[1]).trimStart().startsWith("```")
    ? range
    : null;
}

function isBacktickVrnPlanFenceSlice(slice: string): boolean {
  if (!slice.trimStart().startsWith("```")) return false;
  const tree = markdownBodyParser.parse(slice) as Root;
  const first = tree.children[0];
  return (
    tree.children.length === 1 &&
    first?.type === "code" &&
    backtickVrnPlanRange(first, slice) !== null
  );
}

function findTopLevelVrnPlanFences(
  raw: string,
): Array<{ start: number; end: number }> {
  const { tree, source, bomOffset } = parseMarkdownDocument(raw);
  const fences: Array<{ start: number; end: number }> = [];
  visit(tree, "code", (node, _index, parent) => {
    if (parent?.type !== "root") return;
    const range = backtickVrnPlanRange(node, source);
    if (range)
      fences.push({ start: bomOffset + range[0], end: bomOffset + range[1] });
  });
  return fences;
}

export function matchServerPlanBlock(
  blocks: ProposalPlanBlockMatch[],
  cleaned: string,
  node: MarkdownCodeNode | undefined,
  rawCode: string,
): ProposalPlanBlockMatch | null {
  const range = nodeOffsetRange(node);
  if (range) {
    const [start, end] = range;
    if (!isBacktickVrnPlanFenceSlice(cleaned.slice(start, end))) return null;
    return (
      blocks.find(
        (b) =>
          start >= b.start &&
          start <= b.end &&
          end <= b.end + 2 &&
          /^[ \t]*$/.test(cleaned.slice(b.start, start)),
      ) ?? null
    );
  }
  const normalized = rawCode.trim();
  return blocks.find((b) => b.rawPayload.trim() === normalized) ?? null;
}

export function normalizeIndentedPlanBlocks(
  raw: string,
  blocks: ProposalPlanBlockMatch[],
): { text: string; blocks: ProposalPlanBlockMatch[] } {
  if (blocks.length === 0) return { text: raw, blocks };
  const topLevelFences = findTopLevelVrnPlanFences(raw);
  let out = "";
  let cursor = 0;
  let changed = false;
  for (const b of blocks) {
    const parsedAsFence = topLevelFences.some(
      (f) =>
        f.start >= b.start &&
        f.start <= b.end &&
        /^[ \t]*$/.test(raw.slice(b.start, f.start)),
    );
    if (parsedAsFence) continue;
    const sep = b.rawPayload === "" || b.rawPayload.endsWith("\n") ? "" : "\n";
    out += `${raw.slice(cursor, b.start)}\`\`\`vrn-plan\n${b.rawPayload}${sep}\`\`\``;
    cursor = b.end;
    changed = true;
  }
  if (!changed) return { text: raw, blocks };
  const text = out + raw.slice(cursor);
  return { text, blocks: extractProposalPlanDraft(text).blocks };
}
