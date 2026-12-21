import { ChevronDown, ChevronRight, ShieldAlert } from "lucide-react";
import * as React from "react";
import type { MockDiffFile } from "@/data/mock-desk-types";
import { cn } from "@/lib/cn";
import { type Locale, useLocale } from "@/lib/i18n";
import {
  type DiffFlowLabels,
  type DiffLayer,
  type DiffLayerSection,
  type DiffOrderMode,
  getDiffFlowLabels,
  groupOrderedDiffFiles,
  normalizeDiffPath,
  type OrderedDiffFile,
} from "./diff-flow-order";

function fileBasename(path: string): string {
  const idx = path.lastIndexOf("/");
  return idx === -1 ? path : path.slice(idx + 1);
}

const LAYER_HEADER_TONE: Record<DiffLayer, string> = {
  contracts: "border-l1-border bg-l1-bg text-l1-fg",
  domain: "border-l2-border bg-l2-bg text-l2-fg",
  adapters: "border-c4-border bg-c4-bg text-c4-fg",
  tests: "border-success-border bg-success-bg text-success-fg",
  other: "border-border-subtle bg-surface-subtle text-muted-foreground",
};

function FlowFileButton({
  item,
  isOutOfPlan,
  isHighRisk,
  isActive,
  onSelectFile,
}: {
  item: OrderedDiffFile<MockDiffFile>;
  isOutOfPlan: boolean;
  isHighRisk: boolean;
  isActive: boolean;
  onSelectFile: (filePath: string) => void;
}) {
  return (
    <button
      type="button"
      data-flow-file={item.path}
      title={item.path}
      onClick={() => onSelectFile(item.path)}
      className={cn(
        "inline-flex max-w-full items-center gap-1.5 rounded-md border px-2 py-0.5 font-mono text-[11px] transition-colors cursor-pointer",
        isHighRisk
          ? "border-danger-border bg-danger-bg/60 text-danger-fg hover:bg-danger-bg"
          : isOutOfPlan
            ? "border-warning-border bg-warning-bg/60 text-warning-fg hover:bg-warning-bg"
            : isActive
              ? "border-border-strong bg-surface text-foreground"
              : item.isGenerated
                ? "border-border-subtle bg-surface-subtle/35 text-muted-foreground hover:text-foreground"
                : "border-border-subtle bg-surface text-foreground-secondary hover:border-border hover:bg-surface-hover hover:text-foreground",
      )}
    >
      {isHighRisk && <ShieldAlert className="size-3 shrink-0" aria-hidden="true" />}
      <span className="max-w-[190px] truncate">{fileBasename(item.path)}</span>
      <span className="text-[10px] tabular-nums text-success-fg">+{item.file.additions}</span>
      {item.file.deletions > 0 && (
        <span className="text-[10px] tabular-nums text-danger-fg">-{item.file.deletions}</span>
      )}
    </button>
  );
}

function FlowLayerSections({
  sections,
  labels,
  outOfPlanSet,
  highRiskSet,
  normalizedActivePath,
  onSelectFile,
}: {
  sections: readonly DiffLayerSection<MockDiffFile>[];
  labels: DiffFlowLabels;
  outOfPlanSet: ReadonlySet<string>;
  highRiskSet: ReadonlySet<string>;
  normalizedActivePath?: string;
  onSelectFile: (filePath: string) => void;
}) {
  return (
    <>
      {sections.map((section) => (
        <div key={section.layer} data-diff-layer={section.layer} className="space-y-1">
          <div className="flex items-center gap-1.5">
            <span
              className={cn(
                "inline-flex h-4 items-center rounded border px-1.5 text-[10px] font-semibold tracking-tight",
                LAYER_HEADER_TONE[section.layer],
              )}
            >
              {labels.layers[section.layer]}
            </span>
            <span className="font-mono text-[10px] tabular-nums text-muted-foreground">
              {section.totalFiles}
            </span>
          </div>
          <div className="space-y-1 pl-2">
            {section.groups.map((grp) => (
              <div
                key={`${section.layer}:${grp.group}`}
                data-diff-group={grp.group}
                className="flex flex-wrap items-center gap-1.5"
              >
                <span className="font-mono text-[10px] text-muted-foreground">{grp.group}</span>
                {grp.items.map((item) => (
                  <FlowFileButton
                    key={item.path}
                    item={item}
                    isOutOfPlan={outOfPlanSet.has(item.path)}
                    isHighRisk={highRiskSet.has(item.path)}
                    isActive={normalizedActivePath === item.path}
                    onSelectFile={onSelectFile}
                  />
                ))}
              </div>
            ))}
          </div>
        </div>
      ))}
    </>
  );
}

export function DiffFlowOutline({
  orderedFiles,
  orderMode,
  hideGenerated,
  outOfPlanSet,
  highRiskSet,
  activeFilePath,
  defaultExpanded = true,
  onSelectFile,
  locale: localeProp,
}: {
  orderedFiles: readonly OrderedDiffFile<MockDiffFile>[];
  orderMode: DiffOrderMode;
  hideGenerated: boolean;
  outOfPlanSet: ReadonlySet<string>;
  highRiskSet: ReadonlySet<string>;
  activeFilePath?: string;
  defaultExpanded?: boolean;
  onSelectFile: (filePath: string) => void;
  locale?: Locale;
}) {
  const [activeLocale] = useLocale();
  const labels = getDiffFlowLabels(localeProp ?? activeLocale);
  const [expanded, setExpanded] = React.useState(defaultExpanded);

  const normalizedActivePath = React.useMemo(
    () => (activeFilePath ? normalizeDiffPath(activeFilePath) : undefined),
    [activeFilePath],
  );
  const visibleItems = React.useMemo(
    () => (hideGenerated ? orderedFiles.filter((item) => !item.isGenerated) : [...orderedFiles]),
    [orderedFiles, hideGenerated],
  );
  const hiddenCount = orderedFiles.length - visibleItems.length;
  const sections = React.useMemo(
    () => (orderMode === "flow" ? groupOrderedDiffFiles(visibleItems) : []),
    [orderMode, visibleItems],
  );

  if (orderedFiles.length === 0) return null;

  return (
    <div
      data-diff-flow-outline={orderMode}
      className="shrink-0 border-b border-border-subtle bg-surface/85 px-3 sm:px-5 py-1.5"
    >
      <div className="flex items-center justify-between gap-2 text-[11px]">
        <button
          type="button"
          aria-expanded={expanded}
          onClick={() => setExpanded((v) => !v)}
          className="inline-flex items-center gap-1.5 font-medium text-foreground-secondary hover:text-foreground transition-colors cursor-pointer"
        >
          {expanded ? (
            <ChevronDown className="size-3 shrink-0" aria-hidden="true" />
          ) : (
            <ChevronRight className="size-3 shrink-0" aria-hidden="true" />
          )}
          <span>{labels.flowMapTitle}</span>
          <span className="rounded bg-surface-subtle px-1.5 py-0.5 font-mono text-[10px] tabular-nums text-muted-foreground">
            {visibleItems.length}
          </span>
        </button>

        {hiddenCount > 0 && (
          <span className="font-mono text-[10.5px] tabular-nums text-muted-foreground">
            {hiddenCount} {labels.generatedHiddenNote}
          </span>
        )}
      </div>

      {expanded && visibleItems.length > 0 && (
        <div className="mt-2 max-h-40 space-y-2 overflow-y-auto pr-1 pb-0.5">
          {orderMode === "flow" ? (
            <FlowLayerSections
              sections={sections}
              labels={labels}
              outOfPlanSet={outOfPlanSet}
              highRiskSet={highRiskSet}
              normalizedActivePath={normalizedActivePath}
              onSelectFile={onSelectFile}
            />
          ) : (
            <div className="flex flex-wrap gap-1.5">
              {visibleItems.map((item) => (
                <FlowFileButton
                  key={item.path}
                  item={item}
                  isOutOfPlan={outOfPlanSet.has(item.path)}
                  isHighRisk={highRiskSet.has(item.path)}
                  isActive={normalizedActivePath === item.path}
                  onSelectFile={onSelectFile}
                />
              ))}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
