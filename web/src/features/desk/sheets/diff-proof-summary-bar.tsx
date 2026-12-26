import {
  AlertTriangle, Bot, Check, ChevronDown, ChevronRight, Filter, MessageSquare, ShieldAlert,
} from "lucide-react";
import * as React from "react";
import { cn } from "@/lib/cn";
import { type Locale, useLocale } from "@/lib/i18n";
import type { DiffContextPocketTab } from "./diff-context-pocket";

export type DiffProofMode = "quiet_green" | "uncertainty";

export type DiffProofReasonKey =
  | "checks_failed" | "high_risk_out_of_plan" | "out_of_plan" | "surviving_mutants"
  | "claim_mismatch" | "unwired" | "unevaluated" | "blind_edit" | "unobserved_diff" | "stale_files";

export type DiffProofReasonTone = "danger" | "warning";

export interface DiffProofReason {
  key: DiffProofReasonKey;
  count: number;
  tone: DiffProofReasonTone;
}

export interface DiffProofSummaryInput {
  checksPassed?: number;
  checksTotal?: number;
  outOfPlanCount?: number;
  highRiskOutOfPlanCount?: number;
  survivingMutantsCount?: number;
  unwiredCount?: number;
  unevaluatedCount?: number;
  claimMismatchCount?: number;
  blindEditCount?: number;
  unobservedDiffCount?: number;
  staleFilesCount?: number;
  notesCount?: number;
  subthreadCount?: number;
}

export interface DiffProofSummary {
  mode: DiffProofMode;
  checksPassed: number;
  checksTotal: number;
  failedChecksCount: number;
  outOfPlanCount: number;
  highRiskOutOfPlanCount: number;
  survivingMutantsCount: number;
  unwiredCount: number;
  unevaluatedCount: number;
  claimMismatchCount: number;
  blindEditCount: number;
  unobservedDiffCount: number;
  staleFilesCount: number;
  notesCount: number;
  subthreadCount: number;
  uncertaintyCount: number;
  hasHighRisk: boolean;
  reasons: DiffProofReason[];
}

export interface DiffProofSummaryLabels {
  barAriaLabel: string;
  quietChecksPrefix: string;
  withinPlan: string;
  onlyUncertainty: string;
  showDetails: string;
  hideDetails: string;
  notesButton: string;
  advisorButton: string;
  reasons: Record<DiffProofReasonKey, string>;
}

export const DIFF_PROOF_SUMMARY_LABELS: Partial<Record<Locale, DiffProofSummaryLabels>> = {
  en: {
    barAriaLabel: "Diff verification summary",
    quietChecksPrefix: "Checks",
    withinPlan: "Within plan",
    onlyUncertainty: "Only uncertainty",
    showDetails: "Details",
    hideDetails: "Hide details",
    notesButton: "Notes",
    advisorButton: "Advisor",
    reasons: {
      checks_failed: "Checks", high_risk_out_of_plan: "High risk", out_of_plan: "Out of plan",
      surviving_mutants: "Surviving mutants", claim_mismatch: "Fact mismatches", unwired: "Unwired",
      unevaluated: "Unchecked", blind_edit: "Unread edits", unobserved_diff: "Unobserved edits",
      stale_files: "Code changed",
    },
  },
  ru: {
    barAriaLabel: "Сводка проверок диффа",
    quietChecksPrefix: "Проверки",
    withinPlan: "В рамках плана",
    onlyUncertainty: "Только неопределённость",
    showDetails: "Детали",
    hideDetails: "Скрыть детали",
    notesButton: "Заметки",
    advisorButton: "Советник",
    reasons: {
      checks_failed: "Проверки", high_risk_out_of_plan: "Высокий риск", out_of_plan: "Вне плана",
      surviving_mutants: "Выжившие мутанты", claim_mismatch: "Расхождения фактов", unwired: "Не подключено",
      unevaluated: "Непроверенные", blind_edit: "Правки без чтения", unobserved_diff: "Правки без следа",
      stale_files: "Код изменился",
    },
  },
};

export function getDiffProofSummaryLabels(locale: Locale): DiffProofSummaryLabels {
  return DIFF_PROOF_SUMMARY_LABELS[locale] ?? DIFF_PROOF_SUMMARY_LABELS.en!;
}

function toCount(value?: number): number {
  return typeof value === "number" && Number.isFinite(value) && value > 0 ? Math.floor(value) : 0;
}

export function deriveDiffProofSummary(input: DiffProofSummaryInput): DiffProofSummary {
  const checksTotal = toCount(input.checksTotal);
  const rawPassed = toCount(input.checksPassed);
  const checksPassed = checksTotal > 0 ? Math.min(rawPassed, checksTotal) : rawPassed;
  const failedChecksCount = checksTotal > 0 ? Math.max(0, checksTotal - checksPassed) : 0;
  const outOfPlanCount = toCount(input.outOfPlanCount);
  const highRiskOutOfPlanCount = toCount(input.highRiskOutOfPlanCount);
  const survivingMutantsCount = toCount(input.survivingMutantsCount);
  const unwiredCount = toCount(input.unwiredCount);
  const unevaluatedCount = toCount(input.unevaluatedCount);
  const claimMismatchCount = toCount(input.claimMismatchCount);
  const blindEditCount = toCount(input.blindEditCount);
  const unobservedDiffCount = toCount(input.unobservedDiffCount);
  const staleFilesCount = toCount(input.staleFilesCount);
  const notesCount = toCount(input.notesCount);
  const subthreadCount = toCount(input.subthreadCount);

  const candidates: Array<[DiffProofReasonKey, number, DiffProofReasonTone]> = [
    ["checks_failed", failedChecksCount, "danger"],
    ["high_risk_out_of_plan", highRiskOutOfPlanCount, "danger"],
    ["out_of_plan", outOfPlanCount, highRiskOutOfPlanCount > 0 ? "danger" : "warning"],
    ["surviving_mutants", survivingMutantsCount, "danger"],
    ["claim_mismatch", claimMismatchCount, "danger"],
    ["unwired", unwiredCount, "warning"],
    ["unevaluated", unevaluatedCount, "warning"],
    ["blind_edit", blindEditCount, "warning"],
    ["unobserved_diff", unobservedDiffCount, "warning"],
    ["stale_files", staleFilesCount, "warning"],
  ];
  const reasons: DiffProofReason[] = candidates
    .filter(([, count]) => count > 0)
    .map(([key, count, tone]) => ({ key, count, tone }));

  const uncertaintyCount =
    failedChecksCount + Math.max(outOfPlanCount, highRiskOutOfPlanCount) + survivingMutantsCount +
    unwiredCount + unevaluatedCount + claimMismatchCount + blindEditCount + unobservedDiffCount + staleFilesCount;

  return {
    mode: uncertaintyCount > 0 ? "uncertainty" : "quiet_green",
    checksPassed, checksTotal, failedChecksCount, outOfPlanCount, highRiskOutOfPlanCount,
    survivingMutantsCount, unwiredCount, unevaluatedCount, claimMismatchCount, blindEditCount,
    unobservedDiffCount, staleFilesCount, notesCount, subthreadCount, uncertaintyCount,
    hasHighRisk: failedChecksCount > 0 || highRiskOutOfPlanCount > 0 || survivingMutantsCount > 0 || claimMismatchCount > 0,
    reasons,
  };
}

function buildTechnicalA0Tooltip(summary: DiffProofSummary): string {
  const parts: string[] = [
    `A0 checks ${summary.checksPassed}/${summary.checksTotal}`,
    summary.mode === "quiet_green" ? "status=clean" : `uncertainty=${summary.uncertaintyCount}`,
  ];
  const pairs: Array<[string, number]> = [
    ["out_of_plan", summary.outOfPlanCount], ["high_risk", summary.highRiskOutOfPlanCount],
    ["mutants", summary.survivingMutantsCount], ["unwired", summary.unwiredCount],
    ["unevaluated", summary.unevaluatedCount], ["claim_mismatch", summary.claimMismatchCount],
    ["blind_edit", summary.blindEditCount], ["unobserved_diff", summary.unobservedDiffCount],
    ["stale_files", summary.staleFilesCount],
  ];
  for (const [key, count] of pairs) {
    if (count > 0) parts.push(`${key}=${count}`);
  }
  return parts.join(" · ");
}

function formatReasonLabel(reason: DiffProofReason, summary: DiffProofSummary, labels: DiffProofSummaryLabels): string {
  return reason.key === "checks_failed"
    ? `${labels.reasons.checks_failed}: ${summary.checksPassed}/${summary.checksTotal}`
    : `${labels.reasons[reason.key]}: ${reason.count}`;
}

function ProofRightControls({
  summary, detailsOpen, onToggleDetails, pocketOpen, activePocketTab, onOpenPocket, labels,
}: {
  summary: DiffProofSummary;
  detailsOpen: boolean;
  onToggleDetails?: () => void;
  pocketOpen: boolean;
  activePocketTab?: DiffContextPocketTab;
  onOpenPocket?: (tab: DiffContextPocketTab) => void;
  labels: DiffProofSummaryLabels;
}) {
  const quietBtnCls =
    "inline-flex h-6 items-center gap-1 rounded-md border border-transparent px-1.5 text-[11px] font-medium text-muted-foreground transition-colors hover:border-border-subtle hover:bg-surface hover:text-foreground cursor-pointer outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)]";

  return (
    <div className="ml-auto flex shrink-0 items-center gap-1">
      {onToggleDetails && (
        <button
          type="button" data-diff-proof-details-toggle="true" aria-expanded={detailsOpen} onClick={onToggleDetails}
          className={cn(quietBtnCls, detailsOpen && "border-border-subtle bg-surface text-foreground")}
        >
          {detailsOpen
            ? <ChevronDown className="size-3 shrink-0" aria-hidden="true" />
            : <ChevronRight className="size-3 shrink-0" aria-hidden="true" />}
          <span>{detailsOpen ? labels.hideDetails : labels.showDetails}</span>
        </button>
      )}
      {onOpenPocket && (
        <>
          <button
            type="button" data-diff-proof-open-notes="true"
            aria-pressed={pocketOpen && activePocketTab === "notes"} onClick={() => onOpenPocket("notes")}
            className={cn(quietBtnCls, pocketOpen && activePocketTab === "notes" && "border-border-strong bg-surface text-foreground")}
          >
            <MessageSquare className="size-3 shrink-0" aria-hidden="true" />
            <span>{labels.notesButton}{summary.notesCount > 0 ? ` (${summary.notesCount})` : ""}</span>
          </button>
          <button
            type="button" data-diff-proof-open-advisor="true"
            aria-pressed={pocketOpen && activePocketTab === "advisor"} onClick={() => onOpenPocket("advisor")}
            className={cn(quietBtnCls, pocketOpen && activePocketTab === "advisor" && "border-l2-border bg-l2-bg/50 text-l2-fg")}
          >
            <Bot className="size-3 shrink-0" aria-hidden="true" />
            <span>{labels.advisorButton}{summary.subthreadCount > 0 ? ` (${summary.subthreadCount})` : ""}</span>
          </button>
        </>
      )}
    </div>
  );
}

function UncertaintyReasonTags({
  summary, tooltip, labels,
}: {
  summary: DiffProofSummary;
  tooltip: string;
  labels: DiffProofSummaryLabels;
}) {
  return (
    <div data-diff-proof-status="uncertainty" title={tooltip} className="flex min-w-0 flex-wrap items-center gap-1.5">
      {summary.hasHighRisk
        ? <ShieldAlert className="size-3.5 shrink-0 text-danger-fg" aria-hidden="true" />
        : <AlertTriangle className="size-3.5 shrink-0 text-warning-fg" aria-hidden="true" />}
      {summary.reasons.map((reason) => (
        <span
          key={reason.key} data-proof-reason={reason.key} data-proof-reason-count={reason.count}
          className={cn(
            "inline-flex h-5 items-center rounded-md border px-1.5 text-[11px] font-medium tabular-nums",
            reason.tone === "danger"
              ? "border-danger-border/80 bg-danger-bg/70 text-danger-fg"
              : "border-warning-border/80 bg-warning-bg/70 text-warning-fg",
          )}
        >
          {formatReasonLabel(reason, summary, labels)}
        </span>
      ))}
    </div>
  );
}

export interface DiffProofSummaryBarProps {
  input?: DiffProofSummaryInput;
  summary?: DiffProofSummary;
  uncertaintyFilterActive?: boolean;
  onToggleUncertaintyFilter?: () => void;
  detailsOpen?: boolean;
  onToggleDetails?: () => void;
  pocketOpen?: boolean;
  activePocketTab?: DiffContextPocketTab;
  onOpenPocket?: (tab: DiffContextPocketTab) => void;
  locale?: Locale;
  className?: string;
}

export function DiffProofSummaryBar({
  input, summary: summaryProp, uncertaintyFilterActive = false, onToggleUncertaintyFilter,
  detailsOpen = false, onToggleDetails, pocketOpen = false, activePocketTab, onOpenPocket,
  locale: localeProp, className,
}: DiffProofSummaryBarProps) {
  const [ctxLocale] = useLocale();
  const labels = getDiffProofSummaryLabels(localeProp ?? ctxLocale);
  const summary = React.useMemo(() => summaryProp ?? deriveDiffProofSummary(input ?? {}), [summaryProp, input]);
  const tooltip = React.useMemo(() => buildTechnicalA0Tooltip(summary), [summary]);

  const rightControls = (
    <ProofRightControls
      summary={summary} detailsOpen={detailsOpen} onToggleDetails={onToggleDetails}
      pocketOpen={pocketOpen} activePocketTab={activePocketTab} onOpenPocket={onOpenPocket} labels={labels}
    />
  );

  if (summary.mode === "quiet_green") {
    const checksText =
      summary.checksTotal > 0
        ? `${labels.quietChecksPrefix} ✓ (${summary.checksPassed}/${summary.checksTotal}) · ${labels.withinPlan}`
        : `${labels.quietChecksPrefix} ✓ · ${labels.withinPlan}`;
    return (
      <section
        aria-label={labels.barAriaLabel} data-diff-proof-bar="true" data-proof-mode="quiet_green" data-uncertainty-count="0"
        className={cn("shrink-0 flex flex-wrap items-center gap-x-2 gap-y-1 border-b border-border-subtle bg-surface-subtle/25 px-3 py-1.5 sm:px-5", className)}
      >
        <span
          data-diff-proof-status="quiet_green" title={tooltip}
          className="inline-flex min-w-0 items-center gap-1.5 text-[11.5px] font-medium text-foreground-secondary tabular-nums"
        >
          <Check className="size-3.5 shrink-0 text-success-fg" aria-hidden="true" />
          <span className="truncate">{checksText}</span>
        </span>
        {rightControls}
      </section>
    );
  }

  return (
    <section
      aria-label={labels.barAriaLabel} data-diff-proof-bar="true" data-proof-mode="uncertainty" data-uncertainty-count={summary.uncertaintyCount}
      className={cn(
        "shrink-0 flex flex-wrap items-center gap-x-2 gap-y-1.5 border-b px-3 py-1.5 sm:px-5",
        summary.hasHighRisk ? "border-danger-border/70 bg-danger-bg/25" : "border-warning-border/70 bg-warning-bg/25",
        className,
      )}
    >
      <UncertaintyReasonTags summary={summary} tooltip={tooltip} labels={labels} />
      {onToggleUncertaintyFilter && (
        <button
          type="button" data-diff-uncertainty-filter="true" aria-pressed={uncertaintyFilterActive} title={tooltip}
          onClick={onToggleUncertaintyFilter}
          className={cn(
            "inline-flex h-6 items-center gap-1.5 rounded-md border px-2 text-[11px] font-medium tabular-nums transition-colors cursor-pointer outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)]",
            uncertaintyFilterActive
              ? "border-border-strong bg-foreground text-surface"
              : "border-border bg-surface text-foreground hover:bg-surface-hover",
          )}
        >
          <Filter className="size-3 shrink-0" aria-hidden="true" />
          <span>{labels.onlyUncertainty} ({summary.uncertaintyCount})</span>
        </button>
      )}
      {rightControls}
    </section>
  );
}
