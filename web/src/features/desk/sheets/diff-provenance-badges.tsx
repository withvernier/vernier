import {
  AlertTriangle,
  Bot,
  EyeOff,
  HelpCircle,
  History,
  UserCheck,
} from "lucide-react";
import * as React from "react";
import {
  type FileProvenance,
  type HunkProvenance,
  normalizeProvenancePath,
  type ProvenanceCoverage,
  type ProvenanceEpistemic,
  type ProvenanceLabel,
  type ProvenanceReport,
} from "@/api/desk/hunk-provenance";
import { Badge, type BadgeProps } from "@/components/ui/badge";
import type {
  DiffLineAnnotation,
  DiffLineAnnotationsByFile,
  DiffLineAnnotationTone,
} from "@/components/ui/code-diff";
import { cn } from "@/lib/cn";
import { type Locale, useLocale } from "@/lib/i18n";
import {
  type DiffProvenanceLabels,
  formatProvenanceReason,
  getDiffProvenanceLabels,
} from "./diff-provenance-labels";

export const PROVENANCE_BADGE_ORDER: readonly ProvenanceLabel[] = [
  "unobserved_diff",
  "blind_edit",
  "human_direct",
  "agent_observed",
  "carried_over",
  "not_observed",
];

const LABEL_BADGE_VARIANT: Record<ProvenanceLabel, NonNullable<BadgeProps["variant"]>> = {
  agent_observed: "success",
  blind_edit: "warning",
  carried_over: "neutral",
  human_direct: "info",
  unobserved_diff: "danger",
  not_observed: "outline",
};

const COMPACT_LABEL_TONE: Record<ProvenanceLabel, string> = {
  agent_observed: "border-success-border bg-success-bg text-success-fg",
  blind_edit: "border-warning-border bg-warning-bg text-warning-fg",
  carried_over: "border-border-subtle bg-surface-subtle text-muted-foreground",
  human_direct: "border-info-border bg-info-bg text-info-fg",
  unobserved_diff: "border-danger-border bg-danger-bg text-danger-fg",
  not_observed: "border-border bg-surface text-muted-foreground",
};

const COVERAGE_BADGE_VARIANT: Record<ProvenanceCoverage, NonNullable<BadgeProps["variant"]>> = {
  full: "success",
  partial: "warning",
  none: "outline",
  unknown: "outline",
};

const ANNOTATION_TONE: Partial<Record<ProvenanceLabel, DiffLineAnnotationTone>> = {
  unobserved_diff: "danger",
  blind_edit: "warning",
  human_direct: "info",
};

export function getProvenanceBadgeVariant(
  label: ProvenanceLabel,
): NonNullable<BadgeProps["variant"]> {
  return LABEL_BADGE_VARIANT[label];
}

function ProvenanceIcon({
  label,
  className = "size-3 shrink-0",
}: {
  label: ProvenanceLabel;
  className?: string;
}) {
  switch (label) {
    case "agent_observed":
      return <Bot className={className} aria-hidden="true" />;
    case "blind_edit":
      return <EyeOff className={className} aria-hidden="true" />;
    case "carried_over":
      return <History className={className} aria-hidden="true" />;
    case "human_direct":
      return <UserCheck className={className} aria-hidden="true" />;
    case "unobserved_diff":
      return <AlertTriangle className={className} aria-hidden="true" />;
    case "not_observed":
      return <HelpCircle className={className} aria-hidden="true" />;
  }
}

export function buildProvenanceTooltip(
  entry: {
    label: ProvenanceLabel;
    epistemic?: ProvenanceEpistemic;
    reason?: string;
  },
  labels: DiffProvenanceLabels,
): string {
  const parts: string[] = [
    labels.labels[entry.label],
    labels.descriptions[entry.label],
  ];
  const reasonText = formatProvenanceReason(entry.reason, labels);
  if (reasonText) {
    parts.push(reasonText);
  }
  if (entry.epistemic === "not_observed") {
    parts.push(labels.epistemic.not_observed);
  }
  return parts.join(" · ");
}

export interface ProvenanceLabelBadgeProps {
  label: ProvenanceLabel;
  epistemic?: ProvenanceEpistemic;
  reason?: string;
  count?: number;
  compact?: boolean;
  locale?: Locale;
  className?: string;
}

export function ProvenanceLabelBadge({
  label,
  epistemic,
  reason,
  count,
  compact = false,
  locale: localeProp,
  className,
}: ProvenanceLabelBadgeProps) {
  const [activeLocale] = useLocale();
  const labels = getDiffProvenanceLabels(localeProp ?? activeLocale);
  const title = buildProvenanceTooltip({ label, epistemic, reason }, labels);
  const text = labels.labels[label];

  if (compact) {
    return (
      <span
        data-provenance-badge={label}
        data-provenance-epistemic={epistemic}
        data-provenance-reason={reason || undefined}
        title={title}
        className={cn(
          "inline-flex shrink-0 items-center gap-0.5 rounded border px-1 text-[9.5px] font-semibold leading-tight whitespace-nowrap",
          COMPACT_LABEL_TONE[label],
          className,
        )}
      >
        <ProvenanceIcon label={label} className="size-2.5 shrink-0" />
        <span>{text}</span>
        {typeof count === "number" && (
          <span className="font-mono tabular-nums">{count}</span>
        )}
      </span>
    );
  }

  return (
    <Badge
      variant={LABEL_BADGE_VARIANT[label]}
      data-provenance-badge={label}
      data-provenance-epistemic={epistemic}
      data-provenance-reason={reason || undefined}
      title={title}
      className={className}
    >
      <ProvenanceIcon label={label} />
      <span>{text}</span>
      {typeof count === "number" && (
        <span className="font-mono tabular-nums">{count}</span>
      )}
    </Badge>
  );
}

function getSummaryCount(report: ProvenanceReport, label: ProvenanceLabel): number {
  const summaryCount = report.summary[label];
  if (summaryCount > 0 || report.summary.total_files > 0) {
    return summaryCount;
  }
  return report.files.reduce((sum, file) => sum + (file.label === label ? 1 : 0), 0);
}

export interface DiffProvenanceSummaryStripProps {
  report: ProvenanceReport | null | undefined;
  onSelectFile?: (filePath: string) => void;
  compact?: boolean;
  locale?: Locale;
  className?: string;
}

export function DiffProvenanceSummaryStrip({
  report,
  onSelectFile,
  compact = false,
  locale: localeProp,
  className,
}: DiffProvenanceSummaryStripProps) {
  const [activeLocale] = useLocale();
  const labels = getDiffProvenanceLabels(localeProp ?? activeLocale);

  if (!report) return null;

  const isDegraded = report.coverage !== "full" || report.epistemic === "not_observed";
  const showUnobservedAlert = !isDegraded && report.has_unobserved_diff;
  const counts = PROVENANCE_BADGE_ORDER.map((label) => ({
    label,
    count: getSummaryCount(report, label),
  })).filter((item) => item.count > 0);

  return (
    <div
      role="region"
      aria-label={labels.summaryAriaLabel}
      data-provenance-summary={report.epistemic}
      data-provenance-coverage={report.coverage}
      className={cn(
        "flex flex-wrap items-center gap-1.5",
        compact
          ? "rounded-md border border-border-subtle bg-surface-subtle/40 px-2 py-1 text-[10.5px]"
          : "border-b border-border-subtle bg-surface/85 px-3 sm:px-5 py-1.5 text-[11px]",
        className,
      )}
    >
      <span className="font-medium text-foreground-secondary">{labels.sectionTitle}</span>
      <Badge
        variant={COVERAGE_BADGE_VARIANT[report.coverage]}
        mono
        data-provenance-coverage-badge={report.coverage}
        title={isDegraded ? labels.degradedNotice : labels.epistemic[report.epistemic]}
      >
        {labels.coverage[report.coverage]}
      </Badge>

      {counts.map(({ label, count }) => (
        <span key={label} data-provenance-summary-count={label}>
          <ProvenanceLabelBadge
            label={label}
            epistemic={report.epistemic}
            count={count}
            compact={compact}
            locale={localeProp ?? activeLocale}
          />
        </span>
      ))}

      {isDegraded && (
        <span
          data-provenance-degraded="true"
          className="text-[10.5px] text-muted-foreground"
        >
          {labels.degradedNotice}
        </span>
      )}

      {showUnobservedAlert && (
        <div
          data-provenance-unobserved-alert="true"
          className="flex flex-wrap items-center gap-1 text-danger-fg"
        >
          <span className="font-medium">{labels.unobservedAlert}:</span>
          {report.unobserved_paths.map((rawPath) => {
            const cleanPath = normalizeProvenancePath(rawPath) || rawPath;
            return onSelectFile ? (
              <button
                key={cleanPath}
                type="button"
                data-provenance-unobserved-file={cleanPath}
                onClick={() => onSelectFile(cleanPath)}
                className="rounded border border-danger-border bg-danger-bg/60 px-1.5 py-0.5 font-mono text-[10px] text-danger-fg hover:bg-danger-bg cursor-pointer"
              >
                {cleanPath}
              </button>
            ) : (
              <span
                key={cleanPath}
                data-provenance-unobserved-file={cleanPath}
                className="rounded border border-danger-border bg-danger-bg/60 px-1.5 py-0.5 font-mono text-[10px] text-danger-fg"
              >
                {cleanPath}
              </span>
            );
          })}
        </div>
      )}
    </div>
  );
}

export interface DiffFileHunkProvenanceListProps {
  file: FileProvenance;
  onSelectHunk?: (hunk: HunkProvenance) => void;
  locale?: Locale;
  className?: string;
}

export function DiffFileHunkProvenanceList({
  file,
  onSelectHunk,
  locale: localeProp,
  className,
}: DiffFileHunkProvenanceListProps) {
  const [activeLocale] = useLocale();
  const resolvedLocale = localeProp ?? activeLocale;
  const labels = getDiffProvenanceLabels(resolvedLocale);
  const cleanPath = normalizeProvenancePath(file.path) || file.path;

  return (
    <div
      data-provenance-file={cleanPath}
      data-provenance-file-label={file.label}
      className={cn("space-y-1.5", className)}
    >
      <div className="flex flex-wrap items-center gap-1.5">
        <span className="font-mono text-[11px] font-medium text-foreground">{cleanPath}</span>
        <ProvenanceLabelBadge
          label={file.label}
          epistemic={file.epistemic}
          reason={file.reason}
          locale={resolvedLocale}
        />
      </div>

      {file.hunks.length > 0 && (
        <ul
          aria-label={labels.hunksLabel}
          className="space-y-1 pl-2"
        >
          {file.hunks.map((hunk, idx) => {
            const fpShort = hunk.hunk_fingerprint ? hunk.hunk_fingerprint.slice(0, 8) : "";
            const key = hunk.hunk_fingerprint || `${hunk.hunk_header}:${idx}`;
            const content = (
              <>
                <ProvenanceLabelBadge
                  label={hunk.label}
                  epistemic={hunk.epistemic}
                  reason={hunk.reason}
                  compact
                  locale={resolvedLocale}
                />
                <span className="truncate font-mono text-[10.5px] text-foreground-secondary">
                  {hunk.hunk_header}
                </span>
                {fpShort && (
                  <span className="font-mono text-[9.5px] text-muted-foreground">
                    #{fpShort}
                  </span>
                )}
              </>
            );

            return (
              <li
                key={key}
                data-provenance-hunk={hunk.hunk_fingerprint || undefined}
                className="flex items-center gap-1.5"
              >
                {onSelectHunk ? (
                  <button
                    type="button"
                    onClick={() => onSelectHunk(hunk)}
                    className="inline-flex max-w-full items-center gap-1.5 rounded border border-border-subtle bg-surface px-1.5 py-0.5 text-left hover:border-border hover:bg-surface-hover cursor-pointer"
                  >
                    {content}
                  </button>
                ) : (
                  <div className="inline-flex max-w-full items-center gap-1.5 rounded border border-border-subtle bg-surface px-1.5 py-0.5">
                    {content}
                  </div>
                )}
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}

function parseHunkNewStartLine(header: string): number {
  const match = /\+(\d+)(?:,\d+)?/.exec(header);
  if (!match) return 1;
  const line = Number.parseInt(match[1], 10);
  return Number.isSafeInteger(line) && line > 0 ? line : 1;
}

export function buildProvenanceLineAnnotations(
  report: ProvenanceReport | null | undefined,
  labels: DiffProvenanceLabels,
): DiffLineAnnotationsByFile {
  const byFile = new Map<string, Map<number, DiffLineAnnotation[]>>();
  if (!report || report.files.length === 0) return byFile;

  for (const file of report.files) {
    const tone = ANNOTATION_TONE[file.label];
    if (!tone) continue;
    const cleanPath = normalizeProvenancePath(file.path);
    if (!cleanPath) continue;

    const lineMap = new Map<number, DiffLineAnnotation[]>();
    const entries: readonly { header: string; id: string; label: ProvenanceLabel; reason: string }[] =
      file.hunks.length > 0
        ? file.hunks.map((hunk, idx) => ({
            header: hunk.hunk_header,
            id: `prov:${cleanPath}:${hunk.hunk_fingerprint || idx}`,
            label: hunk.label,
            reason: hunk.reason,
          }))
        : [
            {
              header: "@@ -1,1 +1,1 @@",
              id: `prov:${cleanPath}:file`,
              label: file.label,
              reason: file.reason,
            },
          ];

    for (const item of entries) {
      const itemTone = ANNOTATION_TONE[item.label];
      if (!itemTone) continue;
      const lineNum = parseHunkNewStartLine(item.header);
      const list = lineMap.get(lineNum) ?? [];
      list.push({
        id: item.id,
        label: labels.labels[item.label],
        detail: formatProvenanceReason(item.reason, labels) ?? labels.descriptions[item.label],
        tone: itemTone,
        status: item.label,
        kind: "provenance",
      });
      lineMap.set(lineNum, list);
    }

    if (lineMap.size > 0) {
      byFile.set(cleanPath, lineMap);
    }
  }
  return byFile;
}
