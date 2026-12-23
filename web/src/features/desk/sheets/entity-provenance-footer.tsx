import { EvidenceList, formatReadableProse } from "@/features/task-timeline/task-timeline-prose";
import * as React from "react";
import { Check, ChevronRight, History, Inbox, RotateCcw } from "lucide-react";
import type { DeskScenarioEvidence } from "@/api/use-desk-data";
import { DisclosureSection } from "@/components/ui/disclosure-section";
import { MarkdownProse } from "@/components/ui/markdown";
import { buildTimeline, reviewLabel, type Review } from "@/features/task-timeline/timeline";
import { cn } from "@/lib/cn";
import { plural, t, useT } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import type { ReviewArtifact } from "./review-artifacts-model";

const LazyReviewArtifactsPanel = React.lazy(() =>
  import("./review-artifacts-panel").then((m) => ({ default: m.ReviewArtifactsPanel })),
);

function pluralSteps(n: number): string {
  return plural(n, {
    one: t("sheet.historyStepsOne"),
    few: t("sheet.historyStepsFew"),
    many: t("sheet.historyStepsMany"),
    other: t("sheet.historyStepsMany"),
  });
}

function computePlanVersions(reviews: readonly Review[]): Map<number, number> {
  const map = new Map<number, number>();
  const planReviews = reviews.filter((r) => !r.key || isPlanKey(r.key));
  if (planReviews.length <= 1) return map;
  planReviews.forEach((r, idx) => {
    map.set(r.id, idx + 1);
  });
  return map;
}

function summarizePastSteps(
  hasSource: boolean,
  reviews: Review[],
  planVersions: ReadonlyMap<number, number>,
): string {
  const parts: string[] = [];
  if (hasSource) parts.push(t("stream.statusProposal"));
  for (const r of reviews) {
    const label = reviewLabel(r, planVersions.get(r.id));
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

function normalizePartKey(key?: string | null): string | undefined {
  const trimmed = (key ?? "").trim().toUpperCase();
  return trimmed && trimmed !== "PLAN" ? trimmed : undefined;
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
  expectedTreeShaByPart: Record<string, string>;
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

function resolvePartKeyForRequest(
  entity: StreamEntity,
  historyById: ReadonlyMap<number, Review>,
  requestId?: number,
  explicitKey?: string | null,
): string | undefined {
  const direct = normalizePartKey(explicitKey);
  if (direct) return direct;
  if (requestId) {
    const partMatch = entity.parts.find((p) => positiveId(p.requestId) === requestId);
    const fromPart = normalizePartKey(partMatch?.key);
    if (fromPart) return fromPart;
    const fromHistory = normalizePartKey(historyById.get(requestId)?.key);
    if (fromHistory) return fromHistory;
  }
  return normalizePartKey(entity.part);
}

function collectExpectedTreeShaByPart(
  entity: StreamEntity,
  historyById: ReadonlyMap<number, Review>,
  expectedTreeShaByRequest: Readonly<Record<number, string>>,
  reviewItemId?: number,
  reviewItemSha?: string,
  liveId?: number,
  liveSha?: string,
): Record<string, string> {
  const byPart: Record<string, string> = {};
  const orderedHistory = [...entity.history]
    .filter((h) => positiveId(h.id) && !isPlanKey(h.key))
    .sort((a, b) => a.id - b.id);
  for (const h of orderedHistory) {
    const partKey = normalizePartKey(h.key);
    const sha = extractExpectedTreeSha(h.evidence);
    if (partKey && sha) byPart[partKey] = sha;
  }
  for (const h of orderedHistory) {
    if (REJECTED_DECISIONS.has((h.decision ?? "").trim().toLowerCase())) continue;
    const partKey = normalizePartKey(h.key);
    const sha = extractExpectedTreeSha(h.evidence);
    if (partKey && sha) byPart[partKey] = sha;
  }
  for (const part of entity.parts) {
    const partKey = normalizePartKey(part.key);
    if (!partKey) continue;
    const partExtra = part as { evidence?: readonly EvidenceWithTreeSha[]; tree_sha?: string; treeSha?: string };
    const partReqId = positiveId(part.requestId);
    const partHist = partReqId ? historyById.get(partReqId) : undefined;
    const isRejectedPartReq = Boolean(partHist && REJECTED_DECISIONS.has((partHist.decision ?? "").trim().toLowerCase()));
    const partSha =
      extractExpectedTreeSha(partExtra.evidence) ??
      ((partExtra.tree_sha || partExtra.treeSha || "").trim() || undefined) ??
      (partReqId && !isRejectedPartReq ? expectedTreeShaByRequest[partReqId] : undefined);
    if (partSha) byPart[partKey] = partSha;
  }
  if (reviewItemSha) {
    const reviewExtra = entity.reviewItem as { part?: string; partKey?: string } | undefined;
    const partKey = resolvePartKeyForRequest(
      entity,
      historyById,
      reviewItemId,
      reviewExtra?.part ?? reviewExtra?.partKey,
    );
    if (partKey) byPart[partKey] = reviewItemSha;
  }
  if (liveSha) {
    const liveExtra = entity.liveRef as { part?: string; partKey?: string } | undefined;
    const partKey = resolvePartKeyForRequest(
      entity,
      historyById,
      liveId,
      liveExtra?.partKey ?? liveExtra?.part,
    );
    if (partKey) byPart[partKey] = liveSha;
  }
  return byPart;
}

function isPlanContextId(
  id: number,
  entity: StreamEntity,
  historyById: ReadonlyMap<number, Review>,
  liveId?: number,
  livePartKey?: string | null,
  reviewItemId?: number,
  reviewItemPartKey?: string | null,
): boolean {
  const entry = historyById.get(id);
  if (entry) return !isResultHistoryEntry(entry);

  if (id === liveId) {
    if (isPlanKey(livePartKey)) return true;
    if (normalizePartKey(livePartKey)) return false;
  }
  if (id === reviewItemId) {
    if (isPlanKey(reviewItemPartKey)) return true;
    if (normalizePartKey(reviewItemPartKey)) return false;
  }

  const matchingParts = entity.parts.filter((p) => positiveId(p.requestId) === id);
  if (matchingParts.length > 0) {
    return matchingParts.every((p) => isPlanKey(p.key));
  }

  if (isPlanKey(entity.part)) return true;
  if ((entity.state ?? "").trim().toLowerCase() === "plan_review") return true;
  if (
    id === reviewItemId &&
    (entity.reviewItem?.state ?? "").trim().toLowerCase() === "plan_review"
  ) {
    return true;
  }
  return entity.parts.length > 0 && entity.parts.every((p) => isPlanKey(p.key));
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
  const reviewExtra = entity.reviewItem as { part?: string; partKey?: string } | undefined;
  const reviewItemPartKey = reviewExtra?.part ?? reviewExtra?.partKey;
  const reviewItemId = positiveId(entity.reviewItem?.requestId);
  const reviewItemSha = extractExpectedTreeSha(entity.reviewItem?.evidence);

  const liveExtra = entity.liveRef as { part?: string; partKey?: string } | undefined;
  const livePartKey = liveExtra?.partKey ?? liveExtra?.part;
  const liveId = positiveId(entity.liveRef?.requestId);
  const liveSha = extractExpectedTreeSha(entity.liveRef?.evidence);

  const isPlanOnlyRequest = (id: number): boolean =>
    isPlanContextId(id, entity, historyById, liveId, livePartKey, reviewItemId, reviewItemPartKey);

  const liveIsPlan = liveId ? isPlanOnlyRequest(liveId) : isPlanKey(livePartKey);
  const reviewItemIsPlan = reviewItemId
    ? isPlanOnlyRequest(reviewItemId)
    : isPlanKey(reviewItemPartKey);

  if (reviewItemId && reviewItemSha && !reviewItemIsPlan) {
    expectedTreeShaByRequest[reviewItemId] = reviewItemSha;
  }
  if (liveId && liveSha && !liveIsPlan) {
    expectedTreeShaByRequest[liveId] = liveSha;
  }
  const expectedTreeShaByPart = collectExpectedTreeShaByPart(
    entity,
    historyById,
    expectedTreeShaByRequest,
    reviewItemIsPlan ? undefined : reviewItemId,
    reviewItemIsPlan ? undefined : reviewItemSha,
    liveIsPlan ? undefined : liveId,
    liveIsPlan ? undefined : liveSha,
  );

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
    (!liveIsPlan ? liveSha : undefined) ??
    (primaryId ? expectedTreeShaByRequest[primaryId] : undefined) ??
    (!reviewItemIsPlan ? reviewItemSha : undefined);
  return { requestIds, expectedTreeSha, expectedTreeShaByRequest, expectedTreeShaByPart };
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
  planVersion,
  shownRequestIds,
}: {
  review: Review;
  planVersion?: number;
  shownRequestIds?: ReadonlySet<number>;
}) {
  const [detailsOpen, setDetailsOpen] = React.useState(false);
  const accepted = ["approve", "approved"].includes(review.decision);
  const Icon = accepted ? Check : RotateCcw;
  const label = reviewLabel(review, planVersion);
  const hasDetails = Boolean(
    review.reason || review.commitSha || review.ref || review.evidence?.length || review.checkOutcomes?.length,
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
            <span className="font-medium text-foreground/90">{label}</span>
            {review.actorName && (
              <span
                data-provenance-actor={review.actorName}
                className="truncate text-[11px] text-muted-foreground"
              >
                {review.actorName}
              </span>
            )}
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
              {t("sheet.historyDecisionNum", {
                id: review.id,
                ref: review.commitSha?.slice(0, 8) || review.ref || "",
              }).trim()}
            </p>
            {Boolean(review.key || review.evidence?.length) && (
              <EvidenceList
                evidence={review.evidence ?? []}
                expectedSha={review.commitSha}
                partKey={review.key ?? undefined}
                requestId={review.id}
                outcomes={review.checkOutcomes}
                guardPassed={review.guardPassed}
              />
            )}
            {detailsOpen && review.id > 0 && !shownTopLevel && (
              <React.Suspense fallback={null}>
                <LazyReviewArtifactsPanel
                  requestId={review.id}
                  expectedTreeSha={reviewTreeSha}
                  className="mt-2"
                />
              </React.Suspense>
            )}
          </div>
        </details>
      ) : (
        <div className="flex min-h-7 items-center gap-2 py-0.5 text-[12px]">
          <span className={iconBadgeClass}>
            <Icon className="size-3" />
          </span>
          <span className="font-medium text-foreground/90">{label}</span>
          {review.actorName && (
            <span
              data-provenance-actor={review.actorName}
              className="truncate text-[11px] text-muted-foreground"
            >
              {review.actorName}
            </span>
          )}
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
  hideTopLevelArtifacts = false,
}: {
  entity: StreamEntity;
  initialArtifacts?: ReviewArtifact[];
  hideTopLevelArtifacts?: boolean;
}) {
  const tr = useT();
  const [open, setOpen] = React.useState(false);

  React.useEffect(() => {
    setOpen(false);
  }, [entity.code]);

  const model = React.useMemo(() => buildTimeline(entity), [entity]);
  const reviewCtx = React.useMemo(() => resolveTaskReviewContexts(entity), [entity]);
  const shownRequestIds = React.useMemo(
    () => (hideTopLevelArtifacts ? new Set<number>() : new Set(reviewCtx.requestIds)),
    [reviewCtx.requestIds, hideTopLevelArtifacts],
  );
  const { source, incoming, reviews } = model;
  const planVersions = React.useMemo(() => computePlanVersions(reviews), [reviews]);
  const hasSource = Boolean(source && !incoming);
  const pastStepCount = (hasSource ? 1 : 0) + reviews.length;
  const hasReviewRequests = !hideTopLevelArtifacts && reviewCtx.requestIds.length > 0;

  const summary = React.useMemo(
    () => summarizePastSteps(hasSource, reviews, planVersions),
    [hasSource, reviews, planVersions, tr],
  );

  const reviewPanel = hasReviewRequests ? (
    <React.Suspense fallback={null}>
      <LazyReviewArtifactsPanel
        requestId={reviewCtx.requestIds[0]}
        requestIds={reviewCtx.requestIds}
        expectedTreeSha={reviewCtx.expectedTreeSha}
        expectedTreeShaByRequest={reviewCtx.expectedTreeShaByRequest}
        expectedTreeShaByPart={reviewCtx.expectedTreeShaByPart}
        initialArtifacts={initialArtifacts}
      />
    </React.Suspense>
  ) : null;

  if (pastStepCount === 0) return reviewPanel;

  return (
    <section data-entity-provenance={entity.code} className="space-y-3">
      {reviewPanel}
      <DisclosureSection
        variant="hairline"
        open={open}
        onOpenChange={setOpen}
        icon={<History className="size-3.5 opacity-75" />}
        title={tr("sheet.historyTitle")}
        collapsedSummary={[pluralSteps(pastStepCount), summary].filter(Boolean).join(" · ")}
        divided={false}
        bodyClassName="text-[12.5px]"
      >
        <ol
          aria-label={tr("sheet.historyStepsAria")}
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
                {source.status === "accepted"
                  ? tr("sheet.historySourceProposal")
                  : tr("sheet.historyFirstMessage")}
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
              planVersion={planVersions.get(review.id)}
              shownRequestIds={shownRequestIds}
            />
          ))}
        </ol>
      </DisclosureSection>
    </section>
  );
});
