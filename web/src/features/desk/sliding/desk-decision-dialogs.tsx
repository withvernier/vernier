import { canApprove, decisionKey } from "@/features/task-timeline/decision";
import { isProposal } from "@/features/task-timeline/timeline";
import { AlertTriangle, Check, Lightbulb } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Textarea } from "@/components/ui/input";
import type { StreamEntity } from "@/lib/stream-items";
import type { SlidingDeskProps } from "./desk-props";
import type { SlidingDeskState } from "./use-sliding-desk";

type DecisionDialogProps = { props: SlidingDeskProps; state: SlidingDeskState };

export function getReturnDialogCopy(entity: StreamEntity | undefined, remarksCount: number) {
  const code = entity?.code ?? "";
  if (entity && isProposal(entity)) {
    return {
      title: `Отклонить предложение ${code}`,
      description:
        remarksCount > 0
          ? `Замечания из текста и диффа (${remarksCount}) будут приложены к отклонению.`
          : "Укажите причину отклонения предложения (необязательно).",
      placeholder: "Причина отклонения…",
      submitLabel: "Отклонить",
    };
  }
  return {
    title: `Вернуть ${code} на доработку`,
    description:
      remarksCount > 0
        ? `Замечания из текста и диффа (${remarksCount}) будут приложены к возврату.`
        : "Опишите, что нужно скорректировать перед повторной сдачей.",
    placeholder: "Комментарий агенту…",
    submitLabel: "Вернуть на доработку",
  };
}

function DeskReturnDialog({ props, state }: DecisionDialogProps) {
  const { returnTargetCode, setReturnTargetCode, returnReason, setReturnReason,
    returnEntity, returnRemarks, handleReturnSubmit } = state;
  const copy = getReturnDialogCopy(returnEntity, returnRemarks.length);
  return (
    <Dialog
      open={Boolean(returnTargetCode)}
      onOpenChange={(open) => {
        if (!open) setReturnTargetCode(null);
      }}
    >
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{copy.title}</DialogTitle>
          <DialogDescription>{copy.description}</DialogDescription>
        </DialogHeader>
        <form onSubmit={handleReturnSubmit} className="space-y-4 px-5 pb-5">
          {returnRemarks.length > 0 && (
            <div className="max-h-36 overflow-y-auto rounded-xl border border-border-subtle bg-surface-subtle/50 p-3 space-y-1.5 text-[12px]">
              {returnRemarks.map((rm) => (
                <div key={rm.id} className="flex items-start gap-1.5">
                  <Lightbulb className="mt-0.5 size-3 shrink-0 text-info-fg" />
                  <span>
                    <span className="font-mono text-[11px] text-muted-foreground">
                      {rm.source === "code" ? `${rm.anchor}${rm.commitSha ? ` · ${rm.commitSha.slice(0, 7)}` : ""}` : `«${rm.anchor.slice(0, 32)}…»`}
                    </span>{" "}
                    — {rm.note}
                  </span>
                </div>
              ))}
            </div>
          )}
          <Textarea
            autoFocus
            value={returnReason}
            onChange={(e) => setReturnReason(e.target.value)}
            placeholder={copy.placeholder}
          />
          <div className="flex justify-end gap-2">
            <Button variant="ghost" size="sm" onClick={() => setReturnTargetCode(null)}>
              Отмена
            </Button>
            <Button variant="primary" size="sm" type="submit" disabled={props.isMutating}>
              {copy.submitLabel}
            </Button>
          </div>
        </form>
      </DialogContent>
    </Dialog>
  );
}

export function resolveDeskApprovalTarget(
  entities: SlidingDeskProps["entities"],
  confirmation: SlidingDeskState["approveConfirmTarget"],
) {
  const confirmed = confirmation?.entity;
  if (!confirmed) return undefined;
  const current = entities.find((entity) => entity.code === confirmed.code);
  return current && decisionKey(current) === decisionKey(confirmed) && canApprove(current) ? current : undefined;
}

function DeskApproveDialog({ props, state }: DecisionDialogProps) {
  const { isMutating, onDecide } = props;
  const { approveConfirmTarget, setApproveConfirmTarget, isCleanupWorktree } = state;
  const target = resolveDeskApprovalTarget(props.entities, approveConfirmTarget);
  return (
    <Dialog
      open={Boolean(approveConfirmTarget)}
      onOpenChange={(open) => {
        if (!open) setApproveConfirmTarget(null);
      }}
    >
      <DialogContent>
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <AlertTriangle className="size-4 text-warning-fg shrink-0" />
            Подтвердить утверждение {approveConfirmTarget?.entity.code}
          </DialogTitle>
          <DialogDescription>
            {target ? "Проверьте перед утверждением" : "Решение изменилось. Закройте окно и проверьте новую версию."}
          </DialogDescription>
        </DialogHeader>
        <div className="space-y-4 px-5 pb-5">
          <ul className="space-y-2 rounded-xl border border-warning-border/80 bg-warning-bg/30 p-3.5 text-[12.5px] text-foreground">
            {(approveConfirmTarget?.reasons ?? []).map((reason, idx) => (
              <li key={`${reason}-${idx}`} className="flex items-start gap-2">
                <AlertTriangle className="mt-0.5 size-3.5 shrink-0 text-warning-fg" />
                <span>{reason}</span>
              </li>
            ))}
          </ul>
          <div className="flex justify-end gap-2">
            <Button
              variant="ghost"
              size="sm"
              onClick={() => setApproveConfirmTarget(null)}
            >
              Отмена
            </Button>
            <Button
              variant="primary"
              size="sm"
              disabled={isMutating || !target}
              onClick={() => {
                if (!target) return;
                setApproveConfirmTarget(null);
                if (target.inboxItem) {
                  onDecide(
                    [target.inboxItem],
                    "approved",
                    undefined,
                    target.kind === "merge"
                      ? { cleanupWorktree: isCleanupWorktree(target.code) }
                      : undefined,
                  );
                }
              }}
            >
              <Check className="size-3.5" />
              {approveConfirmTarget?.entity.kind === "merge"
                ? "Подтвердить слияние"
                : "Подтвердить утверждение"}
            </Button>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}

function DeskCloseTaskDialog({ props, state }: DecisionDialogProps) {
  const { closeTargetCode, setCloseTargetCode, closeReason, setCloseReason, closeEntity, handleCloseSubmit } = state;
  return (
    <Dialog
      open={Boolean(closeTargetCode)}
      onOpenChange={(open) => {
        if (!open) setCloseTargetCode(null);
      }}
    >
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Закрыть задачу {closeEntity?.code}</DialogTitle>
          <DialogDescription>
            Задача будет закрыта как отменённая и перенесена в архив потока.
          </DialogDescription>
        </DialogHeader>
        <form onSubmit={handleCloseSubmit} className="space-y-4 px-5 pb-5">
          <Textarea
            autoFocus
            value={closeReason}
            onChange={(e) => setCloseReason(e.target.value)}
            placeholder="Причина закрытия…"
          />
          <div className="flex justify-end gap-2">
            <Button variant="ghost" size="sm" onClick={() => setCloseTargetCode(null)}>
              Отмена
            </Button>
            <Button variant="destructive" size="sm" type="submit" disabled={props.isMutating}>
              Закрыть
            </Button>
          </div>
        </form>
      </DialogContent>
    </Dialog>
  );
}

export function DeskDecisionDialogs({ props, state }: DecisionDialogProps) {
  return (
    <>
      <DeskReturnDialog props={props} state={state} />
      <DeskApproveDialog props={props} state={state} />
      <DeskCloseTaskDialog props={props} state={state} />
    </>
  );
}
