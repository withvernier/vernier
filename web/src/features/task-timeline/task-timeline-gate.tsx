import {
  ArrowUpRight,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  GitBranch,
} from "lucide-react";
import { useState } from "react";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import { cn } from "@/lib/cn";
import { type Locale, useLocale, useT } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import type { EntityGate, PreFlightBlocker } from "@/lib/vernier-insights";
import { EvidenceList, type ProofProps, summarizeProof } from "./review-proof";
import { proofLabels } from "./review-proof-labels";
import {
  ActiveWorkProgress,
  CollapsibleTaskPlan,
  stripPartKeyPrefix,
  TaskPartsList,
} from "./task-timeline-parts";

export {
  ActiveWorkProgress,
  CollapsibleTaskPlan,
  stripPartKeyPrefix,
  TaskPartsList,
};

const gateLabels: Record<Locale, { pathsHeld: string; preflight: string; dirtyFiles: string }> = {
  en: {
    pathsHeld: "Another task is already working on these paths",
    preflight: "Plan preflight: overlaps with active branches",
    dirtyFiles: "Uncommitted files",
  },
  ru: {
    pathsHeld: "Пути этой задачи удерживаются впереди идущим решением",
    preflight: "Pre-flight плана: пересечение с уже активными ветками",
    dirtyFiles: "Незакоммиченные файлы",
  },
  "zh-CN": {
    pathsHeld: "其他任务已在处理这些路径",
    preflight: "计划预检：与活跃分支重叠",
    dirtyFiles: "未提交的文件",
  },
  ja: {
    pathsHeld: "別のタスクがこれらのパスで作業中です",
    preflight: "計画の事前確認：作業中のブランチと重複",
    dirtyFiles: "未コミットのファイル",
  },
  de: {
    pathsHeld: "Eine andere Aufgabe bearbeitet diese Pfade bereits",
    preflight: "Planprüfung: Überschneidungen mit aktiven Branches",
    dirtyFiles: "Dateien mit nicht committeten Änderungen",
  },
  es: {
    pathsHeld: "Otra tarea ya está trabajando en estas rutas",
    preflight: "Comprobación del plan: coincidencias con ramas activas",
    dirtyFiles: "Archivos sin confirmar",
  },
  fr: {
    pathsHeld: "Une autre tâche travaille déjà sur ces chemins",
    preflight: "Vérification du plan : chevauchements avec des branches actives",
    dirtyFiles: "Fichiers non commités",
  },
  ko: {
    pathsHeld: "다른 작업이 이미 이 경로에서 진행 중입니다",
    preflight: "계획 사전 검사: 활성 브랜치와 겹치는 경로",
    dirtyFiles: "커밋되지 않은 파일",
  },
  "pt-BR": {
    pathsHeld: "Outra tarefa já está trabalhando nestes caminhos",
    preflight: "Verificação do plano: sobreposição com branches ativos",
    dirtyFiles: "Arquivos sem commit",
  },
};

interface TaskTimelineTitleProps {
  priority?: string | null;
  cleanTitle: string;
}

export function TaskTimelineTitle({
  priority,
  cleanTitle,
}: TaskTimelineTitleProps) {
  return (
    <h2 className="text-[19px] font-semibold leading-[1.28] tracking-[-0.02em] text-foreground">
      {priority && (
        <span
          className={cn(
            "mr-2 inline-flex align-[2px] items-center rounded border px-1.5 py-0.5 font-mono text-[10px] font-semibold leading-none",
            priority === "P0"
              ? "border-danger-border/80 bg-danger-bg/60 text-danger-fg"
              : priority === "P1"
                ? "border-border bg-surface-subtle text-foreground-secondary"
                : "border-border-subtle bg-surface-subtle/60 text-muted-foreground",
          )}
        >
          {priority}
        </span>
      )}
      {cleanTitle}
    </h2>
  );
}

interface TaskTimelineStepBarProps {
  step: string;
  version?: number | null;
  source?: { id: number; sender: string; timeLabel?: string };
  merge?: NonNullable<StreamEntity["liveRef"]>["merge"];
  active: boolean;
}

export function TaskTimelineStepBar({
  version,
  source,
  merge,
  active,
}: TaskTimelineStepBarProps) {
  const metaParts: string[] = [];
  if (source) {
    metaParts.push(`№${source.id}`);
    if (source.sender) metaParts.push(source.sender);
    if (source.timeLabel) metaParts.push(source.timeLabel);
  }
  const hasMergeBranch = Boolean(merge && active);
  if (metaParts.length === 0 && !version && !hasMergeBranch) return null;

  return (
    <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted-foreground">
      {metaParts.length > 0 && <span>{metaParts.join(" · ")}</span>}
      {version && (
        <span className="inline-flex h-5 items-center rounded-md border border-border-subtle bg-surface-subtle px-1.5 font-mono text-[11px] font-medium leading-none text-foreground-secondary">
          v{version}
        </span>
      )}
      {hasMergeBranch && merge && (
        <span className="inline-flex h-5 items-center gap-1 rounded-md border border-border-subtle bg-surface-subtle px-1.5 font-mono text-[11px] font-medium leading-none text-foreground-secondary">
          <GitBranch className="size-3 shrink-0 text-l4-fg" />
          <span className="truncate max-w-[260px]">
            {merge.source || merge.sha.slice(0, 8)} → {merge.target}
          </span>
        </span>
      )}
    </div>
  );
}

interface PreflightBlockersCardProps {
  blockers: PreFlightBlocker[];
  gate: EntityGate;
  onOpenRelatedTask?: (code: string) => void;
}

export function PreflightBlockersCard({
  blockers,
  gate,
  onOpenRelatedTask,
}: PreflightBlockersCardProps) {
  const [locale] = useLocale();
  const tr = useT();
  const labels = gateLabels[locale];
  if (blockers.length === 0) return null;
  return (
    <div
      data-preflight-blockers={blockers.length}
      className="rounded-xl border border-danger-border/65 bg-danger-bg/15 divide-y divide-border-subtle/70"
    >
      <div className="px-3 py-1.5 text-[11px] font-medium text-danger-fg">
        {gate === "active_work" ? labels.pathsHeld : labels.preflight}
      </div>
      {blockers.map((b) => (
        <div
          key={b.peerCode}
          className="flex items-center justify-between gap-2 px-3 py-2 text-[12px]"
        >
          <div className="min-w-0">
            <div className="flex items-center gap-1.5">
              <span className="font-mono text-[11.5px] font-semibold text-foreground">
                {b.peerCode}
              </span>
              <span className="break-words text-[11.5px] text-muted-foreground">
                · {b.reason}
              </span>
            </div>
            {b.sharedPaths.length > 0 && (
              <div className="mt-0.5 break-words font-mono text-[10.5px] text-muted-foreground/85">
                {b.sharedPaths.slice(0, 2).join(", ")}
                {b.sharedPaths.length > 2
                  ? ` (+${b.sharedPaths.length - 2})`
                  : ""}
              </div>
            )}
          </div>
          {onOpenRelatedTask && (
            <button
              type="button"
              onClick={() => onOpenRelatedTask(b.peerCode)}
              className="inline-flex shrink-0 items-center gap-0.5 rounded-md border border-border-subtle bg-surface px-2 py-1 text-[11px] font-medium text-foreground transition-colors hover:border-border-strong cursor-pointer"
            >
              {tr("common.open")}
              <ArrowUpRight className="size-3" />
            </button>
          )}
        </div>
      ))}
    </div>
  );
}

interface MergeAirlockProofProps {
  merge: NonNullable<NonNullable<StreamEntity["liveRef"]>["merge"]>;
  parts: StreamEntity["parts"];
  mergeEvidence: ProofProps["evidence"];
  context?: Omit<ProofProps, "evidence">;
}

export function MergeAirlockProof({
  merge,
  parts,
  mergeEvidence,
  context,
}: MergeAirlockProofProps) {
  const [mergeProofOpen, setMergeProofOpen] = useState(false);
  const [locale] = useLocale();
  const proof = { ...context, evidence: mergeEvidence, expectedSha: merge.sha };
  const { rows, passed, complete } = summarizeProof(proof);
  const canCollapseProof = complete && merge.canMerge && !merge.mergeBlocked;
  const firstPart = parts.find((p) => p.key === context?.partKey);
  const summaryLabel = [context?.partKey, proofLabels[locale].checks, `${passed}/${rows.length}`]
    .filter(Boolean)
    .join(" · ");

  const dirtyPaths = (merge.dirtyPaths ?? []).filter((p): p is string =>
    Boolean(p?.trim()),
  );

  return (
    <div className="space-y-2.5">
      {merge.mergeBlocked && (
        <div
          data-merge-blocked="true"
          className="rounded-xl border border-danger-border/75 bg-danger-bg/35 px-3 py-2 text-[12px] text-danger-fg"
        >
          <div className="font-medium">≠ {merge.mergeBlocked}</div>
          {dirtyPaths.length > 0 && (
            <div
              data-dirty-paths={dirtyPaths.length}
              className="mt-2 border-t border-danger-border/40 pt-1.5"
            >
              <div className="text-[10.5px] font-medium text-danger-fg/80">
                {gateLabels[locale].dirtyFiles}
                {merge.dirtyBranch && ` (${merge.dirtyBranch})`}:
              </div>
              <ul className="mt-1 flex flex-wrap gap-1">
                {dirtyPaths.map((path) => (
                  <li
                    key={path}
                    className="max-w-full truncate rounded-md border border-danger-border/50 bg-surface/75 px-1.5 py-0.5 font-mono text-[10.5px] text-foreground-secondary"
                    title={path}
                  >
                    {path}
                  </li>
                ))}
              </ul>
            </div>
          )}
        </div>
      )}

      {canCollapseProof ? (
        <div className="overflow-hidden rounded-xl border border-border-subtle bg-surface-subtle/25">
          <button
            type="button"
            onClick={() => setMergeProofOpen((v) => !v)}
            aria-expanded={mergeProofOpen}
            data-merge-proof-toggle="true"
            className="flex w-full items-center justify-between gap-2 px-3 py-2 text-left transition-colors hover:bg-surface-subtle/60 cursor-pointer"
          >
            <div className="flex min-w-0 items-center gap-2">
              <CheckCircle2 className="size-3.5 shrink-0 text-success-fg" />
              <span className="shrink-0 font-mono text-[11px] font-medium text-foreground">
                {summaryLabel}
              </span>
              {firstPart?.text && (
                <span className="min-w-0 truncate text-[11.5px] text-muted-foreground">
                  — {stripPartKeyPrefix(firstPart.key, firstPart.text)}
                </span>
              )}
            </div>
            <span className="inline-flex shrink-0 items-center gap-0.5 text-[11px] text-muted-foreground">
              {mergeProofOpen ? (
                <ChevronDown className="size-3.5" />
              ) : (
                <ChevronRight className="size-3.5" />
              )}
            </span>
          </button>
          <SmoothCollapse open={mergeProofOpen}>
            <div className="space-y-2.5 border-t border-border-subtle/70 p-2.5">
              <TaskPartsList
                parts={parts}
                containerClassName="rounded-lg border border-border-subtle/80 bg-surface divide-y divide-border-subtle/70"
                itemTextClassName="text-[12px]"
                pendingIconClassName="text-muted-foreground"
              />
              <EvidenceList {...proof} />
            </div>
          </SmoothCollapse>
        </div>
      ) : (
        <>
          <TaskPartsList
            parts={parts}
            containerClassName="rounded-xl border border-border-subtle bg-surface-subtle/30 divide-y divide-border-subtle/70"
            itemTextClassName="text-[12.5px]"
            pendingIconClassName="text-muted-foreground"
          />
          <EvidenceList {...proof} />
        </>
      )}
    </div>
  );
}
