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
  CollapsibleTaskPlan,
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
import { currentProof } from "./review-proof";
import { buildTimeline, proposalPlanApproval, splitProposal } from "./timeline";
import { type Locale, useLocale, useT } from "@/lib/i18n";
import {
  hasWorkResultContent,
  resolveLatestResultMeta,
} from "@/features/desk/sheets/entity-result-card";

const PLAN_LABELS = {
  en: {
    parts: "Plan parts", original: "Plan from letter",
    review: "Requires separate approval", auto: "Server accepts and approves",
    onAccept: "Server approves on acceptance", accept: "Server accepts",
    noAuto: "no automatic approval", block: (total) => `block 1 of ${total}`,
    returned: (id) => `After return · #${id}`,
  },
  ru: {
    parts: "Части плана", original: "План из письма",
    review: "На отдельное утверждение", auto: "Примет и утвердит сервер",
    onAccept: "Утвердится сервером при принятии", accept: "Примет сервер",
    noAuto: "без автоутверждения", block: (total) => `блок 1 из ${total}`,
    returned: (id) => `После возврата · №${id}`,
  },
  "zh-CN": {
    parts: "计划分项", original: "来信中的计划",
    review: "需单独审批", auto: "服务器接收并批准",
    onAccept: "接收时由服务器批准", accept: "由服务器接收",
    noAuto: "不自动批准", block: (total) => `第 1 块，共 ${total} 块`,
    returned: (id) => `退回后 · #${id}`,
  },
  ja: {
    parts: "計画の項目", original: "メッセージ内の計画",
    review: "個別の承認が必要", auto: "サーバーが受理して承認",
    onAccept: "受理時にサーバーが承認", accept: "サーバーが受理",
    noAuto: "自動承認なし", block: (total) => `全 ${total} ブロック中 1 件目`,
    returned: (id) => `差し戻し後 · #${id}`,
  },
  de: {
    parts: "Planteile", original: "Plan aus der Nachricht",
    review: "Separate Genehmigung erforderlich", auto: "Server nimmt an und genehmigt",
    onAccept: "Server genehmigt bei Annahme", accept: "Server nimmt an",
    noAuto: "ohne automatische Genehmigung", block: (total) => `Block 1 von ${total}`,
    returned: (id) => `Nach Rückgabe · Nr. ${id}`,
  },
  es: {
    parts: "Partes del plan", original: "Plan del mensaje",
    review: "Requiere aprobación por separado", auto: "El servidor acepta y aprueba",
    onAccept: "El servidor aprueba al aceptar", accept: "El servidor acepta",
    noAuto: "sin aprobación automática", block: (total) => `bloque 1 de ${total}`,
    returned: (id) => `Tras la devolución · n.º ${id}`,
  },
  fr: {
    parts: "Parties du plan", original: "Plan du message",
    review: "Approbation séparée requise", auto: "Le serveur accepte et approuve",
    onAccept: "Le serveur approuve à l’acceptation", accept: "Le serveur accepte",
    noAuto: "sans approbation automatique", block: (total) => `bloc 1 sur ${total}`,
    returned: (id) => `Après le retour · nº ${id}`,
  },
  ko: {
    parts: "계획 항목", original: "메시지의 계획",
    review: "별도 승인 필요", auto: "서버가 접수 및 승인",
    onAccept: "접수 시 서버가 승인", accept: "서버가 접수",
    noAuto: "자동 승인 없음", block: (total) => `${total}개 중 첫 번째 블록`,
    returned: (id) => `반려 후 · #${id}`,
  },
  "pt-BR": {
    parts: "Partes do plano", original: "Plano da mensagem",
    review: "Requer aprovação separada", auto: "O servidor aceita e aprova",
    onAccept: "O servidor aprova ao aceitar", accept: "O servidor aceita",
    noAuto: "sem aprovação automática", block: (total) => `bloco 1 de ${total}`,
    returned: (id) => `Após a devolução · nº ${id}`,
  },
} satisfies Record<Locale, {
  parts: string; original: string; review: string; auto: string; onAccept: string;
  accept: string; noAuto: string; block: (total: number) => string; returned: (id: number) => string;
}>;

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
  const [locale] = useLocale();
  const labels = PLAN_LABELS[locale];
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
  const block = totalServerBlocks > 1 ? labels.block(totalServerBlocks) : "";
  const blockTitle = block.charAt(0).toLocaleUpperCase(locale) + block.slice(1);
  let planBadge: string | undefined;
  if (approvalReason === "plan_review") {
    planBadge = block ? `${labels.review} · ${block}` : labels.review;
  } else if (willAutoApprove) {
    planBadge = block ? `${labels.auto} · ${block}` : labels.onAccept;
  } else if (block) {
    planBadge = blockedContext
      ? `${blockTitle} · ${labels.noAuto}`
      : `${labels.accept} · ${block}`;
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
              {labels.original}
            </summary>
            <PlanRowsView
              rows={rows}
              title={labels.parts}
              badge={blockTitle || undefined}
              badgeVariant="outline"
              className="mt-2"
            />
          </details>
        ) : (
          <PlanRowsView
            rows={rows}
            title={labels.parts}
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
  const [locale] = useLocale();
  const ref = entity.liveRef;
  const proof = currentProof(entity);
  const body = resolveCurrentBody(entity);
  const plan = parsePlanRows(body);
  const review =
    ref?.requestId && entity.history.find((r) => r.id === ref.requestId);
  return (
    <>
      {plan ? (
        <PlanRowsView rows={plan} title={PLAN_LABELS[locale].parts} />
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
      {Boolean(ref?.requestId || proof.evidence.length) && <EvidenceList {...proof} />}
    </>
  );
}

interface TaskTimelineProps {
  entity: StreamEntity;
  allEntities?: StreamEntity[];
  onOpenRelatedTask?: (code: string) => void;
  blockerNotice?: ReactNode;
  escalationSlot?: ReactNode;
  heroSlot?: ReactNode;
  caliperSlot?: ReactNode;
  passportSlot?: ReactNode;
  hideProvenance?: boolean;
  children?: ReactNode;
}

function isPlanApprovalView(entity: StreamEntity, gate: EntityGate): boolean {
  if (gate === "plan") return true;
  const ref = entity.liveRef;
  const hasExplicitPart = Boolean(
    ref?.partKey?.trim() ||
      entity.inboxItem?.part?.trim() ||
      ref?.evidence?.length,
  );
  if (hasExplicitPart || ref?.merge || ref?.critical || ref?.options?.length) {
    return false;
  }
  const state = entity.state.trim().toLowerCase();
  if (
    state === "plan_review" ||
    state === "plan_pending" ||
    state === "awaiting_plan"
  ) {
    return true;
  }
  return Boolean(entity.isPending && entity.level === "L2" && ref?.requestId);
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
  const isPlanReview = Boolean(
    active && !model.incoming && !merge && isPlanApprovalView(entity, gate),
  );
  const blockers = useMemo(
    () =>
      allEntities && (gate === "plan" || gate === "proposal" || isPlanReview)
        ? computeEntityBlockers(entity, allEntities)
        : [],
    [entity, allEntities, gate, isPlanReview],
  );
  const mergeProof = useMemo(() => currentProof(entity), [entity]);
  const renderedBody = useMemo(() => {
    if (!active || model.incoming || merge) return undefined;
    const body = resolveCurrentBody(entity);
    if (!body || parsePlanRows(body)) return undefined;
    return splitProposal(body).text;
  }, [active, model.incoming, merge, entity]);
  const showPlanParts = useMemo(() => {
    if (!isPlanReview || entity.parts.length === 0) {
      return false;
    }
    const body = resolveCurrentBody(entity);
    if (!body) return true;
    return !parsePlanRows(body) && !splitProposal(body).rows?.length;
  }, [isPlanReview, entity]);
  const hasWorkResult = useMemo(() => hasWorkResultContent(entity), [entity]);
  const resultSummaryText = useMemo(
    () => (hasWorkResult ? resolveLatestResultMeta(entity).rawSummary : ""),
    [entity, hasWorkResult],
  );

  return {
    model,
    approval,
    gate,
    merge,
    active,
    isPlanReview,
    hasWorkResult,
    resultSummaryText,
    priority,
    cleanTitle,
    blockers,
    mergeProof,
    renderedBody,
    showPlanParts,
  };
}

type TaskTimelineViewModel = ReturnType<typeof useTaskTimelineView>;

function TaskTimelineReturnedBanner({
  returned,
}: {
  returned: TaskTimelineViewModel["model"]["returned"];
}) {
  const [locale] = useLocale();
  if (!returned || (!returned.reason && !returned.diffComments?.length)) return null;
  return (
    <div className="space-y-1 rounded-xl border border-warning-border bg-warning-bg/30 p-3 text-[13px]">
      <p className="font-medium text-warning-fg">
        {PLAN_LABELS[locale].returned(returned.id)}
      </p>
      {returned?.reason && (
        <MarkdownProse content={formatReadableProse(returned.reason)} />
      )}
      <DiffCommentsList comments={returned?.diffComments} />
    </div>
  );
}

function TaskTimelinePlanReviewBody({
  entity,
  view,
  blockerNotice,
  returnedBanner,
  caliperOrPassport,
  closedReasonBlock,
  onOpenRelatedTask,
}: {
  entity: StreamEntity;
  view: TaskTimelineViewModel;
  blockerNotice?: ReactNode;
  returnedBanner: ReactNode;
  caliperOrPassport: ReactNode;
  closedReasonBlock: ReactNode;
  onOpenRelatedTask?: (code: string) => void;
}) {
  const tr = useT();
  return (
    <>
      {blockerNotice}
      {returnedBanner}
      <PreflightBlockersCard
        blockers={view.blockers}
        gate={view.gate}
        onOpenRelatedTask={onOpenRelatedTask}
      />
      <CurrentContent entity={entity} />
      {view.showPlanParts && (
        <section className="overflow-hidden rounded-xl border border-border/60 bg-surface-subtle/35 px-3.5 py-3">
          <TaskPartsList
            parts={entity.parts}
            runs={entity.runs}
            showHeader
            flat
            clampPartText={false}
            containerClassName="divide-y divide-border-subtle/60"
            itemTextClassName="text-[12.5px]"
            pendingIconClassName="text-muted-foreground"
          />
        </section>
      )}
      {caliperOrPassport}
      <TaskDescriptionBlock
        entity={entity}
        incoming={view.model.incoming}
        sourceBody={view.model.source?.body}
        renderedBody={view.renderedBody}
        cleanTitle={view.cleanTitle}
        compactClamp
        heading={tr("sheet.taskDescriptionHeading")}
      />
      {closedReasonBlock}
    </>
  );
}

function TaskTimelineDefaultBody({
  entity,
  view,
  blockerNotice,
  escalationSlot,
  returnedBanner,
  caliperOrPassport,
  closedReasonBlock,
  onOpenRelatedTask,
}: {
  entity: StreamEntity;
  view: TaskTimelineViewModel;
  blockerNotice?: ReactNode;
  escalationSlot?: ReactNode;
  returnedBanner: ReactNode;
  caliperOrPassport: ReactNode;
  closedReasonBlock: ReactNode;
  onOpenRelatedTask?: (code: string) => void;
}) {
  const { source, incoming } = view.model;
  return (
    <>
      {blockerNotice}
      {escalationSlot}
      <TaskDescriptionBlock
        entity={entity}
        incoming={incoming}
        sourceBody={source?.body}
        renderedBody={view.renderedBody}
        cleanTitle={view.cleanTitle}
      />
      {returnedBanner}
      <PreflightBlockersCard
        blockers={view.blockers}
        gate={view.gate}
        onOpenRelatedTask={onOpenRelatedTask}
      />
      {incoming && (
        <ProposalBody
          body={source?.body || entity.markdownBody}
          allowOneClickPlanDraft={view.approval.willAutoApprove}
          approvalReason={view.approval.reason}
        />
      )}
      {view.active && !incoming && !view.merge && !escalationSlot && (
        <CurrentContent entity={entity} />
      )}
      {view.merge && view.active && (
        <MergeAirlockProof
          merge={view.merge}
          parts={entity.parts}
          mergeEvidence={view.mergeProof.evidence}
          context={view.mergeProof}
        />
      )}
      {!view.active && <ActiveWorkProgress entity={entity} />}
      {closedReasonBlock}
      {caliperOrPassport}
    </>
  );
}

/**
 * State-Driven Task Header & Primary Content Hierarchy (ADR-0025).
 * Adapts vertical hierarchy by task state (needs_plan / plan_review / results_due / result & merge).
 */
export const TaskTimeline = memo(function TaskTimeline({
  entity,
  allEntities,
  onOpenRelatedTask,
  blockerNotice,
  escalationSlot,
  heroSlot,
  caliperSlot,
  passportSlot,
  hideProvenance = false,
  children,
}: TaskTimelineProps) {
  const view = useTaskTimelineView(entity, allEntities);
  const { source, incoming, returned, version, step } = view.model;
  const isResultFocused = Boolean(
    heroSlot &&
      view.hasWorkResult &&
      !view.isPlanReview &&
      !incoming &&
      entity.state !== "needs_plan",
  );
  const returnedBanner = <TaskTimelineReturnedBanner returned={returned} />;
  const closedReasonBlock = entity.closedReason &&
    !isClosedReasonInLetters(entity.closedReason, entity.letters) && (
      <MarkdownProse content={formatReadableProse(entity.closedReason)} />
    );
  const caliperOrPassport = caliperSlot ?? passportSlot;

  return (
    <section
      data-slot="task-timeline"
      data-entity-gate={view.gate}
      className="min-w-0 space-y-3.5 [overflow-wrap:anywhere]"
    >
      <div className="space-y-1">
        <TaskTimelineTitle
          priority={view.priority}
          cleanTitle={view.cleanTitle}
        />
        <TaskTimelineStepBar
          step={step}
          version={version}
          source={source}
          merge={isResultFocused ? undefined : view.merge}
          active={view.active}
        />
      </div>

      <div
        data-timeline-letter={incoming || undefined}
        aria-current="step"
        className="min-w-0 space-y-3"
      >
        {isResultFocused ? (
          <>
            {blockerNotice}
            {escalationSlot}
            <TaskDescriptionBlock
              entity={entity}
              incoming={incoming}
              sourceBody={source?.body}
              excludeText={view.resultSummaryText}
              cleanTitle={view.cleanTitle}
              compactClamp
            />
            {returnedBanner}
            {caliperSlot}
            <CollapsibleTaskPlan entity={entity} />
            {heroSlot}
            {closedReasonBlock}
          </>
        ) : view.isPlanReview ? (
          <>
            {escalationSlot}
            <TaskTimelinePlanReviewBody
              entity={entity}
              view={view}
              blockerNotice={blockerNotice}
              returnedBanner={returnedBanner}
              caliperOrPassport={caliperOrPassport}
              closedReasonBlock={closedReasonBlock}
              onOpenRelatedTask={onOpenRelatedTask}
            />
          </>
        ) : (
          <TaskTimelineDefaultBody
            entity={entity}
            view={view}
            blockerNotice={blockerNotice}
            escalationSlot={escalationSlot}
            returnedBanner={returnedBanner}
            caliperOrPassport={caliperOrPassport}
            closedReasonBlock={closedReasonBlock}
            onOpenRelatedTask={onOpenRelatedTask}
          />
        )}

        {!hideProvenance && entity.kind !== "group" && (
          <EntityProvenanceFooter entity={entity} />
        )}
        {children}
      </div>
    </section>
  );
});
