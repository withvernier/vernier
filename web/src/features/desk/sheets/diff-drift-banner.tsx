import {
  AlertTriangle,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Eye,
  EyeOff,
  Layers,
  ShieldAlert,
} from "lucide-react";
import * as React from "react";
import { Badge } from "@/components/ui/badge";
import { cn } from "@/lib/cn";
import { type Locale, useLocale } from "@/lib/i18n";
import {
  analyzeIntentDrift,
  DIFF_LAYER_ORDER,
  type DiffFlowLabels,
  type DiffLayer,
  getDiffFlowLabels,
  type IntentDriftReport,
  normalizeDiffPath,
  orderDiffFiles,
} from "./diff-flow-order";

export interface DiffDriftBannerProps {
  diffPaths: readonly string[];
  plannedPaths?: readonly string[];
  serverOutside?: readonly string[];
  driftReport?: IntentDriftReport;
  hideGenerated?: boolean;
  defaultExpanded?: boolean;
  onToggleHideGenerated?: () => void;
  onSelectFile?: (filePath: string) => void;
  locale?: Locale;
  className?: string;
}

type BannerTone = "danger" | "warning" | "success" | "neutral";

function resolveTone(report: IntentDriftReport): BannerTone {
  if (!report.hasPlan) return "neutral";
  if (report.highRiskOutOfPlan.length > 0) return "danger";
  if (report.outOfPlan.length > 0) return "warning";
  return "success";
}

function countByLayer(diffPaths: readonly string[]): { layer: DiffLayer; count: number }[] {
  const ordered = orderDiffFiles(
    diffPaths.map((path) => ({ path })),
    "flow",
  );
  const counts = new Map<DiffLayer, number>();
  for (const item of ordered) {
    counts.set(item.layer, (counts.get(item.layer) ?? 0) + 1);
  }
  return DIFF_LAYER_ORDER.flatMap((layer) => {
    const count = counts.get(layer) ?? 0;
    return count > 0 ? [{ layer, count }] : [];
  });
}

function DriftStatusIcon({ tone }: { tone: BannerTone }) {
  if (tone === "danger") {
    return <ShieldAlert className="size-3.5 shrink-0 text-danger-fg" aria-hidden="true" />;
  }
  if (tone === "warning") {
    return <AlertTriangle className="size-3.5 shrink-0 text-warning-fg" aria-hidden="true" />;
  }
  if (tone === "success") {
    return <CheckCircle2 className="size-3.5 shrink-0 text-success-fg" aria-hidden="true" />;
  }
  return <Layers className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />;
}

function DriftSummaryBadges({
  report,
  layerSummary,
  labels,
}: {
  report: IntentDriftReport;
  layerSummary: readonly { layer: DiffLayer; count: number }[];
  labels: DiffFlowLabels;
}) {
  if (!report.hasPlan) {
    return (
      <div className="flex flex-wrap items-center gap-1.5">
        {layerSummary.map(({ layer, count }) => (
          <Badge key={layer} variant="outline" mono>
            {labels.layers[layer]} {count}
          </Badge>
        ))}
      </div>
    );
  }
  return (
    <div className="flex flex-wrap items-center gap-1.5">
      <Badge variant={report.inPlan.length > 0 ? "success" : "neutral"} mono>
        {report.inPlan.length} {labels.inPlan}
      </Badge>
      {report.outOfPlan.length > 0 && (
        <Badge variant={report.highRiskOutOfPlan.length > 0 ? "danger" : "warning"} mono>
          {report.outOfPlan.length} {labels.outOfPlan}
        </Badge>
      )}
      {report.highRiskOutOfPlan.length > 0 && (
        <Badge variant="danger" mono>
          {report.highRiskOutOfPlan.length} {labels.highRisk}
        </Badge>
      )}
      {report.missingFromDiff.length > 0 && (
        <Badge variant="neutral" mono>
          {report.missingFromDiff.length} {labels.missing}
        </Badge>
      )}
    </div>
  );
}

function DriftBannerActions({
  generatedNoiseCount,
  hideGenerated,
  onToggleHideGenerated,
  hasExpandableDetails,
  expanded,
  onToggleExpanded,
  labels,
}: {
  generatedNoiseCount: number;
  hideGenerated: boolean;
  onToggleHideGenerated?: () => void;
  hasExpandableDetails: boolean;
  expanded: boolean;
  onToggleExpanded: () => void;
  labels: DiffFlowLabels;
}) {
  return (
    <div className="ml-auto flex items-center gap-1.5">
      {generatedNoiseCount > 0 &&
        (onToggleHideGenerated ? (
          <button
            type="button"
            data-toggle-generated="true"
            aria-pressed={hideGenerated}
            onClick={onToggleHideGenerated}
            className="inline-flex h-6 items-center gap-1 rounded-md border border-border bg-surface px-2 font-mono text-[11px] text-foreground-secondary transition-colors hover:bg-surface-hover hover:text-foreground cursor-pointer"
          >
            {hideGenerated ? (
              <Eye className="size-3 shrink-0" aria-hidden="true" />
            ) : (
              <EyeOff className="size-3 shrink-0" aria-hidden="true" />
            )}
            <span>
              {hideGenerated ? labels.showGenerated : labels.hideGenerated} ({generatedNoiseCount})
            </span>
          </button>
        ) : (
          <Badge variant="neutral" mono>
            {generatedNoiseCount} {labels.generated}
          </Badge>
        ))}

      {hasExpandableDetails && (
        <button
          type="button"
          data-toggle-drift-details="true"
          aria-expanded={expanded}
          onClick={onToggleExpanded}
          className="inline-flex h-6 items-center gap-1 rounded-md border border-border bg-surface px-2 text-[11px] font-medium text-foreground-secondary transition-colors hover:bg-surface-hover hover:text-foreground cursor-pointer"
        >
          {expanded ? (
            <ChevronDown className="size-3 shrink-0" aria-hidden="true" />
          ) : (
            <ChevronRight className="size-3 shrink-0" aria-hidden="true" />
          )}
          <span>{expanded ? labels.hideOutOfPlan : labels.showOutOfPlan}</span>
        </button>
      )}
    </div>
  );
}

function DriftExpandedDetails({
  outOfPlan,
  highRiskSet,
  missingFromDiff,
  onSelectFile,
  labels,
}: {
  outOfPlan: readonly string[];
  highRiskSet: ReadonlySet<string>;
  missingFromDiff: readonly string[];
  onSelectFile?: (filePath: string) => void;
  labels: DiffFlowLabels;
}) {
  return (
    <div
      data-drift-details="true"
      className="mt-2 space-y-2 border-t border-border-subtle/80 pt-2 text-[11px]"
    >
      {outOfPlan.length > 0 && (
        <div className="space-y-1">
          <div className="font-medium text-foreground-secondary">{labels.showOutOfPlan}</div>
          <ul className="flex flex-wrap gap-1.5">
            {outOfPlan.map((filePath) => {
              const isHighRisk = highRiskSet.has(filePath);
              const chipClass = cn(
                "inline-flex max-w-full items-center gap-1 rounded-md border px-2 py-0.5 font-mono text-[11px] transition-colors",
                isHighRisk
                  ? "border-danger-border bg-danger-bg text-danger-fg"
                  : "border-warning-border bg-warning-bg text-warning-fg",
                onSelectFile && "cursor-pointer hover:bg-surface-hover",
              );
              const inner = (
                <>
                  {isHighRisk && <ShieldAlert className="size-3 shrink-0" aria-hidden="true" />}
                  <span className="truncate">{filePath}</span>
                </>
              );

              return (
                <li key={filePath} className="max-w-full">
                  {onSelectFile ? (
                    <button
                      type="button"
                      data-drift-file={filePath}
                      data-drift-high-risk={isHighRisk ? "true" : "false"}
                      title={labels.jumpToFile}
                      onClick={() => onSelectFile(normalizeDiffPath(filePath))}
                      className={chipClass}
                    >
                      {inner}
                    </button>
                  ) : (
                    <span
                      data-drift-file={filePath}
                      data-drift-high-risk={isHighRisk ? "true" : "false"}
                      className={chipClass}
                    >
                      {inner}
                    </span>
                  )}
                </li>
              );
            })}
          </ul>
        </div>
      )}

      {missingFromDiff.length > 0 && (
        <div className="space-y-1">
          <div className="font-medium text-muted-foreground">{labels.missingHeading}</div>
          <ul className="flex flex-wrap gap-1.5">
            {missingFromDiff.map((planned) => (
              <li key={planned} className="max-w-full">
                <span className="inline-flex max-w-full items-center rounded-md border border-border-subtle bg-surface px-2 py-0.5 font-mono text-[11px] text-muted-foreground">
                  <span className="truncate">{planned}</span>
                </span>
              </li>
            ))}
          </ul>
        </div>
      )}
    </div>
  );
}

const CONTAINER_TONE_CLASS: Record<BannerTone, string> = {
  danger: "border-danger-border bg-danger-bg/45",
  warning: "border-warning-border bg-warning-bg/45",
  success: "border-border-subtle bg-surface-subtle/50",
  neutral: "border-border-subtle bg-surface-subtle/35",
};

export function DiffDriftBanner({
  diffPaths,
  plannedPaths = [],
  serverOutside,
  driftReport,
  hideGenerated = false,
  defaultExpanded = false,
  onToggleHideGenerated,
  onSelectFile,
  locale: localeProp,
  className,
}: DiffDriftBannerProps) {
  const [activeLocale] = useLocale();
  const labels = getDiffFlowLabels(localeProp ?? activeLocale);
  const [expanded, setExpanded] = React.useState(defaultExpanded);

  const report = React.useMemo(
    () => driftReport ?? analyzeIntentDrift(diffPaths, plannedPaths, serverOutside),
    [driftReport, diffPaths, plannedPaths, serverOutside],
  );
  const layerSummary = React.useMemo(() => countByLayer(diffPaths), [diffPaths]);
  const highRiskSet = React.useMemo(
    () => new Set(report.highRiskOutOfPlan),
    [report.highRiskOutOfPlan],
  );

  if (diffPaths.length === 0) return null;

  const tone = resolveTone(report);
  const hasExpandableDetails =
    report.hasPlan && (report.outOfPlan.length > 0 || report.missingFromDiff.length > 0);
  const statusText = !report.hasPlan
    ? labels.driftNoPlan
    : tone === "danger"
      ? labels.driftHighRisk
      : tone === "warning"
        ? labels.driftDetected
        : labels.driftAligned;

  return (
    <section
      data-diff-drift-banner={tone}
      aria-label={labels.driftTitle}
      className={cn("shrink-0 border-b px-3 sm:px-5 py-2", CONTAINER_TONE_CLASS[tone], className)}
    >
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1.5 text-[11.5px]">
        <div className="inline-flex items-center gap-1.5 font-medium text-foreground">
          <DriftStatusIcon tone={tone} />
          <span>{statusText}</span>
        </div>

        <DriftSummaryBadges report={report} layerSummary={layerSummary} labels={labels} />

        <DriftBannerActions
          generatedNoiseCount={report.generatedNoiseCount}
          hideGenerated={hideGenerated}
          onToggleHideGenerated={onToggleHideGenerated}
          hasExpandableDetails={hasExpandableDetails}
          expanded={expanded}
          onToggleExpanded={() => setExpanded((prev) => !prev)}
          labels={labels}
        />
      </div>

      {expanded && hasExpandableDetails && (
        <DriftExpandedDetails
          outOfPlan={report.outOfPlan}
          highRiskSet={highRiskSet}
          missingFromDiff={report.missingFromDiff}
          onSelectFile={onSelectFile}
          labels={labels}
        />
      )}
    </section>
  );
}
