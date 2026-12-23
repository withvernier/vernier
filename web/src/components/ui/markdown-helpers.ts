import * as React from "react";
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
const INDENTED_PLAN_FENCE_RE = /^(?: {4,}| *\t)/;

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
  position?: {
    start?: { offset?: number };
    end?: { offset?: number };
  };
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
  const matches: InlineEntityMatch[] = [];
  for (const match of text.matchAll(INLINE_ENTITY_RE)) {
    const raw = match[0];
    const descriptor = classifyEntityRef(raw);
    if (!descriptor) continue;
    const start = match.index ?? 0;
    matches.push({ start, end: start + raw.length, raw, descriptor });
  }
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
  if (ADR_CODE_RE.test(normalizedPath)) {
    return normalizedPath.toUpperCase();
  }
  const direct = DIRECT_ADR_PATH_RE.exec(normalizedPath);
  return direct?.[1] ? direct[1].toUpperCase() : null;
}

export function resolveMarkdownLink(rawHref?: string): MarkdownLinkTarget {
  const trimmed = (rawHref ?? "").trim();
  if (!trimmed) {
    return { kind: "blocked", href: "" };
  }

  const file = /^#vrn-file-([a-f0-9]{64})$/.exec(trimmed);
  if (file) return { kind: "file", id: file[1] };

  const bareOrHashCandidate = trimmed.startsWith("#")
    ? trimmed.slice(1)
    : trimmed;
  if (isMarkdownTaskKey(bareOrHashCandidate)) {
    return { kind: "task", code: bareOrHashCandidate.toUpperCase() };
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

  if (EXTERNAL_HTTP_RE.test(trimmed)) {
    return { kind: "external", href: trimmed };
  }

  if (URI_SCHEME_RE.test(trimmed) || trimmed.startsWith("//")) {
    return { kind: "blocked", href: trimmed };
  }

  if (trimmed.startsWith("#")) {
    if (FOOTNOTE_HREF_RE.test(trimmed)) {
      return { kind: "footnote", href: trimmed };
    }
    const adrHash = /^#(ADR-\d{3,4})$/i.exec(trimmed);
    if (adrHash?.[1]) {
      return { kind: "doc", docQuery: adrHash[1].toUpperCase() };
    }
    return { kind: "blocked", href: trimmed };
  }

  const withoutFragment = trimmed.split(/[?#]/, 1)[0] ?? "";
  const normalizedPath = normalizeMarkdownDocPath(withoutFragment);
  if (!normalizedPath) {
    return { kind: "blocked", href: trimmed };
  }

  const hasNonMdExt =
    ANY_FILE_EXT_RE.test(normalizedPath) &&
    !MARKDOWN_DOC_EXT_RE.test(normalizedPath);

  if (!hasNonMdExt) {
    const adrCode = extractDirectAdrCode(normalizedPath);
    if (adrCode) {
      return { kind: "doc", docQuery: adrCode };
    }

    const specMatch = OPENSPEC_HREF_RE.exec(normalizedPath);
    if (specMatch?.[1]) {
      return { kind: "doc", docQuery: specMatch[1].toLowerCase() };
    }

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
  if (
    /[./]/.test(source.path) ||
    trimmed.startsWith("./") ||
    KNOWN_ROOT_REPO_FILES_RE.test(source.path)
  ) {
    return source;
  }
  return undefined;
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
  if (target.kind === "task") {
    nav?.openTask(target.code);
  } else if (target.kind === "doc") {
    nav?.openKnowledge({ docQuery: target.docQuery });
  }
}

export function stripYamlFrontmatter(content: string): string {
  const openMatch = /^\uFEFF?---[ \t]*\r?\n/.exec(content);
  if (!openMatch) return content;

  let cursor = openMatch[0].length;
  let hasMappingKey = false;
  let blockValueState: "none" | "empty-key" | "zero-indent-seq" = "none";

  while (cursor < content.length) {
    const nlIndex = content.indexOf("\n", cursor);
    const lineEnd = nlIndex === -1 ? content.length : nlIndex;
    const rawLine = content.slice(cursor, lineEnd);
    const line = rawLine.endsWith("\r") ? rawLine.slice(0, -1) : rawLine;
    const nextCursor = nlIndex === -1 ? content.length : nlIndex + 1;

    if (/^---[ \t]*$/.test(line)) {
      if (!hasMappingKey) return content;
      let restStart = nextCursor;
      while (restStart < content.length) {
        if (content[restStart] === "\r" && content[restStart + 1] === "\n") {
          restStart += 2;
        } else if (content[restStart] === "\n") {
          restStart += 1;
        } else {
          break;
        }
      }
      return content.slice(restStart);
    }

    if (/^[ \t]*$/.test(line) || /^[ \t]*#/.test(line)) {
      cursor = nextCursor;
      continue;
    }

    const keyMatch = YAML_MAPPING_KEY_RE.exec(line);
    if (keyMatch) {
      hasMappingKey = true;
      blockValueState = YAML_EMPTY_VALUE_RE.test(keyMatch[1] ?? "")
        ? "empty-key"
        : "none";
      cursor = nextCursor;
      continue;
    }

    if (hasMappingKey && /^[ \t]+\S/.test(line)) {
      if (blockValueState === "empty-key") {
        blockValueState = "none";
      }
      cursor = nextCursor;
      continue;
    }

    if (blockValueState !== "none" && /^-[ \t]+/.test(line)) {
      blockValueState = "zero-indent-seq";
      cursor = nextCursor;
      continue;
    }

    return content;
  }

  return content;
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

export function matchServerPlanBlock(
  blocks: ProposalPlanBlockMatch[],
  cleaned: string,
  node: MarkdownCodeNode | undefined,
  rawCode: string,
): ProposalPlanBlockMatch | null {
  const start = node?.position?.start?.offset;
  const end = node?.position?.end?.offset;
  if (typeof start === "number" && typeof end === "number") {
    const slice = cleaned.slice(start, end);
    if (!slice.trimStart().startsWith("```")) return null;
    for (const block of blocks) {
      if (
        start >= block.start &&
        start <= block.end &&
        end <= block.end + 2 &&
        /^[ \t]*$/.test(cleaned.slice(block.start, start))
      ) {
        return block;
      }
    }
    return null;
  }
  const normalized = rawCode.trim();
  return blocks.find((b) => b.rawPayload.trim() === normalized) ?? null;
}

export function normalizeIndentedPlanBlocks(
  raw: string,
  blocks: ProposalPlanBlockMatch[],
): { text: string; blocks: ProposalPlanBlockMatch[] } {
  let out = "";
  let cursor = 0;
  let changed = false;
  for (const b of blocks) {
    if (!INDENTED_PLAN_FENCE_RE.test(raw.slice(b.start, b.end))) continue;
    const sep = b.rawPayload === "" || b.rawPayload.endsWith("\n") ? "" : "\n";
    out += `${raw.slice(cursor, b.start)}\`\`\`vrn-plan\n${b.rawPayload}${sep}\`\`\``;
    cursor = b.end;
    changed = true;
  }
  if (!changed) return { text: raw, blocks };
  const text = out + raw.slice(cursor);
  return { text, blocks: extractProposalPlanDraft(text).blocks };
}
