import type { Nodes, Root, Table } from "mdast";
import remarkGfm from "remark-gfm";
import remarkParse from "remark-parse";
import { unified } from "unified";

const markdownParser = unified().use(remarkParse).use(remarkGfm);
const YAML_MAPPING_KEY_RE =
  /^(?:[\p{L}_][\p{L}\p{N}_.-]*|"(?:[^"\\]|\\.)+"|'(?:[^']|'')+'):(?:[ \t]*(.*))$/u;

function collectInlineText(node: Nodes): string {
  switch (node.type) {
    case "text":
    case "inlineCode":
    case "html":
      return node.value;
    case "break":
      return " ";
    case "image":
    case "imageReference":
      return node.alt ?? "";
    case "footnoteReference":
      return "";
    case "emphasis":
    case "strong":
    case "delete":
    case "link":
    case "linkReference":
    case "paragraph":
    case "heading":
    case "tableCell":
      return node.children.map(collectInlineText).join("");
    default:
      return "";
  }
}

function pushNormalizedSegment(segments: string[], text: string): void {
  const clean = text.replace(/\s+/g, " ").trim();
  if (clean) segments.push(clean);
}

function collectTableSegments(table: Table, segments: string[]): void {
  const headerRow = table.children[0];
  if (!headerRow) return;
  const columnCount = headerRow.children.length;
  for (const row of table.children) {
    for (const cell of row.children.slice(0, columnCount)) {
      pushNormalizedSegment(segments, collectInlineText(cell));
    }
  }
}

function collectBlockSegments(node: Nodes, segments: string[]): void {
  switch (node.type) {
    case "root":
    case "blockquote":
    case "list":
    case "listItem":
    case "footnoteDefinition":
      for (const child of node.children) {
        collectBlockSegments(child, segments);
      }
      return;
    case "paragraph":
    case "heading":
      pushNormalizedSegment(segments, collectInlineText(node));
      return;
    case "table":
      collectTableSegments(node, segments);
      return;
    case "html":
      pushNormalizedSegment(segments, node.value);
      return;
    case "code":
    case "definition":
    case "thematicBreak":
    case "yaml":
      return;
    default:
      if ("children" in node && Array.isArray(node.children)) {
        for (const child of node.children as Nodes[]) {
          collectBlockSegments(child, segments);
        }
      }
  }
}

function hasControlChar(value: string): boolean {
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i);
    if (code <= 0x1f || code === 0x7f) return true;
  }
  return false;
}

function formatInlineLinkDestination(
  url: string,
  title: string | null | undefined,
): string {
  const needsAngles = !url || /[\s<>()\\]/.test(url) || hasControlChar(url);
  const dest = needsAngles
    ? `<${url.replace(/[\\<>]/g, "\\$&").replace(/\r?\n/g, "%0A")}>`
    : url;
  if (!title) return `(${dest})`;
  const safeTitle = title
    .replace(/\\/g, "\\\\")
    .replace(/"/g, '\\"')
    .replace(/\r?\n/g, " ");
  return `(${dest} "${safeTitle}")`;
}

function findReferenceLabelClose(
  source: string,
  referenceType: "shortcut" | "collapsed" | "full",
  end: number,
): number {
  if (referenceType === "shortcut") return end - 1;
  if (referenceType === "collapsed") return end - 3;
  // CommonMark link labels cannot contain unescaped brackets, so scan back from ']'.
  for (let i = end - 2; i >= 0; i -= 1) {
    if (source[i] !== "[") continue;
    let backslashes = 0;
    for (let j = i - 1; j >= 0 && source[j] === "\\"; j -= 1) backslashes += 1;
    if (backslashes % 2 === 0) return i - 1;
  }
  return -1;
}

function quoteFootnoteScopePrefix(
  body: string,
  usedIds: ReadonlySet<string>,
): string {
  let hash = 0x811c9dc5;
  for (let i = 0; i < body.length; i += 1) {
    hash = Math.imul(hash ^ body.charCodeAt(i), 0x01000193) >>> 0;
  }
  let prefix = `q-${hash.toString(16)}-`;
  while (Array.from(usedIds).some((id) => id.startsWith(prefix))) {
    prefix += "x";
  }
  return prefix;
}

function walkMdast(
  node: Nodes,
  visit: (current: Nodes) => boolean | undefined,
): void {
  if (visit(node) === false) return;
  if ("children" in node && Array.isArray(node.children)) {
    for (const child of node.children as Nodes[]) walkMdast(child, visit);
  }
}

/** Strips a leading YAML frontmatter block (with optional UTF-8 BOM) when present. */
export function stripLeadingYamlFrontmatter(content: string): string {
  const source = content.startsWith("\uFEFF") ? content.slice(1) : content;
  const openMatch = /^---[ \t]*\n/.exec(source);
  if (!openMatch) return content;

  let cursor = openMatch[0].length;
  let hasMappingKey = false;
  let expectingBlockValue = false;
  while (cursor < source.length) {
    const nlIndex = source.indexOf("\n", cursor);
    const line = source.slice(cursor, nlIndex === -1 ? source.length : nlIndex);
    const nextCursor = nlIndex === -1 ? source.length : nlIndex + 1;

    if (/^---[ \t]*$/.test(line)) {
      if (!hasMappingKey) return content;
      let restStart = nextCursor;
      while (restStart < source.length && source[restStart] === "\n") {
        restStart += 1;
      }
      return source.slice(restStart);
    }
    if (/^[ \t]*$/.test(line) || /^[ \t]*#/.test(line)) {
      cursor = nextCursor;
      continue;
    }
    const keyMatch = YAML_MAPPING_KEY_RE.exec(line);
    if (keyMatch) {
      const valuePart = (keyMatch[1] ?? "").trim();
      hasMappingKey = true;
      expectingBlockValue =
        !valuePart ||
        valuePart.startsWith("#") ||
        valuePart === "|" ||
        valuePart === ">";
      cursor = nextCursor;
      continue;
    }
    if (
      hasMappingKey &&
      (/^[ \t]+\S/.test(line) || (expectingBlockValue && /^-[ \t]+/.test(line)))
    ) {
      cursor = nextCursor;
      continue;
    }
    return content;
  }
  return content;
}

/**
 * Inlines resolved reference links/images, drops their definitions, and scopes
 * footnote labels so quoted Markdown cannot collide with references in a reply.
 */
export function isolateMarkdownReferences(body: string): string {
  const tree = markdownParser.parse(body) as Root;
  const defs = new Map<string, { url: string; title: string | null }>();
  const footnoteIds = new Set<string>();
  let hasReferenceSyntax = false;

  walkMdast(tree, (node) => {
    if (node.type === "definition") {
      hasReferenceSyntax = true;
      if (!defs.has(node.identifier)) {
        defs.set(node.identifier, { url: node.url, title: node.title ?? null });
      }
      return false;
    }
    if (node.type === "linkReference" || node.type === "imageReference") {
      hasReferenceSyntax = true;
    } else if (
      node.type === "footnoteReference" ||
      node.type === "footnoteDefinition"
    ) {
      hasReferenceSyntax = true;
      footnoteIds.add(node.identifier);
    }
    return undefined;
  });
  if (!hasReferenceSyntax) return body;

  const fnPrefix =
    footnoteIds.size > 0 ? quoteFootnoteScopePrefix(body, footnoteIds) : "";
  const edits: Array<{ start: number; end: number; text: string }> = [];

  walkMdast(tree, (node) => {
    const start = node.position?.start?.offset;
    const end = node.position?.end?.offset;
    if (typeof start !== "number" || typeof end !== "number") return undefined;
    if (node.type === "definition") {
      edits.push({ start, end, text: "" });
      return false;
    }
    if (node.type === "linkReference" || node.type === "imageReference") {
      const def = defs.get(node.identifier);
      const labelClose = def
        ? findReferenceLabelClose(body, node.referenceType, end)
        : -1;
      if (def && labelClose >= start) {
        edits.push({
          start: labelClose + 1,
          end,
          text: formatInlineLinkDestination(def.url, def.title),
        });
      }
    } else if (node.type === "footnoteReference") {
      edits.push({ start, end, text: `[^${fnPrefix}${node.identifier}]` });
      return false;
    } else if (node.type === "footnoteDefinition") {
      const closeBracket = body.indexOf("]:", start);
      if (closeBracket !== -1 && closeBracket < end) {
        edits.push({
          start,
          end: closeBracket + 1,
          text: `[^${fnPrefix}${node.identifier}]`,
        });
      }
    }
    return undefined;
  });
  if (edits.length === 0) return body;

  edits.sort((a, b) => b.start - a.start || b.end - a.end);
  let rewritten = body;
  for (const edit of edits) {
    rewritten =
      rewritten.slice(0, edit.start) + edit.text + rewritten.slice(edit.end);
  }
  return rewritten;
}

/**
 * Strip inline and block Markdown syntax into normalized single-line plain text
 * for previews (claims, connection rail cards, and graph nodes) using the same
 * CommonMark + GFM parser as MarkdownProse.
 */
export function stripMarkdownInline(raw: string): string {
  if (!raw) return "";
  const tree = markdownParser.parse(raw) as Root;
  const segments: string[] = [];
  collectBlockSegments(tree, segments);
  return segments.join(" ").replace(/\s+/g, " ").trim();
}
