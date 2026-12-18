import { EvidenceList, formatReadableProse } from "@/features/task-timeline/task-timeline-prose";
import * as React from "react";
import { Check, ChevronDown, ChevronRight, History, Inbox, RotateCcw } from "lucide-react";
import type { DeskScenarioEvidence } from "@/api/use-desk-data";
import { MarkdownProse } from "@/components/ui/markdown";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import { buildTimeline, reviewLabel, type Review } from "@/features/task-timeline/timeline";
import { cn } from "@/lib/cn";
import type { StreamEntity } from "@/lib/stream-items";
import { ReviewArtifactsPanel, type ReviewArtifact } from "./review-artifacts-panel";

function pluralSteps(n: number): string {
  const mod100 = n % 100;
  const mod10 = n % 10;
  if (mod100 >= 11 && mod100 <= 14) return `${n} шагов`;
  if (mod10 === 1) return `${n} шаг`;
  if (mod10 >= 2 && mod10 <= 4) return `${n} шага`;
  return `${n} шагов`;
}

function summarizePastSteps(hasSource: boolean, reviews: Review[]): string {
  const parts: string[] = [];
  if (hasSource) parts.push("Предложение");
  for (const r of reviews) {
    const label = reviewLabel(r);
    const last = parts[parts.length - 1];
    if (last === label) {
      parts[parts.length - 1] = `${label} ×2`;
    } else if (last && last.startsWith(`${label} ×`)) {
      const n = Number(last.slice(label.length + 2)) || 2;
      parts[parts.length - 1] = `${label} ×${n + 1}`;
    } else {
      parts.push(label);
    }
  }
  return parts.join(" → ");
}

type EvidenceWithTreeSha = DeskScenarioEvidence & { treeSha?: string };

function extractExpectedTreeSha(evidence?: readonly EvidenceWithTreeSha[]): string | undefined {
  if (!evidence?.length) return undefined;
  for (const item of evidence) {
    const sha = (item.tree_sha || item.treeSha || "").trim();
    if (sha) return sha;
  }
  return undefined;
}

const APPROVED_DECISIONS = new Set(["approve", "approved"]);
const REJECTED_DECISIONS = new Set(["return", "returned", "reject", "rejected"]);
const COMPLETED_STATES = new Set([
  "done", "completed", "merged", "evidence_complete", "approved", "accepted",
]);

function positiveId(value?: number | null): number | undefined {
  return typeof value === "number" && Number.isFinite(value) && value > 0 ? value : undefined;
}

function isPlanKey(key?: string | null): boolean {
  return (key ?? "").trim().toLowerCase() === "plan";
}

function isResultHistoryEntry(entry: Review): boolean {
  if (!positiveId(entry.id) || isPlanKey(entry.key)) return false;
  return Boolean(
    entry.key?.trim() ||
    entry.commitSha?.trim() ||
    entry.hasProof ||
    entry.evidence?.length,
  );
}

function isCompletedTask(entity: StreamEntity): boolean {
  if (entity.closedStatus) return true;
  return COMPLETED_STATES.has((entity.state ?? "").trim().toLowerCase());
}

export interface TaskReviewContexts {
  requestIds: number[];
  expectedTreeSha?: string;
  expectedTreeShaByRequest: Record<number, string>;
}

function collectHistoryResultRequestIds(entity: StreamEntity): number[] {
  const completed = isCompletedTask(entity);
  const byPart = new Map<string, Review[]>();
  for (const h of entity.history) {
    if (!isResultHistoryEntry(h)) continue;
    const bucketKey = h.key?.trim() || "__default__";
    const list = byPart.get(bucketKey);
    if (list) list.push(h);
    else byPart.set(bucketKey, [h]);
  }
  const partOrder = new Map<string, number>();
  entity.parts.forEach((p, idx) => {
    const key = p.key.trim();
    if (key && !partOrder.has(key)) partOrder.set(key, idx);
  });
  const sortedBuckets = [...byPart.entries()].sort(([keyA, listA], [keyB, listB]) => {
    const orderA = partOrder.get(keyA) ?? Number.MAX_SAFE_INTEGER;
    const orderB = partOrder.get(keyB) ?? Number.MAX_SAFE_INTEGER;
    if (orderA !== orderB) return orderA - orderB;
    return Math.max(...listA.map((i) => i.id)) - Math.max(...listB.map((i) => i.id));
  });
  const ids: number[] = [];
  for (const [, entries] of sortedBuckets) {
    const ordered = [...entries].sort((a, b) => a.id - b.id);
    const latestApproved = [...ordered]
      .reverse()
      .find((h) => APPROVED_DECISIONS.has((h.decision ?? "").trim().toLowerCase()));
    if (latestApproved) {
      ids.push(latestApproved.id);
      continue;
    }
    if (completed) {
      const latestFinal =
        [...ordered]
          .reverse()
          .find((h) => !REJECTED_DECISIONS.has((h.decision ?? "").trim().toLowerCase())) ??
        ordered.at(-1);
      if (latestFinal) ids.push(latestFinal.id);
    }
  }
  return ids;
}

export function resolveTaskReviewContexts(entity: StreamEntity): TaskReviewContexts {
  const historyById = new Map<number, Review>();
  const expectedTreeShaByRequest: Record<number, string> = {};
  for (const h of entity.history) {
    const id = positiveId(h.id);
    if (!id) continue;
    historyById.set(id, h);
    const sha = extractExpectedTreeSha(h.evidence);
    if (sha) expectedTreeShaByRequest[id] = sha;
  }
  const reviewItemId = positiveId(entity.reviewItem?.requestId);
  const reviewItemSha = extractExpectedTreeSha(entity.reviewItem?.evidence);
  if (reviewItemId && reviewItemSha) expectedTreeShaByRequest[reviewItemId] = reviewItemSha;
  const liveId = positiveId(entity.liveRef?.requestId);
  const liveSha = extractExpectedTreeSha(entity.liveRef?.evidence);
  if (liveId && liveSha) expectedTreeShaByRequest[liveId] = liveSha;

  const isPlanOnlyRequest = (id: number): boolean => {
    const entry = historyById.get(id);
    return Boolean(entry && !isResultHistoryEntry(entry));
  };
  const requestIds: number[] = [];
  const seen = new Set<number>();
  const addId = (raw?: number | null) => {
    const id = positiveId(raw);
    if (!id || seen.has(id) || isPlanOnlyRequest(id)) return;
    seen.add(id);
    requestIds.push(id);
  };

  addId(liveId);
  addId(reviewItemId);
  const activePart = entity.part
    ? entity.parts.find((p) => p.key === entity.part && !isPlanKey(p.key))
    : undefined;
  addId(activePart?.requestId);
  for (const part of entity.parts) {
    if (!isPlanKey(part.key)) addId(part.requestId);
  }
  for (const id of collectHistoryResultRequestIds(entity)) addId(id);

  const primaryId = requestIds[0];
  const expectedTreeSha =
    liveSha ?? (primaryId ? expectedTreeShaByRequest[primaryId] : undefined) ?? reviewItemSha;
  return { requestIds, expectedTreeSha, expectedTreeShaByRequest };
}

export function resolveActiveReviewContext(entity: StreamEntity): {
  requestId?: number;
  expectedTreeSha?: string;
} {
  const ctx = resolveTaskReviewContexts(entity);
  return {
    requestId: ctx.requestIds[0],
    expectedTreeSha: ctx.expectedTreeSha,
  };
}

function ProvenanceReviewItem({
  review,
  shownRequestIds,
}: {
  review: Review;
  shownRequestIds?: ReadonlySet<number>;
}) {
  const [detailsOpen, setDetailsOpen] = React.useState(false);
  const accepted = ["approve", "approved"].includes(review.decision);
  const Icon = accepted ? Check : RotateCcw;
  const hasDetails = Boolean(
    review.reason || review.commitSha || review.ref || review.evidence?.length,
  );
  const reviewTreeSha = extractExpectedTreeSha(review.evidence);
  const shownTopLevel = Boolean(shownRequestIds?.has(review.id));
  const iconBadgeClass = cn(
    "absolute left-0 top-1 grid size-5 place-items-center rounded-full border bg-surface",
    accepted ? "border-success-border text-success-fg" : "border-warning-border text-warning-fg",
  );

  return (
    <li
      data-provenance-review={review.id}
      data-artifacts-shown-top-level={shownTopLevel ? "true" : undefined}
      className="relative min-w-0 pl-7"
    >
      {hasDetails ? (
        <details
          className="group/history"
          onToggle={(e) => setDetailsOpen(e.currentTarget.open)}
        >
          <summary className="flex min-h-7 cursor-pointer list-none items-center gap-2 py-0.5 text-[12px] hover:text-foreground [&::-webkit-details-marker]:hidden">
            <span className={iconBadgeClass}>
              <Icon className="size-3" />
            </span>
            <span className="font-medium text-foreground/90">{reviewLabel(review)}</span>
            <span className="font-mono text-[11px] text-muted-foreground">
              {[review.commitSha?.slice(0, 8), review.at].filter(Boolean).join(" · ")}
            </span>
            <ChevronRight className="ml-auto size-3.5 shrink-0 text-muted-foreground/70 group-open/history:rotate-90 transition-transform" />
          </summary>
          <div className="py-2 space-y-1.5 text-foreground-secondary">
            {review.reason && (
              <MarkdownProse content={formatReadableProse(review.reason)} />
            )}
            <p className="font-mono text-[11px] text-muted-foreground">
              Решение №{review.id} {review.commitSha?.slice(0, 8) || review.ref}
            </p>
            {review.evidence && <EvidenceList evidence={review.evidence} />}
            {detailsOpen && review.id > 0 && !shownTopLevel && (
              <ReviewArtifactsPanel
                requestId={review.id}
                expectedTreeSha={reviewTreeSha}
                className="mt-2"
              />
            )}
          </div>
        </details>
      ) : (
        <div className="flex min-h-7 items-center gap-2 py-0.5 text-[12px]">
          <span className={iconBadgeClass}>
            <Icon className="size-3" />
          </span>
          <span className="font-medium text-foreground/90">{reviewLabel(review)}</span>
          {review.at && (
            <span className="font-mono text-[11px] text-muted-foreground">
              {review.at}
            </span>
          )}
        </div>
      )}
    </li>
  );
}

/**
 * Clean task history and acceptance-proof section for EntitySheet (expanded by default).
 * Shows the chronological progression without duplicating the source proposal body,
 * which is already rendered at the top of the card.
 */
export const EntityProvenanceFooter = React.memo(function EntityProvenanceFooter({
  entity,
  initialArtifacts,
}: {
  entity: StreamEntity;
  initialArtifacts?: ReviewArtifact[];
}) {
  const [open, setOpen] = React.useState(true);

  React.useEffect(() => {
    setOpen(true);
  }, [entity.code]);

  const model = React.useMemo(() => buildTimeline(entity), [entity]);
  const reviewCtx = React.useMemo(() => resolveTaskReviewContexts(entity), [entity]);
  const shownRequestIds = React.useMemo(
    () => new Set(reviewCtx.requestIds),
    [reviewCtx.requestIds],
  );
  const { source, incoming, reviews } = model;
  const hasSource = Boolean(source && !incoming);
  const pastStepCount = (hasSource ? 1 : 0) + reviews.length;
  const hasReviewRequests = reviewCtx.requestIds.length > 0;

  const summary = React.useMemo(
    () => summarizePastSteps(hasSource, reviews),
    [hasSource, reviews],
  );

  // If there are no review steps and no review requests, nothing to display here.
  if (reviews.length === 0 && !hasReviewRequests) return null;

  if (reviews.length === 0 && hasReviewRequests) {
    return (
      <ReviewArtifactsPanel
        requestId={reviewCtx.requestIds[0]}
        requestIds={reviewCtx.requestIds}
        expectedTreeSha={reviewCtx.expectedTreeSha}
        expectedTreeShaByRequest={reviewCtx.expectedTreeShaByRequest}
        initialArtifacts={initialArtifacts}
      />
    );
  }

  return (
    <section
      data-entity-provenance={entity.code}
      className="pt-1 space-y-2.5"
    >
      {hasReviewRequests && (
        <ReviewArtifactsPanel
          requestId={reviewCtx.requestIds[0]}
          requestIds={reviewCtx.requestIds}
          expectedTreeSha={reviewCtx.expectedTreeSha}
          expectedTreeShaByRequest={reviewCtx.expectedTreeShaByRequest}
          initialArtifacts={initialArtifacts}
        />
      )}
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        aria-expanded={open}
        className="flex w-full items-center justify-between gap-2 rounded-lg border border-border-subtle/75 bg-surface-subtle/25 px-2.5 py-1.5 text-left text-[11.5px] text-muted-foreground transition-colors hover:border-border hover:bg-surface-subtle/55 hover:text-foreground cursor-pointer"
      >
        <span className="flex min-w-0 items-center gap-1.5">
          <History className="size-3 shrink-0 opacity-75" />
          <span className="shrink-0 font-medium text-foreground-secondary">
            История · {pluralSteps(pastStepCount)}
          </span>
          {!open && (
            <span className="min-w-0 truncate text-[11px] text-muted-foreground">
              ({summary})
            </span>
          )}
        </span>
        {open ? (
          <ChevronDown className="size-3.5 shrink-0" />
        ) : (
          <ChevronRight className="size-3.5 shrink-0" />
        )}
      </button>

      <SmoothCollapse open={open}>
        <div className="pt-0.5">
          <div className="rounded-xl border border-border-subtle bg-surface px-3 py-2.5 text-[12.5px]">
            <ol
              aria-label="История шагов задачи"
              className="relative isolate pl-0.5 space-y-1.5 before:absolute before:inset-y-2.5 before:left-[11.5px] before:-z-10 before:w-px before:bg-border"
            >
              {hasSource && source && (
                <li
                  data-timeline-letter="true"
                  className="relative flex min-h-7 min-w-0 items-center gap-2 py-0.5 pl-7 text-[12px]"
                >
                  <span className="absolute left-0 top-1 grid size-5 place-items-center rounded-full border border-border bg-surface text-muted-foreground">
                    <Inbox className="size-3" />
                  </span>
                  <span className="font-medium text-foreground/90">
                    {source.status === "accepted" ? "Исходное предложение" : "Первое сообщение"}
                  </span>
                  <span className="truncate text-[11px] text-muted-foreground">
                    №{source.id} · {source.sender}
                    {source.timeLabel ? ` · ${source.timeLabel}` : ""}
                  </span>
                </li>
              )}
              {reviews.map((review) => (
                <ProvenanceReviewItem
                  key={review.id}
                  review={review}
                  shownRequestIds={shownRequestIds}
                />
              ))}
            </ol>
          </div>
        </div>
      </SmoothCollapse>
    </section>
  );
});
