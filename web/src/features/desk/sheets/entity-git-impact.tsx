import {
  AlertTriangle,
  ArrowUpRight,
  BookOpen,
  Box,
  CheckCircle2,
  FolderGit2,
  GitBranch,
  GitCommitHorizontal,
  Layers,
  RefreshCw,
} from "lucide-react";
import * as React from "react";
import { Button } from "@/components/ui/button";
import { CopyChip } from "@/components/ui/copy-chip";
import { DisclosureSection } from "@/components/ui/disclosure-section";
import { cn } from "@/lib/cn";
import { type MessageKey, plural, t, useT } from "@/lib/i18n";
import { normalizeSpecSlug } from "@/lib/nav-graph";
import type { EntitySheetProps, EntitySheetState } from "./use-entity-sheet";

const MAX_INLINE_SPECS = 2;
const MAX_INLINE_FILES = 4;

function impactToggleLabel(kind: "Specs" | "Files", expanded: boolean, count: number) {
  if (expanded) return t(`sheet.gitImpactCollapse${kind}`);
  const many = t(`sheet.gitImpactMore${kind}Many`);
  return plural(count, {
    one: t(`sheet.gitImpactMore${kind}One`),
    few: t(`sheet.gitImpactMore${kind}Few`),
    many,
    other: many,
  });
}

export function EntityGitImpact({
  entity,
  onOpenRelatedTask,
  onHoverLinkSheet,
  oobFilesExpanded,
  setOobFilesExpanded,
  driftChecking,
  driftResult,
  driftError,
  handleCheckOobDrift,
  openDocLink,
  openC4Link,
}: Pick<EntitySheetProps, "entity" | "onOpenRelatedTask" | "onHoverLinkSheet"> &
  Pick<
    EntitySheetState,
    | "oobFilesExpanded"
    | "setOobFilesExpanded"
    | "driftChecking"
    | "driftResult"
    | "driftError"
    | "handleCheckOobDrift"
    | "openDocLink"
    | "openC4Link"
  >) {
  const tr = useT();
  const oob = entity.oobCommit;
  if (!oob) return null;
  const effectiveC4 = driftResult?.affected_c4 ?? oob.affectedC4;
  const effectiveSpecs = driftResult?.affected_specs ?? oob.affectedSpecs;
  const effectiveAdrs = driftResult?.affected_adrs ?? oob.affectedAdrs;
  const effectiveOverlaps = driftResult?.active_task_overlaps
    ? driftResult.active_task_overlaps.map((o) => ({
        taskKey: (o.task_key ?? o.task_id ?? "").trim(),
        taskId: o.task_id,
        overlappingPaths: o.overlapping_paths ?? [],
      }))
    : oob.activeTaskOverlaps;
  const reflexionState =
    driftResult !== null ? driftResult.reflexion_ok : oob.reflexionOk;
  return (
    <DisclosureSection
      data-oob-impact-card="true"
      defaultOpen
      icon={<GitCommitHorizontal className="size-3.5 text-warning-fg" />}
      title={tr("sheet.gitImpactTitle")}
      badge={<GitImpactStatusBadge reflexionState={reflexionState} />}
      headerActions={
        <Button
          variant="outline"
          size="xs"
          data-oob-check-drift="true"
          disabled={driftChecking}
          onClick={() => void handleCheckOobDrift()}
        >
          <RefreshCw className={cn("size-3", driftChecking && "animate-spin")} />
          {driftChecking ? tr("footer.checkingDrift") : tr("footer.checkDrift")}
        </Button>
      }
    >
      {/* Commit metadata + contour row */}
      <div className="px-3.5 py-2.5 space-y-2">
        <div className="flex flex-wrap items-center gap-2 text-[12px] text-foreground-secondary">
          {oob.commitSha && (
            <CopyChip
              kind="sha"
              value={oob.commitSha}
              display={oob.commitSha.slice(0, 7)}
              icon={<GitCommitHorizontal className="size-3" />}
            />
          )}
          <span className="inline-flex items-center gap-1 rounded-md border border-border-subtle bg-surface-subtle/60 px-2 py-0.5 font-mono text-[11px] text-foreground-secondary">
            <GitBranch className="size-3 text-muted-foreground" />
            {oob.branch}
          </span>
          <span className="text-[12px] text-muted-foreground">{oob.author}</span>
        </div>

        <ImpactLinks
          key={entity.code}
          effectiveC4={effectiveC4}
          effectiveSpecs={effectiveSpecs}
          effectiveAdrs={effectiveAdrs}
          onHoverLinkSheet={onHoverLinkSheet}
          openDocLink={openDocLink}
          openC4Link={openC4Link}
        />
      </div>

      <TaskOverlaps
        overlaps={effectiveOverlaps}
        onOpenRelatedTask={onOpenRelatedTask}
      />

      <ChangedFiles
        files={oob.files}
        oobFilesExpanded={oobFilesExpanded}
        setOobFilesExpanded={setOobFilesExpanded}
      />

      {/* Inline Drift Check Result */}
      {driftError && (
        <div className="bg-danger-bg/35 px-3.5 py-2 text-[12px] text-danger-fg">
          {driftError}
        </div>
      )}
      {driftResult && (
        <DriftResult driftResult={driftResult} commitSha={oob.commitSha} />
      )}
    </DisclosureSection>
  );
}

function TaskOverlaps({
  overlaps,
  onOpenRelatedTask,
}: {
  overlaps: NonNullable<
    EntitySheetProps["entity"]["oobCommit"]
  >["activeTaskOverlaps"];
} & Pick<EntitySheetProps, "onOpenRelatedTask">) {
  return (
    overlaps.length > 0 && (
      <div data-oob-overlaps="true" className="bg-warning-bg/25">
        <div className="flex items-center gap-1.5 px-3.5 pt-2.5 pb-1.5 text-[11px] font-semibold uppercase tracking-wider text-warning-fg">
          <AlertTriangle className="size-3.5 shrink-0" />
          {t("sheet.gitImpactOverlaps", { count: overlaps.length })}
        </div>
        <div className="divide-y divide-warning-border/35">
          {overlaps.map((ov, idx) => {
            const targetCode = ov.taskKey || ov.taskId || "";
            return (
              <div
                key={`${targetCode}-${idx}`}
                className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2 text-[12px] transition-colors hover:bg-warning-bg/35"
              >
                <div className="min-w-0 flex-1">
                  <span className="font-mono text-[11.5px] font-semibold text-foreground">
                    {targetCode}
                  </span>
                  {ov.overlappingPaths.length > 0 && (
                    <span className="ml-2 font-mono text-[11px] text-muted-foreground">
                      {ov.overlappingPaths.slice(0, 2).join(", ")}
                      {ov.overlappingPaths.length > 2
                        ? ` +${ov.overlappingPaths.length - 2}`
                        : ""}
                    </span>
                  )}
                </div>
                {targetCode && (
                  <Button
                    variant="outline"
                    size="xs"
                    onClick={() => onOpenRelatedTask(targetCode)}
                    className="h-6 px-2 text-[11px]"
                  >
                    {t("today.openCode", { code: targetCode })}
                    <ArrowUpRight className="size-3" />
                  </Button>
                )}
              </div>
            );
          })}
        </div>
      </div>
    )
  );
}

const IMPACT_LINK_STYLES = {
  c4: {
    Icon: Box,
    surface: "border-c4-border/80 bg-c4-bg/55",
    text: "text-c4-fg hover:bg-c4-bg",
  },
  spec: {
    Icon: Layers,
    surface: "border-l2-border/80 bg-l2-bg/45",
    text: "text-l2-fg hover:bg-l2-bg/80",
  },
  adr: {
    Icon: BookOpen,
    surface: "border-border bg-surface-subtle/75",
    text: "text-foreground-secondary hover:border-border-strong hover:text-foreground",
  },
};

function ImpactLinkChip({
  kind,
  link,
  onOpen,
  onHoverLinkSheet,
  children,
}: {
  kind: keyof typeof IMPACT_LINK_STYLES;
  link: string;
  onOpen: () => void;
  children: React.ReactNode;
} & Pick<EntitySheetProps, "onHoverLinkSheet">) {
  const { Icon, surface, text } = IMPACT_LINK_STYLES[kind];
  return (
    <button
      type="button"
      data-flow-link={link}
      onClick={onOpen}
      onMouseEnter={() => onHoverLinkSheet?.(link)}
      onMouseLeave={() => onHoverLinkSheet?.(null)}
      className={`inline-flex items-center gap-1 rounded-lg border ${surface} px-2 py-0.5 font-mono text-[11px] font-medium ${text} transition-colors cursor-pointer`}
    >
      <Icon className="size-3" />
      <span>{children}</span>
    </button>
  );
}

function ImpactSpecChips({
  specs,
  keyPrefix,
  openDocLink,
  onHoverLinkSheet,
}: { specs: string[]; keyPrefix: string } & Pick<EntitySheetProps, "onHoverLinkSheet"> &
  Pick<EntitySheetState, "openDocLink">) {
  return specs.map((spec) => {
    const slug = normalizeSpecSlug(spec);
    const path = `openspec/specs/${slug}`;
    return (
      <ImpactLinkChip
        key={`${keyPrefix}-${slug}`}
        kind="spec"
        link={`doc:${path}`}
        onOpen={() => openDocLink(`${path}/spec.md`)}
        onHoverLinkSheet={onHoverLinkSheet}
      >
        {slug}
      </ImpactLinkChip>
    );
  });
}

function ImpactAdrGrid({
  adrCodes,
  openDocLink,
  onHoverLinkSheet,
}: { adrCodes: string[] } & Pick<EntitySheetProps, "onHoverLinkSheet"> &
  Pick<EntitySheetState, "openDocLink">) {
  return (
    <div
      data-oob-adr-grid="true"
      className="flex flex-wrap items-center gap-1.5"
    >
      {adrCodes.map((adrCode) => (
        <ImpactLinkChip
          key={`oob-adr-${adrCode}`}
          kind="adr"
          link={`doc:${adrCode.toLowerCase()}`}
          onOpen={() => openDocLink(adrCode)}
          onHoverLinkSheet={onHoverLinkSheet}
        >
          {adrCode}
        </ImpactLinkChip>
      ))}
    </div>
  );
}

function ImpactLinks({
  effectiveC4,
  effectiveSpecs,
  effectiveAdrs,
  onHoverLinkSheet,
  openDocLink,
  openC4Link,
}: {
  effectiveC4: string[];
  effectiveSpecs: string[];
  effectiveAdrs: string[];
} & Pick<EntitySheetProps, "onHoverLinkSheet"> &
  Pick<EntitySheetState, "openDocLink" | "openC4Link">) {
  const [specsExpanded, setSpecsExpanded] = React.useState(false);
  const [adrsExpanded, setAdrsExpanded] = React.useState(false);

  if (
    effectiveC4.length === 0 &&
    effectiveSpecs.length === 0 &&
    effectiveAdrs.length === 0
  ) {
    return null;
  }

  const inlineSpecs = effectiveSpecs.slice(0, MAX_INLINE_SPECS);
  const extraSpecs = effectiveSpecs.slice(MAX_INLINE_SPECS);
  const adrCodes = effectiveAdrs.map((adr) => adr.toUpperCase());

  return (
    <div className="space-y-1.5">
      <div className="flex flex-wrap items-center gap-1.5">
        <span className="mr-0.5 font-mono text-[10px] font-medium uppercase tracking-wider text-muted-foreground">
          {t("sheet.gitImpactContour")}
        </span>
        {effectiveC4.map((compId) => (
          <ImpactLinkChip
            key={`oob-c4-${compId}`}
            kind="c4"
            link={`c4:${compId}`}
            onOpen={() => openC4Link(compId)}
            onHoverLinkSheet={onHoverLinkSheet}
          >
            C4 · {compId}
          </ImpactLinkChip>
        ))}
        <ImpactSpecChips
          specs={inlineSpecs}
          keyPrefix="oob-spec"
          openDocLink={openDocLink}
          onHoverLinkSheet={onHoverLinkSheet}
        />
        {extraSpecs.length > 0 && (
          <button
            type="button"
            data-oob-specs-toggle="true"
            aria-expanded={specsExpanded}
            onClick={() => setSpecsExpanded((v) => !v)}
            className="inline-flex items-center gap-1 rounded-lg border border-border bg-surface-subtle/75 px-2 py-0.5 font-mono text-[11px] font-medium text-foreground-secondary hover:border-border-strong hover:text-foreground transition-colors cursor-pointer"
          >
            {impactToggleLabel("Specs", specsExpanded, extraSpecs.length)}
          </button>
        )}
        {adrCodes.length > 0 && (
          <button
            type="button"
            data-oob-adr-toggle="true"
            aria-expanded={adrsExpanded}
            title={adrCodes.join(", ")}
            onClick={() => setAdrsExpanded((v) => !v)}
            className="inline-flex items-center gap-1 rounded-lg border border-l2-border/75 bg-surface-subtle/75 px-2 py-0.5 font-mono text-[11px] font-medium text-l2-fg hover:border-l2-border hover:bg-l2-bg/45 transition-colors cursor-pointer"
          >
            <BookOpen className="size-3" />
            <span>
              {adrsExpanded ? t("sheet.gitImpactCollapseAdr") : `ADR (${adrCodes.length}) ▾`}
            </span>
          </button>
        )}
      </div>

      {specsExpanded && extraSpecs.length > 0 && (
        <div
          data-oob-specs-extra="true"
          className="flex flex-wrap items-center gap-1.5"
        >
          <ImpactSpecChips
            specs={extraSpecs}
            keyPrefix="oob-spec-extra"
            openDocLink={openDocLink}
            onHoverLinkSheet={onHoverLinkSheet}
          />
        </div>
      )}

      {adrsExpanded && adrCodes.length > 0 && (
        <ImpactAdrGrid
          adrCodes={adrCodes}
          openDocLink={openDocLink}
          onHoverLinkSheet={onHoverLinkSheet}
        />
      )}
    </div>
  );
}

const REFLEXION_STATUS = {
  drift: {
    Icon: AlertTriangle,
    text: "text-danger-fg",
    resultLabel: "sheet.gitImpactDriftFound",
    badgeLabel: "sheet.gitImpactDriftBadge",
    badgeSurface: "border-danger-border/80 bg-danger-bg/65",
  },
  verified: {
    Icon: CheckCircle2,
    text: "text-success-fg",
    resultLabel: "sheet.gitImpactDriftOk",
    badgeLabel: null,
    badgeSurface: "border-success-border/75 bg-success-bg/55",
  },
  unverified: {
    Icon: AlertTriangle,
    text: "text-warning-fg",
    resultLabel: "sheet.gitImpactDriftUnverified",
    badgeLabel: "sheet.gitImpactUnverifiedBadge",
    badgeSurface: "border-warning-border/80 bg-warning-bg/55",
  },
} as const;

function reflexionStatus(state?: boolean | null): keyof typeof REFLEXION_STATUS {
  if (state === false) return "drift";
  if (state === true) return "verified";
  return "unverified";
}

type DriftCheckResult = NonNullable<EntitySheetState["driftResult"]>;
type DriftEdge = NonNullable<DriftCheckResult["divergences"]>[number];

function formatDriftEdge(edge: DriftEdge) {
  if (typeof edge === "string") return edge;
  return `${edge.from ?? "?"} → ${edge.to ?? "?"}${edge.reason ? ` (${edge.reason})` : ""}`;
}

function DriftFindings<T>({
  items,
  title,
  id,
  formatItem,
}: {
  items?: T[];
  title: MessageKey;
  id: "div" | "abs" | "stale";
  formatItem: (item: T) => string;
}) {
  if (!Array.isArray(items) || items.length === 0) return null;
  const titleTone = id === "div" ? "text-danger-fg" : "text-warning-fg";
  const listType = id === "stale" ? "text-[11.5px]" : "font-mono text-[11px]";
  return (
    <div className="space-y-1">
      <div className={`text-[10.5px] font-semibold uppercase tracking-wider ${titleTone}`}>
        {t(title, { count: items.length })}
      </div>
      <ul className={`space-y-0.5 ${listType} text-foreground-secondary`}>
        {items.map((item, idx) => (
          <li key={`${id}-${idx}`}>{formatItem(item)}</li>
        ))}
      </ul>
    </div>
  );
}

function DriftResult({
  driftResult,
  commitSha,
}: {
  driftResult: DriftCheckResult;
  commitSha: string;
}) {
  const status = reflexionStatus(driftResult.reflexion_ok);
  const { Icon, text, resultLabel } = REFLEXION_STATUS[status];
  return (
    <div
      data-oob-drift-result="true"
      data-oob-drift-status={status}
      className="bg-surface-subtle/30 px-3.5 py-2.5 space-y-2 text-[12px]"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className={`inline-flex items-center gap-1.5 font-medium ${text}`}>
          <Icon className="size-3.5 shrink-0" />
          {t(resultLabel)}
        </span>
        <span className="font-mono text-[10.5px] text-muted-foreground">
          {driftResult.commit_sha?.slice(0, 7) || commitSha.slice(0, 7)}
        </span>
      </div>

      <DriftFindings
        items={driftResult.divergences}
        title="sheet.gitImpactDivergences"
        id="div"
        formatItem={formatDriftEdge}
      />
      <DriftFindings
        items={driftResult.absences}
        title="sheet.gitImpactAbsences"
        id="abs"
        formatItem={formatDriftEdge}
      />
      <DriftFindings
        items={driftResult.stale_claims}
        title="sheet.gitImpactStaleClaims"
        id="stale"
        formatItem={(claim) =>
          typeof claim === "string"
            ? claim
            : claim.statement || claim.id || t("sheet.gitImpactClaimFallback")
        }
      />
    </div>
  );
}

function ChangedFiles({
  files,
  oobFilesExpanded,
  setOobFilesExpanded,
}: { files: string[] } & Pick<
  EntitySheetState,
  "oobFilesExpanded" | "setOobFilesExpanded"
>) {
  if (files.length === 0) return null;
  const visibleFiles = oobFilesExpanded
    ? files
    : files.slice(0, MAX_INLINE_FILES);
  const hiddenFilesCount = Math.max(0, files.length - MAX_INLINE_FILES);
  return (
    <div data-oob-files="true" className="divide-y divide-border-subtle/70">
      <div className="flex items-center justify-between bg-surface-subtle/20 px-3.5 py-1.5 text-[10.5px] font-semibold uppercase tracking-wider text-muted-foreground">
        <span className="inline-flex items-center gap-1.5">
          <FolderGit2 className="size-3" />
          {t("sheet.gitImpactFiles", { count: files.length })}
        </span>
      </div>
      {visibleFiles.map((filePath) => (
        <div
          key={filePath}
          data-oob-file-row={filePath}
          className="flex items-center px-3.5 py-1.5 transition-colors hover:bg-surface-subtle/40"
        >
          <CopyChip kind="path" value={filePath} />
        </div>
      ))}
      {hiddenFilesCount > 0 && (
        <button
          type="button"
          data-oob-files-toggle="true"
          aria-expanded={oobFilesExpanded}
          onClick={() => setOobFilesExpanded((v) => !v)}
          className="flex w-full items-center justify-center px-3.5 py-1.5 font-mono text-[11px] font-medium text-muted-foreground transition-colors hover:bg-surface-subtle/50 hover:text-foreground cursor-pointer"
        >
          {impactToggleLabel("Files", oobFilesExpanded, hiddenFilesCount)}
        </button>
      )}
    </div>
  );
}

function GitImpactStatusBadge({
  reflexionState,
}: {
  reflexionState?: boolean | null;
}) {
  const tr = useT();
  const status = reflexionStatus(reflexionState);
  const { badgeLabel, badgeSurface, text } = REFLEXION_STATUS[status];
  return (
    <span
      data-oob-reflexion-state={status}
      className={`inline-flex items-center rounded-full border ${badgeSurface} px-2 py-0.5 font-mono text-[10px] font-medium ${text}`}
    >
      {badgeLabel ? tr(badgeLabel) : "✓ C4 OK"}
    </span>
  );
}
