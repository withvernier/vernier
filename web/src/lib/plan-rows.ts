import {
  decodePlanRowsAst,
  extractProposalPlanDraft,
  parseJsonAst,
  trimGoSpace,
} from "./proposal-plan-draft";

export interface ParsedPlanRow {
  Text: string;
  Source?: number | string;
  Paths?: string[];
  Depends?: string[];
  Impact?: boolean;
  Inputs?: { task: string; part: string }[];
  required_checks?: string[];
}

function formatPlanRowsPreview(rows: ParsedPlanRow[], fallback: string): string {
  const first = rows[0]?.Text.trim() ?? "";
  if (!first) return fallback;
  return rows.length > 1 ? `${first} (+ ещё ${rows.length - 1} ч.)` : first;
}

function firstReadableLine(raw: string): string | undefined {
  return raw
    .split(/\r?\n/)
    .map((line) => line.replace(/^ {0,3}#{1,6}(?:[ \t]+|$)/, "").trim())
    .find(Boolean);
}

/**
 * In Vernier, L2 plan review bodies are serialized as either a JSON array of
 * Criteria or a `{ rows: [...] }` envelope containing only known plan keys.
 * Plain JSON tables with unrelated business fields return null.
 */
export function parsePlanRows(raw?: string | null): ParsedPlanRow[] | null {
  if (!raw) return null;
  const trimmed = trimGoSpace(raw);
  if (!trimmed.startsWith("[") && !trimmed.startsWith("{")) return null;
  const ast = parseJsonAst(trimmed);
  if (!ast) return null;
  return decodePlanRowsAst(ast, {
    requireTextField: true,
    allowImpact: true,
    rejectUnknownKeys: true,
  });
}

/**
 * Produces a clean human-readable preview line for inbox list cards when body is
 * PlanRow[], a standalone `vrn-plan` block, or Markdown prose.
 */
export function summarizePlanOrText(raw?: string | null, fallback = ""): string {
  const rows = parsePlanRows(raw);
  if (rows && rows.length > 0) {
    return formatPlanRowsPreview(rows, fallback);
  }
  if (!raw) return fallback;

  const extracted = extractProposalPlanDraft(raw);
  if (extracted.found && extracted.serverBlock) {
    const surrounding = (
      raw.slice(0, extracted.serverBlock.start) +
      raw.slice(extracted.serverBlock.end)
    ).trim();
    if (!surrounding) {
      if (extracted.rows && extracted.rows.length > 0) {
        return formatPlanRowsPreview(extracted.rows, fallback);
      }
      return fallback || extracted.error || "";
    }
    return firstReadableLine(surrounding) || fallback;
  }

  return firstReadableLine(raw) || fallback;
}
