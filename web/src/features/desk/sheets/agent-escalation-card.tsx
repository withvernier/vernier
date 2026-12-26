import { Bot, Check, Loader2, RotateCcw } from "lucide-react";
import * as React from "react";
import {
  shouldDisplayPartKey,
  stripGateCodesFromLabel,
} from "@/api/desk/card-status";
import { Button } from "@/components/ui/button";
import { MarkdownProse } from "@/components/ui/markdown";
import { cn } from "@/lib/cn";
import { getLocale, useT } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import type { DeskThreadLetter } from "@/lib/thread-tree";

function stripGateCodeText(raw: string): string {
  const withoutParens = raw.replace(/\s*\(\s*A[1-4]\s*\)\s*/gi, " ").trim();
  return stripGateCodesFromLabel(withoutParens);
}

function escalationBadgeLabel(isCritical: boolean, fallback: string): string {
  const locale = getLocale();
  if (isCritical) {
    if (locale === "ru") return "Требует подтверждения";
    if (locale === "en") return "Needs confirmation";
    return stripGateCodeText(fallback);
  }
  if (locale === "ru") return "Вопрос агента";
  if (locale === "en") return "Agent question";
  return stripGateCodeText(fallback);
}

function hasMeaningfulCriticalValue(value?: string | null): boolean {
  const trimmed = (value ?? "").trim();
  return Boolean(
    trimmed && trimmed !== "—" && trimmed !== "-" && trimmed !== "–",
  );
}

/** True when the entity currently requires an operator A3 critical decision or A1 question answer. */
export function hasActiveAgentEscalation(entity: StreamEntity): boolean {
  if (!entity.isPending || entity.closedStatus) return false;
  return Boolean(
    entity.liveRef?.critical || entity.liveRef?.options?.length,
  );
}

/** Resolves the agent letter that triggered the active A3/A1 escalation, if present in the thread. */
export function resolveEscalationLetter(
  entity: StreamEntity,
): DeskThreadLetter | undefined {
  if (!hasActiveAgentEscalation(entity)) return undefined;
  const letterId = entity.liveRef?.letterId;
  if (typeof letterId === "number") {
    const exact = entity.letters.find((l) => l.id === letterId && !l.obsolete);
    if (exact) return exact;
  }
  const activeLetters = [...entity.letters].reverse().filter((l) => !l.obsolete && !l.private);
  if (entity.liveRef?.options?.length) {
    const q = activeLetters.find((l) => Boolean(l.options?.length) && !l.answer);
    if (q) return q;
  }
  return activeLetters[0];
}

function resolveEscalationAgentBody(
  entity: StreamEntity,
  letter: DeskThreadLetter | undefined,
): string {
  const letterBody = letter?.body?.trim();
  if (letterBody) return letterBody;
  const md = entity.markdownBody?.trim();
  if (md) return md;
  return "";
}

function EscalationOptionsBlock({
  entity,
  isMutating,
  onAnswerQuestion,
}: {
  entity: StreamEntity;
  isMutating?: boolean;
  onAnswerQuestion: (
    item: NonNullable<StreamEntity["inboxItem"]>,
    option: string,
  ) => unknown;
}) {
  const t = useT();
  const [pendingOption, setPendingOption] = React.useState<string | null>(null);
  const submittingRef = React.useRef(false);
  const letterId = entity.liveRef?.letterId;
  const answered = Boolean(entity.liveRef?.answer);

  React.useEffect(() => {
    submittingRef.current = false;
    setPendingOption(null);
  }, [letterId, answered]);

  const handleSelectOption = (opt: string) => {
    if (submittingRef.current || isMutating || answered || !entity.inboxItem) {
      return;
    }
    submittingRef.current = true;
    setPendingOption(opt);
    const result: unknown = onAnswerQuestion(entity.inboxItem, opt);
    if (result && typeof (result as PromiseLike<unknown>).then === "function") {
      void Promise.resolve(result).finally(() => {
        submittingRef.current = false;
        setPendingOption(null);
      });
    } else {
      submittingRef.current = false;
      setPendingOption(null);
    }
  };

  if (!entity.liveRef?.options?.length || !entity.inboxItem) return null;
  const isDisabled = isMutating || pendingOption !== null || answered;
  const impacts = entity.liveRef.optionImpacts;

  return (
    <div data-slot="question-options" className="space-y-2">
      <span
        title={t("sheet.chooseOptionL1")}
        className="text-[11px] font-semibold uppercase tracking-wider text-l1-fg"
      >
        {stripGateCodeText(t("sheet.chooseOptionL1"))}
      </span>
      <div className="grid gap-1.5">
        {entity.liveRef.options.map((opt, idx) => {
          const chosen = entity.liveRef?.answer === opt;
          const isSelectedPending = pendingOption === opt;
          const impact = impacts?.find((i) => i.option === opt);
          return (
            <button
              key={opt}
              type="button"
              disabled={isDisabled}
              aria-busy={isSelectedPending || undefined}
              onClick={() => handleSelectOption(opt)}
              className={cn(
                "flex items-center justify-between gap-3 rounded-xl border px-3 py-2 text-left text-[13px] transition-all",
                isDisabled ? "cursor-not-allowed opacity-60" : "cursor-pointer",
                chosen
                  ? "border-success-border bg-success-bg text-success-fg font-medium opacity-100"
                  : isSelectedPending
                    ? "border-l1-border bg-l1-bg/50 text-foreground font-medium opacity-100"
                    : "border-border bg-surface-subtle/40 text-foreground enabled:hover:border-l1-border enabled:hover:bg-l1-bg/50",
              )}
            >
              <span className="flex items-center gap-2.5 min-w-0">
                <span className="inline-flex size-5 shrink-0 items-center justify-center rounded-md border border-border bg-surface font-mono text-[11px] text-muted-foreground">
                  {String.fromCharCode(65 + idx)}
                </span>
                <span className="leading-snug">{opt}</span>
              </span>
              <span className="flex shrink-0 items-center gap-1.5">
                {impact && impact.count > 0 && !chosen && (
                  <span className="rounded border border-border-subtle bg-surface px-1.5 py-0 font-mono text-[10px] text-muted-foreground">
                    +{impact.count}
                  </span>
                )}
                {isSelectedPending ? (
                  <Loader2 className="size-4 shrink-0 animate-spin text-l1-fg" />
                ) : chosen ? (
                  <Check className="size-4 shrink-0" />
                ) : null}
              </span>
            </button>
          );
        })}
      </div>
    </div>
  );
}

function EscalationCriticalBlock({
  entity,
  isMutating,
  onDecideCritical,
  onOpenReturnDialog,
}: {
  entity: StreamEntity;
  isMutating?: boolean;
  onDecideCritical?: (
    item: NonNullable<StreamEntity["inboxItem"]>,
    verdict: "approve" | "return",
  ) => unknown;
  onOpenReturnDialog?: () => void;
}) {
  const t = useT();
  const critical = entity.liveRef?.critical;
  if (!critical || !entity.inboxItem) return null;
  const hasBefore = hasMeaningfulCriticalValue(critical.before);
  const hasChange = hasMeaningfulCriticalValue(critical.change);
  const criticalReason =
    "reason" in critical && typeof critical.reason === "string"
      ? critical.reason.trim()
      : "";
  const showPart = Boolean(
    critical.part &&
      shouldDisplayPartKey({ parts: entity.parts ?? [] }, critical.part),
  );
  const criticalBaseTitle = stripGateCodeText(t("sheet.criticalL3Title"));
  const criticalHeading = showPart
    ? `${criticalBaseTitle} · ${critical.part}`
    : criticalBaseTitle;
  const criticalTooltip = critical.part
    ? t("sheet.criticalL3PartTitle", { part: critical.part })
    : t("sheet.criticalL3Title");
  const allowLabel = stripGateCodeText(t("footer.allowL3"));
  const hasInlineActions = Boolean(onDecideCritical || onOpenReturnDialog);

  return (
    <div data-slot="critical-gate" className="space-y-3">
      <div
        title={criticalTooltip}
        className="text-[11px] font-semibold uppercase tracking-wider text-danger-fg"
      >
        {criticalHeading}
      </div>
      {(hasBefore || hasChange) && (
        <div
          className={cn(
            "grid gap-3",
            hasBefore && hasChange && "@[480px]:grid-cols-2",
          )}
        >
          {hasBefore && (
            <div className="border-l-2 border-border-strong/75 pl-3 py-0.5 text-[12.5px]">
              <div className="mb-0.5 text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">
                {t("sheet.criticalBefore")}
              </div>
              <div className="leading-snug text-foreground-secondary">
                {critical.before}
              </div>
            </div>
          )}
          {hasChange && (
            <div className="border-l-2 border-warning-fg pl-3 py-0.5 text-[12.5px]">
              <div className="mb-0.5 text-[10px] font-semibold uppercase tracking-wider text-warning-fg">
                {t("sheet.criticalChange")}
              </div>
              <div className="leading-snug text-foreground">
                {critical.change}
              </div>
            </div>
          )}
        </div>
      )}
      {criticalReason && (
        <div className="border-l-2 border-danger-fg/75 pl-3 py-0.5 text-[12.5px]">
          <MarkdownProse content={criticalReason} />
        </div>
      )}
      {!critical.verdict && hasInlineActions && (
        <div className="flex flex-wrap items-center gap-2 pt-0.5">
          {onDecideCritical && (
            <Button
              variant="primary"
              size="xs"
              disabled={isMutating}
              title={t("footer.allowL3")}
              onClick={() => onDecideCritical(entity.inboxItem!, "approve")}
            >
              <Check className="size-3.5" />
              {allowLabel}
            </Button>
          )}
          {onOpenReturnDialog && (
            <Button
              variant="destructive-outline"
              size="xs"
              disabled={isMutating}
              onClick={() => onOpenReturnDialog()}
            >
              <RotateCcw className="size-3.5" />
              {t("footer.forbid")}
            </Button>
          )}
        </div>
      )}
    </div>
  );
}

export interface AgentEscalationCardProps {
  entity: StreamEntity;
  isMutating?: boolean;
  onAnswerQuestion: (
    item: NonNullable<StreamEntity["inboxItem"]>,
    option: string,
  ) => unknown;
  onDecideCritical?: (
    item: NonNullable<StreamEntity["inboxItem"]>,
    verdict: "approve" | "return",
  ) => unknown;
  onOpenReturnDialog?: () => void;
}

/**
 * Cohesive Agent Escalation card (A3 Critical / A1 Question):
 * keeps the agent's explanation text directly paired with the escalation decision controls,
 * eliminating vertical separation by WorkResultSummaryCard, CaliperBar, or Subtasks.
 */
export function AgentEscalationCard({
  entity,
  isMutating,
  onAnswerQuestion,
  onDecideCritical,
  onOpenReturnDialog,
}: AgentEscalationCardProps) {
  const t = useT();
  if (!hasActiveAgentEscalation(entity)) return null;

  const isCritical = Boolean(entity.liveRef?.critical);
  const letter = resolveEscalationLetter(entity);
  const agentBody = resolveEscalationAgentBody(entity, letter);
  const sender = letter?.sender || entity.author;
  const timeLabel = letter?.timeLabel || entity.time;
  const rawPartKey = entity.liveRef?.critical?.part || entity.part;
  const partKey =
    rawPartKey &&
    shouldDisplayPartKey({ parts: entity.parts ?? [] }, rawPartKey)
      ? rawPartKey
      : undefined;
  const badgeTitle = isCritical
    ? t("sheet.levelBadge.L3")
    : t("sheet.levelBadge.L1");
  const badgeLabel = escalationBadgeLabel(isCritical, badgeTitle);

  return (
    <article
      data-agent-escalation-card={entity.code}
      data-escalation-kind={isCritical ? "critical" : "question"}
      className={cn(
        "overflow-hidden rounded-2xl border bg-surface coss-panel",
        isCritical ? "border-l3-border/80" : "border-l1-border/80",
      )}
    >
      <div
        className={cn(
          "flex flex-wrap items-center justify-between gap-2 border-b px-4 py-2 text-[11.5px]",
          isCritical
            ? "border-l3-border/40 bg-l3-bg/25"
            : "border-l1-border/40 bg-l1-bg/25",
        )}
      >
        <div className="flex min-w-0 items-center gap-1.5">
          <Bot
            className={cn(
              "size-3.5 shrink-0",
              isCritical ? "text-l3-fg" : "text-l1-fg",
            )}
          />
          <span className="truncate font-semibold text-foreground">
            {sender}
          </span>
          {(partKey || timeLabel) && (
            <span className="shrink-0 font-mono text-[10.5px] text-muted-foreground">
              {[partKey, timeLabel].filter(Boolean).join(" · ")}
            </span>
          )}
        </div>
        <span
          data-escalation-badge="true"
          title={badgeTitle}
          className={cn(
            "inline-flex h-5 shrink-0 items-center gap-1.5 rounded-md border px-1.5 text-[11px] font-medium leading-none",
            isCritical
              ? "border-l3-border bg-l3-bg text-l3-fg"
              : "border-l1-border bg-l1-bg text-l1-fg",
          )}
        >
          <span
            className={cn(
              "size-1.5 rounded-full",
              isCritical ? "bg-l3-bar" : "bg-l1-bar",
            )}
          />
          {badgeLabel}
        </span>
      </div>

      <div className="p-4 space-y-3">
        {agentBody && (
          <div data-escalation-agent-text="true">
            <MarkdownProse
              content={agentBody}
              className="text-[13px] leading-[1.58] text-foreground"
            />
          </div>
        )}

        <div className={cn(agentBody && "border-t border-border-subtle/75 pt-3 space-y-3")}>
          <EscalationOptionsBlock
            entity={entity}
            isMutating={isMutating}
            onAnswerQuestion={onAnswerQuestion}
          />
          <EscalationCriticalBlock
            entity={entity}
            isMutating={isMutating}
            onDecideCritical={onDecideCritical}
            onOpenReturnDialog={onOpenReturnDialog}
          />
        </div>
      </div>
    </article>
  );
}
