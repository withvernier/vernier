import {
  ArrowUpRight,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  GitBranch,
} from "lucide-react";
import { type ReactNode, useState } from "react";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import { cn } from "@/lib/cn";
import type { StreamEntity } from "@/lib/stream-items";
import type { EntityGate, PreFlightBlocker } from "@/lib/vernier-insights";
import { EvidenceList } from "./task-timeline-prose";

function escapeRegExp(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

/** Remove a leading duplicated part key prefix (e.g. "R1: ..." when key "R1" is already shown). */
export function stripPartKeyPrefix(key: string, text: string): string {
  const trimmedKey = key.trim();
  const trimmedText = text.trim();
  if (!trimmedKey || !trimmedText) return text;
  const prefixRe = new RegExp(
    `^${escapeRegExp(trimmedKey)}\\s*[:·\\-–—]\\s*`,
    "i",
  );
  const cleaned = trimmedText.replace(prefixRe, "").trim();
  return cleaned || trimmedText;
}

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
  step,
  version,
  source,
  merge,
  active,
}: TaskTimelineStepBarProps) {
  const isBlockedMerge = Boolean(
    merge && active && (merge.mergeBlocked || merge.canMerge === false),
  );
  const isReadyMerge = Boolean(
    merge && active && merge.canMerge && !merge.mergeBlocked,
  );
  return (
    <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
      <span
        className={cn(
          "inline-flex items-center gap-1.5 text-[12.5px] font-semibold",
          isBlockedMerge
            ? "text-danger-fg"
            : isReadyMerge
              ? "text-success-fg"
              : "text-foreground",
        )}
      >
        <span
          className={cn(
            "size-1.5 rounded-full",
            isBlockedMerge
              ? "bg-danger-fg"
              : isReadyMerge
                ? "bg-success-fg"
                : "bg-foreground",
          )}
          aria-hidden="true"
        />
        {step}
      </span>
      {version && (
        <span className="font-mono text-[11px] text-muted-foreground">
          v{version}
        </span>
      )}
      {source && (
        <span className="text-[11.5px] text-muted-foreground">
          · №{source.id} · {source.sender}
          {source.timeLabel ? ` · ${source.timeLabel}` : ""}
        </span>
      )}
      {merge && active && (
        <span className="inline-flex items-center gap-1 rounded-md border border-border-subtle bg-surface-subtle/60 px-2 py-0.5 font-mono text-[11px] text-foreground-secondary">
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
  if (blockers.length === 0) return null;
  return (
    <div
      data-preflight-blockers={blockers.length}
      className="rounded-xl border border-danger-border/65 bg-danger-bg/15 divide-y divide-border-subtle/70"
    >
      <div className="px-3 py-1.5 text-[11px] font-medium text-danger-fg">
        {gate === "active_work"
          ? "Пути этой задачи удерживаются впереди идущим решением"
          : "Pre-flight плана: пересечение с уже активными ветками"}
      </div>
      {blockers.slice(0, 3).map((b) => (
        <div
          key={b.peerCode}
          className="flex items-center justify-between gap-2 px-3 py-2 text-[12px]"
        >
          <div className="min-w-0">
            <div className="flex items-center gap-1.5">
              <span className="font-mono text-[11.5px] font-semibold text-foreground">
                {b.peerCode}
              </span>
              <span className="truncate text-[11.5px] text-muted-foreground">
                · {b.reason}
              </span>
            </div>
            {b.sharedPaths.length > 0 && (
              <div className="mt-0.5 truncate font-mono text-[10.5px] text-muted-foreground/85">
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
              Открыть
              <ArrowUpRight className="size-3" />
            </button>
          )}
        </div>
      ))}
    </div>
  );
}

function formatFileCount(count: number): string {
  const mod100 = count % 100;
  const mod10 = count % 10;
  if (mod100 >= 11 && mod100 <= 14) return `${count} файлов`;
  if (mod10 === 1) return `${count} файл`;
  if (mod10 >= 2 && mod10 <= 4) return `${count} файла`;
  return `${count} файлов`;
}

function renderInlineCodeText(text: string): ReactNode {
  if (!text.includes("`")) return text;
  const segments = text.split(/(`[^`]+`)/g);
  return segments.map((seg, idx) => {
    if (seg.length >= 2 && seg.startsWith("`") && seg.endsWith("`")) {
      return (
        <code
          key={`${idx}-${seg}`}
          className="rounded border border-border-subtle bg-surface-subtle/90 px-1 py-0 font-mono text-[11px] text-foreground"
        >
          {seg.slice(1, -1)}
        </code>
      );
    }
    return seg;
  });
}

interface TaskPartsListProps {
  parts: StreamEntity["parts"];
  containerClassName: string;
  itemTextClassName: string;
  pendingIconClassName: string;
}

export function TaskPartsList({
  parts,
  containerClassName,
  itemTextClassName,
  pendingIconClassName,
}: TaskPartsListProps) {
  if (parts.length === 0) return null;
  return (
    <div data-slot="task-parts-list" className={containerClassName}>
      {parts.map((part) => {
        const accepted = ["accepted", "approve", "approved"].includes(
          part.state.toLowerCase(),
        );
        const fileMeta =
          part.paths.length > 0 ? formatFileCount(part.paths.length) : null;
        const firstCheck = part.requiredChecks.find((c) => c.trim())?.trim();
        const checkMeta = firstCheck ? `check: ${firstCheck}` : null;
        const subline = [fileMeta, checkMeta].filter(Boolean).join(" · ");
        return (
          <div
            key={part.key}
            className={cn(
              "flex items-start gap-2 px-3 py-2 leading-snug",
              itemTextClassName,
            )}
          >
            <span
              aria-hidden="true"
              className={cn(
                "mt-0.5 inline-flex size-4 shrink-0 items-center justify-center rounded-full border text-[9.5px]",
                accepted
                  ? "border-success-border bg-success-bg text-success-fg"
                  : cn("border-border bg-surface-subtle", pendingIconClassName),
              )}
            >
              {accepted ? (
                <Check className="size-2.5" />
              ) : (
                <span className="size-1.5 rounded-full border border-current opacity-70" />
              )}
            </span>
            <span className="mt-0.5 shrink-0 rounded border border-border-subtle bg-surface-subtle px-1.5 py-0.5 font-mono text-[10.5px] font-semibold leading-none text-foreground-secondary">
              {part.key}
            </span>
            <div className="min-w-0 flex-1">
              <div className="text-foreground-secondary">
                {renderInlineCodeText(stripPartKeyPrefix(part.key, part.text))}
              </div>
              {subline && (
                <div className="mt-1 truncate font-mono text-[10.5px] text-muted-foreground">
                  {subline}
                </div>
              )}
            </div>
          </div>
        );
      })}
    </div>
  );
}

interface MergeAirlockProofProps {
  merge: NonNullable<NonNullable<StreamEntity["liveRef"]>["merge"]>;
  parts: StreamEntity["parts"];
  mergeEvidence: Array<{
    scenario: string;
    status: "passed" | "failed" | "skipped" | "missing";
  }>;
}

export function MergeAirlockProof({
  merge,
  parts,
  mergeEvidence,
}: MergeAirlockProofProps) {
  const [mergeProofOpen, setMergeProofOpen] = useState(false);

  const passedCount = mergeEvidence.filter((e) => e.status === "passed").length;
  const hasFailedOrMissing = mergeEvidence.some((e) => e.status !== "passed");
  const canCollapseProof =
    !hasFailedOrMissing && (parts.length > 0 || mergeEvidence.length > 0);
  const firstPart = parts[0];
  const summaryLabel = [
    parts.length > 0 ? parts.map((p) => p.key).join(" · ") : null,
    mergeEvidence.length > 0
      ? `${passedCount}/${mergeEvidence.length} проверок пройдено`
      : parts.length > 0
        ? "принято"
        : null,
  ]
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
                {merge.dirtyBranch
                  ? `Незакоммиченные файлы (${merge.dirtyBranch}):`
                  : "Незакоммиченные файлы:"}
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
              {mergeEvidence.length > 0 && (
                <EvidenceList evidence={mergeEvidence} />
              )}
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
          {mergeEvidence.length > 0 && (
            <EvidenceList evidence={mergeEvidence} />
          )}
        </>
      )}
    </div>
  );
}

export function ActiveWorkProgress({ entity }: { entity: StreamEntity }) {
  if (entity.parts.length === 0) return null;
  return (
    <div className="space-y-2">
      <TaskPartsList
        parts={entity.parts}
        containerClassName="rounded-xl border border-border-subtle bg-surface-subtle/25 divide-y divide-border-subtle/70"
        itemTextClassName="text-[12px]"
        pendingIconClassName="text-muted-foreground/50"
      />
    </div>
  );
}
