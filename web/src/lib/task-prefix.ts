export const DEFAULT_TASK_PREFIX = "VRN";

export const TASK_PREFIX_PATTERN = /^[A-Z][A-Z0-9]{1,9}$/;

const ANY_TASK_KEY_PATTERN = /^([A-Z][A-Z0-9]{1,9})-([1-9][0-9]*)$/i;

export function normalizeTaskPrefix(raw?: string | null): string {
  const trimmed = (raw ?? "").trim().toUpperCase();
  return TASK_PREFIX_PATTERN.test(trimmed) ? trimmed : DEFAULT_TASK_PREFIX;
}

export function formatTaskKey(num: number, prefix?: string): string {
  return `${normalizeTaskPrefix(prefix)}-${num}`;
}

export function parseTaskKey(raw: string, prefix?: string): number | null {
  const trimmed = raw.trim();
  if (!trimmed) return null;
  const trimmedPrefix = prefix?.trim();
  if (trimmedPrefix) {
    const normPrefix = trimmedPrefix.toUpperCase();
    if (!TASK_PREFIX_PATTERN.test(normPrefix)) return null;
    const match = new RegExp(`^${normPrefix}-([1-9][0-9]*)$`, "i").exec(trimmed);
    if (!match) return null;
    const num = Number(match[1]);
    return Number.isSafeInteger(num) && num > 0 ? num : null;
  }
  const match = ANY_TASK_KEY_PATTERN.exec(trimmed);
  if (!match) return null;
  const num = Number(match[2]);
  return Number.isSafeInteger(num) && num > 0 ? num : null;
}

export function taskKeyRegex(prefix?: string): RegExp {
  const trimmedPrefix = prefix?.trim();
  if (trimmedPrefix) {
    const norm = normalizeTaskPrefix(trimmedPrefix);
    return new RegExp(`\\b${norm}-[1-9][0-9]*\\b`, "gi");
  }
  return /\b[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*\b/gi;
}

export function isTaskKey(raw: string, prefix?: string): boolean {
  return parseTaskKey(raw, prefix) !== null;
}
