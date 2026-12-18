import {
  ArchiveX,
  ArrowDown,
  Check,
  FileCode2,
  GitMerge,
  Layers,
  MessageSquare,
  MessageSquareQuote,
  Plus,
  RefreshCw,
  RotateCcw,
  X,
} from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { deskFetch } from "@/api/mutator";
import { Status } from "@/components/dice/status";
import { Button } from "@/components/ui/button";
import { Kbd } from "@/components/ui/kbd";
import { canApprove } from "@/features/task-timeline/decision";
import { isProposal, needsQuarantine } from "@/features/task-timeline/timeline";
import { cn } from "@/lib/cn";
import { entityStateMeta, type StreamEntity } from "@/lib/stream-items";
import type { SlidingDeskProps } from "./desk-props";
import type { DeskPaneActionProps, DeskPaneProps } from "./pane-props";
import type { SlidingDeskState } from "./use-sliding-desk";

type TaskFooterProps = {
  props: SlidingDeskProps;
  state: SlidingDeskState;
  pane: DeskPaneProps;
  actions: DeskPaneActionProps;
};

type TaskActionProps = TaskFooterProps & { sheetEntity: StreamEntity };

const PRIMARY_CTA_CLASS =
  "border-primary bg-primary text-primary-foreground shadow-[0_1px_0_oklch(0_0_0/8%)] hover:border-primary-hover hover:bg-primary-hover dark:border-primary dark:bg-primary dark:text-primary-foreground dark:hover:border-primary-hover dark:hover:bg-primary-hover";
const PRIMARY_KBD_CLASS =
  "ml-0.5 border-primary-foreground/25 bg-primary-foreground/15 text-primary-foreground dark:border-primary-foreground/25 dark:bg-primary-foreground/15 dark:text-primary-foreground";

function primaryBtnProps(disabled?: boolean) {
  return {
    variant: (disabled ? "outline" : "primary") as "outline" | "primary",
    className: disabled ? undefined : PRIMARY_CTA_CLASS,
  };
}

function RemarksToggleButton({
  ctx: { state, pane, actions },
  suffix,
}: {
  ctx: TaskActionProps;
  suffix?: string;
}) {
  const count = actions.sheetRemarks.length;
  if (count === 0) return null;
  const id = pane.sheet.id;
  return (
    <Button
      variant={state.remarksSheetId === id ? "secondary" : "outline"}
      size="xs"
      onClick={() => state.setRemarksSheetId((c) => (c === id ? null : id))}
      className="border-info-border bg-info-bg/70 text-info-fg hover:bg-info-bg"
    >
      <MessageSquareQuote className="size-3" />
      {suffix ? `${count} ${suffix}` : count}
    </Button>
  );
}

function ExternalFooterRight(ctx: TaskActionProps) {
  const { state, pane, actions, sheetEntity } = ctx;
  return (
    <div className="flex items-center gap-1.5 shrink-0">
      <RemarksToggleButton ctx={ctx} />
      {sheetEntity.discrepancy && !actions.diffAlreadyOpen && (
        <Button
          variant="ghost"
          size="xs"
          onClick={() =>
            state.handleOpenDiscrepancy(sheetEntity.discrepancy!, pane.sheet.id)
          }
        >
          <FileCode2 className="size-3 text-danger-fg" />
          Код
        </Button>
      )}
    </div>
  );
}

export function notifyOobDriftOutcome(
  reflexionOk: boolean | null | undefined,
  notifier: Pick<typeof toast, "success" | "warning"> = toast,
): "verified" | "drift" | "unverified" {
  if (reflexionOk === false) {
    notifier.warning("Обнаружен архитектурный дрифт C4");
    return "drift";
  }
  if (reflexionOk === true) {
    notifier.success("Проверка дрифта выполнена: связи C4 совпадают");
    return "verified";
  }
  notifier.warning("Проверка дрифта не подтверждена (нет данных reflexion)");
  return "unverified";
}

function OobEntityFooter(ctx: TaskActionProps) {
  const { props, state, sheetEntity } = ctx;
  const [driftChecking, setDriftChecking] = React.useState(false);
  const [pendingAction, setPendingAction] = React.useState<
    "take" | "dismiss" | null
  >(null);
  const oob = sheetEntity.oobCommit!;
  const busy =
    Boolean(props.isMutating) || driftChecking || pendingAction !== null;

  const handleCheckDrift = async () => {
    if (busy) return;
    setDriftChecking(true);
    try {
      const res = await deskFetch<{ reflexion_ok?: boolean | null }>(
        `/api/oob/${oob.id}/check-drift`,
        { method: "POST" },
      );
      props.onRefresh();
      notifyOobDriftOutcome(res?.reflexion_ok);
    } catch (err) {
      toast.error("Не удалось проверить дрифт", {
        description: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setDriftChecking(false);
    }
  };

  const runQuarantine = async (action: "take" | "dismiss") => {
    if (busy) return;
    setPendingAction(action);
    try {
      await state.handleQuarantineAction(sheetEntity, action);
    } finally {
      setPendingAction(null);
    }
  };

  return (
    <>
      <div className="flex flex-wrap items-center gap-1.5 min-w-0">
        <Button
          variant="outline"
          size="xs"
          data-oob-footer-check-drift="true"
          disabled={busy}
          onClick={() => void handleCheckDrift()}
        >
          <RefreshCw
            className={cn("size-3", driftChecking && "animate-spin")}
          />
          {driftChecking ? "Проверяю…" : "Проверить дрифт"}
        </Button>
        {sheetEntity.quarantined && (
          <>
            <Button
              variant="secondary"
              size="xs"
              data-oob-footer-create-task="true"
              disabled={busy}
              onClick={() => void runQuarantine("take")}
            >
              <Plus className="size-3" />
              Создать задачу
            </Button>
            <Button
              variant="ghost"
              size="xs"
              data-oob-footer-dismiss="true"
              disabled={busy}
              onClick={() => void runQuarantine("dismiss")}
              className="text-muted-foreground hover:text-foreground"
            >
              <Check className="size-3" />
              Снять расхождение
            </Button>
          </>
        )}
      </div>
      <ExternalFooterRight {...ctx} />
    </>
  );
}

function ExternalEntityFooter(ctx: TaskActionProps) {
  const { state, pane, sheetEntity } = ctx;
  const sheetId = pane.sheet.id;
  const disc = sheetEntity.discrepancy;
  const applyToPlan = (body: string, kind: "plan" | "openspec") => {
    state.handleUseInPlan(sheetEntity, body, kind);
    state.setRemarksSheetId(sheetId);
  };
  return (
    <>
      <div className="flex flex-wrap items-center gap-1.5 min-w-0">
        {disc ? (
          <>
            <Button
              {...primaryBtnProps()}
              size="xs"
              onClick={() => applyToPlan(disc.summary, "plan")}
            >
              <Plus className="size-3" />В задачу (чинить у нас)
            </Button>
            <Button
              variant="outline"
              size="xs"
              onClick={() => {
                state.setReplyTextFor(
                  sheetEntity.code,
                  `В main всё ещё есть расхождение (${disc.codeRef ?? disc.summary}). Просим не отключать до переноса вызовов.`,
                );
                state.openComposerFor(sheetId);
              }}
            >
              Оспорить с кодом
            </Button>
          </>
        ) : (
          <>
            <Button
              {...primaryBtnProps()}
              size="xs"
              onClick={() =>
                applyToPlan(
                  sheetEntity.letters[0]?.body || sheetEntity.title,
                  "openspec",
                )
              }
            >
              <Layers className="size-3" />В план / OpenSpec
            </Button>
            <Button
              variant="outline"
              size="xs"
              onClick={() => state.openComposerFor(sheetId)}
            >
              <MessageSquare className="size-3" />
              Ответить
            </Button>
          </>
        )}
      </div>
      <ExternalFooterRight {...ctx} />
    </>
  );
}

export function canUseStandardDecisionFooter(
  entity: StreamEntity | undefined,
): boolean {
  if (!entity?.isPending || !entity.inboxItem || entity.closedStatus)
    return false;
  if (entity.kind === "group") return false;
  const isPendingMerge = entity.inboxItem.kind === "merge" && entity.isPending;
  if (entity.oobCommit && !isPendingMerge) return false;
  const isExternal =
    entity.origin === "external_human" || entity.origin === "external_ai";
  return !isExternal || isPendingMerge;
}

function scrollToSheetSlot(el: HTMLElement | null, slot: string): boolean {
  if (!el) return false;
  const sel = `[data-slot="${slot}"]`;
  let target =
    el.closest?.("[data-sheet-id]")?.querySelector<HTMLElement>(sel) ?? null;
  for (let p = el.parentElement; !target && p; p = p.parentElement) {
    target = p.querySelector<HTMLElement>(sel);
  }
  if (!target) return false;
  target.scrollIntoView?.({ behavior: "smooth", block: "center" });
  const btn =
    target.querySelector<HTMLButtonElement>("button:not(:disabled)") ??
    target.querySelector<HTMLButtonElement>("button");
  btn?.focus?.({ preventScroll: true });
  return true;
}

export const scrollToQuestionOptions = (el: HTMLElement | null) =>
  scrollToSheetSlot(el, "question-options");

export const scrollToCriticalGate = (el: HTMLElement | null) =>
  scrollToSheetSlot(el, "critical-gate");

const PLAN_REVIEW_STATES = new Set([
  "plan_review",
  "plan_pending",
  "awaiting_plan",
]);

function isPlanReviewEntity(entity: StreamEntity): boolean {
  if (PLAN_REVIEW_STATES.has(entity.state.trim().toLowerCase())) return true;
  const r = entity.liveRef;
  if (
    entity.isPending &&
    r?.requestId &&
    !r.partKey &&
    !r.merge &&
    !r.critical &&
    !r.options?.length
  )
    return true;
  return !entity.part && !r?.partKey;
}

function approveButtonLabel(
  entity: StreamEntity,
  proposal: boolean,
  blockedMerge: boolean,
): string {
  if (entity.kind === "merge" || entity.level === "L4")
    return blockedMerge ? "Слить (блок)" : "Слить";
  if (proposal) return "Принять предложение";
  if (entity.level !== "L2") return "Утвердить";
  if (isPlanReviewEntity(entity)) return "Утвердить план";
  const part = entity.liveRef?.partKey || entity.part;
  return part ? `Принять ${part}` : "Утвердить";
}

export function disabledApproveTitle(entity: StreamEntity): string | undefined {
  if (canApprove(entity)) return undefined;
  const merge = entity.liveRef?.merge;
  if (
    entity.kind === "merge" &&
    (merge?.canMerge === false || merge?.mergeBlocked)
  ) {
    return merge?.mergeBlocked || "Слияние недоступно: обновите состояние Git";
  }
  if (needsQuarantine(entity))
    return "Требуется проверка карантина перед утверждением";
  if (entity.liveRef?.critical)
    return "Критичное отклонение L3: примите решение в карточке выше";
  return merge?.mergeBlocked || "Утверждение сейчас недоступно";
}

function TaskReturnButton({
  ctx: { props, state, actions, sheetEntity },
  primary,
  proposal,
}: {
  ctx: TaskActionProps;
  primary?: boolean;
  proposal: boolean;
}) {
  const count = actions.sheetRemarks.length;
  return (
    <Button
      {...(primary
        ? primaryBtnProps(props.isMutating)
        : { variant: "outline" as const })}
      size="xs"
      data-return-primary={primary ? "true" : undefined}
      disabled={props.isMutating}
      onClick={() => state.setReturnTargetCode(sheetEntity.code)}
    >
      <RotateCcw className="size-3" />
      {proposal ? "Отклонить" : "На доработку"}
      {count > 0 && (
        <span className="rounded-full bg-info-bg px-1 font-mono text-[10px] text-info-fg">
          {count}
        </span>
      )}
    </Button>
  );
}

function TaskPrimaryButtons(ctx: TaskActionProps) {
  const { props, state, pane, sheetEntity } = ctx;
  const proposal = isProposal(sheetEntity);
  const optionCount = sheetEntity.liveRef?.options?.length ?? 0;
  const criticalPending =
    sheetEntity.isPending &&
    !sheetEntity.closedStatus &&
    ((sheetEntity.liveRef?.critical && !sheetEntity.liveRef.critical.verdict) ||
      sheetEntity.level === "L3");
  const blockedMerge = Boolean(
    (sheetEntity.level === "L4" || sheetEntity.kind === "merge") &&
      sheetEntity.liveRef?.merge?.mergeBlocked,
  );
  if (criticalPending && props.onDecideCritical && sheetEntity.inboxItem) {
    const item = sheetEntity.inboxItem;
    return (
      <>
        <Button
          {...primaryBtnProps(props.isMutating)}
          size="xs"
          data-critical-approve="true"
          disabled={props.isMutating}
          onClick={() => props.onDecideCritical(item, "approve")}
        >
          <Check className="size-3" />
          Разрешить L3
        </Button>
        <Button
          variant="destructive-outline"
          size="xs"
          className="border-danger-border bg-danger-bg/60 text-danger-fg hover:bg-danger-bg"
          data-critical-reject="true"
          disabled={props.isMutating}
          onClick={() => props.onDecideCritical(item, "return")}
        >
          <X className="size-3" />
          Запретить
        </Button>
      </>
    );
  }
  const title = disabledApproveTitle(sheetEntity);
  const label = approveButtonLabel(sheetEntity, proposal, blockedMerge);
  if (blockedMerge) {
    return (
      <>
        <TaskReturnButton ctx={ctx} primary proposal={proposal} />
        <Button variant="outline" size="xs" disabled title={title}>
          <GitMerge className="size-3" />
          {label}
        </Button>
      </>
    );
  }
  const approveDisabled = props.isMutating || !canApprove(sheetEntity);
  const primaryBtn =
    optionCount > 0 ? (
      <Button
        {...primaryBtnProps()}
        size="xs"
        data-question-options-jump="true"
        onClick={(e) => scrollToQuestionOptions(e.currentTarget)}
      >
        <ArrowDown className="size-3" />
        {`К вариантам (${optionCount})`}
      </Button>
    ) : criticalPending ? (
      <Button
        {...primaryBtnProps()}
        size="xs"
        data-critical-gate-jump="true"
        onClick={(e) => scrollToCriticalGate(e.currentTarget)}
      >
        <ArrowDown className="size-3" />К решению L3
      </Button>
    ) : (
      <Button
        {...primaryBtnProps(approveDisabled)}
        size="xs"
        disabled={approveDisabled}
        title={title}
        onClick={() => state.requestApprove(sheetEntity)}
      >
        {sheetEntity.kind === "merge" ? (
          <GitMerge className="size-3" />
        ) : (
          <Check className="size-3" />
        )}
        {label}
        {pane.isFocused && (
          <Kbd
            variant={approveDisabled ? "default" : "inverted"}
            className={approveDisabled ? "ml-0.5" : PRIMARY_KBD_CLASS}
          >
            A
          </Kbd>
        )}
      </Button>
    );
  return (
    <>
      {primaryBtn}
      <TaskReturnButton ctx={ctx} proposal={proposal} />
    </>
  );
}

function TaskDecisionActions(ctx: TaskActionProps) {
  return (
    <>
      <div className="flex flex-wrap items-center gap-1.5 min-w-0">
        <TaskPrimaryButtons {...ctx} />
      </div>
      <div className="flex items-center gap-1 shrink-0">
        <Button
          variant="ghost"
          size="xs"
          onClick={() => ctx.state.openComposerFor(ctx.pane.sheet.id)}
        >
          <MessageSquare className="size-3" />
          Ответить
        </Button>
        <RemarksToggleButton ctx={ctx} />
      </div>
    </>
  );
}

function TaskReplyActions(ctx: TaskActionProps) {
  const { props, state, pane, sheetEntity } = ctx;
  const meta = entityStateMeta(sheetEntity);
  const canCloseNeedsPlan =
    sheetEntity.state === "needs_plan" &&
    !sheetEntity.closedStatus &&
    Boolean(sheetEntity.taskItem || sheetEntity.liveRef?.taskId);
  return (
    <>
      <div className="flex flex-wrap items-center gap-1.5 min-w-0">
        <Button
          variant="outline"
          size="xs"
          onClick={() => state.openComposerFor(pane.sheet.id)}
        >
          <MessageSquare className="size-3" />
          Ответить
          {pane.isFocused && <Kbd className="ml-0.5">E</Kbd>}
        </Button>
        {canCloseNeedsPlan && (
          <Button
            variant="outline"
            size="xs"
            data-close-task-footer="true"
            disabled={props.isMutating}
            onClick={() => {
              props.onFocusSheet(pane.sheet.id);
              state.setCloseTargetCode(sheetEntity.code);
            }}
            className="text-muted-foreground hover:border-danger-border hover:text-danger-fg"
          >
            <ArchiveX className="size-3" />
            Закрыть
          </Button>
        )}
      </div>
      <div className="flex items-center gap-1.5 shrink-0">
        <RemarksToggleButton ctx={ctx} suffix="замеч." />
        <Status
          variant={meta.variant}
          ping={sheetEntity.runs.length > 0}
          className="text-[10.5px]"
        >
          {meta.label}
        </Status>
      </div>
    </>
  );
}

export function DeskTaskFooter(ctx: TaskFooterProps) {
  const { props, pane, actions } = ctx;
  const { sheet, sheetEntity } = pane;
  if (sheet.kind !== "entity" || !sheetEntity) return null;
  const actionProps: TaskActionProps = { ...ctx, sheetEntity };
  const isPendingMerge =
    sheetEntity.inboxItem?.kind === "merge" && sheetEntity.isPending;
  if (sheetEntity.oobCommit && !isPendingMerge)
    return <OobEntityFooter {...actionProps} />;
  if (
    (sheetEntity.origin === "external_human" ||
      sheetEntity.origin === "external_ai") &&
    !isPendingMerge
  ) {
    return <ExternalEntityFooter {...actionProps} />;
  }
  if (sheetEntity.kind === "group") {
    const gp = actions.groupProg;
    return (
      <>
        <span className="truncate font-mono text-[11px] text-muted-foreground">
          {gp ? `Группа · ${gp.done}/${gp.total} завершено` : "Группа задач"}
        </span>
        <Button variant="ghost" size="xs" onClick={props.onRefresh}>
          <RefreshCw className="size-3" />
          Обновить
        </Button>
      </>
    );
  }
  return canUseStandardDecisionFooter(sheetEntity) ? (
    <TaskDecisionActions {...actionProps} />
  ) : (
    <TaskReplyActions {...actionProps} />
  );
}
