import type { StreamEntity } from "@/lib/stream-items";

export interface CommitFactSheetSummary {
  files_changed?: number;
  unwired_exports?: number;
  test_only_exports?: number;
  unwired_routes?: number;
  unwired_sql?: number;
  unevaluated_packages?: number;
  surface_changes?: number;
  side_effect_hits?: number;
  claim_mismatches?: number;
}

export interface CommitFactSheetUnwiredExport {
  file: string;
  line?: number;
  symbol: string;
  kind?: string;
  status?: string;
}

export interface CommitFactSheetUnwiredRoute {
  file: string;
  line?: number;
  method?: string;
  path?: string;
}

export interface CommitFactSheetUnwiredSQL {
  file: string;
  line?: number;
  kind?: string;
  name?: string;
}

export interface CommitFactSheetImpactEval {
  changed_packages?: string[];
  downstream_packages?: string[];
  evaluated_packages?: string[];
  unevaluated_packages?: string[];
  unevaluated_changed_packages?: string[];
  unevaluated_downstream_packages?: string[];
  manifest_changes_unevaluated?: string[];
}

export interface CommitFactSheetSurfaceDelta {
  changes?: Array<{
    file: string;
    symbol: string;
    kind?: string;
    change?: string;
    line?: number;
  }>;
  total_changes?: number;
  has_breaking?: boolean;
}

export interface CommitFactSheetSideEffect {
  category?: string;
  file: string;
  line?: number;
  pattern?: string;
}

export interface CommitFactSheetClaimMismatch {
  kind?: string;
  claim?: string;
  detail?: string;
  file?: string;
  path?: string;
}

export interface CommitFactSheet {
  base_sha?: string;
  head_sha?: string;
  duration_ms?: number;
  incomplete?: boolean;
  incomplete_reason?: string;
  summary?: CommitFactSheetSummary;
  unwired_exports?: CommitFactSheetUnwiredExport[];
  unwired_routes?: CommitFactSheetUnwiredRoute[];
  unwired_sql?: CommitFactSheetUnwiredSQL[];
  impact_eval?: CommitFactSheetImpactEval;
  impact_vs_eval?: CommitFactSheetImpactEval;
  surface?: CommitFactSheetSurfaceDelta;
  side_effects?: CommitFactSheetSideEffect[];
  claims?: CommitFactSheetClaimMismatch[];
  claim_mismatches?: CommitFactSheetClaimMismatch[];
}

export interface FactSheetDigest {
  evaluatedCount: number;
  impactTotalCount: number;
  unevaluatedCount: number;
  unevaluatedPackages: string[];
  unwiredExportsCount: number;
  unwiredRoutesCount: number;
  unwiredSqlCount: number;
  unwiredTotal: number;
  claimsCount: number;
  claims: CommitFactSheetClaimMismatch[];
  sideEffectsCount: number;
  sideEffectCategories: string[];
  hasBreaking: boolean;
  incomplete: boolean;
  incompleteReason: string;
  hasAnyFinding: boolean;
}

export interface FactSheetDiffSets {
  unwiredFiles: Set<string>;
  unevaluatedFiles: Set<string>;
  claimFiles: Set<string>;
  claimMismatchCount: number;
}

interface FactSheetCandidate {
  requestId: number;
  partKey: string;
  sheetHeadSha: string;
  shas: string[];
  sheet: CommitFactSheet;
  allowEmptyKeyFallback: boolean;
}

const FACT_SHEET_KEYS = [
  "summary",
  "impact_eval",
  "impact_vs_eval",
  "unwired_exports",
  "unwired_routes",
  "unwired_sql",
  "claims",
  "claim_mismatches",
  "side_effects",
  "surface",
  "base_sha",
  "head_sha",
  "incomplete",
] as const;

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function uniqueNonEmpty(
  values: readonly (string | null | undefined)[] | undefined,
): string[] {
  if (!values?.length) return [];
  return [...new Set(values.map((raw) => (raw ?? "").trim()).filter(Boolean))];
}

function toPositiveInt(value: unknown): number {
  const n =
    typeof value === "number"
      ? value
      : typeof value === "string"
        ? Number(value)
        : Number.NaN;
  return Number.isFinite(n) && n > 0 ? n : 0;
}

function normalizeKey(value: unknown): string {
  return typeof value === "string" ? value.trim().toLowerCase() : "";
}

export function parseCommitFactSheet(raw: unknown): CommitFactSheet | null {
  let candidate: unknown = raw;
  if (typeof candidate === "string") {
    const trimmed = candidate.trim();
    if (!trimmed) return null;
    try {
      candidate = JSON.parse(trimmed);
    } catch {
      return null;
    }
  }
  if (!isRecord(candidate)) return null;
  return FACT_SHEET_KEYS.some((key) => key in candidate)
    ? (candidate as CommitFactSheet)
    : null;
}

function collectRecordShas(
  record: Record<string, unknown>,
  sheetHeadSha: string,
): string[] {
  const rawShas = [
    record.commitSha,
    record.commit_sha,
    record.proof,
    ...(isRecord(record.commits) ? Object.values(record.commits) : []),
    sheetHeadSha,
  ];
  return uniqueNonEmpty(rawShas.map((v) => normalizeKey(v)));
}

function toFactSheetCandidate(
  item: unknown,
  kind: "review" | "history" | "part",
): FactSheetCandidate | null {
  if (!isRecord(item)) return null;
  const sheet = parseCommitFactSheet(item.fact_sheet ?? item.factSheet);
  if (!sheet) return null;
  const requestId =
    kind === "part"
      ? toPositiveInt(item.request ?? item.requestId)
      : toPositiveInt(item.id ?? item.request ?? item.requestId);
  const sheetHeadSha = normalizeKey(sheet.head_sha);
  return {
    requestId,
    partKey: normalizeKey(item.key ?? item.part_key ?? item.partKey),
    sheetHeadSha,
    shas: collectRecordShas(item, sheetHeadSha),
    sheet,
    allowEmptyKeyFallback: kind === "review",
  };
}

function collectCandidates(
  items: readonly unknown[] | undefined,
  kind: "history" | "part",
): FactSheetCandidate[] {
  if (!Array.isArray(items) || items.length === 0) return [];
  const source = kind === "part" ? [...items].reverse() : items;
  const candidates = source
    .map((item) => toFactSheetCandidate(item, kind))
    .filter((c): c is FactSheetCandidate => c !== null);
  return kind === "history"
    ? candidates.sort((a, b) => b.requestId - a.requestId)
    : candidates;
}

function listRawItems(
  container: unknown,
  key: "history" | "parts",
): readonly unknown[] {
  const raw = isRecord(container) ? container[key] : undefined;
  return Array.isArray(raw) ? raw : [];
}

function shaPrefixMatch(a: string, b: string): boolean {
  return Boolean(a && b && (a === b || a.startsWith(b) || b.startsWith(a)));
}

function candidateMatchesSha(
  candidate: FactSheetCandidate,
  targetSha: string,
): boolean {
  return candidate.shas.some((sha) => shaPrefixMatch(sha, targetSha));
}

function isCandidateCompatible(
  candidate: FactSheetCandidate,
  targetRequestId: number,
  targetSha: string,
  targetPartKey: string,
): boolean {
  if (
    targetRequestId > 0 &&
    candidate.requestId > 0 &&
    candidate.requestId !== targetRequestId
  ) {
    return false;
  }
  if (
    targetSha &&
    candidate.sheetHeadSha &&
    !shaPrefixMatch(candidate.sheetHeadSha, targetSha)
  ) {
    return false;
  }
  if (
    targetSha &&
    candidate.shas.length > 0 &&
    !candidateMatchesSha(candidate, targetSha)
  ) {
    return false;
  }
  return !(
    targetPartKey &&
    candidate.partKey &&
    candidate.partKey !== targetPartKey
  );
}

export function extractEntityFactSheet(
  entity: StreamEntity,
  opts: {
    rawTask?: unknown;
    rawReview?: unknown;
    requestId?: number | null;
    partKey?: string | null;
    commitSha?: string | null;
  } = {},
): CommitFactSheet | null {
  const reviewCandidate = toFactSheetCandidate(opts.rawReview, "review");
  const candidates: FactSheetCandidate[] = [
    ...(reviewCandidate ? [reviewCandidate] : []),
    ...collectCandidates(listRawItems(opts.rawTask, "history"), "history"),
    ...collectCandidates(listRawItems(opts.rawTask, "parts"), "part"),
    ...collectCandidates(entity.history, "history"),
    ...collectCandidates(entity.parts, "part"),
  ];
  if (candidates.length === 0) return null;

  const targetRequestId = toPositiveInt(opts.requestId);
  const targetSha = normalizeKey(opts.commitSha);
  const targetPartKey = normalizeKey(opts.partKey);
  const hasExplicitTarget = Boolean(
    targetRequestId > 0 || targetSha || targetPartKey,
  );
  const eligible = hasExplicitTarget
    ? candidates.filter((c) =>
        isCandidateCompatible(c, targetRequestId, targetSha, targetPartKey),
      )
    : candidates;

  if (targetRequestId > 0) {
    const byRequest = eligible.find((c) => c.requestId === targetRequestId);
    if (byRequest) return byRequest.sheet;
  }
  if (targetSha) {
    const shaMatches = eligible.filter((c) =>
      candidateMatchesSha(c, targetSha),
    );
    const bySha = targetPartKey
      ? (shaMatches.find((c) => c.partKey === targetPartKey) ?? shaMatches[0])
      : shaMatches[0];
    if (bySha) return bySha.sheet;
  }
  if (targetPartKey && targetRequestId === 0 && !targetSha) {
    const byPart = eligible.find((c) => c.partKey === targetPartKey);
    if (byPart) return byPart.sheet;
  }
  if (hasExplicitTarget) return null;

  const fallback = candidates.find((c) =>
    c.allowEmptyKeyFallback
      ? c.partKey !== "plan"
      : Boolean(c.partKey && c.partKey !== "plan"),
  );
  return fallback?.sheet ?? null;
}

function computeImpactCounts(sheet: CommitFactSheet) {
  const impact = sheet.impact_eval ?? sheet.impact_vs_eval;
  const changedPkgs = uniqueNonEmpty(impact?.changed_packages);
  const downstreamPkgs = uniqueNonEmpty(impact?.downstream_packages);
  const evaluatedPkgs = uniqueNonEmpty(impact?.evaluated_packages);
  const unevaluatedManifests = uniqueNonEmpty(
    impact?.manifest_changes_unevaluated,
  );
  const unevaluatedPackages = uniqueNonEmpty([
    ...(impact?.unevaluated_packages ?? []),
    ...(impact?.unevaluated_changed_packages ?? []),
    ...(impact?.unevaluated_downstream_packages ?? []),
    ...unevaluatedManifests,
  ]);
  const impactedSize = new Set([
    ...changedPkgs,
    ...downstreamPkgs,
    ...unevaluatedManifests,
  ]).size;
  const unevaluatedCount = Math.max(
    unevaluatedPackages.length,
    sheet.summary?.unevaluated_packages ?? 0,
  );
  const unionFallback = new Set([...evaluatedPkgs, ...unevaluatedPackages])
    .size;
  const impactTotalCount =
    impactedSize > 0
      ? impactedSize
      : evaluatedPkgs.length + unevaluatedCount > 0
        ? Math.max(unionFallback, evaluatedPkgs.length + unevaluatedCount)
        : unevaluatedCount;
  return {
    evaluatedCount: Math.max(0, impactTotalCount - unevaluatedCount),
    impactTotalCount,
    unevaluatedCount,
    unevaluatedPackages,
  };
}

export function summarizeFactSheet(sheet: CommitFactSheet): FactSheetDigest {
  const impact = computeImpactCounts(sheet);
  const unwiredExportsList = (sheet.unwired_exports ?? []).filter(
    (u) => (u.status ?? "unwired") !== "test_only",
  );
  const unwiredExportsCount = Math.max(
    unwiredExportsList.length,
    sheet.summary?.unwired_exports ?? 0,
  );
  const unwiredRoutesCount = Math.max(
    (sheet.unwired_routes ?? []).length,
    sheet.summary?.unwired_routes ?? 0,
  );
  const unwiredSqlCount = Math.max(
    (sheet.unwired_sql ?? []).length,
    sheet.summary?.unwired_sql ?? 0,
  );
  const unwiredTotal =
    unwiredExportsCount + unwiredRoutesCount + unwiredSqlCount;
  const claims = sheet.claims ?? sheet.claim_mismatches ?? [];
  const claimsCount = Math.max(
    claims.length,
    sheet.summary?.claim_mismatches ?? 0,
  );
  const sideEffects = sheet.side_effects ?? [];
  const sideEffectsCount = Math.max(
    sideEffects.length,
    sheet.summary?.side_effect_hits ?? 0,
  );
  const sideEffectCategories = uniqueNonEmpty(
    sideEffects.map((hit) => hit.category),
  );
  const hasBreaking = Boolean(sheet.surface?.has_breaking);
  const incomplete = Boolean(sheet.incomplete);
  const incompleteReason = sheet.incomplete_reason?.trim() ?? "";

  return {
    ...impact,
    unwiredExportsCount,
    unwiredRoutesCount,
    unwiredSqlCount,
    unwiredTotal,
    claimsCount,
    claims,
    sideEffectsCount,
    sideEffectCategories,
    hasBreaking,
    incomplete,
    incompleteReason,
    hasAnyFinding:
      impact.unevaluatedCount > 0 ||
      unwiredTotal > 0 ||
      claimsCount > 0 ||
      hasBreaking ||
      sideEffectsCount > 0 ||
      incomplete,
  };
}
