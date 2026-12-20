import type { DeskCheckOutcome } from "@/api/desk/types";
import type { summarizeProof } from "@/features/task-timeline/review-proof";
import { plural, type useT } from "@/lib/i18n";
import { parsePlanRows } from "@/lib/plan-rows";
import type { StreamEntity } from "@/lib/stream-items";
import { stripMarkdownInline } from "@/lib/strip-markdown";
import { resolveTaskReviewContexts } from "./entity-provenance-footer";
import {
  formatArtifactCaption,
  isA4DiagnosticArtifact,
  type ReviewArtifact,
} from "./review-artifacts-model";

const GIT_COMMIT_SHA_RE = /^[0-9a-f]{7,40}$/i;

export interface UnifiedCheckItem {
  scenario: string;
  state: string;
  commitSha?: string;
  treeSha?: string;
  outcome?: DeskCheckOutcome;
  artifact?: ReviewArtifact;
}

export interface UnifiedCheckSummaryData {
  unifiedRows: UnifiedCheckItem[];
  diagnosticLogs: ReviewArtifact[];
  extraLogs: ReviewArtifact[];
  hasA4Failure: boolean;
  passedChecks: number;
  failedChecksCount: number;
  totalChecks: number;
  hasExplicitFailure: boolean;
}

export function formatDurationHuman(ms?: number | null): string {
  if (!ms || ms <= 0) return "";
  if (ms < 1000) return `${Math.round(ms)} мс`;
  return `${(ms / 1000).toFixed(1)} с`;
}

export function splitFilePath(filePath: string): { name: string; dir: string } {
  const clean = filePath.replace(/^\.?\//, "");
  const idx = clean.lastIndexOf("/");
  if (idx < 0) return { name: clean, dir: "" };
  return { name: clean.slice(idx + 1), dir: clean.slice(0, idx) };
}

export function formatMergeModeLabel(mode?: string | null): string {
  const m = (mode || "fast_forward").trim().toLowerCase();
  if (m === "fast_forward" || m === "ff") return "fast-forward";
  if (m === "three_way" || m === "3way" || m === "merge") return "3-way";
  return m.replace(/_/g, "-");
}

function isRealCommitSha(value?: string | null): boolean {
  const trimmed = (value ?? "").trim();
  return Boolean(trimmed && GIT_COMMIT_SHA_RE.test(trimmed));
}

function isPlanBodyText(value?: string | null): boolean {
  const trimmed = (value ?? "").trim();
  if (!trimmed) return false;
  if (parsePlanRows(trimmed)) return true;
  return trimmed.startsWith("[{") && trimmed.includes('"Paths"');
}

export function formatHonestScopeCount(
  realDiffFilesCount: number,
  rawPaths: readonly string[],
  tr: ReturnType<typeof useT>,
): string | null {
  if (realDiffFilesCount > 0) {
    return plural(realDiffFilesCount, {
      one: tr("sheet.filesCountOne"),
      few: tr("sheet.filesCountFew"),
      many: tr("sheet.filesCountMany"),
      other: tr("sheet.filesCountMany"),
    });
  }
  const cleaned = rawPaths.map((p) => p.trim()).filter(Boolean);
  if (cleaned.length === 0) return null;
  const dirCount = cleaned.filter((p) => p.endsWith("/")).length;
  if (dirCount === cleaned.length) {
    return plural(cleaned.length, {
      one: tr("sheet.dirsCountOne"),
      few: tr("sheet.dirsCountFew"),
      many: tr("sheet.dirsCountMany"),
      other: tr("sheet.dirsCountMany"),
    });
  }
  return plural(cleaned.length, {
    one: tr("sheet.planPathsCountOne"),
    few: tr("sheet.planPathsCountFew"),
    many: tr("sheet.planPathsCountMany"),
    other: tr("sheet.planPathsCountMany"),
  });
}

export function hasWorkResultContent(entity: StreamEntity): boolean {
  if (entity.kind === "group") return false;
  const ctx = resolveTaskReviewContexts(entity);
  const hasPartResult = entity.parts.some(
    (p) =>
      p.key.trim().toLowerCase() !== "plan" &&
      (Boolean(p.body?.trim() && !isPlanBodyText(p.body)) ||
        p.state.toLowerCase() === "accepted" ||
        p.state.toLowerCase() === "approved" ||
        p.state.toLowerCase() === "review" ||
        p.state.toLowerCase() === "review_pending" ||
        (p.testGuardPassed !== null && p.testGuardPassed !== undefined)),
  );
  const hasResultHistory = entity.history.some(
    (h) =>
      Boolean(h.key && h.key.trim().toLowerCase() !== "plan") &&
      Boolean(
        isRealCommitSha(h.commitSha) ||
          h.evidence?.length ||
          h.checkOutcomes?.length ||
          h.decision,
      ),
  );
  const hasNonPlanReviewItem = Boolean(
    entity.reviewItem &&
      ((entity.reviewItem.evidence?.length ?? 0) > 0 ||
        (Boolean(entity.reviewItem.body?.trim()) &&
          !isPlanBodyText(entity.reviewItem.body) &&
          Boolean(entity.part && entity.part.toLowerCase() !== "plan"))),
  );
  return Boolean(
    hasPartResult ||
      hasResultHistory ||
      ctx.requestIds.length > 0 ||
      hasNonPlanReviewItem ||
      Boolean(entity.liveRef?.merge),
  );
}

function resolveResultCheckCounts(
  entity: StreamEntity,
  latestReview: StreamEntity["history"][number] | undefined,
): { checksPassed: number; checksTotal: number } {
  const evidenceItems = entity.reviewItem?.evidence?.length
    ? entity.reviewItem.evidence
    : entity.liveRef?.evidence?.length
      ? entity.liveRef.evidence
      : latestReview?.evidence ?? [];
  const checkOutcomes = latestReview?.checkOutcomes ?? [];

  if (checkOutcomes.length > 0) {
    return {
      checksTotal: checkOutcomes.length,
      checksPassed: checkOutcomes.filter((c) => c.passed).length,
    };
  }
  if (evidenceItems.length > 0) {
    return {
      checksTotal: evidenceItems.length,
      checksPassed: evidenceItems.filter((e) => e.status === "passed").length,
    };
  }
  return { checksPassed: 0, checksTotal: 0 };
}

function resolveResultStatusFlags(
  entity: StreamEntity,
  latestReview: StreamEntity["history"][number] | undefined,
) {
  const isMergeDue = Boolean(
    entity.liveRef?.merge && entity.isPending && !entity.closedStatus,
  );
  const isInReview =
    !isMergeDue &&
    entity.isPending &&
    !entity.closedStatus &&
    (entity.state === "result_review" ||
      entity.state === "review" ||
      entity.state === "review_pending" ||
      Boolean(entity.liveRef?.partKey));
  const decision =
    latestReview?.decision ||
    (entity.state === "evidence_complete" ||
    entity.state === "done" ||
    entity.state === "merged"
      ? "approved"
      : "");
  const isAccepted =
    !isInReview &&
    (decision === "approve" ||
      decision === "approved" ||
      entity.state === "evidence_complete" ||
      entity.state === "done" ||
      entity.state === "merged");
  return { decision, isMergeDue, isInReview, isAccepted };
}

export function resolveLatestResultMeta(entity: StreamEntity) {
  const resultParts = entity.parts.filter(
    (p) => p.key.trim().toLowerCase() !== "plan",
  );
  const latestPart =
    [...resultParts].reverse().find((p) => Boolean(p.body?.trim())) ??
    resultParts[0];
  const resultHistory = [...entity.history]
    .filter((h) => Boolean(h.key && h.key.trim().toLowerCase() !== "plan"))
    .sort((a, b) => b.id - a.id);
  const latestReview = resultHistory[0];

  const commitSha =
    (isRealCommitSha(latestReview?.commitSha) ? latestReview?.commitSha : "") ||
    (isRealCommitSha(entity.liveRef?.merge?.sha)
      ? entity.liveRef?.merge?.sha
      : "") ||
    (isRealCommitSha(entity.sha) ? entity.sha : "") ||
    "";
  const branch =
    entity.liveRef?.merge?.source ||
    entity.runs[0]?.branch ||
    entity.branch ||
    "";

  const candidateSummaries = [
    latestPart?.body?.trim(),
    entity.reviewItem?.body?.trim(),
    latestReview?.reason?.trim(),
  ].filter((s): s is string => Boolean(s && !isPlanBodyText(s)));
  const rawSummary = candidateSummaries[0] ?? "";
  const summary = stripMarkdownInline(rawSummary);

  const { checksPassed, checksTotal } = resolveResultCheckCounts(
    entity,
    latestReview,
  );
  const guardPassed =
    latestPart?.testGuardPassed ??
    latestReview?.guardPassed ??
    (entity.parts.some((p) => p.testGuardPassed === false)
      ? false
      : entity.parts.some((p) => p.testGuardPassed === true)
        ? true
        : null);
  const { decision, isMergeDue, isInReview, isAccepted } =
    resolveResultStatusFlags(entity, latestReview);

  const rawPaths =
    latestPart?.paths?.length
      ? latestPart.paths
      : entity.paths.length
        ? entity.paths
        : entity.openspecFiles.map((f) => f.path);

  return {
    latestPart,
    latestReview,
    commitSha,
    branch,
    summary,
    rawSummary,
    checksPassed,
    checksTotal,
    guardPassed,
    decision,
    isMergeDue,
    isInReview,
    isAccepted,
    rawPaths,
    filePathsCount: rawPaths.length,
  };
}

export type LatestResultMeta = ReturnType<typeof resolveLatestResultMeta>;

export function matchArtifactForCheck(
  scenario: string,
  primaryLogs: readonly ReviewArtifact[],
  usedIds: Set<number>,
  totalChecks: number,
): ReviewArtifact | undefined {
  const normScenario = scenario.trim().toLowerCase();
  if (normScenario) {
    const byCaption = primaryLogs.find(
      (a) =>
        !usedIds.has(a.id) && a.caption.toLowerCase().includes(normScenario),
    );
    if (byCaption) {
      usedIds.add(byCaption.id);
      return byCaption;
    }
  }
  if (totalChecks === 1) {
    const single = primaryLogs.find((a) => !usedIds.has(a.id));
    if (single) {
      usedIds.add(single.id);
      return single;
    }
  }
  return undefined;
}

export function matchOutcomeForCheck(
  scenario: string,
  outcomes: readonly DeskCheckOutcome[],
  totalChecks: number,
): DeskCheckOutcome | undefined {
  const normScenario = scenario.trim().toLowerCase();
  if (normScenario) {
    const exact = outcomes.find(
      (o) =>
        o.check_key.trim().toLowerCase() === normScenario ||
        normScenario.includes(o.check_key.trim().toLowerCase()),
    );
    if (exact) return exact;
  }
  return totalChecks === 1 && outcomes.length === 1 ? outcomes[0] : undefined;
}

export function buildUnifiedCheckSummary({
  summarized,
  primaryLogs,
  effectiveOutcomes,
  commitSha,
  expectedTreeSha,
  guardPassed,
}: {
  summarized: ReturnType<typeof summarizeProof>;
  primaryLogs: readonly ReviewArtifact[];
  effectiveOutcomes: readonly DeskCheckOutcome[];
  commitSha: string;
  expectedTreeSha?: string;
  guardPassed: boolean | null;
}): UnifiedCheckSummaryData {
  const usedIds = new Set<number>();
  const unifiedRows: UnifiedCheckItem[] = summarized.rows.map(
    ({ row, state }) => ({
      scenario: row.scenario,
      state,
      commitSha: row.sha || commitSha,
      treeSha: row.tree_sha || expectedTreeSha,
      outcome: matchOutcomeForCheck(
        row.scenario,
        effectiveOutcomes,
        summarized.rows.length,
      ),
      artifact: matchArtifactForCheck(
        row.scenario,
        primaryLogs,
        usedIds,
        summarized.rows.length,
      ),
    }),
  );
  const diagnosticLogs: ReviewArtifact[] = [];
  const extraLogs: ReviewArtifact[] = [];
  for (const item of primaryLogs) {
    if (usedIds.has(item.id)) continue;
    const verdict = formatArtifactCaption(item.caption).verdict;
    if (isA4DiagnosticArtifact(item) || verdict === "fail") {
      diagnosticLogs.push(item);
    } else {
      extraLogs.push(item);
    }
  }

  const hasGuardRow = guardPassed !== null;
  const hasA4Failure = diagnosticLogs.length > 0;
  const passedChecks = summarized.passed + (guardPassed === true ? 1 : 0);
  const failedScenarioChecks = unifiedRows.filter(
    (r) => r.state !== "passed",
  ).length;
  const failedGuardChecks = guardPassed === false ? 1 : 0;
  const failedChecksCount =
    failedScenarioChecks + failedGuardChecks + (hasA4Failure ? 1 : 0);
  const totalChecks =
    unifiedRows.length + (hasGuardRow ? 1 : 0) + (hasA4Failure ? 1 : 0);
  const hasExplicitFailure =
    hasA4Failure ||
    failedGuardChecks > 0 ||
    unifiedRows.some((r) => r.state === "failed" || r.state === "dirty");

  return {
    unifiedRows,
    diagnosticLogs,
    extraLogs,
    hasA4Failure,
    passedChecks,
    failedChecksCount,
    totalChecks,
    hasExplicitFailure,
  };
}

export function formatChecksBadgeLabel(
  passedChecks: number,
  failedChecksCount: number,
  totalChecks: number,
  tr: ReturnType<typeof useT>,
): string {
  if (failedChecksCount > 0) {
    return [
      passedChecks > 0
        ? tr("sheet.resultChecksPassedOnly", { passed: passedChecks })
        : "",
      plural(failedChecksCount, {
        one: tr("sheet.resultChecksErrorsOne"),
        few: tr("sheet.resultChecksErrorsFew"),
        many: tr("sheet.resultChecksErrorsMany"),
        other: tr("sheet.resultChecksErrorsMany"),
      }),
    ]
      .filter(Boolean)
      .join(" · ");
  }
  return tr("sheet.resultChecksPassedRatio", {
    passed: passedChecks,
    total: totalChecks,
  });
}
