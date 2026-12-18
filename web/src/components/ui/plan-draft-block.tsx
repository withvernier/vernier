import { AlertTriangle, CheckCircle2, Info } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { cn } from "@/lib/cn";
import type { ProposalPlanPayloadResult } from "@/lib/proposal-plan-draft";
import { PlanRowItems } from "./plan-row-items";

export type PlanDraftBlockRole =
  "server-selected" | "server-ignored" | "non-server-fence";

type PlanDraftBlockProps = {
  parsed: ProposalPlanPayloadResult;
  rawCode: string;
  role: PlanDraftBlockRole;
  blockNumber?: number;
  totalServerBlocks: number;
  allowOneClickPlanDraft: boolean;
};

export function PlanDraftBlock({
  parsed,
  rawCode,
  role,
  blockNumber,
  totalServerBlocks,
  allowOneClickPlanDraft,
}: PlanDraftBlockProps) {
  const isServerSelected = role === "server-selected";
  const isServerIgnored = role === "server-ignored";
  const willAutoApprove = isServerSelected && allowOneClickPlanDraft;
  const hasMultipleServerBlocks = totalServerBlocks > 1;

  if (!parsed.ok) {
    return (
      <PlanDraftError
        error={parsed.error}
        rawCode={rawCode}
        role={role}
        blockNumber={blockNumber}
        totalServerBlocks={totalServerBlocks}
        willAutoApprove={willAutoApprove}
      />
    );
  }

  const title = isServerIgnored
    ? "Дополнительный блок vrn-plan"
    : willAutoApprove
      ? "Черновик плана (утвердится в 1 клик)"
      : "Черновик плана";

  return (
    <div
      data-slot="vrn-plan-draft"
      data-plan-block-role={role}
      className={cn(
        "my-2 min-w-0 space-y-2.5 rounded-xl border p-3",
        isServerIgnored
          ? "border-border-subtle bg-surface-subtle/25 opacity-85"
          : "border-l2-border/70 bg-surface-subtle/40",
      )}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2 min-w-0">
          <span
            className={cn(
              "inline-flex items-center gap-1.5 text-[10.5px] font-semibold uppercase tracking-[0.06em]",
              isServerIgnored ? "text-muted-foreground" : "text-l2-fg",
            )}
          >
            {willAutoApprove && <CheckCircle2 className="size-3.5 shrink-0" />}
            {isServerIgnored && <Info className="size-3.5 shrink-0" />}
            <span>{title}</span>
          </span>
          {hasMultipleServerBlocks && blockNumber != null && (
            <Badge
              variant={isServerSelected ? "info" : "outline"}
              className="h-auto max-w-full whitespace-normal px-1.5 py-0.5 text-left text-[10.5px] leading-4 [overflow-wrap:anywhere]"
            >
              {isServerSelected
                ? `Примет сервер · блок ${blockNumber} из ${totalServerBlocks}`
                : `Игнорируется сервером · блок ${blockNumber} из ${totalServerBlocks}`}
            </Badge>
          )}
          {role === "non-server-fence" && allowOneClickPlanDraft && (
            <Badge
              variant="outline"
              className="h-auto max-w-full whitespace-normal px-1.5 py-0.5 text-left text-[10.5px] leading-4 [overflow-wrap:anywhere]"
            >
              Не утверждается сервером (ожидается ```vrn-plan)
            </Badge>
          )}
        </div>
        <span className="font-mono text-[11px] text-muted-foreground shrink-0">
          {parsed.rows.length} ч.
        </span>
      </div>

      <PlanRowItems rows={parsed.rows} muted={isServerIgnored} />
    </div>
  );
}

function PlanDraftError({
  error,
  rawCode,
  role,
  blockNumber,
  totalServerBlocks,
  willAutoApprove,
}: Omit<PlanDraftBlockProps, "parsed" | "allowOneClickPlanDraft"> & {
  error: string;
  willAutoApprove: boolean;
}) {
  const isServerSelected = role === "server-selected";
  const isServerIgnored = role === "server-ignored";
  const hasMultipleServerBlocks = totalServerBlocks > 1;
  return (
    <div
      data-slot="vrn-plan-draft-error"
      data-plan-block-role={role}
      className={cn(
        "my-2 min-w-0 space-y-2.5 rounded-xl border p-3",
        isServerSelected
          ? "border-danger-border/80 bg-danger-bg/25"
          : "border-border-subtle bg-surface-subtle/40",
      )}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span
          className={cn(
            "inline-flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-[0.05em]",
            isServerSelected ? "text-danger-fg" : "text-muted-foreground",
          )}
        >
          <AlertTriangle className="size-3.5 shrink-0" />
          <span>
            {isServerIgnored
              ? "Дополнительный блок vrn-plan (ошибка JSON)"
              : "Ошибка черновика плана"}
          </span>
        </span>
        {hasMultipleServerBlocks && blockNumber != null && (
          <Badge
            variant={isServerSelected ? "danger" : "outline"}
            className="h-auto max-w-full whitespace-normal px-1.5 py-0.5 text-left text-[10.5px] leading-4 [overflow-wrap:anywhere]"
          >
            {isServerSelected
              ? `Блок ${blockNumber} из ${totalServerBlocks} · проверяется сервером`
              : `Блок ${blockNumber} из ${totalServerBlocks} · игнорируется сервером`}
          </Badge>
        )}
      </div>

      <p
        className={cn(
          "text-[12.5px] leading-snug",
          isServerSelected ? "text-danger-fg" : "text-muted-foreground",
        )}
      >
        {error}
        {willAutoApprove
          ? " — сервер отклонит принятие письма, пока блок не будет исправлен."
          : ""}
      </p>

      <pre className="m-0 overflow-x-auto rounded-lg border border-border-subtle bg-surface p-3 text-[12px] leading-relaxed text-foreground">
        <code>{rawCode}</code>
      </pre>
    </div>
  );
}
