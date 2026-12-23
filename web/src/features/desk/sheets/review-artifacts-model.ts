import {
  getReviewArtifactContent,
  getReviewArtifacts,
  type ReviewArtifact,
  type ReviewArtifactKind,
  type ReviewArtifactProvenance,
  type ReviewArtifactsResponse,
  type ReviewArtifactVariant,
} from "@/api/desk/review-artifacts";
import { DeskApiError } from "@/api/mutator";
import { getLocale, INTL_LOCALE_BY_CODE, type Locale, t } from "@/lib/i18n";

export type {
  ReviewArtifact,
  ReviewArtifactKind,
  ReviewArtifactProvenance,
  ReviewArtifactsResponse,
  ReviewArtifactVariant,
};
export type LightboxViewMode = "single" | "before" | "after" | "compare";
export type LogLineTone = "pass" | "error" | "normal";
export type ArtifactCaptionVerdict = "pass" | "fail" | "neutral";
export interface FormattedArtifactCaption { text: string; verdict: ArtifactCaptionVerdict; }
export interface ArtifactTextLoadState { content?: string; loading: boolean; error: string | null; }
export interface BeforeAfterPair { groupKey: string; before: ReviewArtifact; after: ReviewArtifact; }
export interface PartitionedLogArtifacts { primary: ReviewArtifact[]; superseded: ReviewArtifact[]; }

export const variantLabelOf = (v: Exclude<ReviewArtifactVariant, "">) =>
  v === "before" ? t("sheet.artifactsVariantBefore") : v === "after" ? t("sheet.artifactsVariantAfter") : v === "desktop" ? "Desktop" : "Mobile";

export const logKindLabelOf = (k: Exclude<ReviewArtifactKind, "screenshot">) =>
  k === "command_log" ? t("sheet.artifactsLogCommand") : k === "http_trace" ? t("sheet.artifactsLogHttp") : t("sheet.artifactsLogTerminal");

const EVALUATE_PREFIX_RE = /^\s*evaluate\s+(pass(?:ed)?|fail(?:ed)?)\s*[:-]\s*/i;
const A4_PASS_PREFIX_RE = /^\s*a4\s+(?:l4_check_)?pass(?:ed)?\s*[:-]\s*/i;
const FAILURE_CAPTION_RE =
  /\b(?:l4_check_failed|check_failed|failed|error)\b|\bexit_code=[1-9]\d*\b/i;
const ZERO_FAILURE_COUNT_RE =
  /(?<![\w.])0\s+(?:fail(?:ed|ures?)?|errors?|fatals?|panics?)\b|\b(?:fail(?:ed|ures?)?|errors?)\s*[:=]\s*0\b(?![\w.])/gi;
const A4_DIAGNOSTIC_RE = /^\s*A4\b|\bl4_check_failed\b/i;
const A4_GROUP_KEY = "l4-merge-check";
const A4_SCENARIO_RE = /\bscenario=([^\s]+)/i;

function stripZeroFailureCounts(text: string): string {
  return text.replace(ZERO_FAILURE_COUNT_RE, " ");
}

function normalizePositiveId(value?: number | null): number {
  return typeof value === "number" && Number.isFinite(value) && value > 0 ? value : 0;
}

function isA4ArtifactSource(
  artifact: Pick<ReviewArtifact, "caption"> & { group_key?: string },
): boolean {
  return (
    A4_DIAGNOSTIC_RE.test(artifact.caption ?? "") ||
    (artifact.group_key ?? "").trim().toLowerCase() === A4_GROUP_KEY
  );
}

export function isA4DiagnosticArtifact(
  artifact: Pick<ReviewArtifact, "caption"> & { group_key?: string },
): boolean {
  const caption = artifact.caption ?? "";
  if (A4_PASS_PREFIX_RE.test(caption)) return false;
  if (A4_DIAGNOSTIC_RE.test(caption)) return true;
  return (
    (artifact.group_key ?? "").trim().toLowerCase() === A4_GROUP_KEY &&
    formatArtifactCaption(caption).verdict === "fail"
  );
}

export function formatA4DiagnosticCaption(
  caption: string,
  treeSha?: string,
): { title: string; exitCode?: string; tree?: string } {
  const trimmed = (caption ?? "").trim();
  const exitMatch = /\bexit_code=(\d+)\b/i.exec(trimmed);
  const treeMatch = /\btree_sha=([0-9a-f]{7,40})\b/i.exec(trimmed);
  const shortTree = (treeMatch?.[1] || treeSha || "").trim().slice(0, 8);
  const isCheckFailed = /\bl4_check_failed\b/i.test(trimmed);
  const title = isCheckFailed
    ? t("sheet.resultA4PreMergeTitle")
    : trimmed.replace(/\s+first_failure=[\s\S]*$/i, "").trim() || t("sheet.resultA4CheckFailed");
  return {
    title,
    exitCode: exitMatch?.[1] ? `exit ${exitMatch[1]}` : undefined,
    tree: shortTree ? `tree ${shortTree}` : undefined,
  };
}

export function isSafeArtifactUrl(url: string): boolean {
  const trimmed = url.trim();
  return trimmed.startsWith("/api/review-artifacts/") && !trimmed.includes("..") && !trimmed.includes("\\");
}

const byteUnitFormatters = new Map<string, Intl.NumberFormat>();
const BYTE_FORMAT_OVERRIDES: Partial<Record<Locale, (bytes: number) => string>> = {
  ru: (bytes) => {
    if (!Number.isFinite(bytes) || bytes < 0) return "0 Б";
    if (bytes < 1024) return `${Math.round(bytes)} Б`;
    if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} КБ`;
    return `${(bytes / (1024 * 1024)).toFixed(1)} МБ`;
  },
};

function formatByteUnit(
  value: number,
  unit: "byte" | "kilobyte" | "megabyte",
  locale: Locale,
): string {
  const intlTag = INTL_LOCALE_BY_CODE[locale] ?? "en";
  const key = `${intlTag}:${unit}`;
  let formatter = byteUnitFormatters.get(key);
  if (!formatter) {
    formatter = new Intl.NumberFormat(intlTag, {
      style: "unit",
      unit,
      unitDisplay: "short",
      ...(unit === "byte"
        ? { maximumFractionDigits: 0 }
        : { minimumFractionDigits: 1, maximumFractionDigits: 1 }),
    });
    byteUnitFormatters.set(key, formatter);
  }
  return formatter.format(value);
}

export function formatArtifactBytes(
  bytes: number,
  locale: Locale = getLocale(),
): string {
  const override = BYTE_FORMAT_OVERRIDES[locale];
  if (override) return override(bytes);
  if (!Number.isFinite(bytes) || bytes < 0) return formatByteUnit(0, "byte", locale);
  if (bytes < 1024) return formatByteUnit(Math.round(bytes), "byte", locale);
  if (bytes < 1024 * 1024) return formatByteUnit(bytes / 1024, "kilobyte", locale);
  return formatByteUnit(bytes / (1024 * 1024), "megabyte", locale);
}

export function formatArtifactCaption(caption: string): FormattedArtifactCaption {
  const trimmed = (caption ?? "").trim();
  if (!trimmed) return { text: "", verdict: "neutral" };
  const match = EVALUATE_PREFIX_RE.exec(trimmed);
  if (match) {
    const verdict: ArtifactCaptionVerdict = match[1].toLowerCase().startsWith("fail") ? "fail" : "pass";
    return { text: trimmed.slice(match[0].length).trim() || trimmed, verdict };
  }
  const a4PassMatch = A4_PASS_PREFIX_RE.exec(trimmed);
  if (a4PassMatch) {
    return { text: trimmed.slice(a4PassMatch[0].length).trim() || trimmed, verdict: "pass" };
  }
  if (FAILURE_CAPTION_RE.test(stripZeroFailureCounts(trimmed))) {
    return { text: trimmed, verdict: "fail" };
  }
  return { text: trimmed, verdict: "neutral" };
}

export function isArtifactStale(artifact: Pick<ReviewArtifact, "tree_sha">, expectedTreeSha?: string | null): boolean {
  const expected = (expectedTreeSha ?? "").trim().toLowerCase();
  const actual = (artifact.tree_sha ?? "").trim().toLowerCase();
  return Boolean(expected && actual && actual !== expected);
}

export function resolveExpectedTreeSha(
  artifact: Pick<ReviewArtifact, "request_id" | "part_key">,
  expectedTreeSha?: string | null,
  expectedTreeShaByRequest?: Readonly<Record<number, string>>,
  expectedTreeShaByPart?: Readonly<Record<string, string>>,
): string | undefined {
  if (typeof artifact.request_id === "number" && expectedTreeShaByRequest?.[artifact.request_id]) {
    return expectedTreeShaByRequest[artifact.request_id];
  }
  const partKey = (artifact.part_key ?? "").trim().toUpperCase();
  if (partKey && expectedTreeShaByPart?.[partKey]) return expectedTreeShaByPart[partKey];
  const partKeys = expectedTreeShaByPart ? Object.keys(expectedTreeShaByPart) : [];
  if (partKeys.length > 1 || (partKeys.length === 1 && partKey && partKeys[0] !== partKey)) {
    return undefined;
  }
  return (expectedTreeSha ?? "").trim() || undefined;
}

export function normalizeRequestIds(requestId?: number | null, requestIds?: readonly number[]): number[] {
  const seen = new Set<number>();
  const out: number[] = [];
  for (const raw of [...(requestIds ?? []), requestId]) {
    if (typeof raw === "number" && Number.isFinite(raw) && raw > 0 && !seen.has(raw)) { seen.add(raw); out.push(raw); }
  }
  return out;
}

function compareAttemptOrder(a: ReviewArtifact, b: ReviewArtifact): number {
  const [ta, tb] = [Date.parse(a.created_at), Date.parse(b.created_at)];
  return Number.isFinite(ta) && Number.isFinite(tb) && ta !== tb ? ta - tb : a.id - b.id;
}

function evalScenarioKey(a: ReviewArtifact, isA4: boolean): string {
  if (isA4) {
    const scenarioMatch = A4_SCENARIO_RE.exec(a.caption ?? "");
    if (scenarioMatch?.[1]) return scenarioMatch[1].trim().toLowerCase();
  }
  return formatArtifactCaption(a.caption).text.trim().toLowerCase();
}

function evalGroupKey(a: ReviewArtifact): string | null {
  const reqId = normalizePositiveId(a.request_id);
  const base = `${(a.task_key ?? "").trim().toLowerCase()}\0${(a.part_key ?? "").trim().toLowerCase()}\0${reqId}`;
  const tree = (a.tree_sha ?? "").trim().toLowerCase();
  const scope = tree || (a.run_id != null && a.run_id > 0 ? `run:${a.run_id}` : "");
  if (!scope) return null;
  const groupKey = (a.group_key ?? "").trim().toLowerCase();
  const isA4 = isA4ArtifactSource(a);
  const source = isA4 ? `a4:${groupKey || A4_GROUP_KEY}` : `eval:${groupKey}`;
  const scenario = evalScenarioKey(a, isA4);
  if (!scenario) return null;
  return `${base}\0${scope}\0${source}\0${scenario}`;
}

const logPriorityRank = (verdict: ArtifactCaptionVerdict, stale: boolean): number =>
  (verdict === "fail" ? 0 : verdict === "pass" ? 1 : 2) + (stale ? 3 : 0);

export function partitionAndOrderLogArtifacts(
  logs: readonly ReviewArtifact[], expectedTreeSha?: string | null,
  expectedTreeShaByRequest?: Readonly<Record<number, string>>, expectedTreeShaByPart?: Readonly<Record<string, string>>,
): PartitionedLogArtifacts {
  const verdicts = new Map<number, ArtifactCaptionVerdict>();
  const latestAnyPass = new Map<string, ReviewArtifact>();
  const latestHarnessPass = new Map<string, ReviewArtifact>();
  const bumpLatest = (map: Map<string, ReviewArtifact>, key: string, item: ReviewArtifact) => {
    const prev = map.get(key);
    if (!prev || compareAttemptOrder(prev, item) < 0) map.set(key, item);
  };
  for (const item of logs) {
    const { verdict } = formatArtifactCaption(item.caption);
    verdicts.set(item.id, verdict);
    if (verdict !== "pass") continue;
    const key = evalGroupKey(item);
    if (!key) continue;
    bumpLatest(latestAnyPass, key, item);
    if (item.provenance === "harness_captured") bumpLatest(latestHarnessPass, key, item);
  }
  const primary: ReviewArtifact[] = [];
  const superseded: ReviewArtifact[] = [];
  for (const item of logs) {
    const key = verdicts.get(item.id) === "fail" ? evalGroupKey(item) : null;
    const newerPass = key ? (item.provenance === "harness_captured" ? latestHarnessPass.get(key) : latestAnyPass.get(key)) : undefined;
    if (newerPass && compareAttemptOrder(item, newerPass) < 0) superseded.push(item);
    else primary.push(item);
  }
  const staleById = new Map<number, boolean>();
  const isStale = (item: ReviewArtifact) => {
    let val = staleById.get(item.id);
    if (val === undefined) {
      val = isArtifactStale(item, resolveExpectedTreeSha(item, expectedTreeSha, expectedTreeShaByRequest, expectedTreeShaByPart));
      staleById.set(item.id, val);
    }
    return val;
  };
  primary.sort((a, b) => {
    const va = verdicts.get(a.id) ?? "neutral";
    const vb = verdicts.get(b.id) ?? "neutral";
    const diff = logPriorityRank(va, isStale(a)) - logPriorityRank(vb, isStale(b));
    return diff !== 0 ? diff : va === "neutral" ? a.id - b.id : compareAttemptOrder(b, a);
  });
  superseded.sort(compareAttemptOrder);
  return { primary, superseded };
}

function isSameScreenshotScope(target: ReviewArtifact, candidate: ReviewArtifact): boolean {
  const targetTask = (target.task_key ?? "").trim().toLowerCase();
  const candidateTask = (candidate.task_key ?? "").trim().toLowerCase();
  if (targetTask && candidateTask && targetTask !== candidateTask) return false;
  const targetPart = (target.part_key ?? "").trim().toLowerCase();
  const candidatePart = (candidate.part_key ?? "").trim().toLowerCase();
  if (targetPart !== candidatePart) return false;
  const targetReqId = normalizePositiveId(target.request_id);
  const candidateReqId = normalizePositiveId(candidate.request_id);
  if (targetReqId > 0 && candidateReqId > 0 && targetReqId !== candidateReqId) return false;
  return true;
}

export function findBeforeAfterPair(
  target: ReviewArtifact, screenshots: readonly ReviewArtifact[],
): BeforeAfterPair | null {
  const groupKey = target.group_key.trim();
  if (!groupKey) return null;
  let before: ReviewArtifact | undefined = target.variant === "before" ? target : undefined;
  let after: ReviewArtifact | undefined = target.variant === "after" ? target : undefined;
  for (const item of screenshots) {
    if (item.kind !== "screenshot" || item.group_key.trim() !== groupKey) continue;
    if (!isSameScreenshotScope(target, item)) continue;
    if (item.variant === "before" && !before) before = item;
    if (item.variant === "after" && !after) after = item;
  }
  return before && after ? { groupKey, before, after } : null;
}

const ESC_CODE = 0x1b;
const BEL_CODE = 0x07;
const ESC_CHAR = String.fromCharCode(ESC_CODE);

function matchAnsiEscapeEnd(raw: string, start: number): number {
  const next = raw.charCodeAt(start + 1);
  if (next === 0x5d) {
    let i = start + 2;
    while (i < raw.length) {
      const code = raw.charCodeAt(i);
      if (code === BEL_CODE) return i + 1;
      if (code === ESC_CODE) {
        return raw.charCodeAt(i + 1) === 0x5c ? i + 2 : start + 2;
      }
      i += 1;
    }
    return start + 2;
  }
  if (next === 0x5b) {
    let i = start + 2;
    while (i < raw.length) {
      const code = raw.charCodeAt(i);
      if (code >= 0x30 && code <= 0x3f) i += 1;
      else break;
    }
    while (i < raw.length) {
      const code = raw.charCodeAt(i);
      if (code >= 0x20 && code <= 0x2f) i += 1;
      else break;
    }
    const finalCode = raw.charCodeAt(i);
    return finalCode >= 0x40 && finalCode <= 0x7e ? i + 1 : -1;
  }
  if ((next >= 0x40 && next <= 0x5a) || (next >= 0x5c && next <= 0x5f)) {
    return start + 2;
  }
  return -1;
}

function stripAnsiEscapes(raw: string): string {
  let idx = raw.indexOf(ESC_CHAR);
  if (idx === -1) return raw;
  let out = "";
  let last = 0;
  while (idx !== -1) {
    const end = matchAnsiEscapeEnd(raw, idx);
    if (end !== -1) {
      out += raw.slice(last, idx);
      last = end;
      idx = raw.indexOf(ESC_CHAR, end);
    } else {
      idx = raw.indexOf(ESC_CHAR, idx + 1);
    }
  }
  return last === 0 ? raw : out + raw.slice(last);
}

/**
 * Normalize raw terminal/harness output lines:
 * - Strip ANSI escape sequences.
 * - Split on `\n` and keep the final non-empty `\r`-overwritten segment of each line
 *   (so Vite/Bun progress spinners and carriage-return overwrites render cleanly).
 */
export function normalizeTerminalLogLines(raw: string): string[] {
  if (!raw) return [];
  const cleaned = stripAnsiEscapes(raw);
  return cleaned.split("\n").map((line) => {
    if (!line.includes("\r")) return line;
    const segments = line.split("\r");
    for (let i = segments.length - 1; i >= 0; i -= 1) {
      const seg = segments[i];
      if (seg && seg.trim().length > 0) return seg;
    }
    return "";
  });
}

export function classifyLogLine(line: string): LogLineTone {
  const effectiveLine = stripZeroFailureCounts(line);
  if (/(^|\s)(--- FAIL:|FAIL\b|FAILED\b|ERROR\b|FATAL\b|PANIC\b)/i.test(effectiveLine)) return "error";
  if (/(^|\s)(--- PASS:|PASS\b|PASSED\b)|^ok\s+\S+/i.test(line)) return "pass";
  return "normal";
}

export async function fetchReviewArtifacts(requestId: number): Promise<ReviewArtifact[]> {
  if (!Number.isFinite(requestId) || requestId <= 0) return [];
  try {
    const data = await getReviewArtifacts(requestId);
    return Array.isArray(data?.artifacts) ? data.artifacts : [];
  } catch { return []; }
}

export async function fetchReviewArtifactsBatch(requestIds: readonly number[]): Promise<ReviewArtifact[]> {
  const uniqueIds = normalizeRequestIds(undefined, requestIds);
  if (uniqueIds.length === 0) return [];
  const lists = await Promise.all(uniqueIds.map((id) => fetchReviewArtifacts(id)));
  const byId = new Map<number, ReviewArtifact>();
  for (const list of lists) for (const item of list) if (!byId.has(item.id)) byId.set(item.id, item);
  return [...byId.values()].sort((a, b) => a.id - b.id);
}

export async function fetchReviewArtifactText(contentUrl: string): Promise<string> {
  if (!isSafeArtifactUrl(contentUrl)) throw new DeskApiError(400, t("sheet.artifactsInvalidPath"));
  const { text: raw, contentType } = await getReviewArtifactContent(contentUrl);
  if (contentType.includes("application/json") && raw.trim()) {
    try { return JSON.stringify(JSON.parse(raw), null, 2); } catch { return raw; }
  }
  return raw;
}

export function createArtifactTextLoader(fetcher: (url: string) => Promise<string> = fetchReviewArtifactText) {
  let loadedUrl: string | null = null;
  let cancelActive: (() => void) | null = null;
  return {
    reset() { cancelActive?.(); cancelActive = null; loadedUrl = null; },
    load(url: string, onState: (state: ArtifactTextLoadState) => void, force = false): () => void {
      if (!force && loadedUrl === url) return () => {};
      cancelActive?.();
      let cancelled = false;
      const cancel = () => { cancelled = true; };
      cancelActive = cancel;
      onState({ loading: true, error: null });
      void fetcher(url)
        .then((text) => { if (!cancelled) { loadedUrl = url; onState({ content: text, loading: false, error: null }); } })
        .catch(() => { if (!cancelled) onState({ loading: false, error: t("sheet.artifactsLoadError") }); });
      return cancel;
    },
  };
}

function formatDistinctTrees(fullTrees: readonly string[]): string[] {
  let prefixLen = 8;
  const maxLen = Math.max(...fullTrees.map((tree) => tree.length));
  while (prefixLen < maxLen) {
    const prefixes = new Set(fullTrees.map((tree) => tree.slice(0, prefixLen)));
    if (prefixes.size === fullTrees.length) break;
    prefixLen += 1;
  }
  return fullTrees.map((tree) => tree.slice(0, prefixLen));
}

export function buildPanelSummary(
  artifacts: readonly ReviewArtifact[], expectedTreeSha?: string | null,
  expectedTreeShaByRequest?: Readonly<Record<number, string>>, expectedTreeShaByPart?: Readonly<Record<string, string>>,
): { headerMeta: string; staleCount: number } {
  let harnessCount = 0;
  let staleCount = 0;
  const fullTrees: string[] = [];
  const seenTrees = new Set<string>();
  for (const a of artifacts) {
    if (a.provenance === "harness_captured") harnessCount += 1;
    if (isArtifactStale(a, resolveExpectedTreeSha(a, expectedTreeSha, expectedTreeShaByRequest, expectedTreeShaByPart))) staleCount += 1;
    const fullTree = (a.tree_sha ?? "").trim().toLowerCase();
    if (fullTree && !seenTrees.has(fullTree)) {
      seenTrees.add(fullTree);
      fullTrees.push(fullTree);
    }
  }
  const agentCount = artifacts.length - harnessCount;
  const expectedShort = (expectedTreeSha ?? "").trim().slice(0, 8);
  const treePart = staleCount > 0 ? (expectedShort ? `tree:${expectedShort}` : "")
    : fullTrees.length === 1 || fullTrees.length === 2 ? `tree:${formatDistinctTrees(fullTrees).join(", ")}`
      : fullTrees.length > 2 ? `${fullTrees.length} tree` : expectedShort ? `tree:${expectedShort}` : "";
  const headerMeta = [harnessCount > 0 ? t("sheet.artifactsHarnessCount", { count: harnessCount }) : "", agentCount > 0 ? t("sheet.artifactsAgentCount", { count: agentCount }) : "", treePart].filter(Boolean).join(" · ");
  return { headerMeta, staleCount };
}
