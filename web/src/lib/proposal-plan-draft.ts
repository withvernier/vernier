import type { ParsedPlanRow } from "./plan-rows";

/**
 * Exact mirror of Go's `planDraftFence` in `internal/desk/work.go`:
 * `(?m)^[ \t]*```vrn-plan[ \t]*\r?\n([\s\S]*?)^[ \t]*```[ \t]*\r?$`
 *
 * Only top-level backtick fences with exact info string `vrn-plan` match.
 * `vrn-plan-example`, blockquotes (`> ```vrn-plan`), and tilde fences (`~~~vrn-plan`)
 * are never extracted by the server.
 */
export const PLAN_DRAFT_FENCE_SOURCE =
  "^[ \\t]*```vrn-plan[ \\t]*\\r?\\n([\\s\\S]*?)^[ \\t]*```[ \\t]*\\r?$";

export const EMPTY_PLAN_DRAFT_ERROR = "Блок vrn-plan пуст";
export const INVALID_PLAN_DRAFT_ERROR =
  "Некорректный JSON черновика плана в блоке vrn-plan";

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
  /** True only when taking a pending unlinked proposal letter */
  isPendingTake: boolean;
  /** True for task group creation (`Command.Group`) or group entity */
  group?: boolean;
  /** Mirrors `Command.ApprovePlan` (omission sends a trusted draft to review) */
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

function isPlainObject(v: unknown): v is Record<string, unknown> {
  return Boolean(v) && typeof v === "object" && !Array.isArray(v);
}

function decodeStringSlice(v: unknown): { ok: true; value: string[] | undefined } | { ok: false } {
  if (v === null) return { ok: true, value: undefined };
  if (!Array.isArray(v)) return { ok: false };
  const out: string[] = [];
  for (const elem of v) {
    if (elem === null) {
      out.push("");
    } else if (typeof elem === "string") {
      out.push(elem);
    } else {
      return { ok: false };
    }
  }
  return { ok: true, value: out };
}

function decodeInputRefs(
  v: unknown,
): { ok: true; value: { task: string; part: string }[] | undefined } | { ok: false } {
  if (v === null) return { ok: true, value: undefined };
  if (!Array.isArray(v)) return { ok: false };
  const out: { task: string; part: string }[] = [];
  for (const elem of v) {
    if (elem === null) {
      out.push({ task: "", part: "" });
      continue;
    }
    if (!isPlainObject(elem)) return { ok: false };
    let task = "";
    let part = "";
    for (const [k, val] of Object.entries(elem)) {
      const lower = k.toLowerCase();
      if (lower === "task") {
        if (val === null) continue;
        if (typeof val !== "string") return { ok: false };
        task = val;
      } else if (lower === "part") {
        if (val === null) continue;
        if (typeof val !== "string") return { ok: false };
        part = val;
      }
    }
    out.push({ task, part });
  }
  return { ok: true, value: out };
}

/**
 * Decodes a single JSON value as Go's `desk.Criteria` struct using `encoding/json` rules:
 * case-insensitive field matching, strict scalar/slice types, unknown keys ignored.
 */
export function decodeCriteriaItem(
  item: unknown,
  options?: { requireTextField?: boolean },
): { ok: true; row: ParsedPlanRow } | { ok: false } {
  if (item === null) {
    if (options?.requireTextField) return { ok: false };
    return { ok: true, row: { Text: "" } };
  }
  if (!isPlainObject(item)) return { ok: false };

  let text = "";
  let hasText = false;
  let source: number | undefined;
  let paths: string[] | undefined;
  let depends: string[] | undefined;
  let inputs: { task: string; part: string }[] | undefined;
  let requiredChecks: string[] | undefined;
  let impact: boolean | undefined;

  for (const [key, val] of Object.entries(item)) {
    switch (key.toLowerCase()) {
      case "text":
        if (val === null) break;
        if (typeof val !== "string") return { ok: false };
        text = val;
        hasText = true;
        break;
      case "source":
        if (val === null) break;
        if (typeof val !== "number" || !Number.isInteger(val)) return { ok: false };
        source = val;
        break;
      case "paths": {
        const dec = decodeStringSlice(val);
        if (!dec.ok) return { ok: false };
        paths = dec.value;
        break;
      }
      case "depends": {
        const dec = decodeStringSlice(val);
        if (!dec.ok) return { ok: false };
        depends = dec.value;
        break;
      }
      case "inputs": {
        const dec = decodeInputRefs(val);
        if (!dec.ok) return { ok: false };
        inputs = dec.value;
        break;
      }
      case "required_checks": {
        const dec = decodeStringSlice(val);
        if (!dec.ok) return { ok: false };
        requiredChecks = dec.value;
        break;
      }
      case "impact":
        if (typeof val === "boolean") impact = val;
        break;
      default:
        break;
    }
  }

  if (options?.requireTextField && !hasText) return { ok: false };

  const row: ParsedPlanRow = {
    Text: text,
    Source: source,
    Paths: paths,
    Impact: impact,
    Inputs: inputs,
    required_checks: requiredChecks,
  };
  if (depends !== undefined) {
    row.Depends = depends;
  }
  return { ok: true, row };
}

/**
 * Parses the inner JSON payload of a `vrn-plan` block with exact Go `extractProposalPlanDraft` semantics.
 */
export function parseProposalPlanDraftPayload(rawPayload: string): ProposalPlanPayloadResult {
  const trimmed = rawPayload.trim();
  if (trimmed === "") {
    return { ok: false, error: EMPTY_PLAN_DRAFT_ERROR, rawPayload };
  }

  let parsed: unknown;
  try {
    parsed = JSON.parse(trimmed) as unknown;
  } catch {
    return { ok: false, error: INVALID_PLAN_DRAFT_ERROR, rawPayload };
  }

  let rawRows: unknown;
  if (trimmed.startsWith("{")) {
    if (!isPlainObject(parsed)) {
      return { ok: false, error: INVALID_PLAN_DRAFT_ERROR, rawPayload };
    }
    let foundRowsKey = false;
    for (const [key, val] of Object.entries(parsed)) {
      if (key.toLowerCase() === "rows") {
        rawRows = val;
        foundRowsKey = true;
      }
    }
    if (!foundRowsKey || !Array.isArray(rawRows) || rawRows.length === 0) {
      return { ok: false, error: INVALID_PLAN_DRAFT_ERROR, rawPayload };
    }
  } else {
    if (!Array.isArray(parsed) || parsed.length === 0) {
      return { ok: false, error: INVALID_PLAN_DRAFT_ERROR, rawPayload };
    }
    rawRows = parsed;
  }

  const rows: ParsedPlanRow[] = [];
  for (const item of rawRows as unknown[]) {
    const decoded = decodeCriteriaItem(item);
    if (!decoded.ok) {
      return { ok: false, error: INVALID_PLAN_DRAFT_ERROR, rawPayload };
    }
    rows.push(decoded.row);
  }
  return { ok: true, rows, rawPayload };
}

/**
 * Finds all top-level ```vrn-plan blocks in `body` using the exact server regex
 * and identifies `serverBlock` (the first block evaluated by Go's `extractProposalPlanDraft`).
 */
export function extractProposalPlanDraft(body: string): ProposalPlanDraftExtraction {
  const re = new RegExp(PLAN_DRAFT_FENCE_SOURCE, "gm");
  const blocks: ProposalPlanBlockMatch[] = [];
  let match: RegExpExecArray | null;
  while ((match = re.exec(body)) !== null) {
    const rawPayload = match[1] ?? "";
    blocks.push({
      index: blocks.length,
      start: match.index,
      end: match.index + match[0].length,
      fullMatch: match[0],
      rawPayload,
      parsed: parseProposalPlanDraftPayload(rawPayload),
    });
  }
  const serverBlock = blocks[0] ?? null;
  if (!serverBlock) {
    return { found: false, blocks, serverBlock: null, rows: null, error: null };
  }
  return serverBlock.parsed.ok
    ? { found: true, blocks, serverBlock, rows: serverBlock.parsed.rows, error: null }
    : { found: true, blocks, serverBlock, rows: null, error: serverBlock.parsed.error };
}

export function hasServerProposalPlanFence(body: string): boolean {
  return new RegExp(PLAN_DRAFT_FENCE_SOURCE, "m").test(body);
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

/**
 * Exact mirror of Go's `applyTakePlanDraft` decision in `internal/desk/work.go`.
 */
export function evaluateTakePlanDraftContext(
  ctx: TakePlanDraftContext,
): PlanDraftApprovalDecision {
  if (!ctx.isPendingTake) {
    return { willAutoApprove: false, reason: "not_pending_take" };
  }
  if (ctx.group) {
    return { willAutoApprove: false, reason: "group" };
  }
  if (ctx.approvePlan === false) {
    return { willAutoApprove: false, reason: "approve_plan_disabled" };
  }
  if (ctx.private) {
    return { willAutoApprove: false, reason: "private" };
  }
  if (ctx.quarantined) {
    return { willAutoApprove: false, reason: "quarantined" };
  }
  if (!isTrustedPlanDraftProvenance(ctx.imported, ctx.private, ctx.provenance)) {
    return { willAutoApprove: false, reason: "untrusted_provenance" };
  }
  if (ctx.approvePlan !== true) {
    return { willAutoApprove: false, reason: "plan_review" };
  }
  return { willAutoApprove: true, reason: "will_auto_approve" };
}
