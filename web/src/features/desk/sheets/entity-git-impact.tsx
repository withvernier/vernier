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
import { cn } from "@/lib/cn";
import { normalizeSpecSlug } from "@/lib/nav-graph";
import type { EntitySheetProps, EntitySheetState } from "./use-entity-sheet";

const MAX_INLINE_SPECS = 2;
const MAX_INLINE_FILES = 4;

function pluralRu(n: number, one: string, few: string, many: string): string {
  const mod100 = n % 100;
  const mod10 = n % 10;
  if (mod100 >= 11 && mod100 <= 14) return many;
  if (mod10 === 1) return one;
  if (mod10 >= 2 && mod10 <= 4) return few;
  return many;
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
    <section
      data-oob-impact-card="true"
      className="rounded-2xl border border-border bg-surface p-4 coss-panel space-y-3"
    >
      <GitImpactHeader
        reflexionState={reflexionState}
        driftChecking={driftChecking}
        handleCheckOobDrift={handleCheckOobDrift}
      />

      {/* Commit metadata strip */}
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

      <TaskOverlaps
        overlaps={effectiveOverlaps}
        onOpenRelatedTask={onOpenRelatedTask}
      />
      <ImpactLinks
        key={entity.id}
        effectiveC4={effectiveC4}
        effectiveSpecs={effectiveSpecs}
        effectiveAdrs={effectiveAdrs}
        onHoverLinkSheet={onHoverLinkSheet}
        openDocLink={openDocLink}
        openC4Link={openC4Link}
      />
      <ChangedFiles
        files={oob.files}
        oobFilesExpanded={oobFilesExpanded}
        setOobFilesExpanded={setOobFilesExpanded}
      />

      {/* Inline Drift Check Result */}
      {driftError && (
        <div className="rounded-xl border border-danger-border/80 bg-danger-bg/50 px-3 py-2 text-[12px] text-danger-fg">
          {driftError}
        </div>
      )}
      {driftResult && (
        <DriftResult driftResult={driftResult} commitSha={oob.commitSha} />
      )}
    </section>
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
      <div className="rounded-xl border border-warning-border/80 bg-warning-bg/35 p-3 space-y-2">
        <div className="flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wider text-warning-fg">
          <AlertTriangle className="size-3.5 shrink-0" />
          Пересечение с активными задачами ({overlaps.length})
        </div>
        <div className="space-y-1.5">
          {overlaps.map((ov, idx) => {
            const targetCode = ov.taskKey || ov.taskId || "";
            return (
              <div
                key={`${targetCode}-${idx}`}
                className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-warning-border/50 bg-surface/85 px-2.5 py-1.5 text-[12px]"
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
                    Открыть {targetCode}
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

function ImpactC4Chip({
  compId,
  openC4Link,
  onHoverLinkSheet,
}: { compId: string } & Pick<EntitySheetProps, "onHoverLinkSheet"> &
  Pick<EntitySheetState, "openC4Link">) {
  return (
    <button
      type="button"
      data-flow-link={`c4:${compId}`}
      onClick={() => openC4Link(compId)}
      onMouseEnter={() => onHoverLinkSheet?.(`c4:${compId}`)}
      onMouseLeave={() => onHoverLinkSheet?.(null)}
      className="inline-flex items-center gap-1 rounded-lg border border-c4-border/80 bg-c4-bg/55 px-2 py-0.5 font-mono text-[11px] font-medium text-c4-fg hover:bg-c4-bg transition-colors cursor-pointer"
    >
      <Box className="size-3" />
      <span>C4 · {compId}</span>
    </button>
  );
}

function ImpactSpecChip({
  rawSpec,
  openDocLink,
  onHoverLinkSheet,
}: { rawSpec: string } & Pick<EntitySheetProps, "onHoverLinkSheet"> &
  Pick<EntitySheetState, "openDocLink">) {
  const slug = normalizeSpecSlug(rawSpec);
  return (
    <button
      type="button"
      data-flow-link={`doc:openspec/specs/${slug}`}
      onClick={() => openDocLink(`openspec/specs/${slug}/spec.md`)}
      onMouseEnter={() => onHoverLinkSheet?.(`doc:openspec/specs/${slug}`)}
      onMouseLeave={() => onHoverLinkSheet?.(null)}
      className="inline-flex items-center gap-1 rounded-lg border border-l2-border/80 bg-l2-bg/45 px-2 py-0.5 font-mono text-[11px] font-medium text-l2-fg hover:bg-l2-bg/80 transition-colors cursor-pointer"
    >
      <Layers className="size-3" />
      <span>{slug}</span>
    </button>
  );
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
        <button
          key={`oob-adr-${adrCode}`}
          type="button"
          data-flow-link={`doc:${adrCode.toLowerCase()}`}
          onClick={() => openDocLink(adrCode)}
          onMouseEnter={() =>
            onHoverLinkSheet?.(`doc:${adrCode.toLowerCase()}`)
          }
          onMouseLeave={() => onHoverLinkSheet?.(null)}
          className="inline-flex items-center gap-1 rounded-lg border border-border bg-surface-subtle/75 px-2 py-0.5 font-mono text-[11px] font-medium text-foreground-secondary hover:border-border-strong hover:text-foreground transition-colors cursor-pointer"
        >
          <BookOpen className="size-3" />
          <span>{adrCode}</span>
        </button>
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
          Контур:
        </span>
        {effectiveC4.map((compId) => (
          <ImpactC4Chip
            key={`oob-c4-${compId}`}
            compId={compId}
            openC4Link={openC4Link}
            onHoverLinkSheet={onHoverLinkSheet}
          />
        ))}
        {inlineSpecs.map((rawSpec) => (
          <ImpactSpecChip
            key={`oob-spec-${normalizeSpecSlug(rawSpec)}`}
            rawSpec={rawSpec}
            openDocLink={openDocLink}
            onHoverLinkSheet={onHoverLinkSheet}
          />
        ))}
        {extraSpecs.length > 0 && (
          <button
            type="button"
            data-oob-specs-toggle="true"
            aria-expanded={specsExpanded}
            onClick={() => setSpecsExpanded((v) => !v)}
            className="inline-flex items-center gap-1 rounded-lg border border-border bg-surface-subtle/75 px-2 py-0.5 font-mono text-[11px] font-medium text-foreground-secondary hover:border-border-strong hover:text-foreground transition-colors cursor-pointer"
          >
            {specsExpanded
              ? "Свернуть спеки ▴"
              : `+${extraSpecs.length} ${pluralRu(extraSpecs.length, "спека", "спеки", "спек")} ▾`}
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
              {adrsExpanded ? "Свернуть ADR ▴" : `ADR (${adrCodes.length}) ▾`}
            </span>
          </button>
        )}
      </div>

      {specsExpanded && extraSpecs.length > 0 && (
        <div
          data-oob-specs-extra="true"
          className="flex flex-wrap items-center gap-1.5"
        >
          {extraSpecs.map((rawSpec) => (
            <ImpactSpecChip
              key={`oob-spec-extra-${normalizeSpecSlug(rawSpec)}`}
              rawSpec={rawSpec}
              openDocLink={openDocLink}
              onHoverLinkSheet={onHoverLinkSheet}
            />
          ))}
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

function DriftResult({
  driftResult,
  commitSha,
}: {
  driftResult: NonNullable<EntitySheetState["driftResult"]>;
  commitSha: string;
}) {
  return (
    <div
      data-oob-drift-result="true"
      data-oob-drift-status={
        driftResult.reflexion_ok === false
          ? "drift"
          : driftResult.reflexion_ok === true
            ? "verified"
            : "unverified"
      }
      className="rounded-xl border border-border-subtle bg-surface-subtle/45 p-3 space-y-2 text-[12px]"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span
          className={cn(
            "inline-flex items-center gap-1.5 font-medium",
            driftResult.reflexion_ok === false
              ? "text-danger-fg"
              : driftResult.reflexion_ok === true
                ? "text-success-fg"
                : "text-warning-fg",
          )}
        >
          {driftResult.reflexion_ok === true ? (
            <CheckCircle2 className="size-3.5 shrink-0" />
          ) : (
            <AlertTriangle className="size-3.5 shrink-0" />
          )}
          {driftResult.reflexion_ok === false
            ? "Обнаружен архитектурный дрифт"
            : driftResult.reflexion_ok === true
              ? "Связи C4 соответствуют архитектуре"
              : "Статус C4 не подтверждён (нет данных reflexion)"}
        </span>
        <span className="font-mono text-[10.5px] text-muted-foreground">
          {driftResult.commit_sha?.slice(0, 7) || commitSha.slice(0, 7)}
        </span>
      </div>

      {Array.isArray(driftResult.divergences) &&
        driftResult.divergences.length > 0 && (
          <div className="space-y-1">
            <div className="text-[10.5px] font-semibold uppercase tracking-wider text-danger-fg">
              Незадекларированные связи ({driftResult.divergences.length})
            </div>
            <ul className="space-y-0.5 font-mono text-[11px] text-foreground-secondary">
              {driftResult.divergences.map((div, idx) => (
                <li key={`div-${idx}`}>
                  {typeof div === "string"
                    ? div
                    : `${div.from ?? "?"} → ${div.to ?? "?"}${div.reason ? ` (${div.reason})` : ""}`}
                </li>
              ))}
            </ul>
          </div>
        )}

      {Array.isArray(driftResult.absences) &&
        driftResult.absences.length > 0 && (
          <div className="space-y-1">
            <div className="text-[10.5px] font-semibold uppercase tracking-wider text-warning-fg">
              Отсутствующие связи ({driftResult.absences.length})
            </div>
            <ul className="space-y-0.5 font-mono text-[11px] text-foreground-secondary">
              {driftResult.absences.map((abs, idx) => (
                <li key={`abs-${idx}`}>
                  {typeof abs === "string"
                    ? abs
                    : `${abs.from ?? "?"} → ${abs.to ?? "?"}${abs.reason ? ` (${abs.reason})` : ""}`}
                </li>
              ))}
            </ul>
          </div>
        )}

      {Array.isArray(driftResult.stale_claims) &&
        driftResult.stale_claims.length > 0 && (
          <div className="space-y-1">
            <div className="text-[10.5px] font-semibold uppercase tracking-wider text-warning-fg">
              Устаревшие утверждения ({driftResult.stale_claims.length})
            </div>
            <ul className="space-y-0.5 text-[11.5px] text-foreground-secondary">
              {driftResult.stale_claims.map((cl, idx) => (
                <li key={`stale-${idx}`}>
                  {typeof cl === "string"
                    ? cl
                    : cl.statement || cl.id || "Утверждение"}
                </li>
              ))}
            </ul>
          </div>
        )}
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
    <div className="space-y-1.5 border-t border-border-subtle pt-2.5">
      <div className="flex items-center justify-between text-[10.5px] font-semibold uppercase tracking-wider text-muted-foreground">
        <span className="inline-flex items-center gap-1">
          <FolderGit2 className="size-3" />
          Затронутые файлы ({files.length})
        </span>
      </div>
      <div className="flex flex-wrap items-center gap-1.5">
        {visibleFiles.map((filePath) => (
          <CopyChip key={filePath} kind="path" value={filePath} />
        ))}
        {hiddenFilesCount > 0 && (
          <button
            type="button"
            data-oob-files-toggle="true"
            aria-expanded={oobFilesExpanded}
            onClick={() => setOobFilesExpanded((v) => !v)}
            className="inline-flex items-center gap-1 rounded-lg border border-border bg-surface-subtle/75 px-2 py-0.5 font-mono text-[11px] font-medium text-foreground-secondary hover:border-border-strong hover:text-foreground transition-colors cursor-pointer"
          >
            {oobFilesExpanded
              ? "Свернуть ▴"
              : `+${hiddenFilesCount} ${pluralRu(hiddenFilesCount, "файл", "файла", "файлов")} ▾`}
          </button>
        )}
      </div>
    </div>
  );
}

function GitImpactHeader({
  reflexionState,
  driftChecking,
  handleCheckOobDrift,
}: { reflexionState?: boolean | null } & Pick<
  EntitySheetState,
  "driftChecking" | "handleCheckOobDrift"
>) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-2">
      <div className="flex items-center gap-2 min-w-0">
        <span className="inline-flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">
          <GitCommitHorizontal className="size-3.5 text-warning-fg shrink-0" />
          Прямой коммит мимо harness
        </span>
        {reflexionState === false && (
          <span
            data-oob-reflexion-state="drift"
            className="inline-flex items-center rounded-full border border-danger-border/80 bg-danger-bg/65 px-2 py-0.5 font-mono text-[10px] font-medium text-danger-fg"
          >
            ≠ C4 дрифт
          </span>
        )}
        {reflexionState === true && (
          <span
            data-oob-reflexion-state="verified"
            className="inline-flex items-center rounded-full border border-success-border/75 bg-success-bg/55 px-2 py-0.5 font-mono text-[10px] font-medium text-success-fg"
          >
            ✓ C4 OK
          </span>
        )}
        {reflexionState == null && (
          <span
            data-oob-reflexion-state="unverified"
            className="inline-flex items-center rounded-full border border-warning-border/80 bg-warning-bg/55 px-2 py-0.5 font-mono text-[10px] font-medium text-warning-fg"
          >
            ? C4 не проверен
          </span>
        )}
      </div>
      <Button
        variant="outline"
        size="xs"
        data-oob-check-drift="true"
        disabled={driftChecking}
        onClick={() => void handleCheckOobDrift()}
      >
        <RefreshCw className={cn("size-3", driftChecking && "animate-spin")} />
        {driftChecking ? "Проверяю…" : "Проверить дрифт"}
      </Button>
    </div>
  );
}
