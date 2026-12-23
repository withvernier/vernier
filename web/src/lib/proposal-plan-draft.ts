import type { ParsedPlanRow } from "./plan-rows";

/**
 * Top-level backtick fence regex reference matching Go's `planDraftFence` in
 * `internal/desk/transaction/work.go`. Scanning uses `scanTopLevelPlanFences`
 * for LF/CRLF-only line boundaries (Go RE2 parity) and outer fence skipping.
 */
export const PLAN_DRAFT_FENCE_SOURCE =
  "^[ \\t]*```vrn-plan[ \\t]*\\r?\\n([\\s\\S]*?)^[ \\t]*```[ \\t]*\\r?$";

export const EMPTY_PLAN_DRAFT_ERROR = "Блок vrn-plan пуст";
export const INVALID_PLAN_DRAFT_ERROR =
  "Некорректный JSON черновика плана в блоке vrn-plan";

const GO_SPACE_START_RE =
  /^[\t\n\v\f\r \u0085\u00A0\u1680\u2000-\u200A\u2028\u2029\u202F\u205F\u3000]+/;
const GO_SPACE_END_RE =
  /[\t\n\v\f\r \u0085\u00A0\u1680\u2000-\u200A\u2028\u2029\u202F\u205F\u3000]+$/;
const VRN_PLAN_OPEN_RE = /^[ \t]*```vrn-plan[ \t]*$/;
const VRN_PLAN_CLOSE_RE = /^[ \t]*```[ \t]*$/;
const OUTER_FENCE_OPEN_RE = /^ {0,3}(?:(`{3,})([^`]*)|(~{3,})(.*))$/;
const OUTER_BACKTICK_CLOSE_RE = /^ {0,3}(`{3,})[ \t]*$/;
const OUTER_TILDE_CLOSE_RE = /^ {0,3}(~{3,})[ \t]*$/;

const JSON_NUMBER_RE = /-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?/y;
const INT64_TOKEN_RE = /^-?(?:0|[1-9][0-9]*)$/;
const INT64_MIN = -9223372036854775808n;
const INT64_MAX = 9223372036854775807n;
const MIN_SAFE_BIGINT = BigInt(Number.MIN_SAFE_INTEGER);
const MAX_SAFE_BIGINT = BigInt(Number.MAX_SAFE_INTEGER);
const MAX_JSON_DEPTH = 64;

export interface LetterDraftProvenance {
  channel?: string | null;
  sender_kind?: string | null;
  integrity?: string | null;
  confidentiality?: string | null;
}

export type ProposalPlanPayloadResult =
  | { ok: true; rows: ParsedPlanRow[]; rawPayload: string }
  | { ok: false; error: string; rawPayload: string };

export interface ProposalPlanBlockMatch {
  /** 0-based order among top-level ```vrn-plan fences in the body */
  index: number;
  start: number;
  end: number;
  fullMatch: string;
  rawPayload: string;
  parsed: ProposalPlanPayloadResult;
}

export interface ProposalPlanDraftExtraction {
  found: boolean;
  blocks: ProposalPlanBlockMatch[];
  /** Exact block evaluated by Go's `extractProposalPlanDraft` (`blocks[0]`) */
  serverBlock: ProposalPlanBlockMatch | null;
  rows: ParsedPlanRow[] | null;
  error: string | null;
}

export interface TakePlanDraftContext {
  isPendingTake: boolean;
  group?: boolean;
  approvePlan?: boolean;
  private?: boolean;
  imported?: boolean;
  quarantined?: boolean;
  provenance?: LetterDraftProvenance | null;
}

export type PlanDraftApprovalReason =
  | "plan_review"
  | "will_auto_approve"
  | "not_pending_take"
  | "group"
  | "approve_plan_disabled"
  | "private"
  | "quarantined"
  | "untrusted_provenance";

export interface PlanDraftApprovalDecision {
  willAutoApprove: boolean;
  reason: PlanDraftApprovalReason;
}

export type JsonAstValue =
  | { kind: "null" }
  | { kind: "boolean"; value: boolean }
  | { kind: "number"; raw: string }
  | { kind: "string"; value: string }
  | { kind: "array"; items: JsonAstValue[] }
  | { kind: "object"; entries: Array<{ key: string; value: JsonAstValue }> };

export interface CriteriaDecodeOptions {
  requireTextField?: boolean;
  allowImpact?: boolean;
  rejectUnknownKeys?: boolean;
}

/** Exact mirror of Go's `strings.TrimSpace` (trims U+0085, preserves U+FEFF BOM). */
export function trimGoSpace(s: string): string {
  return s.replace(GO_SPACE_START_RE, "").replace(GO_SPACE_END_RE, "");
}

function skipJsonSpace(src: string, pos: number): number {
  let i = pos;
  while (i < src.length) {
    const c = src.charCodeAt(i);
    if (c !== 0x20 && c !== 0x09 && c !== 0x0a && c !== 0x0d) break;
    i++;
  }
  return i;
}

function readJsonString(src: string, start: number): { value: string; next: number } | null {
  for (let i = start + 1; i < src.length; i++) {
    const ch = src.charCodeAt(i);
    if (ch === 0x22) {
      try {
        return { value: JSON.parse(src.slice(start, i + 1)) as string, next: i + 1 };
      } catch {
        return null;
      }
    }
    if (ch === 0x5c) {
      i++;
      continue;
    }
    if (ch < 0x20) return null;
  }
  return null;
}

function parseJsonArray(
  src: string,
  start: number,
  depth: number,
): { value: JsonAstValue; next: number } | null {
  let pos = skipJsonSpace(src, start + 1);
  const items: JsonAstValue[] = [];
  if (src.charCodeAt(pos) === 0x5d) return { value: { kind: "array", items }, next: pos + 1 };
  while (pos < src.length) {
    const elem = parseJsonValue(src, pos, depth + 1);
    if (!elem) return null;
    items.push(elem.value);
    pos = skipJsonSpace(src, elem.next);
    const ch = src.charCodeAt(pos);
    if (ch === 0x5d) return { value: { kind: "array", items }, next: pos + 1 };
    if (ch !== 0x2c) return null;
    pos = skipJsonSpace(src, pos + 1);
  }
  return null;
}

function parseJsonObject(
  src: string,
  start: number,
  depth: number,
): { value: JsonAstValue; next: number } | null {
  let pos = skipJsonSpace(src, start + 1);
  const entries: Array<{ key: string; value: JsonAstValue }> = [];
  if (src.charCodeAt(pos) === 0x7d) return { value: { kind: "object", entries }, next: pos + 1 };
  while (pos < src.length) {
    if (src.charCodeAt(pos) !== 0x22) return null;
    const key = readJsonString(src, pos);
    if (!key) return null;
    pos = skipJsonSpace(src, key.next);
    if (src.charCodeAt(pos) !== 0x3a) return null;
    const val = parseJsonValue(src, skipJsonSpace(src, pos + 1), depth + 1);
    if (!val) return null;
    entries.push({ key: key.value, value: val.value });
    pos = skipJsonSpace(src, val.next);
    const ch = src.charCodeAt(pos);
    if (ch === 0x7d) return { value: { kind: "object", entries }, next: pos + 1 };
    if (ch !== 0x2c) return null;
    pos = skipJsonSpace(src, pos + 1);
  }
  return null;
}

function parseJsonValue(
  src: string,
  start: number,
  depth: number,
): { value: JsonAstValue; next: number } | null {
  if (depth > MAX_JSON_DEPTH || start >= src.length) return null;
  const ch = src.charCodeAt(start);
  if (ch === 0x7b) return parseJsonObject(src, start, depth);
  if (ch === 0x5b) return parseJsonArray(src, start, depth);
  if (ch === 0x22) {
    const str = readJsonString(src, start);
    return str ? { value: { kind: "string", value: str.value }, next: str.next } : null;
  }
  if (src.startsWith("true", start)) return { value: { kind: "boolean", value: true }, next: start + 4 };
  if (src.startsWith("false", start)) return { value: { kind: "boolean", value: false }, next: start + 5 };
  if (src.startsWith("null", start)) return { value: { kind: "null" }, next: start + 4 };
  JSON_NUMBER_RE.lastIndex = start;
  const num = JSON_NUMBER_RE.exec(src);
  return num ? { value: { kind: "number", raw: num[0] }, next: start + num[0].length } : null;
}

/** Parses RFC 8259 JSON preserving raw numeric tokens and duplicate keys in source order. */
export function parseJsonAst(src: string): JsonAstValue | null {
  const parsed = parseJsonValue(src, skipJsonSpace(src, 0), 0);
  return parsed && skipJsonSpace(src, parsed.next) === src.length ? parsed.value : null;
}

function parseInt64Token(raw: string): { ok: true; value: number | string } | { ok: false } {
  if (!INT64_TOKEN_RE.test(raw)) return { ok: false };
  const big = BigInt(raw);
  if (big < INT64_MIN || big > INT64_MAX) return { ok: false };
  const value = big >= MIN_SAFE_BIGINT && big <= MAX_SAFE_BIGINT ? Number(big) : big.toString();
  return { ok: true, value };
}

function decodeJsonStringSlice(
  v: JsonAstValue,
): { ok: true; value: string[] | undefined } | { ok: false } {
  if (v.kind === "null") return { ok: true, value: undefined };
  if (v.kind !== "array") return { ok: false };
  const out: string[] = [];
  for (const elem of v.items) {
    if (elem.kind === "null") out.push("");
    else if (elem.kind === "string") out.push(elem.value);
    else return { ok: false };
  }
  return { ok: true, value: out };
}

function decodeJsonInputRefs(
  v: JsonAstValue,
  rejectUnknownKeys: boolean,
): { ok: true; value: { task: string; part: string }[] | undefined } | { ok: false } {
  if (v.kind === "null") return { ok: true, value: undefined };
  if (v.kind !== "array") return { ok: false };
  const out: { task: string; part: string }[] = [];
  for (const elem of v.items) {
    if (elem.kind === "null") {
      out.push({ task: "", part: "" });
      continue;
    }
    if (elem.kind !== "object") return { ok: false };
    let task = "";
    let part = "";
    for (const { key, value } of elem.entries) {
      const lower = key.toLowerCase();
      if (lower === "task" || lower === "part") {
        if (value.kind === "null") continue;
        if (value.kind !== "string") return { ok: false };
        if (lower === "task") task = value.value;
        else part = value.value;
      } else if (rejectUnknownKeys) {
        return { ok: false };
      }
    }
    out.push({ task, part });
  }
  return { ok: true, value: out };
}

interface CriteriaAccumulator {
  text: string;
  hasText: boolean;
  source?: number | string;
  paths?: string[];
  depends?: string[];
  inputs?: { task: string; part: string }[];
  requiredChecks?: string[];
  impact?: boolean;
}

function applyCriteriaEntry(
  acc: CriteriaAccumulator,
  key: string,
  value: JsonAstValue,
  allowImpact: boolean,
  rejectUnknownKeys: boolean,
): boolean {
  switch (key.toLowerCase()) {
    case "text":
      if (value.kind === "null") return true;
      if (value.kind !== "string") return false;
      acc.text = value.value;
      acc.hasText = true;
      return true;
    case "source": {
      if (value.kind === "null") return true;
      if (value.kind !== "number") return false;
      const parsedInt = parseInt64Token(value.raw);
      if (!parsedInt.ok) return false;
      acc.source = parsedInt.value;
      return true;
    }
    case "paths":
    case "depends":
    case "required_checks": {
      const dec = decodeJsonStringSlice(value);
      if (!dec.ok) return false;
      const lower = key.toLowerCase();
      if (lower === "paths") acc.paths = dec.value;
      else if (lower === "depends") acc.depends = dec.value;
      else acc.requiredChecks = dec.value;
      return true;
    }
    case "inputs": {
      const dec = decodeJsonInputRefs(value, rejectUnknownKeys);
      if (!dec.ok) return false;
      acc.inputs = dec.value;
      return true;
    }
    case "impact":
      if (!allowImpact) return !rejectUnknownKeys;
      if (value.kind === "null") return true;
      if (value.kind !== "boolean") return false;
      acc.impact = value.value;
      return true;
    default:
      return !rejectUnknownKeys;
  }
}

/**
 * Decodes a JSON AST node as Go's `desk.Criteria` struct in source field order.
 * Validates raw int64 tokens for `Source` and processes duplicate keys sequentially.
 */
export function decodeJsonCriteriaItem(
  item: JsonAstValue,
  options?: CriteriaDecodeOptions,
): { ok: true; row: ParsedPlanRow } | { ok: false } {
  if (item.kind === "null") {
    return options?.requireTextField ? { ok: false } : { ok: true, row: { Text: "" } };
  }
  if (item.kind !== "object") return { ok: false };

  const allowImpact = options?.allowImpact ?? false;
  const rejectUnknownKeys = options?.rejectUnknownKeys ?? false;
  const acc: CriteriaAccumulator = { text: "", hasText: false };

  for (const { key, value } of item.entries) {
    if (!applyCriteriaEntry(acc, key, value, allowImpact, rejectUnknownKeys)) {
      return { ok: false };
    }
  }
  if (options?.requireTextField && !acc.hasText) return { ok: false };

  const row: ParsedPlanRow = {
    Text: acc.text,
    Source: acc.source,
    Paths: acc.paths,
    Impact: acc.impact,
    Inputs: acc.inputs,
    required_checks: acc.requiredChecks,
  };
  if (acc.depends !== undefined) row.Depends = acc.depends;
  return { ok: true, row };
}

/** Decodes an already-parsed JS value as Go's `desk.Criteria` struct. */
export function decodeCriteriaItem(
  item: unknown,
  options?: CriteriaDecodeOptions,
): { ok: true; row: ParsedPlanRow } | { ok: false } {
  let serialized: string | undefined;
  try {
    serialized = JSON.stringify(item);
  } catch {
    return { ok: false };
  }
  if (serialized === undefined) return { ok: false };
  const ast = parseJsonAst(serialized);
  return ast ? decodeJsonCriteriaItem(ast, options) : { ok: false };
}

/** Decodes either `[Criteria...]` or `{ rows: [Criteria...] }` from a parsed JSON AST. */
export function decodePlanRowsAst(
  ast: JsonAstValue,
  options: CriteriaDecodeOptions,
): ParsedPlanRow[] | null {
  const rejectUnknownKeys = options.rejectUnknownKeys ?? false;
  if (ast.kind === "array") {
    if (ast.items.length === 0) return null;
    const rows: ParsedPlanRow[] = [];
    for (const elem of ast.items) {
      const decoded = decodeJsonCriteriaItem(elem, options);
      if (!decoded.ok) return null;
      rows.push(decoded.row);
    }
    return rows;
  }
  if (ast.kind !== "object") return null;

  let currentRows: ParsedPlanRow[] | null = null;
  for (const { key, value } of ast.entries) {
    if (key.toLowerCase() !== "rows") {
      if (rejectUnknownKeys) return null;
      continue;
    }
    if (value.kind === "null") {
      currentRows = null;
      continue;
    }
    if (value.kind !== "array") return null;
    const nextRows: ParsedPlanRow[] = [];
    for (const elem of value.items) {
      const decoded = decodeJsonCriteriaItem(elem, options);
      if (!decoded.ok) return null;
      nextRows.push(decoded.row);
    }
    currentRows = nextRows;
  }
  return currentRows && currentRows.length > 0 ? currentRows : null;
}

/**
 * Parses the inner JSON payload of a `vrn-plan` block with exact Go `extractProposalPlanDraft` semantics.
 */
export function parseProposalPlanDraftPayload(rawPayload: string): ProposalPlanPayloadResult {
  const trimmed = trimGoSpace(rawPayload);
  if (trimmed === "") {
    return { ok: false, error: EMPTY_PLAN_DRAFT_ERROR, rawPayload };
  }
  const ast = parseJsonAst(trimmed);
  const rows = ast
    ? decodePlanRowsAst(ast, {
        requireTextField: false,
        allowImpact: false,
        rejectUnknownKeys: false,
      })
    : null;
  if (!rows) {
    return { ok: false, error: INVALID_PLAN_DRAFT_ERROR, rawPayload };
  }
  return { ok: true, rows, rawPayload };
}

interface RawPlanFence {
  start: number;
  end: number;
  rawPayload: string;
}

function isOuterFenceClose(line: string, char: "`" | "~", minLen: number): boolean {
  const match =
    char === "`" ? OUTER_BACKTICK_CLOSE_RE.exec(line) : OUTER_TILDE_CLOSE_RE.exec(line);
  return Boolean(match && match[1].length >= minLen);
}

function matchOuterFenceOpen(line: string): { char: "`" | "~"; len: number } | null {
  const match = OUTER_FENCE_OPEN_RE.exec(line);
  if (!match) return null;
  if (match[1]) return { char: "`", len: match[1].length };
  return match[3] ? { char: "~", len: match[3].length } : null;
}

function scanTopLevelPlanFences(body: string): RawPlanFence[] {
  const fences: RawPlanFence[] = [];
  let outerFence: { char: "`" | "~"; len: number } | null = null;
  let activePlan: { start: number; payloadStart: number } | null = null;

  let pos = 0;
  while (pos <= body.length) {
    const nl = body.indexOf("\n", pos);
    const hasNl = nl !== -1;
    const rawEnd = hasNl ? nl : body.length;
    const hasCr = rawEnd > pos && body.charCodeAt(rawEnd - 1) === 0x0d;
    const lineText = body.slice(pos, hasCr ? rawEnd - 1 : rawEnd);

    if (activePlan) {
      if (VRN_PLAN_CLOSE_RE.test(lineText)) {
        fences.push({
          start: activePlan.start,
          end: rawEnd,
          rawPayload: body.slice(activePlan.payloadStart, pos),
        });
        activePlan = null;
      }
    } else if (outerFence) {
      if (isOuterFenceClose(lineText, outerFence.char, outerFence.len)) outerFence = null;
    } else if (VRN_PLAN_OPEN_RE.test(lineText)) {
      if (hasNl) activePlan = { start: pos, payloadStart: nl + 1 };
    } else {
      outerFence = matchOuterFenceOpen(lineText);
    }

    pos = hasNl ? nl + 1 : body.length + 1;
  }

  return fences;
}

/**
 * Finds all top-level ```vrn-plan blocks in `body` (skipping outer documentation fences
 * and splitting lines only on LF/CRLF like Go) and identifies `serverBlock` (`blocks[0]`).
 */
export function extractProposalPlanDraft(body: string): ProposalPlanDraftExtraction {
  const blocks: ProposalPlanBlockMatch[] = scanTopLevelPlanFences(body).map((fence, index) => ({
    index,
    start: fence.start,
    end: fence.end,
    fullMatch: body.slice(fence.start, fence.end),
    rawPayload: fence.rawPayload,
    parsed: parseProposalPlanDraftPayload(fence.rawPayload),
  }));
  const serverBlock = blocks[0] ?? null;
  if (!serverBlock) {
    return { found: false, blocks, serverBlock: null, rows: null, error: null };
  }
  return serverBlock.parsed.ok
    ? { found: true, blocks, serverBlock, rows: serverBlock.parsed.rows, error: null }
    : { found: true, blocks, serverBlock, rows: null, error: serverBlock.parsed.error };
}

export function hasServerProposalPlanFence(body: string): boolean {
  return scanTopLevelPlanFences(body).length > 0;
}

/**
 * Exact mirror of Go's `isTrustedPlanDraftProvenance` in `internal/desk/work.go`.
 * Fail-closed when provenance is absent, private, imported, external, or untrusted.
 */
export function isTrustedPlanDraftProvenance(
  imported: boolean | undefined,
  isPrivate: boolean | undefined,
  prov: LetterDraftProvenance | null | undefined,
): boolean {
  if (imported || isPrivate || !prov) return false;
  if ((prov.integrity ?? "").trim() !== "trusted") return false;
  if ((prov.confidentiality ?? "").trim() === "private") return false;
  const channel = (prov.channel ?? "").trim().toLowerCase();
  if (channel !== "local" && channel !== "system") return false;
  return (prov.sender_kind ?? "").trim().toLowerCase() !== "external_ai";
}

/** Exact mirror of Go's `applyTakePlanDraft` decision in `internal/desk/work.go`. */
export function evaluateTakePlanDraftContext(
  ctx: TakePlanDraftContext,
): PlanDraftApprovalDecision {
  if (!ctx.isPendingTake) return { willAutoApprove: false, reason: "not_pending_take" };
  if (ctx.group) return { willAutoApprove: false, reason: "group" };
  if (ctx.approvePlan === false) return { willAutoApprove: false, reason: "approve_plan_disabled" };
  if (ctx.private) return { willAutoApprove: false, reason: "private" };
  if (ctx.quarantined) return { willAutoApprove: false, reason: "quarantined" };
  if (!isTrustedPlanDraftProvenance(ctx.imported, ctx.private, ctx.provenance)) {
    return { willAutoApprove: false, reason: "untrusted_provenance" };
  }
  return ctx.approvePlan === true
    ? { willAutoApprove: true, reason: "will_auto_approve" }
    : { willAutoApprove: false, reason: "plan_review" };
}
