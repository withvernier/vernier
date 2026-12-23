import {
  CheckCircle2,
  ChevronRight,
  CircleAlert,
  ShieldCheck,
  XCircle,
} from "lucide-react";
import * as React from "react";
import type { DeskCheckOutcome } from "@/api/desk/types";
import { DisclosureSection } from "@/components/ui/disclosure-section";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import { proofLabels } from "@/features/task-timeline/review-proof-labels";
import { cn } from "@/lib/cn";
import { getLocale, type Locale, plural, useLocale, useT } from "@/lib/i18n";
import {
  formatChecksBadgeLabel,
  formatDurationHuman,
  type UnifiedCheckSummaryData,
} from "./result-summary-helpers";
import { QuietTerminalPanel } from "./result-terminal-panel";
import {
  formatA4DiagnosticCaption,
  formatArtifactBytes,
  formatArtifactCaption,
  resolveExpectedTreeSha,
  type ReviewArtifact,
} from "./review-artifacts-model";

const LazyArtifactLogItem = React.lazy(() =>
  import("./review-artifacts-panel").then((m) => ({ default: m.ArtifactLogItem })),
);
const LazyReviewArtifactsPanel = React.lazy(() =>
  import("./review-artifacts-panel").then((m) => ({ default: m.ReviewArtifactsPanel })),
);

interface CheckSectionLabels {
  harnessTag: string;
  guardZeroFindings: string;
  guardFindingsDetected: string;
}

const DEFAULT_CHECK_LABELS: CheckSectionLabels = {
  harnessTag: "Harness",
  guardZeroFindings: "0 findings",
  guardFindingsDetected: "findings detected",
};

const CHECK_LABELS_BY_LOCALE: Partial<Record<Locale, CheckSectionLabels>> = {
  en: DEFAULT_CHECK_LABELS,
  ru: {
    harnessTag: "Харнес",
    guardZeroFindings: "0 замечаний",
    guardFindingsDetected: "обнаружены замечания",
  },
};

function resolveCheckLabels(locale: Locale = getLocale()): CheckSectionLabels {
  return CHECK_LABELS_BY_LOCALE[locale] ?? DEFAULT_CHECK_LABELS;
}

function resolveCheckRowMeta(
  outcome?: DeskCheckOutcome,
  artifact?: ReviewArtifact,
  locale?: Locale,
) {
  const labels = resolveCheckLabels(locale);
  const sourceTag =
    artifact?.provenance === "harness_captured"
      ? labels.harnessTag
      : outcome?.source === "evaluate"
        ? "evaluate"
        : outcome?.source === "pair_finish"
          ? "pair"
          : undefined;
  const durationText = formatDurationHuman(outcome?.duration_ms, locale);
  const exitText =
    outcome && outcome.source !== "pair_finish"
      ? `exit ${outcome.exit_code}`
      : undefined;
  const sizeText =
    artifact && artifact.size_bytes > 0
      ? formatArtifactBytes(artifact.size_bytes, locale)
      : undefined;
  return { sourceTag, durationText, exitText, sizeText };
}

export function UnifiedCheckRow({
  scenario,
  state,
  commitSha,
  treeSha,
  outcome,
  artifact,
}: {
  scenario: string;
  state: string;
  commitSha?: string;
  treeSha?: string;
  outcome?: DeskCheckOutcome;
  artifact?: ReviewArtifact;
}) {
  const [locale] = useLocale();
  const [open, setOpen] = React.useState(false);
  const ok = state === "passed";
  const danger = state === "failed" || state === "dirty";
  const Icon = ok ? CheckCircle2 : danger ? XCircle : CircleAlert;
  const { sourceTag, durationText, exitText, sizeText } = resolveCheckRowMeta(
    outcome,
    artifact,
    locale,
  );

  return (
    <div data-unified-check-row="true" data-proof-state={state}>
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        aria-expanded={open}
        className="flex w-full items-center justify-between gap-3 px-3.5 py-2.5 text-left transition-colors hover:bg-surface-hover/45 cursor-pointer"
      >
        <div className="flex min-w-0 flex-1 items-center gap-2">
          <Icon
            className={cn(
              "size-4 shrink-0",
              ok
                ? "text-success-fg"
                : danger
                  ? "text-danger-fg"
                  : "text-warning-fg",
            )}
          />
          <span className="min-w-0 truncate font-mono text-[12px] font-medium text-foreground">
            {scenario}
          </span>
          {sourceTag && (
            <span className="inline-flex h-5 shrink-0 items-center rounded-md border border-border-subtle bg-surface-subtle/70 px-1.5 text-[10.5px] font-medium leading-none text-muted-foreground">
              {sourceTag}
            </span>
          )}
        </div>
        <div className="flex shrink-0 items-center gap-1.5 font-mono text-[11px] text-muted-foreground tabular-nums">
          {durationText && <span>{durationText}</span>}
          {durationText && (exitText || sizeText) && (
            <span className="opacity-45" aria-hidden="true">
              ·
            </span>
          )}
          {exitText && (
            <span
              className={cn(
                outcome?.exit_code === 0
                  ? "text-muted-foreground"
                  : "text-danger-fg",
              )}
            >
              {exitText}
            </span>
          )}
          {exitText && sizeText && (
            <span className="opacity-45" aria-hidden="true">
              ·
            </span>
          )}
          {sizeText && <span>{sizeText}</span>}
          <ChevronRight
            className={cn(
              "ml-0.5 size-3.5 shrink-0 text-muted-foreground transition-transform duration-150",
              open && "rotate-90",
            )}
          />
        </div>
      </button>

      <SmoothCollapse open={open}>
        <div className="px-3.5 pb-3 pt-1">
          <QuietTerminalPanel
            artifact={artifact}
            open={open}
            commitSha={commitSha}
            treeSha={treeSha}
          />
        </div>
      </SmoothCollapse>
    </div>
  );
}

export function TestGuardCheckRow({ passed }: { passed: boolean }) {
  const [locale] = useLocale();
  const labels = proofLabels[locale];
  const checkLabels = resolveCheckLabels(locale);
  return (
    <div
      data-unified-check-row="test-guard"
      className="flex items-center justify-between gap-3 px-3.5 py-2.5"
    >
      <div className="flex min-w-0 items-center gap-2">
        <ShieldCheck
          className={cn(
            "size-4 shrink-0",
            passed ? "text-success-fg" : "text-danger-fg",
          )}
        />
        <span className="font-mono text-[12px] font-medium text-foreground">
          test-guard
        </span>
        <span className="truncate text-xs text-muted-foreground">
          {passed
            ? checkLabels.guardZeroFindings
            : checkLabels.guardFindingsDetected}
        </span>
      </div>
      <span
        className={cn(
          "inline-flex h-5 shrink-0 items-center rounded-md border px-1.5 text-[11px] font-medium leading-none",
          passed
            ? "border-success-border/65 bg-success-bg/50 text-success-fg"
            : "border-danger-border/75 bg-danger-bg/50 text-danger-fg",
        )}
      >
        {passed ? labels.passed : labels.failed}
      </span>
    </div>
  );
}

function DiagnosticArtifactRow({ artifact }: { artifact: ReviewArtifact }) {
  const [locale] = useLocale();
  const [open, setOpen] = React.useState(false);
  const info = formatA4DiagnosticCaption(artifact.caption, artifact.tree_sha);
  const sizeText =
    artifact.size_bytes > 0 ? formatArtifactBytes(artifact.size_bytes, locale) : undefined;
  return (
    <div data-diagnostic-log-row={artifact.id} data-proof-state="failed">
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        aria-expanded={open}
        className="flex w-full items-center justify-between gap-3 rounded-lg px-2.5 py-2 text-left transition-colors hover:bg-danger-bg/20 cursor-pointer"
      >
        <div className="flex min-w-0 flex-1 items-center gap-2">
          <XCircle className="size-3.5 shrink-0 text-danger-fg" />
          <span className="min-w-0 truncate text-[12px] font-medium text-foreground">
            {info.title}
          </span>
        </div>
        <div className="flex shrink-0 items-center gap-1.5 font-mono text-[11px] text-muted-foreground tabular-nums">
          {info.exitCode && <span className="text-danger-fg">{info.exitCode}</span>}
          {info.exitCode && (info.tree || sizeText) && (
            <span className="opacity-45" aria-hidden="true">
              ·
            </span>
          )}
          {info.tree && <span>{info.tree}</span>}
          {info.tree && sizeText && (
            <span className="opacity-45" aria-hidden="true">
              ·
            </span>
          )}
          {sizeText && <span>{sizeText}</span>}
          <ChevronRight
            className={cn(
              "ml-0.5 size-3.5 shrink-0 text-muted-foreground transition-transform duration-150",
              open && "rotate-90",
            )}
          />
        </div>
      </button>
      <SmoothCollapse open={open}>
        <div className="px-2.5 pb-2.5 pt-1">
          <QuietTerminalPanel
            artifact={artifact}
            open={open}
            treeSha={artifact.tree_sha}
          />
        </div>
      </SmoothCollapse>
    </div>
  );
}

export function A4MergeCheckRow({ logs }: { logs: readonly ReviewArtifact[] }) {
  const tr = useT();
  const [open, setOpen] = React.useState(false);
  if (logs.length === 0) return null;
  const attemptsText =
    logs.length > 1
      ? plural(logs.length, {
          one: tr("sheet.resultA4AttemptsOne"),
          few: tr("sheet.resultA4AttemptsFew"),
          many: tr("sheet.resultA4AttemptsMany"),
          other: tr("sheet.resultA4AttemptsMany"),
        })
      : undefined;

  return (
    <div
      data-unified-check-row="a4-merge-check"
      data-a4-diagnostics-section="true"
      data-a4-diagnostics-count={logs.length}
      data-proof-state="failed"
    >
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        aria-expanded={open}
        className="flex w-full items-center justify-between gap-3 px-3.5 py-2.5 text-left transition-colors hover:bg-surface-hover/45 cursor-pointer"
      >
        <div className="flex min-w-0 flex-1 items-center gap-2">
          <XCircle className="size-4 shrink-0 text-danger-fg" />
          <span className="min-w-0 truncate text-[12.5px] font-medium text-foreground">
            {tr("sheet.resultA4RowTitle")}
          </span>
          {attemptsText && (
            <span className="shrink-0 font-mono text-[11px] text-muted-foreground tabular-nums">
              {attemptsText}
            </span>
          )}
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          <span className="inline-flex h-5 items-center rounded-md border border-danger-border/75 bg-danger-bg/50 px-1.5 text-[11px] font-medium leading-none text-danger-fg">
            {tr("sheet.resultCheckErrorBadge")}
          </span>
          <ChevronRight
            className={cn(
              "size-3.5 shrink-0 text-muted-foreground transition-transform duration-150",
              open && "rotate-90",
            )}
          />
        </div>
      </button>

      <SmoothCollapse open={open}>
        <div className="px-3.5 pb-3 pt-1">
          {logs.length === 1 ? (
            <QuietTerminalPanel
              artifact={logs[0]}
              open={open}
              treeSha={logs[0]?.tree_sha}
            />
          ) : (
            <div className="divide-y divide-border/50 rounded-lg border border-border/60 bg-surface/75 px-1 py-0.5">
              {logs.map((logItem) => (
                <DiagnosticArtifactRow key={logItem.id} artifact={logItem} />
              ))}
            </div>
          )}
        </div>
      </SmoothCollapse>
    </div>
  );
}

export function FailedCheckLogRow({ artifact }: { artifact: ReviewArtifact }) {
  const [locale] = useLocale();
  const tr = useT();
  const [open, setOpen] = React.useState(false);
  const label =
    formatArtifactCaption(artifact.caption).text || artifact.caption;
  const sourceTag =
    artifact.provenance === "harness_captured"
      ? resolveCheckLabels(locale).harnessTag
      : undefined;
  const sizeText =
    artifact.size_bytes > 0
      ? formatArtifactBytes(artifact.size_bytes, locale)
      : undefined;

  return (
    <div
      data-unified-check-row="failed-check-log"
      data-failed-check-log-row={artifact.id}
      data-proof-state="failed"
    >
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        aria-expanded={open}
        className="flex w-full items-center justify-between gap-3 px-3.5 py-2.5 text-left transition-colors hover:bg-surface-hover/45 cursor-pointer"
      >
        <div className="flex min-w-0 flex-1 items-center gap-2">
          <XCircle className="size-4 shrink-0 text-danger-fg" />
          <span className="min-w-0 truncate font-mono text-[12px] font-medium text-foreground">
            {label}
          </span>
          {sourceTag && (
            <span className="inline-flex h-5 shrink-0 items-center rounded-md border border-border-subtle bg-surface-subtle/70 px-1.5 text-[10.5px] font-medium leading-none text-muted-foreground">
              {sourceTag}
            </span>
          )}
        </div>
        <div className="flex shrink-0 items-center gap-1.5 font-mono text-[11px] text-muted-foreground tabular-nums">
          {sizeText && <span>{sizeText}</span>}
          <span className="inline-flex h-5 items-center rounded-md border border-danger-border/75 bg-danger-bg/50 px-1.5 font-sans text-[11px] font-medium leading-none text-danger-fg">
            {tr("sheet.resultCheckErrorBadge")}
          </span>
          <ChevronRight
            className={cn(
              "size-3.5 shrink-0 text-muted-foreground transition-transform duration-150",
              open && "rotate-90",
            )}
          />
        </div>
      </button>

      <SmoothCollapse open={open}>
        <div className="px-3.5 pb-3 pt-1">
          <QuietTerminalPanel
            artifact={artifact}
            open={open}
            treeSha={artifact.tree_sha}
          />
        </div>
      </SmoothCollapse>
    </div>
  );
}

function ResultChecksRows({
  checkData,
  guardPassed,
  screenshots,
  expectedTreeSha,
  expectedTreeShaByRequest,
  expectedTreeShaByPart,
}: {
  checkData: UnifiedCheckSummaryData;
  guardPassed: boolean | null;
  screenshots: ReviewArtifact[];
  expectedTreeSha?: string;
  expectedTreeShaByRequest?: Readonly<Record<number, string>>;
  expectedTreeShaByPart?: Readonly<Record<string, string>>;
}) {
  const tr = useT();
  const {
    unifiedRows,
    a4DiagnosticLogs,
    failedCheckLogs,
    extraLogs,
    hasA4Failure,
  } = checkData;
  return (
    <>
      <div className="divide-y divide-border/50">
        {hasA4Failure && <A4MergeCheckRow logs={a4DiagnosticLogs} />}

        {failedCheckLogs.map((logItem) => (
          <FailedCheckLogRow key={logItem.id} artifact={logItem} />
        ))}

        {unifiedRows.map((item, idx) => (
          <UnifiedCheckRow
            key={`${item.scenario}-${idx}`}
            scenario={item.scenario}
            state={item.state}
            commitSha={item.commitSha}
            treeSha={item.treeSha}
            outcome={item.outcome}
            artifact={item.artifact}
          />
        ))}

        {guardPassed !== null && <TestGuardCheckRow passed={guardPassed} />}

        <React.Suspense fallback={extraLogs.map((logItem) => (
          <div key={logItem.id} data-artifact-card={logItem.id} className="px-3.5 py-2.5 text-[12.5px]">
            <p>{formatArtifactCaption(logItem.caption).text || logItem.caption}</p>
            <p role="status" className="text-muted-foreground">{tr("common.loading")}</p>
          </div>
        ))}>
          {extraLogs.map((logItem) => (
            <LazyArtifactLogItem
              key={logItem.id}
              artifact={logItem}
              expectedTreeSha={resolveExpectedTreeSha(
                logItem,
                expectedTreeSha,
                expectedTreeShaByRequest,
                expectedTreeShaByPart,
              )}
            />
          ))}
        </React.Suspense>
      </div>

      {screenshots.length > 0 && (
        <div className="border-t border-border/50 p-3.5">
          <React.Suspense fallback={null}>
            <LazyReviewArtifactsPanel
              initialArtifacts={screenshots}
              expectedTreeSha={expectedTreeSha}
              expectedTreeShaByRequest={expectedTreeShaByRequest}
              expectedTreeShaByPart={expectedTreeShaByPart}
            />
          </React.Suspense>
        </div>
      )}
    </>
  );
}

export function ResultChecksCard({
  checksOpen,
  onOpenChange,
  checkData,
  guardPassed,
  screenshots,
  expectedTreeSha,
  expectedTreeShaByRequest,
  expectedTreeShaByPart,
}: {
  checksOpen: boolean;
  onOpenChange: (next: boolean) => void;
  checkData: UnifiedCheckSummaryData;
  guardPassed: boolean | null;
  screenshots: ReviewArtifact[];
  expectedTreeSha?: string;
  expectedTreeShaByRequest?: Readonly<Record<number, string>>;
  expectedTreeShaByPart?: Readonly<Record<string, string>>;
}) {
  const [locale] = useLocale();
  const tr = useT();
  const { unifiedRows, passedChecks, failedChecksCount, totalChecks, extraLogs } = checkData;

  if (totalChecks === 0 && extraLogs.length === 0 && screenshots.length === 0) {
    return null;
  }

  const checksBadgeLabel = formatChecksBadgeLabel(
    passedChecks,
    failedChecksCount,
    totalChecks,
    tr,
  );
  const firstDuration = unifiedRows
    .map((r) => formatDurationHuman(r.outcome?.duration_ms, locale))
    .find(Boolean);

  return (
    <DisclosureSection
      data-unified-checks-section="true"
      variant="hairline"
      open={checksOpen}
      onOpenChange={onOpenChange}
      divided={false}
      icon={
        <ShieldCheck
          className={cn(
            "size-3.5",
            failedChecksCount > 0 ? "text-danger-fg" : "text-success-fg",
          )}
        />
      }
      title={tr("sheet.planChecks")}
      badge={
        totalChecks > 0 ? (
          <span
            className={cn(
              "inline-flex h-5 items-center rounded-md border px-1.5 font-mono text-[11px] font-medium leading-none tabular-nums",
              failedChecksCount === 0
                ? "border-success-border/65 bg-success-bg/50 text-success-fg"
                : "border-danger-border/75 bg-danger-bg/50 text-danger-fg",
            )}
          >
            {checksBadgeLabel}
          </span>
        ) : undefined
      }
      collapsedSummary={firstDuration}
      meta={expectedTreeSha ? `tree ${expectedTreeSha.slice(0, 8)}` : undefined}
      bodyClassName="p-0"
    >
      <ResultChecksRows
        checkData={checkData}
        guardPassed={guardPassed}
        screenshots={screenshots}
        expectedTreeSha={expectedTreeSha}
        expectedTreeShaByRequest={expectedTreeShaByRequest}
        expectedTreeShaByPart={expectedTreeShaByPart}
      />
    </DisclosureSection>
  );
}
