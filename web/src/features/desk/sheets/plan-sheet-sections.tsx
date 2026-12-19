import {
  ArrowRight,
  BookOpen,
  Box,
  CheckCircle2,
  FileCode2,
  FileText,
  FolderGit2,
  Layers,
  PanelLeftClose,
  ShieldCheck,
  X,
} from "lucide-react";
import * as React from "react";
import { BadgeOverflow } from "@/components/dice/badge-overflow";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { CopyChip } from "@/components/ui/copy-chip";
import { DisclosureSection } from "@/components/ui/disclosure-section";
import { MarkdownProse } from "@/components/ui/markdown";
import { Tooltip } from "@/components/ui/tooltip";
import { type DiffFocusTarget } from "@/features/stream/stream-diff-pane";
import { extractAffectedPlanContext } from "@/lib/reality-graph";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import { computeEntityProgress, type StreamEntity } from "@/lib/stream-items";
import { humanPartStateLabel, humanDecisionLabel } from "./sheet-labels";
import type { SpecSheetProps } from "./plan-sheet";

export function PlanSheetHeader({
  entity,
  progress,
  onOpenDiffSheet,
  onFoldSheet,
  onCloseSheet,
}: Pick<
  SpecSheetProps,
  "entity" | "onOpenDiffSheet" | "onFoldSheet" | "onCloseSheet"
> & {
  progress: ReturnType<typeof computeEntityProgress>;
}) {
  const t = useT();
  return (
    <header className="shrink-0 flex h-[48px] items-center justify-between gap-2 border-b border-border-subtle px-4">
      <div className="flex items-center gap-2 min-w-0 overflow-hidden">
        <span className="inline-flex size-6 shrink-0 items-center justify-center rounded-md border border-l2-border bg-l2-bg text-l2-fg">
          <Layers className="size-3.5" />
        </span>
        <span className="truncate font-mono text-[12.5px] font-semibold text-foreground">
          {t("nav.planShort", { code: entity.code })}
        </span>
        {progress && (
          <Badge variant="outline" mono>
            {progress.done}/{progress.total}
          </Badge>
        )}
      </div>

      <div className="flex items-center gap-1 shrink-0">
        {entity.hasDiff && (
          <Button variant="outline" size="xs" onClick={() => onOpenDiffSheet()}>
            <FileCode2 className="size-3 text-l1-fg" />
            {t("nav.diff")}
            <ArrowRight className="size-3" />
          </Button>
        )}
        {onFoldSheet && (
          <Tooltip content={t("common.foldSheetTooltip")}>
            <Button
              variant="ghost"
              size="icon-sm"
              data-fold-trigger="true"
              aria-label={t("common.foldSheetAria")}
              onMouseDown={(e) => e.stopPropagation()}
              onClick={(e) => {
                e.stopPropagation();
                onFoldSheet();
              }}
            >
              <PanelLeftClose className="size-3.5" />
            </Button>
          </Tooltip>
        )}
        <Tooltip content={t("common.closeSheetTooltip")}>
          <Button
            variant="ghost"
            size="icon-sm"
            data-sheet-close="true"
            aria-label={t("nav.closeSheet")}
            onClick={onCloseSheet}
          >
            <X className="size-3.5" />
          </Button>
        </Tooltip>
      </div>
    </header>
  );
}

export function PlanCriteria({
  entity,
  progress,
}: {
  entity: StreamEntity;
  progress: ReturnType<typeof computeEntityProgress>;
}) {
  const t = useT();
  if (entity.parts.length === 0) return null;
  return (
    <DisclosureSection
      data-plan-criteria="true"
      defaultOpen
      icon={<ShieldCheck className="size-3.5" />}
      title={t("sheet.planCriteriaHeading", { count: entity.parts.length })}
      meta={
        progress
          ? t("sheet.planCriteriaAccepted", {
              done: progress.done,
              total: progress.total,
            })
          : undefined
      }
    >
      {entity.parts.map((part) => (
        <div
          key={part.key}
          data-plan-criterion={part.key}
          className="px-3.5 py-3 space-y-2.5 transition-colors hover:bg-surface-subtle/30"
        >
          <div className="flow-root text-[13px] leading-relaxed text-foreground">
            <div className="float-right mb-1 ml-3 flex items-center gap-1.5">
              {part.testGuardPassed !== null &&
                part.testGuardPassed !== undefined &&
                (part.testGuardPassed ? (
                  <span className="inline-flex items-center gap-1 rounded-full border border-border-subtle bg-surface-subtle/80 px-2 py-0.5 font-mono text-[11px] font-medium text-muted-foreground">
                    <span className="text-success-fg">✓</span>
                    <span>test-guard</span>
                  </span>
                ) : (
                  <Badge variant="danger">test-guard ✕</Badge>
                ))}
              {part.state === "accepted" ? (
                <span className="inline-flex items-center gap-1.5 rounded-full border border-border-subtle bg-surface-subtle/80 px-2 py-0.5 text-[11px] font-medium text-muted-foreground">
                  <span
                    className="size-1.5 rounded-full bg-success-fg"
                    aria-hidden="true"
                  />
                  <span>{humanPartStateLabel(part.state)}</span>
                </span>
              ) : (
                <Badge variant="outline">
                  {humanPartStateLabel(part.state)}
                </Badge>
              )}
            </div>
            <span className="float-left mr-2 mt-0.5 inline-flex items-center gap-1 rounded-md border border-border-subtle bg-surface-subtle/80 px-1.5 py-0.5 font-mono text-[11px] font-semibold leading-none text-muted-foreground">
              <span
                className="size-1.5 rounded-full bg-l2-bar"
                aria-hidden="true"
              />
              <span>{part.key}</span>
            </span>
            {part.text}
          </div>

          {part.body && (
            <div className="rounded-lg bg-surface-subtle/35 px-3 py-2">
              <MarkdownProse content={part.body} className="text-[12.5px]" />
            </div>
          )}

          {part.paths.length > 0 && (
            <div>
              <BadgeOverflow
                items={part.paths}
                max={4}
                getKey={(p) => p}
                renderBadge={(p) => (
                  <CopyChip
                    kind="path"
                    value={p}
                    wrap
                    icon={<FolderGit2 className="size-3" />}
                  />
                )}
              />
            </div>
          )}

          {part.requiredChecks.length > 0 && (
            <div className="flex flex-wrap gap-1.5">
              {part.requiredChecks.map((c) => (
                <span
                  key={c}
                  className="inline-flex items-center gap-1 rounded-md border border-border-subtle bg-surface-subtle/80 px-1.5 py-0.5 text-[11px] text-muted-foreground"
                >
                  <ShieldCheck className="size-3 text-success-fg" />
                  {c}
                </span>
              ))}
            </div>
          )}
        </div>
      ))}
    </DisclosureSection>
  );
}

export function PlanProposal({
  proposalFile,
}: {
  proposalFile?: StreamEntity["openspecFiles"][number];
}) {
  return (
    <>
      {proposalFile && (
        <article className="space-y-2.5 border-t border-border-subtle pt-4">
          <div className="flex items-center justify-between gap-2">
            <span className="inline-flex items-center gap-1.5 font-mono text-[11.5px] font-medium text-l2-fg">
              <FileText className="size-3.5" />
              {proposalFile.path}
            </span>
            <Badge variant="outline" mono>
              OpenSpec
            </Badge>
          </div>
          <MarkdownProse content={proposalFile.body} className="text-[13px]" />
        </article>
      )}
    </>
  );
}

export function PlanHistory({
  entity,
  onOpenDiffSheet,
}: Pick<SpecSheetProps, "entity" | "onOpenDiffSheet">) {
  const t = useT();
  if (entity.history.length === 0) return null;
  return (
    <DisclosureSection
      data-plan-history="true"
      defaultOpen
      icon={<CheckCircle2 className="size-3.5" />}
      title={t("sheet.planHistoryHeading", { count: entity.history.length })}
    >
      {entity.history.slice(0, 8).map((h) => {
        const rowFocus: DiffFocusTarget | undefined = h.commitSha
          ? {
              partKey: h.key ?? undefined,
              commitSha: h.commitSha,
              requestId: h.id,
            }
          : undefined;
        const canOpenRowDiff = Boolean(h.commitSha || entity.hasDiff);
        const detail = [h.ref ? `ref ${h.ref}` : "", h.reason]
          .filter(Boolean)
          .join(" — ");
        const dotClass =
          h.decision === "approve"
            ? "bg-success-fg"
            : !h.decision
              ? "bg-info-fg"
              : "bg-warning-fg";
        return (
          <div
            key={h.id}
            data-plan-history-row={h.id}
            role={canOpenRowDiff ? "button" : undefined}
            tabIndex={canOpenRowDiff ? 0 : undefined}
            onClick={() => canOpenRowDiff && onOpenDiffSheet(rowFocus)}
            onKeyDown={
              canOpenRowDiff
                ? (e) => {
                    if (e.key === "Enter" || e.key === " ") {
                      e.preventDefault();
                      onOpenDiffSheet(rowFocus);
                    }
                  }
                : undefined
            }
            className={cn(
              "flex items-start justify-between gap-2.5 px-3.5 py-2.5 transition-colors",
              canOpenRowDiff && "hover:bg-surface-subtle/50 cursor-pointer",
            )}
          >
            <div className="flex min-w-0 flex-1 items-start gap-2.5">
              <span
                className={cn("mt-1.5 size-2 shrink-0 rounded-full", dotClass)}
                aria-hidden="true"
              />
              <div className="min-w-0 flex-1 space-y-0.5">
                <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
                  <span className="text-[12.5px] font-medium text-foreground">
                    {`${h.key ? `Сдача ${h.key}` : "План OpenSpec"} · ${humanDecisionLabel(h.decision)}`}
                  </span>
                  {h.at && (
                    <span className="font-mono text-[11px] text-muted-foreground">
                      {h.at}
                    </span>
                  )}
                </div>
                {detail && (
                  <p className="text-[12px] leading-snug text-muted-foreground break-words">
                    {detail}
                  </p>
                )}
              </div>
            </div>
            {h.commitSha && (
              <Button
                variant="outline"
                size="xs"
                data-history-diff-btn={h.key ?? String(h.id)}
                title={`Открыть дифф ${h.key ? h.key : h.commitSha.slice(0, 7)}`}
                onClick={(e) => {
                  e.stopPropagation();
                  onOpenDiffSheet(rowFocus);
                }}
                className="mt-0.5 h-6 shrink-0 px-2 text-[11px]"
              >
                <FileCode2 className="size-3 text-l1-fg" />
                <span>Дифф</span>
              </Button>
            )}
          </div>
        );
      })}
    </DisclosureSection>
  );
}

const MAX_INLINE_PLAN_ADRS = 4;

export function PlanAffectedScope({
  affectedContext,
  openSpecC4,
  openSpecDoc,
}: {
  affectedContext: ReturnType<typeof extractAffectedPlanContext>;
  openSpecC4: (nodeId: string) => void;
  openSpecDoc: (docQuery: string) => void;
}) {
  const t = useT();
  const adrKey = affectedContext.adrs.map((a) => a.code).join(",");
  const [adrsExpanded, setAdrsExpanded] = React.useState(false);

  React.useEffect(() => {
    setAdrsExpanded(false);
  }, [adrKey]);

  const hasAffectedContext =
    affectedContext.c4.length > 0 ||
    affectedContext.specs.length > 0 ||
    affectedContext.adrs.length > 0;
  if (!hasAffectedContext) return null;

  const visibleAdrs = adrsExpanded
    ? affectedContext.adrs
    : affectedContext.adrs.slice(0, MAX_INLINE_PLAN_ADRS);
  const hiddenAdrCount = Math.max(
    0,
    affectedContext.adrs.length - MAX_INLINE_PLAN_ADRS,
  );

  return (
    <footer
      data-plan-affected-context="true"
      className="flex flex-wrap items-center gap-1.5 border-t border-border-subtle pt-3"
    >
      <span className="mr-1 text-[10.5px] font-medium uppercase tracking-wider text-muted-foreground">
        {t("sheet.planAffectedLabel")}
      </span>
      {affectedContext.c4.map((comp) => (
        <button
          key={`plan-c4-${comp.id}`}
          type="button"
          data-affected-c4={comp.id}
          title={comp.label}
          onClick={() => openSpecC4(comp.id)}
          className="inline-flex items-center gap-1 rounded-lg border border-c4-border/75 bg-c4-bg/45 px-2 py-0.5 font-mono text-[10.5px] font-medium text-c4-fg hover:bg-c4-bg transition-colors cursor-pointer"
        >
          <Box className="size-2.5 shrink-0" />
          <span>C4 · {comp.id}</span>
        </button>
      ))}
      {affectedContext.specs.map((spec) => (
        <button
          key={`plan-spec-${spec.slug}`}
          type="button"
          data-affected-spec={spec.slug}
          title={spec.title}
          onClick={() => openSpecDoc(spec.docQuery)}
          className="inline-flex items-center gap-1 rounded-lg border border-l2-border/75 bg-l2-bg/40 px-2 py-0.5 font-mono text-[10.5px] font-medium text-l2-fg hover:bg-l2-bg/80 transition-colors cursor-pointer"
        >
          <Layers className="size-2.5 shrink-0" />
          <span>{spec.slug}</span>
        </button>
      ))}
      {visibleAdrs.map((adr) => (
        <button
          key={`plan-adr-${adr.code}`}
          type="button"
          data-affected-adr={adr.code}
          title={adr.title}
          onClick={() => openSpecDoc(adr.docQuery)}
          className="inline-flex items-center gap-1 rounded-lg border border-border bg-surface-subtle/70 px-2 py-0.5 font-mono text-[10.5px] font-medium text-foreground-secondary hover:border-border-strong hover:text-foreground transition-colors cursor-pointer"
        >
          <BookOpen className="size-2.5 shrink-0" />
          <span>{adr.code}</span>
        </button>
      ))}
      {hiddenAdrCount > 0 && (
        <button
          type="button"
          data-affected-adr-toggle="true"
          aria-expanded={adrsExpanded}
          onClick={() => setAdrsExpanded((v) => !v)}
          className="inline-flex items-center gap-1 rounded-lg border border-border-subtle bg-surface-subtle/75 px-2 py-0.5 font-mono text-[10.5px] font-medium text-muted-foreground hover:border-border-strong hover:text-foreground transition-colors cursor-pointer"
        >
          {adrsExpanded
            ? t("sheet.affectedAdrCollapse")
            : t("sheet.affectedAdrMore", { count: hiddenAdrCount })}
        </button>
      )}
    </footer>
  );
}
