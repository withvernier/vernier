import {
  Check,
  FileCode2,
  Layers,
  MessageSquare,
  MessageSquareQuote,
  Plus,
  RefreshCw,
} from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import { deskFetch } from "@/api/mutator";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/cn";
import { t } from "@/lib/i18n";
import {
  notifyOobDriftOutcome,
  primaryBtnProps,
  type TaskActionProps,
} from "./desk-task-footer-logic";

export function RemarksToggleButton({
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
          {t("footer.code")}
        </Button>
      )}
    </div>
  );
}

export function OobEntityFooter(ctx: TaskActionProps) {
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
      toast.error(t("footer.oobDriftError"), {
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
          {driftChecking ? t("footer.checkingDrift") : t("footer.checkDrift")}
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
              {t("footer.createTask")}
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
              {t("footer.dismissDiscrepancy")}
            </Button>
          </>
        )}
      </div>
      <ExternalFooterRight {...ctx} />
    </>
  );
}

export function ExternalEntityFooter(ctx: TaskActionProps) {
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
              <Plus className="size-3" />{t("footer.toTaskFixHere")}
            </Button>
            <Button
              variant="outline"
              size="xs"
              onClick={() => {
                state.setReplyTextFor(
                  sheetEntity.code,
                  t("footer.disputeReplyTemplate", { ref: disc.codeRef ?? disc.summary }),
                );
                state.openComposerFor(sheetId);
              }}
            >
              {t("footer.disputeWithCode")}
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
              <Layers className="size-3" />{t("footer.toPlanOpenSpec")}
            </Button>
            <Button
              variant="outline"
              size="xs"
              onClick={() => state.openComposerFor(sheetId)}
            >
              <MessageSquare className="size-3" />
              {t("sheet.reply")}
            </Button>
          </>
        )}
      </div>
      <ExternalFooterRight {...ctx} />
    </>
  );
}
