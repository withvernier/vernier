import {
  AlertTriangle,
  CheckCircle2,
  FileWarning,
  ShieldAlert,
  Unplug,
  Zap,
} from "lucide-react";
import * as React from "react";
import type { DeskCheckOutcome } from "@/api/desk/types";
import { Badge } from "@/components/ui/badge";
import { cn } from "@/lib/cn";
import { useLocale, useT } from "@/lib/i18n";
import { normalizeDiffPath } from "./diff-flow-order";
import {
  type CommitFactSheet,
  type FactSheetDiffSets,
  type FactSheetDigest,
  summarizeFactSheet,
} from "./run-passport-helpers";

export {
  type CommitFactSheet,
  type CommitFactSheetClaimMismatch,
  type CommitFactSheetImpactEval,
  type CommitFactSheetSideEffect,
  type CommitFactSheetSummary,
  type CommitFactSheetSurfaceDelta,
  type CommitFactSheetUnwiredExport,
  type CommitFactSheetUnwiredRoute,
  type CommitFactSheetUnwiredSQL,
  extractEntityFactSheet,
  type FactSheetDiffSets,
  type FactSheetDigest,
  parseCommitFactSheet,
  summarizeFactSheet,
} from "./run-passport-helpers";

function fileDir(normalizedFilePath: string): string {
  const idx = normalizedFilePath.lastIndexOf("/");
  return idx < 0 ? "." : normalizedFilePath.slice(0, idx);
}

function fileMatchesPackage(
  normalizedFilePath: string,
  rawPkg: string,
): boolean {
  const trimmed = rawPkg.trim();
  if (!trimmed) return false;
  if (trimmed === "." || trimmed === "./") {
    return !normalizedFilePath.includes("/");
  }
  const cleanPkg = trimmed.replace(/^(?:\.\/|\/)+/, "").replace(/\/+$/, "");
  if (!cleanPkg) return false;
  if (cleanPkg === ".") return !normalizedFilePath.includes("/");
  if (cleanPkg === "...") return true;
  if (cleanPkg.endsWith("/...")) {
    const prefix = cleanPkg.slice(0, -4);
    if (!prefix || prefix === ".") return true;
    return (
      normalizedFilePath === prefix ||
      normalizedFilePath.startsWith(`${prefix}/`)
    );
  }
  return (
    fileDir(normalizedFilePath) === cleanPkg || normalizedFilePath === cleanPkg
  );
}

const PATH_TOKEN_CHAR_RE = /[\p{L}\p{N}_\-/\\]/u;

function isPathBoundaryBefore(text: string, start: number): boolean {
  if (start === 0) return true;
  const prev = text[start - 1];
  if (prev === "/" && start >= 2 && text[start - 2] === ".") {
    return (
      start === 2 ||
      (!PATH_TOKEN_CHAR_RE.test(text[start - 3]) && text[start - 3] !== ".")
    );
  }
  return prev !== "." && !PATH_TOKEN_CHAR_RE.test(prev);
}

function isPathBoundaryAfter(text: string, end: number): boolean {
  if (end >= text.length) return true;
  const next = text[end];
  if (next === ".") {
    return (
      end + 1 >= text.length ||
      (!PATH_TOKEN_CHAR_RE.test(text[end + 1]) && text[end + 1] !== ".")
    );
  }
  return !PATH_TOKEN_CHAR_RE.test(next);
}

function textMentionsPath(haystack: string, path: string): boolean {
  if (!haystack || !path) return false;
  let from = 0;
  while (from <= haystack.length - path.length) {
    const idx = haystack.indexOf(path, from);
    if (idx < 0) return false;
    if (
      isPathBoundaryBefore(haystack, idx) &&
      isPathBoundaryAfter(haystack, idx + path.length)
    ) {
      return true;
    }
    from = idx + 1;
  }
  return false;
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
      if (textMentionsPath(haystack, p)) out.add(p);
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
  if (!sheet) {
    return {
      unwiredFiles,
      unevaluatedFiles,
      claimFiles,
      claimMismatchCount: 0,
    };
  }

  const normalizedDiffPaths = diffPaths.map(normalizeDiffPath).filter(Boolean);
  const digest = summarizeFactSheet(sheet);

  for (const item of sheet.unwired_exports ?? []) {
    if ((item.status ?? "unwired") !== "test_only") {
      const p = normalizeDiffPath(item.file);
      if (p) unwiredFiles.add(p);
    }
  }
  for (const item of [
    ...(sheet.unwired_routes ?? []),
    ...(sheet.unwired_sql ?? []),
  ]) {
    const p = normalizeDiffPath(item.file);
    if (p) unwiredFiles.add(p);
  }

  const impact = sheet.impact_eval ?? sheet.impact_vs_eval;
  const manifestUneval = new Set(
    (impact?.manifest_changes_unevaluated ?? [])
      .map(normalizeDiffPath)
      .filter(Boolean),
  );
  for (const p of normalizedDiffPaths) {
    if (
      manifestUneval.has(p) ||
      digest.unevaluatedPackages.some((pkg) => fileMatchesPackage(p, pkg))
    ) {
      unevaluatedFiles.add(p);
    }
  }

  for (const p of collectClaimFiles(
    sheet,
    digest,
    normalizedDiffPaths,
    unevaluatedFiles,
  )) {
    claimFiles.add(p);
  }
  return {
    unwiredFiles,
    unevaluatedFiles,
    claimFiles,
    claimMismatchCount: digest.claimsCount,
  };
}

function formatPassportChecksLabel(
  digest: FactSheetDigest,
  isPartial: boolean,
  locale: string,
  tr: ReturnType<typeof useT>,
): string {
  const base = tr("sheet.passport.checks", {
    passed: digest.evaluatedCount,
    total: digest.impactTotalCount,
  });
  if (!isPartial) return base;
  if (locale === "ru") {
    return `${base} (не проверено: ${digest.unevaluatedCount})`;
  }
  if (locale === "en") {
    return `${base} (unchecked: ${digest.unevaluatedCount})`;
  }
  const localized = tr("sheet.passport.a0Uncovered", {
    covered: digest.evaluatedCount,
    total: digest.impactTotalCount,
    uncovered: digest.unevaluatedCount,
  });
  return localized.replace(/^A0\s*[:：]\s*\d+\/\d+/i, base);
}

function PassportA0Pill({ digest }: { digest: FactSheetDigest }) {
  const tr = useT();
  const [locale] = useLocale();
  const isPartial = digest.unevaluatedCount > 0;
  const rawTooltip =
    isPartial && digest.unevaluatedPackages.length > 0
      ? tr("sheet.passport.a0UncoveredTooltip", {
          packages: digest.unevaluatedPackages.join(", "),
        })
      : tr("sheet.passport.a0Tooltip", {
          covered: digest.evaluatedCount,
          total: digest.impactTotalCount,
        });
  const title = /\bA0\b/.test(rawTooltip) ? rawTooltip : `A0 · ${rawTooltip}`;
  const label = formatPassportChecksLabel(digest, isPartial, locale, tr);
  return (
    <Badge
      variant={isPartial ? "warning" : "success"}
      mono
      data-passport-a0={isPartial ? "partial" : "covered"}
      title={title}
    >
      {isPartial ? (
        <AlertTriangle className="size-3 shrink-0" aria-hidden="true" />
      ) : (
        <CheckCircle2 className="size-3 shrink-0" aria-hidden="true" />
      )}
      {label}
    </Badge>
  );
}

function PassportWarningPills({ digest }: { digest: FactSheetDigest }) {
  const tr = useT();
  const claimsTooltip = digest.claims
    .map((c) => [c.claim, c.detail].filter(Boolean).join(": "))
    .filter(Boolean)
    .join(" | ");
  return (
    <>
      {digest.unwiredTotal > 0 && (
        <Badge
          variant="warning"
          mono
          data-passport-unwired={digest.unwiredTotal}
          title={tr("sheet.passport.unwiredTooltip", {
            exports: digest.unwiredExportsCount,
            routes: digest.unwiredRoutesCount,
            sql: digest.unwiredSqlCount,
          })}
        >
          <Unplug className="size-3 shrink-0" aria-hidden="true" />
          {tr("sheet.passport.unwired", { count: digest.unwiredTotal })}
        </Badge>
      )}
      {digest.claimsCount > 0 && (
        <Badge
          variant="danger"
          mono
          data-passport-claims={digest.claimsCount}
          title={claimsTooltip || undefined}
        >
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
          variant="warning"
          mono
          data-passport-side-effects={digest.sideEffectsCount}
          title={
            digest.sideEffectCategories.length > 0
              ? tr("sheet.passport.sideEffectsTooltip", {
                  categories: digest.sideEffectCategories.join(", "),
                })
              : undefined
          }
        >
          <Zap className="size-3 shrink-0" aria-hidden="true" />
          {tr("sheet.passport.sideEffects", {
            count: digest.sideEffectsCount,
          })}
        </Badge>
      )}
      {digest.incomplete && (
        <Badge
          variant="neutral"
          mono
          data-passport-incomplete="true"
          title={digest.incompleteReason || undefined}
        >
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
  factSheet,
  testGuardPassed,
  checkOutcomes,
  className,
}: RunPassportStripProps) {
  const tr = useT();
  const [locale] = useLocale();
  const digest = React.useMemo(
    () => (factSheet ? summarizeFactSheet(factSheet) : null),
    [factSheet],
  );
  if (!digest) return null;

  const outcomesTotal = checkOutcomes?.length ?? 0;
  const outcomesPassed = checkOutcomes?.filter((o) => o.passed).length ?? 0;
  const hasA0Coverage =
    digest.impactTotalCount > 0 || digest.unevaluatedCount > 0;
  const showTestGuardFailure = testGuardPassed === false;
  const testGuardFailLabel =
    locale === "ru"
      ? "Контроль тестов"
      : locale === "en"
        ? "Test guard"
        : tr("sheet.passport.testGuardFail");
  const hasAnyPill =
    hasA0Coverage ||
    showTestGuardFailure ||
    outcomesTotal > 0 ||
    digest.hasAnyFinding;

  return (
    <div
      data-run-passport-strip="true"
      role="group"
      aria-label={tr("sheet.passport.ariaLabel")}
      title={
        testGuardPassed === true
          ? tr("sheet.passport.testGuardPass")
          : undefined
      }
      className={cn(
        "flex flex-wrap items-center gap-1.5 rounded-xl border border-border-subtle bg-surface-subtle/50 px-2.5 py-1.5",
        className,
      )}
    >
      {hasA0Coverage && <PassportA0Pill digest={digest} />}
      {showTestGuardFailure && (
        <Badge
          variant="danger"
          data-passport-test-guard="fail"
          title={tr("sheet.passport.testGuardFail")}
        >
          <ShieldAlert className="size-3 shrink-0" aria-hidden="true" />
          {testGuardFailLabel}
        </Badge>
      )}
      {outcomesTotal > 0 && (
        <Badge
          variant={outcomesPassed < outcomesTotal ? "danger" : "neutral"}
          mono
          data-passport-checks={`${outcomesPassed}/${outcomesTotal}`}
        >
          {tr("sheet.passport.checks", {
            passed: outcomesPassed,
            total: outcomesTotal,
          })}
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
