import { AlertTriangle, Check, Lightbulb } from "lucide-react";
import * as React from "react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Textarea } from "@/components/ui/input";
import {
  approvalTargetsKey,
  canApprove,
  decisionKey,
} from "@/features/task-timeline/decision";
import { isProposal } from "@/features/task-timeline/timeline";
import { t, useT } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { ScrollFade } from "@/lib/use-scroll-fade";
import type { SlidingDeskProps } from "./desk-props";
import {
  isEntityMergeInFlight,
  resolveEntityMergeTargets,
} from "./desk-task-footer-logic";
import type { SlidingDeskState } from "./use-sliding-desk";

type DecisionDialogProps = { props: SlidingDeskProps; state: SlidingDeskState };

export function getReturnDialogCopy(
  entity: StreamEntity | undefined,
  remarksCount: number,
) {
  const code = entity?.code ?? "";
  if (entity && isProposal(entity)) {
    return {
      title: t("sheet.rejectProposalTitle", { code }),
      description:
        remarksCount > 0
          ? t("sheet.rejectProposalDescWithRemarks", { count: remarksCount })
          : t("sheet.rejectProposalDescEmpty"),
      placeholder: t("sheet.rejectProposalPlaceholder"),
      submitLabel: t("sheet.rejectProposalSubmit"),
    };
  }
  return {
    title: t("sheet.returnTitle", { code }),
    description:
      remarksCount > 0
        ? t("sheet.returnDescWithRemarks", { count: remarksCount })
        : t("sheet.returnDescEmpty"),
    placeholder: t("sheet.returnPlaceholder"),
    submitLabel: t("sheet.returnSubmit"),
  };
}

function DeskReturnDialog({ props, state }: DecisionDialogProps) {
  const tr = useT();
  const {
    returnTargetCode,
    setReturnTargetCode,
    returnReason,
    setReturnReason,
    returnEntity,
    returnRemarks,
    handleReturnSubmit,
  } = state;
  const copy = getReturnDialogCopy(returnEntity, returnRemarks.length);
  const requiresReason = Boolean(returnEntity?.liveRef?.critical);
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
            <ScrollFade
              fadeSize={16}
              className="max-h-36 overflow-y-auto rounded-xl border border-border-subtle bg-surface-subtle/50 p-3 space-y-1.5 text-[12px]"
            >
              {returnRemarks.map((rm) => (
                <div key={rm.id} className="flex items-start gap-1.5">
                  <Lightbulb className="mt-0.5 size-3 shrink-0 text-info-fg" />
                  <span>
                    <span className="font-mono text-[11px] text-muted-foreground">
                      {rm.source === "code"
                        ? `${rm.anchor}${rm.commitSha ? ` · ${rm.commitSha.slice(0, 7)}` : ""}`
                        : `«${rm.anchor.slice(0, 32)}…»`}
                    </span>{" "}
                    — {rm.note}
                  </span>
                </div>
              ))}
            </ScrollFade>
          )}
          <Textarea
            autoFocus
            required={requiresReason}
            disabled={props.isMutating}
            value={returnReason}
            onChange={(e) => setReturnReason(e.target.value)}
            placeholder={copy.placeholder}
          />
          <div className="flex justify-end gap-2">
            <Button
              variant="ghost"
              size="sm"
              onClick={() => setReturnTargetCode(null)}
            >
              {tr("common.cancel")}
            </Button>
            <Button
              variant="primary"
              size="sm"
              type="submit"
              disabled={
                props.isMutating || (requiresReason && !returnReason.trim())
              }
            >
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
  if (!current || !canApprove(current)) return undefined;
  if (decisionKey(current) !== decisionKey(confirmed)) return undefined;
  const confirmedTargets = resolveEntityMergeTargets(confirmed);
  const currentTargets = resolveEntityMergeTargets(current);
  if (
    approvalTargetsKey(currentTargets) !== approvalTargetsKey(confirmedTargets)
  ) {
    return undefined;
  }
  return current;
}

function DeskApproveDialog({ props, state }: DecisionDialogProps) {
  const tr = useT();
  const { isMutating, onDecide } = props;
  const { approveConfirmTarget, setApproveConfirmTarget, isCleanupWorktree } =
    state;
  const confirmBtnRef = React.useRef<HTMLButtonElement>(null);
  const target = resolveDeskApprovalTarget(
    props.entities,
    approveConfirmTarget,
  );
  const targetMerging = Boolean(target && isEntityMergeInFlight(target, props));
  const canConfirm = Boolean(target && !isMutating && !targetMerging);
  return (
    <Dialog
      open={Boolean(approveConfirmTarget)}
      onOpenChange={(open) => {
        if (!open) setApproveConfirmTarget(null);
      }}
    >
      <DialogContent initialFocus={canConfirm ? confirmBtnRef : undefined}>
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <AlertTriangle className="size-4 text-warning-fg shrink-0" />
            {tr("sheet.confirmApproveTitle", {
              code: approveConfirmTarget?.entity.code ?? "",
            })}
          </DialogTitle>
          <DialogDescription data-approve-changed={target ? undefined : "true"}>
            {target
              ? tr("sheet.confirmApproveDesc")
              : tr("sheet.confirmApproveChanged")}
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
              {tr("common.cancel")}
            </Button>
            <Button
              ref={confirmBtnRef}
              data-approve-confirm="true"
              variant="primary"
              size="sm"
              disabled={!canConfirm}
              onClick={() => {
                const freshTarget = resolveDeskApprovalTarget(
                  props.entities,
                  approveConfirmTarget,
                );
                if (!freshTarget || isEntityMergeInFlight(freshTarget, props)) {
                  return;
                }
                const confirmedTargets = approveConfirmTarget
                  ? resolveEntityMergeTargets(approveConfirmTarget.entity)
                  : [];
                const targets = resolveEntityMergeTargets(freshTarget);
                if (
                  targets.length === 0 ||
                  approvalTargetsKey(targets) !==
                    approvalTargetsKey(confirmedTargets)
                ) {
                  return;
                }
                setApproveConfirmTarget(null);
                onDecide(
                  targets,
                  "approved",
                  undefined,
                  freshTarget.kind === "merge"
                    ? { cleanupWorktree: isCleanupWorktree(freshTarget.code) }
                    : undefined,
                );
              }}
            >
              <Check className="size-3.5" />
              {approveConfirmTarget?.entity.kind === "merge"
                ? tr("sheet.confirmMerge")
                : tr("sheet.confirmApprove")}
            </Button>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}

function DeskCloseTaskDialog({ props, state }: DecisionDialogProps) {
  const tr = useT();
  const {
    closeTargetCode,
    setCloseTargetCode,
    closeReason,
    setCloseReason,
    closeEntity,
    handleCloseSubmit,
  } = state;
  return (
    <Dialog
      open={Boolean(closeTargetCode)}
      onOpenChange={(open) => {
        if (!open) setCloseTargetCode(null);
      }}
    >
      <DialogContent>
        <DialogHeader>
          <DialogTitle>
            {tr("sheet.closeTaskTitle", { code: closeEntity?.code ?? "" })}
          </DialogTitle>
          <DialogDescription>{tr("sheet.closeTaskDesc")}</DialogDescription>
        </DialogHeader>
        <form onSubmit={handleCloseSubmit} className="space-y-4 px-5 pb-5">
          <Textarea
            autoFocus
            value={closeReason}
            onChange={(e) => setCloseReason(e.target.value)}
            placeholder={tr("sheet.closeTaskPlaceholder")}
          />
          <div className="flex justify-end gap-2">
            <Button
              variant="ghost"
              size="sm"
              onClick={() => setCloseTargetCode(null)}
            >
              {tr("common.cancel")}
            </Button>
            <Button
              variant="destructive"
              size="sm"
              type="submit"
              disabled={props.isMutating}
            >
              {tr("sheet.closeTaskSubmit")}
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
