import { GitCommitHorizontal } from "lucide-react";
import { memo, type ReactNode, useMemo } from "react";
import { MarkdownProse } from "@/components/ui/markdown";
import { PlanRowsView } from "@/components/ui/plan-rows-view";
import { EntityProvenanceFooter } from "@/features/desk/sheets/entity-provenance-footer";
import { parsePlanRows } from "@/lib/plan-rows";
import type { PlanDraftApprovalReason } from "@/lib/proposal-plan-draft";
import { parsePriorityPrefix, type StreamEntity } from "@/lib/stream-items";
import {
  computeEntityBlockers,
  type EntityGate,
  resolveEntityGate,
} from "@/lib/vernier-insights";
import {
  ActiveWorkProgress,
  MergeAirlockProof,
  PreflightBlockersCard,
  TaskPartsList,
  TaskTimelineStepBar,
  TaskTimelineTitle,
} from "./task-timeline-gate";
import {
  DiffCommentsList,
  EvidenceList,
  formatReadableProse,
  isClosedReasonInLetters,
  TaskDescriptionBlock,
} from "./task-timeline-prose";
import { buildTimeline, proposalPlanApproval, splitProposal } from "./timeline";

interface ProposalBodyProps {
  body: string;
  original?: boolean;
  allowOneClickPlanDraft?: boolean;
  approvalReason?: PlanDraftApprovalReason;
}

export function ProposalBody({
  body,
  original = false,
  allowOneClickPlanDraft = false,
  approvalReason,
}: ProposalBodyProps) {
  const { text, rows, totalServerBlocks } = useMemo(
    () => splitProposal(body),
    [body],
  );
  const willAutoApprove = !original && allowOneClickPlanDraft;
  const blockedContext =
    approvalReason === "private" ||
    approvalReason === "group" ||
    approvalReason === "quarantined" ||
    approvalReason === "untrusted_provenance" ||
    approvalReason === "approve_plan_disabled";
  const firstBlock =
    totalServerBlocks > 1 ? ` · блок 1 из ${totalServerBlocks}` : "";
  let planBadge: string | undefined;
  if (approvalReason === "plan_review") {
    planBadge = `На отдельное утверждение${firstBlock}`;
  } else if (willAutoApprove) {
    planBadge = firstBlock
      ? `Примет и утвердит сервер${firstBlock}`
      : "Утвердится сервером при принятии";
  } else if (firstBlock) {
    planBadge = blockedContext
      ? `Блок 1 из ${totalServerBlocks} · без авто-утверждения`
      : `Примет сервер${firstBlock}`;
  }

  const formattedText = useMemo(
    () => (text ? formatReadableProse(text) : ""),
    [text],
  );

  return (
    <div className="min-w-0 space-y-3 [overflow-wrap:anywhere]">
      {formattedText && (
        <MarkdownProse
          content={formattedText}
          allowOneClickPlanDraft={rows ? false : willAutoApprove}
          serverBlockAlreadyExtracted={Boolean(rows)}
          className="text-[13.5px] leading-relaxed"
        />
      )}
      {rows &&
        (original ? (
          <details>
            <summary className="cursor-pointer text-xs font-medium text-muted-foreground">
              План из письма
            </summary>
            <PlanRowsView
              rows={rows}
              badge={
                totalServerBlocks > 1
                  ? `Блок 1 из ${totalServerBlocks}`
                  : undefined
              }
              badgeVariant="outline"
              className="mt-2"
            />
          </details>
        ) : (
          <PlanRowsView
            rows={rows}
            badge={planBadge}
            badgeVariant={willAutoApprove ? "success" : "info"}
          />
        ))}
    </div>
  );
}

function resolveCurrentBody(entity: StreamEntity): string | undefined {
  const ref = entity.liveRef;
  return ref?.requestId || !entity.letters.length
    ? entity.markdownBody
    : entity.letters.find((l) => l.id === ref?.letterId && !l.private)?.body;
}

function CurrentContent({ entity }: { entity: StreamEntity }) {
  const ref = entity.liveRef;
  const body = resolveCurrentBody(entity);
  const plan = parsePlanRows(body);
  const review =
    ref?.requestId && entity.history.find((r) => r.id === ref.requestId);
  return (
    <>
      {plan ? (
        <PlanRowsView rows={plan} />
      ) : (
        body && <ProposalBody body={body} />
      )}
      {review && review.commitSha && (
        <div className="inline-flex items-center gap-1.5 rounded-md border border-border-subtle bg-surface-subtle/55 px-2 py-0.5 font-mono text-[11px] tabular-nums text-muted-foreground">
          <GitCommitHorizontal className="size-3 shrink-0 opacity-75" />
          <span>
            {review.baseSha && <>{review.baseSha.slice(0, 8)} → </>}
            {review.commitSha.slice(0, 8)}
          </span>
        </div>
      )}
      {ref?.evidence && ref.evidence.length > 0 && (
        <EvidenceList evidence={ref.evidence} />
      )}
    </>
  );
}

interface TaskTimelineProps {
  entity: StreamEntity;
  allEntities?: StreamEntity[];
  onOpenRelatedTask?: (code: string) => void;
  blockerNotice?: ReactNode;
  passportSlot?: ReactNode;
  hideProvenance?: boolean;
  children?: ReactNode;
}

function isPlanApprovalView(entity: StreamEntity, gate: EntityGate): boolean {
  const state = entity.state.trim().toLowerCase();
  if (
    state === "plan_review" ||
    state === "plan_pending" ||
    state === "awaiting_plan"
  ) {
    return true;
  }
  if (gate === "plan") return true;
  const ref = entity.liveRef;
  return Boolean(
    entity.isPending &&
      entity.level === "L2" &&
      ref?.requestId &&
      !ref.partKey &&
      !ref.merge &&
      !ref.critical &&
      !ref.options?.length,
  );
}

function useTaskTimelineView(
  entity: StreamEntity,
  allEntities?: StreamEntity[],
) {
  const model = useMemo(() => buildTimeline(entity), [entity]);
  const approval = useMemo(() => proposalPlanApproval(entity), [entity]);
  const gate = useMemo(() => resolveEntityGate(entity), [entity]);
  const merge = entity.liveRef?.merge;
  const active = entity.isPending && !entity.closedStatus;
  const { priority, cleanTitle } = useMemo(
    () => parsePriorityPrefix(model.title),
    [model.title],
  );
  const blockers = useMemo(
    () =>
      allEntities && (gate === "plan" || gate === "proposal")
        ? computeEntityBlockers(entity, allEntities)
        : [],
    [entity, allEntities, gate],
  );
  const latestAcceptedReview = useMemo(
    () =>
      [...model.reviews]
        .reverse()
        .find(
          (r) =>
            ["approve", "approved"].includes(r.decision) &&
            (r.reason || r.evidence?.length),
        ),
    [model.reviews],
  );
  const mergeEvidence = useMemo(
    () =>
      entity.liveRef?.evidence?.length
        ? entity.liveRef.evidence
        : (latestAcceptedReview?.evidence ?? []),
    [entity.liveRef?.evidence, latestAcceptedReview?.evidence],
  );
  const renderedBody = useMemo(() => {
    if (!active || model.incoming || merge) return undefined;
    const body = resolveCurrentBody(entity);
    if (!body || parsePlanRows(body)) return undefined;
    return splitProposal(body).text.trim() || body;
  }, [active, model.incoming, merge, entity]);
  const showPlanParts = useMemo(() => {
    if (!active || model.incoming || merge || entity.parts.length === 0) {
      return false;
    }
    if (!isPlanApprovalView(entity, gate)) return false;
    const body = resolveCurrentBody(entity);
    if (!body) return true;
    return !parsePlanRows(body) && !splitProposal(body).rows?.length;
  }, [active, model.incoming, merge, entity, gate]);

  return {
    model,
    approval,
    gate,
    merge,
    active,
    priority,
    cleanTitle,
    blockers,
    mergeEvidence,
    renderedBody,
    showPlanParts,
  };
}

/**
 * Gate-Adaptive Task Header & Primary Step Content.
 * Renders ONLY what is needed for the current decision gate (Proposal / Plan / Part Review /
 * Merge Airlock / Active Work); historical steps & source letter live in EntityProvenanceFooter.
 */
export const TaskTimeline = memo(function TaskTimeline({
  entity,
  allEntities,
  onOpenRelatedTask,
  blockerNotice,
  passportSlot,
  hideProvenance = false,
  children,
}: TaskTimelineProps) {
  const {
    model: { source, incoming, returned, version, step },
    approval,
    gate,
    merge,
    active,
    priority,
    cleanTitle,
    blockers,
    mergeEvidence,
    renderedBody,
    showPlanParts,
  } = useTaskTimelineView(entity, allEntities);

  return (
    <section
      data-slot="task-timeline"
      data-entity-gate={gate}
      className="min-w-0 space-y-3 [overflow-wrap:anywhere]"
    >
      <TaskTimelineTitle priority={priority} cleanTitle={cleanTitle} />

      <div
        data-timeline-letter={incoming || undefined}
        aria-current="step"
        className="min-w-0 space-y-2.5"
      >
        <TaskTimelineStepBar
          step={step}
          version={version}
          source={source}
          merge={merge}
          active={active}
        />
        {blockerNotice}

        <TaskDescriptionBlock
          entity={entity}
          incoming={incoming}
          sourceBody={source?.body}
          renderedBody={renderedBody}
          cleanTitle={cleanTitle}
        />

        {(returned?.reason || Boolean(returned?.diffComments?.length)) && (
          <div className="space-y-1 rounded-xl border border-warning-border bg-warning-bg/30 p-3 text-[13px]">
            <p className="font-medium text-warning-fg">
              После возврата · №{returned!.id}
            </p>
            {returned?.reason && (
              <MarkdownProse content={formatReadableProse(returned.reason)} />
            )}
            <DiffCommentsList comments={returned?.diffComments} />
          </div>
        )}

        <div className="min-w-0 space-y-2.5">
          <PreflightBlockersCard
            blockers={blockers}
            gate={gate}
            onOpenRelatedTask={onOpenRelatedTask}
          />

          {incoming && (
            <ProposalBody
              body={source?.body || entity.markdownBody}
              allowOneClickPlanDraft={approval.willAutoApprove}
              approvalReason={approval.reason}
            />
          )}

          {active && !incoming && !merge && <CurrentContent entity={entity} />}

          {showPlanParts && (
            <TaskPartsList
              parts={entity.parts}
              containerClassName="overflow-hidden rounded-xl border border-border-subtle bg-surface divide-y divide-border-subtle"
              itemTextClassName="text-[12px]"
              pendingIconClassName="text-muted-foreground"
            />
          )}

          {merge && active && (
            <MergeAirlockProof
              merge={merge}
              parts={entity.parts}
              mergeEvidence={mergeEvidence}
            />
          )}

          {!active && !entity.closedStatus && (
            <ActiveWorkProgress entity={entity} />
          )}

          {entity.closedReason &&
            !isClosedReasonInLetters(entity.closedReason, entity.letters) && (
              <MarkdownProse
                content={formatReadableProse(entity.closedReason)}
              />
            )}
          {passportSlot}
          {!hideProvenance && entity.kind !== "group" && (
            <EntityProvenanceFooter entity={entity} />
          )}
          {children}
        </div>
      </div>
    </section>
  );
});
