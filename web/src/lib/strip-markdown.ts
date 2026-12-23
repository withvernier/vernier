const ASCII_PUNCT = new Set("!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~");
const INLINE_SPECIAL = new Set("\\`<[!*_~");
const UNICODE_PUNCT_RE = /[\p{P}\p{S}]/u;
const AUTOLINK_RE = /^<[A-Za-z][A-Za-z0-9+.-]{1,31}:[^\s<>]*>/;
const OPENING_FENCE_RE = /^ {0,3}(`{3,}|~{3,})(.*)$/;
const CLOSING_FENCE_RE = /^ {0,3}(`{3,}|~{3,})[ \t]*$/;
const BLOCKQUOTE_RE = /^ {0,3}>[ \t]?/;
const LIST_MARKER_RE = /^[ \t]*[-*+][ \t]+/;
const ATX_START_RE = /^ {0,3}#{1,6}(?:[ \t]+|$)/;
const ATX_END_RE = /[ \t]+#+[ \t]*$/;

interface TextToken {
  kind: "text" | "literal";
  text: string;
}

interface DelimToken {
  kind: "delim";
  char: "*" | "_" | "~";
  count: number;
  origCount: number;
  canOpen: boolean;
  canClose: boolean;
}

type InlineToken = TextToken | DelimToken;
type FenceState = { char: "`" | "~"; len: number; quoteDepth: number };
type StrippedLine = { depth: number; rest: string };

const isEscapedPunct = (text: string, pos: number): boolean =>
  text[pos] === "\\" && pos + 1 < text.length && ASCII_PUNCT.has(text[pos + 1]);

const isWsOrEmpty = (ch: string): boolean => ch.length === 0 || /\s/.test(ch);
const isPunct = (ch: string): boolean =>
  ch.length > 0 && UNICODE_PUNCT_RE.test(ch);
const normalizeLabel = (raw: string): string =>
  raw.trim().replace(/\s+/g, " ").toLowerCase();

function adjacentChar(text: string, index: number, dir: -1 | 1): string {
  if (dir === -1) {
    if (index <= 0) return "";
    const lo = text.charCodeAt(index - 1);
    if (lo >= 0xdc00 && lo <= 0xdfff && index >= 2) {
      const hi = text.charCodeAt(index - 2);
      if (hi >= 0xd800 && hi <= 0xdbff) return text.slice(index - 2, index);
    }
    return text[index - 1] ?? "";
  }
  if (index >= text.length) return "";
  const hi = text.charCodeAt(index);
  if (hi >= 0xd800 && hi <= 0xdbff && index + 1 < text.length) {
    const lo = text.charCodeAt(index + 1);
    if (lo >= 0xdc00 && lo <= 0xdfff) return text.slice(index, index + 2);
  }
  return text[index] ?? "";
}

function skipWs(text: string, start: number, allowNewlines: boolean): number {
  let pos = start;
  while (pos < text.length) {
    const ch = text[pos];
    if (ch !== " " && ch !== "\t" && (!allowNewlines || ch !== "\n")) break;
    pos += 1;
  }
  return pos;
}

function stripBlockquotePrefixes(line: string): StrippedLine {
  let rest = line;
  let depth = 0;
  for (;;) {
    const match = BLOCKQUOTE_RE.exec(rest);
    if (!match) return { depth, rest };
    depth += 1;
    rest = rest.slice(match[0].length);
  }
}

function matchOpeningFence(
  rest: string,
): { char: "`" | "~"; len: number } | null {
  const match = OPENING_FENCE_RE.exec(rest);
  if (!match) return null;
  const marker = match[1];
  const char = marker[0] as "`" | "~";
  // CommonMark §4.5: backtick code fence info strings cannot contain backticks.
  if (char === "`" && (match[2] ?? "").includes("`")) return null;
  return { char, len: marker.length };
}

function isClosingFence(rest: string, fence: FenceState): boolean {
  const match = CLOSING_FENCE_RE.exec(rest);
  return (
    match !== null && match[1][0] === fence.char && match[1].length >= fence.len
  );
}

function scanLinkDest(
  text: string,
  start: number,
  allowEmpty: boolean,
): number {
  let pos = start;
  if (pos >= text.length) return allowEmpty ? pos : -1;
  if (text[pos] === "<") {
    for (pos += 1; pos < text.length; pos += 1) {
      if (isEscapedPunct(text, pos)) {
        pos += 1;
      } else if (text[pos] === "\n" || text[pos] === "<") {
        return -1;
      } else if (text[pos] === ">") {
        return pos + 1;
      }
    }
    return -1;
  }

  let parenDepth = 0;
  while (pos < text.length) {
    const ch = text[pos];
    const code = ch.charCodeAt(0);
    if (isEscapedPunct(text, pos)) {
      pos += 2;
      continue;
    }
    if (code <= 0x20 || code === 0x7f) break;
    if (ch === "(") {
      parenDepth += 1;
    } else if (ch === ")") {
      if (parenDepth === 0) break;
      parenDepth -= 1;
    }
    pos += 1;
  }
  return parenDepth === 0 && (allowEmpty || pos > start) ? pos : -1;
}

function scanLinkTitle(text: string, start: number, allowNl: boolean): number {
  const open = text[start];
  if (open !== '"' && open !== "'" && open !== "(") return -1;
  const close = open === "(" ? ")" : open;
  for (let pos = start + 1; pos < text.length; pos += 1) {
    if (isEscapedPunct(text, pos)) {
      pos += 1;
    } else if (
      (!allowNl && text[pos] === "\n") ||
      (open === "(" && text[pos] === "(")
    ) {
      return -1;
    } else if (text[pos] === close) {
      return pos + 1;
    }
  }
  return -1;
}

function scanSimpleBracket(
  text: string,
  openIdx: number,
): { end: number; raw: string } | null {
  if (text[openIdx] !== "[") return null;
  for (let pos = openIdx + 1; pos < text.length; pos += 1) {
    if (isEscapedPunct(text, pos)) {
      pos += 1;
    } else if (text[pos] === "[") {
      return null;
    } else if (text[pos] === "]") {
      return { end: pos + 1, raw: text.slice(openIdx + 1, pos) };
    }
  }
  return null;
}

function tryParseLinkRefDef(
  entries: readonly StrippedLine[],
  startIdx: number,
): { label: string; endIdx: number } | null {
  const first = entries[startIdx];
  const leading = /^ {0,3}/.exec(first.rest)?.[0].length ?? 0;
  const bracket = scanSimpleBracket(first.rest, leading);
  if (!bracket || first.rest[bracket.end] !== ":") return null;
  const label = normalizeLabel(bracket.raw);
  if (!label) return null;

  let lineIdx = startIdx;
  let line = first.rest;
  let pos = skipWs(line, bracket.end + 1, false);
  if (pos >= line.length) {
    const next = entries[lineIdx + 1];
    if (!next || next.depth !== first.depth || !next.rest.trim()) return null;
    lineIdx += 1;
    line = next.rest;
    pos = skipWs(line, 0, false);
  }

  const destEnd = scanLinkDest(line, pos, false);
  if (destEnd === -1) return null;
  const afterDest = skipWs(line, destEnd, false);
  if (afterDest < line.length) {
    if (afterDest === destEnd) return null;
    const titleEnd = scanLinkTitle(line, afterDest, false);
    if (titleEnd === -1 || skipWs(line, titleEnd, false) < line.length) {
      return null;
    }
    return { label, endIdx: lineIdx };
  }

  const nextLine = entries[lineIdx + 1];
  if (nextLine && nextLine.depth === first.depth) {
    const tStart = skipWs(nextLine.rest, 0, false);
    const tEnd = scanLinkTitle(nextLine.rest, tStart, false);
    if (
      tEnd !== -1 &&
      skipWs(nextLine.rest, tEnd, false) === nextLine.rest.length
    ) {
      return { label, endIdx: lineIdx + 1 };
    }
  }
  return { label, endIdx: lineIdx };
}

function stripBlockMarkers(rest: string): {
  text: string;
  startsNewBlock: boolean;
} {
  let current = rest;
  let startsNewBlock = false;
  for (;;) {
    const quoteMatch = BLOCKQUOTE_RE.exec(current);
    if (quoteMatch) {
      current = current.slice(quoteMatch[0].length);
      continue;
    }
    const listMatch = LIST_MARKER_RE.exec(current);
    if (listMatch) {
      current = current.slice(listMatch[0].length);
      startsNewBlock = true;
      continue;
    }
    break;
  }
  const headingMatch = ATX_START_RE.exec(current);
  if (headingMatch) {
    current = current.slice(headingMatch[0].length).replace(ATX_END_RE, "");
    startsNewBlock = true;
  }
  return { text: current, startsNewBlock };
}

function extractBlocksAndDefs(raw: string): {
  segments: string[];
  linkDefs: Set<string>;
} {
  const entries = raw
    .replace(/\r\n?/g, "\n")
    .split("\n")
    .map(stripBlockquotePrefixes);
  const linkDefs = new Set<string>();
  const segments: string[] = [];
  let paragraph: string[] = [];
  let fence: FenceState | null = null;

  const flush = () => {
    if (paragraph.length > 0) {
      segments.push(paragraph.join("\n"));
      paragraph = [];
    }
  };

  for (let i = 0; i < entries.length; i += 1) {
    const { depth, rest } = entries[i];
    if (fence !== null) {
      if (depth < fence.quoteDepth) {
        fence = null;
      } else {
        if (isClosingFence(rest, fence)) fence = null;
        continue;
      }
    }

    const opened = matchOpeningFence(rest);
    if (opened) {
      flush();
      fence = { ...opened, quoteDepth: depth };
      continue;
    }
    if (rest.trim().length === 0) {
      flush();
      continue;
    }
    if (paragraph.length === 0) {
      const def = tryParseLinkRefDef(entries, i);
      if (def) {
        linkDefs.add(def.label);
        i = def.endIdx;
        continue;
      }
    }

    const { text, startsNewBlock } = stripBlockMarkers(rest);
    if (startsNewBlock) {
      flush();
      if (text.trim().length > 0) segments.push(text);
    } else {
      paragraph.push(text);
    }
  }

  flush();
  return { segments, linkDefs };
}

function scanCodeSpan(
  text: string,
  start: number,
): { end: number; content: string } | null {
  let openEnd = start;
  while (openEnd < text.length && text[openEnd] === "`") openEnd += 1;
  const tickCount = openEnd - start;

  for (let pos = openEnd; pos < text.length; ) {
    if (text[pos] !== "`") {
      pos += 1;
      continue;
    }
    let closeEnd = pos;
    while (closeEnd < text.length && text[closeEnd] === "`") closeEnd += 1;
    if (closeEnd - pos === tickCount) {
      let content = text.slice(openEnd, pos).replace(/\n/g, " ");
      if (
        content.length >= 2 &&
        content.startsWith(" ") &&
        content.endsWith(" ") &&
        /[^ ]/.test(content)
      ) {
        content = content.slice(1, -1);
      }
      return { end: closeEnd, content };
    }
    pos = closeEnd;
  }
  return null;
}

function findClosingBracket(text: string, openIdx: number): number {
  let depth = 0;
  for (let pos = openIdx + 1; pos < text.length; pos += 1) {
    if (isEscapedPunct(text, pos)) {
      pos += 1;
    } else if (text[pos] === "`") {
      const span = scanCodeSpan(text, pos);
      if (span) {
        pos = span.end - 1;
      } else {
        while (pos + 1 < text.length && text[pos + 1] === "`") pos += 1;
      }
    } else if (text[pos] === "[") {
      depth += 1;
    } else if (text[pos] === "]") {
      if (depth === 0) return pos;
      depth -= 1;
    }
  }
  return -1;
}

function scanInlineLinkTarget(text: string, openParenIdx: number): number {
  if (text[openParenIdx] !== "(") return -1;
  const pos = skipWs(text, openParenIdx + 1, true);
  if (pos >= text.length) return -1;
  if (text[pos] === ")") return pos + 1;

  const destEnd = scanLinkDest(text, pos, true);
  if (destEnd === -1) return -1;
  const afterWs = skipWs(text, destEnd, true);
  if (text[afterWs] === ")") return afterWs + 1;
  if (afterWs > destEnd) {
    const titleEnd = scanLinkTitle(text, afterWs, true);
    if (titleEnd !== -1) {
      const afterTitle = skipWs(text, titleEnd, true);
      if (text[afterTitle] === ")") return afterTitle + 1;
    }
  }
  return -1;
}

function tryScanLinkOrImage(
  text: string,
  start: number,
  linkDefs: ReadonlySet<string>,
): { end: number; label: string } | null {
  const openBracket =
    text[start] === "!" && text[start + 1] === "[" ? start + 1 : start;
  if (text[openBracket] !== "[") return null;
  const closeBracket = findClosingBracket(text, openBracket);
  if (closeBracket === -1) return null;

  const label = text.slice(openBracket + 1, closeBracket);
  const afterClose = closeBracket + 1;

  if (text[afterClose] === "(") {
    const inlineEnd = scanInlineLinkTarget(text, afterClose);
    if (inlineEnd !== -1) return { end: inlineEnd, label };
  }
  if (text[afterClose] === "[") {
    const ref = scanSimpleBracket(text, afterClose);
    if (ref) {
      const key = normalizeLabel(ref.raw.length > 0 ? ref.raw : label);
      return key && linkDefs.has(key) ? { end: ref.end, label } : null;
    }
  }
  const shortcutKey = normalizeLabel(label);
  return shortcutKey && linkDefs.has(shortcutKey)
    ? { end: afterClose, label }
    : null;
}

function buildDelimToken(
  text: string,
  start: number,
  end: number,
  char: "*" | "_" | "~",
): DelimToken {
  const count = end - start;
  const before = adjacentChar(text, start, -1);
  const after = adjacentChar(text, end, 1);
  const beforeWs = isWsOrEmpty(before);
  const afterWs = isWsOrEmpty(after);
  const beforePunct = isPunct(before);
  const afterPunct = isPunct(after);
  const leftFlanking = !afterWs && (!afterPunct || beforeWs || beforePunct);
  const rightFlanking = !beforeWs && (!beforePunct || afterWs || afterPunct);
  const canOpen =
    char === "_"
      ? leftFlanking && (!rightFlanking || beforePunct)
      : leftFlanking;
  const canClose =
    char === "_"
      ? rightFlanking && (!leftFlanking || afterPunct)
      : rightFlanking;
  return { kind: "delim", char, count, origCount: count, canOpen, canClose };
}

function tokenizeInline(
  text: string,
  linkDefs: ReadonlySet<string>,
): InlineToken[] {
  const tokens: InlineToken[] = [];
  for (let pos = 0; pos < text.length; ) {
    const ch = text[pos];
    if (isEscapedPunct(text, pos)) {
      tokens.push({ kind: "literal", text: text[pos + 1] });
      pos += 2;
      continue;
    }
    if (ch === "`") {
      const span = scanCodeSpan(text, pos);
      if (span) {
        tokens.push({ kind: "literal", text: span.content });
        pos = span.end;
      } else {
        let runEnd = pos;
        while (runEnd < text.length && text[runEnd] === "`") runEnd += 1;
        tokens.push({ kind: "text", text: text.slice(pos, runEnd) });
        pos = runEnd;
      }
      continue;
    }
    if (ch === "<") {
      const auto = AUTOLINK_RE.exec(text.slice(pos));
      if (auto) {
        tokens.push({ kind: "literal", text: auto[0].slice(1, -1) });
        pos += auto[0].length;
        continue;
      }
    }
    if (ch === "[" || (ch === "!" && text[pos + 1] === "[")) {
      const link = tryScanLinkOrImage(text, pos, linkDefs);
      if (link) {
        tokens.push({
          kind: "literal",
          text: stripInlineMarkdown(link.label, linkDefs),
        });
        pos = link.end;
        continue;
      }
      const step = ch === "!" ? 2 : 1;
      tokens.push({ kind: "text", text: text.slice(pos, pos + step) });
      pos += step;
      continue;
    }
    if (ch === "*" || ch === "_" || ch === "~") {
      let runEnd = pos;
      while (runEnd < text.length && text[runEnd] === ch) runEnd += 1;
      tokens.push(
        ch === "~" && runEnd - pos !== 2
          ? { kind: "text", text: text.slice(pos, runEnd) }
          : buildDelimToken(text, pos, runEnd, ch),
      );
      pos = runEnd;
      continue;
    }
    let plainEnd = pos + 1;
    while (plainEnd < text.length && !INLINE_SPECIAL.has(text[plainEnd])) {
      plainEnd += 1;
    }
    tokens.push({ kind: "text", text: text.slice(pos, plainEnd) });
    pos = plainEnd;
  }
  return tokens;
}

function findMatchingOpener(
  tokens: readonly InlineToken[],
  openers: readonly number[],
  closer: DelimToken,
): number {
  for (let i = openers.length - 1; i >= 0; i -= 1) {
    const opener = tokens[openers[i]];
    if (opener.kind !== "delim" || opener.char !== closer.char) continue;
    if (closer.char === "~" && opener.count !== closer.count) continue;
    if (
      closer.char !== "~" &&
      (opener.canClose || closer.canOpen) &&
      closer.origCount % 3 !== 0 &&
      (opener.origCount + closer.origCount) % 3 === 0
    ) {
      continue;
    }
    return i;
  }
  return -1;
}

function resolveDelimiters(tokens: InlineToken[]): void {
  const openers: number[] = [];
  for (let closerIdx = 0; closerIdx < tokens.length; closerIdx += 1) {
    const closer = tokens[closerIdx];
    if (closer.kind !== "delim") continue;
    while (closer.canClose && closer.count > 0) {
      const stackPos = findMatchingOpener(tokens, openers, closer);
      if (stackPos === -1) break;
      const opener = tokens[openers[stackPos]];
      if (opener.kind !== "delim") break;
      const use =
        closer.char === "~"
          ? 2
          : opener.count >= 2 && closer.count >= 2
            ? 2
            : 1;
      opener.count -= use;
      closer.count -= use;
      openers.splice(stackPos + 1);
      if (opener.count === 0) openers.splice(stackPos, 1);
    }
    if (closer.canOpen && closer.count > 0) openers.push(closerIdx);
  }
}

function stripInlineMarkdown(
  text: string,
  linkDefs: ReadonlySet<string>,
): string {
  if (!text) return "";
  const tokens = tokenizeInline(text, linkDefs);
  resolveDelimiters(tokens);
  let out = "";
  for (const token of tokens) {
    if (token.kind === "delim") {
      if (token.count > 0) out += token.char.repeat(token.count);
    } else {
      out += token.text;
    }
  }
  return out;
}

/**
 * Strip inline/block Markdown syntax for plain-text previews (claims, connection rail cards, graph nodes).
 */
export function stripMarkdownInline(raw: string): string {
  if (!raw) return "";
  const { segments, linkDefs } = extractBlocksAndDefs(raw);
  const rendered: string[] = [];
  for (const segment of segments) {
    const clean = stripInlineMarkdown(segment, linkDefs)
      .replace(/\s+/g, " ")
      .trim();
    if (clean) rendered.push(clean);
  }
  return rendered.join(" ").replace(/\s+/g, " ").trim();
}
