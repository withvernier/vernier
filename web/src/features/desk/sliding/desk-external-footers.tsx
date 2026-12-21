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
import { postOobCheckDrift } from "@/api/generated/desk";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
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
  const tr = useT();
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
          {tr("footer.code")}
        </Button>
      )}
    </div>
  );
}

export function OobEntityFooter(ctx: TaskActionProps) {
  const tr = useT();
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
      const res = await postOobCheckDrift(String(oob.id));
      props.onRefresh();
      notifyOobDriftOutcome(res?.reflexion_ok);
    } catch (err) {
      toast.error(tr("footer.oobDriftError"), {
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
          {driftChecking ? tr("footer.checkingDrift") : tr("footer.checkDrift")}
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
              {tr("footer.createTask")}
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
              {tr("footer.dismissDiscrepancy")}
            </Button>
          </>
        )}
      </div>
      <ExternalFooterRight {...ctx} />
    </>
  );
}

export function ExternalEntityFooter(ctx: TaskActionProps) {
  const tr = useT();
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
              <Plus className="size-3" />{tr("footer.toTaskFixHere")}
            </Button>
            <Button
              variant="outline"
              size="xs"
              onClick={() => {
                state.setReplyTextFor(
                  sheetEntity.code,
                  tr("footer.disputeReplyTemplate", { ref: disc.codeRef ?? disc.summary }),
                );
                state.openComposerFor(sheetId);
              }}
            >
              {tr("footer.disputeWithCode")}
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
              <Layers className="size-3" />{tr("footer.toPlanOpenSpec")}
            </Button>
            <Button
              variant="outline"
              size="xs"
              onClick={() => state.openComposerFor(sheetId)}
            >
              <MessageSquare className="size-3" />
              {tr("sheet.reply")}
            </Button>
          </>
        )}
      </div>
      <ExternalFooterRight {...ctx} />
    </>
  );
}
