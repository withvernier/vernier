import {
  AlertTriangle, CheckCircle2, FileWarning, ShieldAlert, ShieldCheck, Unplug, Zap,
} from "lucide-react";
import * as React from "react";
import type { DeskCheckOutcome } from "@/api/desk/types";
import { Badge } from "@/components/ui/badge";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { normalizeDiffPath } from "./diff-flow-order";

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
  file: string; line?: number; symbol: string; kind?: string; status?: string;
}

export interface CommitFactSheetUnwiredRoute {
  file: string; line?: number; method?: string; path?: string;
}

export interface CommitFactSheetUnwiredSQL {
  file: string; line?: number; kind?: string; name?: string;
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
  changes?: Array<{ file: string; symbol: string; kind?: string; change?: string; line?: number }>;
  total_changes?: number;
  has_breaking?: boolean;
}

export interface CommitFactSheetSideEffect {
  category?: string; file: string; line?: number; pattern?: string;
}

export interface CommitFactSheetClaimMismatch {
  kind?: string; claim?: string; detail?: string; file?: string; path?: string;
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

const FACT_SHEET_KEYS = [
  "summary", "impact_eval", "impact_vs_eval", "unwired_exports", "unwired_routes",
  "unwired_sql", "claims", "claim_mismatches", "side_effects", "surface",
  "base_sha", "head_sha", "incomplete",
] as const;

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function uniqueNonEmpty(values: readonly (string | null | undefined)[] | undefined): string[] {
  if (!values?.length) return [];
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of values) {
    const cleaned = (raw ?? "").trim();
    if (cleaned && !seen.has(cleaned)) {
      seen.add(cleaned);
      out.push(cleaned);
    }
  }
  return out;
}

export function parseCommitFactSheet(raw: unknown): CommitFactSheet | null {
  let candidate: unknown = raw;
  if (typeof candidate === "string") {
    const trimmed = candidate.trim();
    if (!trimmed) return null;
    try { candidate = JSON.parse(trimmed); } catch { return null; }
  }
  if (!isRecord(candidate)) return null;
  return FACT_SHEET_KEYS.some((key) => key in candidate) ? (candidate as CommitFactSheet) : null;
}

function readRecordFactSheet(record: unknown): CommitFactSheet | null {
  if (!isRecord(record)) return null;
  return parseCommitFactSheet(record.fact_sheet ?? record.factSheet);
}

function listRawItems(container: unknown, key: "history" | "parts"): Record<string, unknown>[] {
  if (!isRecord(container)) return [];
  const raw = container[key];
  return Array.isArray(raw) ? raw.filter(isRecord) : [];
}

function shaPrefixMatch(a: string, b: string): boolean {
  return Boolean(a && b && (a === b || a.startsWith(b) || b.startsWith(a)));
}

function historyEntryMatchesSha(entry: Record<string, unknown>, normSha: string): boolean {
  const direct = String(entry.commitSha ?? entry.proof ?? "").trim().toLowerCase();
  if (shaPrefixMatch(direct, normSha)) return true;
  if (isRecord(entry.commits)) {
    return Object.values(entry.commits).some((v) => shaPrefixMatch(String(v ?? "").trim().toLowerCase(), normSha));
  }
  return false;
}

function matchHistorySheet(
  items: readonly Record<string, unknown>[],
  opts: { requestId?: number | null; partKey?: string | null; commitSha?: string | null },
): CommitFactSheet | null {
  const sorted = [...items].sort((a, b) => Number(b.id ?? 0) - Number(a.id ?? 0));
  if (opts.requestId && opts.requestId > 0) {
    const sheet = readRecordFactSheet(sorted.find((h) => Number(h.id) === opts.requestId));
    if (sheet) return sheet;
  }
  if (opts.commitSha) {
    const normSha = opts.commitSha.trim().toLowerCase();
    const sheet = readRecordFactSheet(sorted.find((h) => historyEntryMatchesSha(h, normSha)));
    if (sheet) return sheet;
  }
  if (opts.partKey) {
    const normKey = opts.partKey.trim().toLowerCase();
    const sheet = readRecordFactSheet(sorted.find((h) => String(h.key ?? "").trim().toLowerCase() === normKey));
    if (sheet) return sheet;
  }
  for (const h of sorted) {
    const key = String(h.key ?? "").trim().toLowerCase();
    if (key && key !== "plan") {
      const sheet = readRecordFactSheet(h);
      if (sheet) return sheet;
    }
  }
  return null;
}

function matchPartSheet(
  items: readonly Record<string, unknown>[],
  opts: { requestId?: number | null; partKey?: string | null },
): CommitFactSheet | null {
  if (opts.requestId && opts.requestId > 0) {
    const sheet = readRecordFactSheet(items.find((p) => Number(p.request ?? p.requestId ?? 0) === opts.requestId));
    if (sheet) return sheet;
  }
  if (opts.partKey) {
    const normKey = opts.partKey.trim().toLowerCase();
    const sheet = readRecordFactSheet(items.find((p) => String(p.key ?? "").trim().toLowerCase() === normKey));
    if (sheet) return sheet;
  }
  for (let i = items.length - 1; i >= 0; i -= 1) {
    const key = String(items[i].key ?? "").trim().toLowerCase();
    if (key && key !== "plan") {
      const sheet = readRecordFactSheet(items[i]);
      if (sheet) return sheet;
    }
  }
  return null;
}

export function extractEntityFactSheet(
  entity: StreamEntity,
  opts: {
    rawTask?: unknown; rawReview?: unknown;
    requestId?: number | null; partKey?: string | null; commitSha?: string | null;
  } = {},
): CommitFactSheet | null {
  const reviewSheet = readRecordFactSheet(opts.rawReview);
  if (reviewSheet) {
    const rawRevId = isRecord(opts.rawReview) ? Number(opts.rawReview.id ?? 0) : 0;
    if (!opts.requestId || rawRevId === opts.requestId) return reviewSheet;
  }
  const rawHistory = listRawItems(opts.rawTask, "history");
  const rawParts = listRawItems(opts.rawTask, "parts");
  const entityHistory = entity.history as unknown as Record<string, unknown>[];
  const entityParts = entity.parts as unknown as Record<string, unknown>[];
  return (
    matchHistorySheet(rawHistory, opts) ??
    matchPartSheet(rawParts, opts) ??
    matchHistorySheet(entityHistory, opts) ??
    matchPartSheet(entityParts, opts)
  );
}

function computeImpactCounts(sheet: CommitFactSheet) {
  const impact = sheet.impact_eval ?? sheet.impact_vs_eval;
  const changedPkgs = uniqueNonEmpty(impact?.changed_packages);
  const downstreamPkgs = uniqueNonEmpty(impact?.downstream_packages);
  const evaluatedPkgs = uniqueNonEmpty(impact?.evaluated_packages);
  const unevaluatedPackages = uniqueNonEmpty([
    ...(impact?.unevaluated_packages ?? []),
    ...(impact?.unevaluated_changed_packages ?? []),
    ...(impact?.unevaluated_downstream_packages ?? []),
  ]);
  const impactedSize = new Set([...changedPkgs, ...downstreamPkgs]).size;
  const unevaluatedCount = Math.max(unevaluatedPackages.length, sheet.summary?.unevaluated_packages ?? 0);
  const unionFallback = new Set([...evaluatedPkgs, ...unevaluatedPackages]).size;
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
  const unwiredExportsList = (sheet.unwired_exports ?? []).filter((u) => (u.status ?? "unwired") !== "test_only");
  const unwiredExportsCount = Math.max(unwiredExportsList.length, sheet.summary?.unwired_exports ?? 0);
  const unwiredRoutesCount = Math.max((sheet.unwired_routes ?? []).length, sheet.summary?.unwired_routes ?? 0);
  const unwiredSqlCount = Math.max((sheet.unwired_sql ?? []).length, sheet.summary?.unwired_sql ?? 0);
  const unwiredTotal = unwiredExportsCount + unwiredRoutesCount + unwiredSqlCount;
  const claims = sheet.claims ?? sheet.claim_mismatches ?? [];
  const claimsCount = Math.max(claims.length, sheet.summary?.claim_mismatches ?? 0);
  const sideEffects = sheet.side_effects ?? [];
  const sideEffectsCount = Math.max(sideEffects.length, sheet.summary?.side_effect_hits ?? 0);
  const sideEffectCategories = uniqueNonEmpty(sideEffects.map((hit) => hit.category));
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
      impact.unevaluatedCount > 0 || unwiredTotal > 0 || claimsCount > 0 ||
      hasBreaking || sideEffectsCount > 0 || incomplete,
  };
}

function fileDir(normalizedFilePath: string): string {
  const idx = normalizedFilePath.lastIndexOf("/");
  return idx < 0 ? "." : normalizedFilePath.slice(0, idx);
}

function fileMatchesPackage(normalizedFilePath: string, rawPkg: string): boolean {
  const cleanPkg = rawPkg.trim().replace(/^\.?\//, "").replace(/\/+$/, "");
  if (!cleanPkg) return false;
  if (cleanPkg === ".") return !normalizedFilePath.includes("/");
  if (cleanPkg === "./...") return true;
  if (cleanPkg.endsWith("/...")) {
    const prefix = cleanPkg.slice(0, -4);
    return normalizedFilePath === prefix || normalizedFilePath.startsWith(`${prefix}/`);
  }
  return fileDir(normalizedFilePath) === cleanPkg || normalizedFilePath === cleanPkg;
}

function collectClaimFiles(
  sheet: CommitFactSheet,
  digest: FactSheetDigest,
  diffPaths: readonly string[],
  unevaluatedFiles: ReadonlySet<string>,
): Set<string> {
  const out = new Set<string>();
  const diffSet = new Set(diffPaths);
  for (const claim of digest.claims) {
    const explicit = normalizeDiffPath(claim.file ?? claim.path ?? "");
    if (explicit && diffSet.has(explicit)) out.add(explicit);
    const haystack = `${claim.claim ?? ""} ${claim.detail ?? ""}`;
    for (const p of diffPaths) {
      if (haystack.includes(p)) out.add(p);
    }
    if (claim.kind === "api_unchanged_contradicted") {
      for (const ch of sheet.surface?.changes ?? []) {
        if (ch.change === "removed" || ch.change === "signature_changed") {
          const p = normalizeDiffPath(ch.file);
          if (p && diffSet.has(p)) out.add(p);
        }
      }
    }
    if (claim.kind === "broad_test_claim_narrow_eval") {
      for (const p of unevaluatedFiles) out.add(p);
    }
  }
  return out;
}

export function extractFactSheetDiffSets(
  sheet: CommitFactSheet | null | undefined,
  diffPaths: readonly string[],
): FactSheetDiffSets {
  const unwiredFiles = new Set<string>();
  const unevaluatedFiles = new Set<string>();
  const claimFiles = new Set<string>();
  if (!sheet) return { unwiredFiles, unevaluatedFiles, claimFiles, claimMismatchCount: 0 };

  const normalizedDiffPaths = diffPaths.map(normalizeDiffPath).filter(Boolean);
  const digest = summarizeFactSheet(sheet);

  for (const item of sheet.unwired_exports ?? []) {
    if ((item.status ?? "unwired") !== "test_only") {
      const p = normalizeDiffPath(item.file);
      if (p) unwiredFiles.add(p);
    }
  }
  for (const item of [...(sheet.unwired_routes ?? []), ...(sheet.unwired_sql ?? [])]) {
    const p = normalizeDiffPath(item.file);
    if (p) unwiredFiles.add(p);
  }

  const impact = sheet.impact_eval ?? sheet.impact_vs_eval;
  const manifestUneval = new Set((impact?.manifest_changes_unevaluated ?? []).map(normalizeDiffPath).filter(Boolean));
  for (const p of normalizedDiffPaths) {
    if (manifestUneval.has(p) || digest.unevaluatedPackages.some((pkg) => fileMatchesPackage(p, pkg))) {
      unevaluatedFiles.add(p);
    }
  }

  for (const p of collectClaimFiles(sheet, digest, normalizedDiffPaths, unevaluatedFiles)) {
    claimFiles.add(p);
  }
  return { unwiredFiles, unevaluatedFiles, claimFiles, claimMismatchCount: digest.claimsCount };
}

function PassportA0Pill({ digest }: { digest: FactSheetDigest }) {
  const tr = useT();
  const isPartial = digest.unevaluatedCount > 0;
  const title = isPartial && digest.unevaluatedPackages.length > 0
    ? tr("sheet.passport.a0UncoveredTooltip", { packages: digest.unevaluatedPackages.join(", ") })
    : tr("sheet.passport.a0Tooltip", { covered: digest.evaluatedCount, total: digest.impactTotalCount });
  return (
    <Badge variant={isPartial ? "warning" : "success"} mono data-passport-a0={isPartial ? "partial" : "covered"} title={title}>
      {isPartial ? <AlertTriangle className="size-3 shrink-0" aria-hidden="true" /> : <CheckCircle2 className="size-3 shrink-0" aria-hidden="true" />}
      {isPartial
        ? tr("sheet.passport.a0Uncovered", { covered: digest.evaluatedCount, total: digest.impactTotalCount, uncovered: digest.unevaluatedCount })
        : tr("sheet.passport.a0Coverage", { covered: digest.evaluatedCount, total: digest.impactTotalCount })}
    </Badge>
  );
}

function PassportWarningPills({ digest }: { digest: FactSheetDigest }) {
  const tr = useT();
  const claimsTooltip = digest.claims.map((c) => [c.claim, c.detail].filter(Boolean).join(": ")).filter(Boolean).join(" | ");
  return (
    <>
      {digest.unwiredTotal > 0 && (
        <Badge
          variant="warning" mono data-passport-unwired={digest.unwiredTotal}
          title={tr("sheet.passport.unwiredTooltip", { exports: digest.unwiredExportsCount, routes: digest.unwiredRoutesCount, sql: digest.unwiredSqlCount })}
        >
          <Unplug className="size-3 shrink-0" aria-hidden="true" />
          {tr("sheet.passport.unwired", { count: digest.unwiredTotal })}
        </Badge>
      )}
      {digest.claimsCount > 0 && (
        <Badge variant="danger" mono data-passport-claims={digest.claimsCount} title={claimsTooltip || undefined}>
          <FileWarning className="size-3 shrink-0" aria-hidden="true" />
          {tr("sheet.passport.claims", { count: digest.claimsCount })}
        </Badge>
      )}
      {digest.hasBreaking && (
        <Badge variant="danger" mono data-passport-breaking="true">
          <ShieldAlert className="size-3 shrink-0" aria-hidden="true" />
          {tr("sheet.passport.breaking")}
        </Badge>
      )}
      {digest.sideEffectsCount > 0 && (
        <Badge
          variant="warning" mono data-passport-side-effects={digest.sideEffectsCount}
          title={digest.sideEffectCategories.length > 0 ? tr("sheet.passport.sideEffectsTooltip", { categories: digest.sideEffectCategories.join(", ") }) : undefined}
        >
          <Zap className="size-3 shrink-0" aria-hidden="true" />
          {tr("sheet.passport.sideEffects", { count: digest.sideEffectsCount })}
        </Badge>
      )}
      {digest.incomplete && (
        <Badge variant="neutral" mono data-passport-incomplete="true" title={digest.incompleteReason || undefined}>
          {tr("sheet.passport.incomplete")}
        </Badge>
      )}
    </>
  );
}

export interface RunPassportStripProps {
  factSheet: CommitFactSheet | null | undefined;
  testGuardPassed?: boolean | null;
  checkOutcomes?: readonly DeskCheckOutcome[];
  className?: string;
}

export function RunPassportStrip({
  factSheet, testGuardPassed, checkOutcomes, className,
}: RunPassportStripProps) {
  const tr = useT();
  const digest = React.useMemo(() => (factSheet ? summarizeFactSheet(factSheet) : null), [factSheet]);
  if (!digest) return null;

  const outcomesTotal = checkOutcomes?.length ?? 0;
  const outcomesPassed = checkOutcomes?.filter((o) => o.passed).length ?? 0;
  const hasA0Coverage = digest.impactTotalCount > 0 || digest.unevaluatedCount > 0;
  const hasTestGuard = testGuardPassed !== null && testGuardPassed !== undefined;
  const hasAnyPill = hasA0Coverage || hasTestGuard || outcomesTotal > 0 || digest.hasAnyFinding;

  return (
    <div
      data-run-passport-strip="true"
      role="group"
      aria-label={tr("sheet.passport.ariaLabel")}
      className={cn(
        "flex flex-wrap items-center gap-1.5 rounded-xl border border-border-subtle bg-surface-subtle/50 px-2.5 py-1.5",
        className,
      )}
    >
      {hasA0Coverage && <PassportA0Pill digest={digest} />}
      {hasTestGuard && (
        <Badge variant={testGuardPassed ? "success" : "danger"} mono data-passport-test-guard={testGuardPassed ? "pass" : "fail"}>
          {testGuardPassed ? <ShieldCheck className="size-3 shrink-0" aria-hidden="true" /> : <ShieldAlert className="size-3 shrink-0" aria-hidden="true" />}
          {testGuardPassed ? tr("sheet.passport.testGuardPass") : tr("sheet.passport.testGuardFail")}
        </Badge>
      )}
      {outcomesTotal > 0 && (
        <Badge variant={outcomesPassed < outcomesTotal ? "danger" : "neutral"} mono data-passport-checks={`${outcomesPassed}/${outcomesTotal}`}>
          {tr("sheet.passport.checks", { passed: outcomesPassed, total: outcomesTotal })}
        </Badge>
      )}
      <PassportWarningPills digest={digest} />
      {!hasAnyPill && (
        <Badge variant="success" data-passport-clean="true">
          <CheckCircle2 className="size-3 shrink-0" aria-hidden="true" />
          {tr("sheet.passport.clean")}
        </Badge>
      )}
    </div>
  );
}
