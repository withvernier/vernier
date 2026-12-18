import { decodeCriteriaItem } from "./proposal-plan-draft";

export interface ParsedPlanRow {
  Text: string;
  Source?: number;
  Paths?: string[];
  Depends?: string[];
  Impact?: boolean;
  Inputs?: { task: string; part: string }[];
  required_checks?: string[];
}

/**
 * In Vernier, L2 plan review bodies and `vrn-plan` blocks are serialized as
 * either a JSON array of Criteria or an object envelope `{ rows: [...] }`.
 * Returns the parsed rows if valid, otherwise null.
 */
export function parsePlanRows(raw?: string | null): ParsedPlanRow[] | null {
  if (!raw) return null;
  const trimmed = raw.trim();
  if (!trimmed.startsWith("[") && !trimmed.startsWith("{")) return null;
  try {
    const parsed = JSON.parse(trimmed) as unknown;
    let rawList: unknown;
    if (trimmed.startsWith("{")) {
      if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return null;
      let foundRows = false;
      for (const [k, v] of Object.entries(parsed as Record<string, unknown>)) {
        if (k.toLowerCase() === "rows") {
          rawList = v;
          foundRows = true;
        }
      }
      if (!foundRows || !Array.isArray(rawList) || rawList.length === 0) return null;
    } else {
      if (!Array.isArray(parsed) || parsed.length === 0) return null;
      rawList = parsed;
    }
    const rows: ParsedPlanRow[] = [];
    for (const item of rawList as unknown[]) {
      const decoded = decodeCriteriaItem(item, { requireTextField: true });
      if (!decoded.ok) return null;
      rows.push(decoded.row);
    }
    return rows;
  } catch {
    return null;
  }
}

/**
 * Produces a clean human-readable preview line for inbox list cards when body is PlanRow[].
 */
export function summarizePlanOrText(raw?: string | null, fallback = ""): string {
  const rows = parsePlanRows(raw);
  if (rows && rows.length > 0) {
    const first = rows[0].Text.trim();
    return rows.length > 1 ? `${first} (+ ещё ${rows.length - 1} ч.)` : first;
  }
  if (!raw) return fallback;
  const firstLine = raw
    .split("\n")
    .map((s) => s.replace(/^#+\s*/, "").trim())
    .find(Boolean);
  return firstLine || fallback;
}
