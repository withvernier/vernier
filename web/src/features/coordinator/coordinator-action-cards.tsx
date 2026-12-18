import {
  AlertTriangle,
  Check,
  ExternalLink,
  Lock,
  RefreshCw,
  Scale,
  ShieldAlert,
  X,
} from "lucide-react";
import * as React from "react";
import { Status } from "@/components/dice/status";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { cn } from "@/lib/cn";
import type {
  CoordinatorActionCardView,
  CoordinatorCardDecideRequest,
  DiceStatusVariant,
} from "./types";

const TASK_KEY_PATTERN = /\b([A-Z]{2,10}-\d+)\b/g;

export interface CoordinatorActionCardsProps {
  cards: CoordinatorActionCardView[];
  stateDigest?: string;
  expiredCardIds?: Record<number, string>;
  enabled: boolean;
  busyAction: string | null;
  compact?: boolean;
  onDecide: (
    id: number,
    req: CoordinatorCardDecideRequest,
  ) => Promise<unknown> | void;
  onRebuildExpired?: (
    card: CoordinatorActionCardView,
  ) => Promise<unknown> | void;
  onOpenTask?: (taskKey: string) => void;
}

const RISK_META: Record<string, { label: string; variant: DiceStatusVariant }> =
  {
    high: { label: "Высокий риск", variant: "danger" },
    medium: { label: "Средний риск", variant: "warning" },
    low: { label: "Низкий риск", variant: "success" },
  };

const CARD_STATUS_META: Record<
  string,
  { label: string; variant: DiceStatusVariant }
> = {
  pending: { label: "Ждёт решения", variant: "info" },
  accepted: { label: "Принято", variant: "success" },
  rejected: { label: "Отклонено", variant: "neutral" },
  expired: { label: "Устарело", variant: "warning" },
  executed: { label: "Выполнено", variant: "success" },
};

const CARD_KIND_LABELS: Record<string, string> = {
  dispatch_batch: "Запуск волны",
  plan_proposal: "Предложение плана",
  triage_intake: "Разбор входящего",
  unblock_conflict: "Разблокировка",
  recovery_action: "Восстановление",
  escalation_l3: "Эскалация L3",
  harness_improvement: "Улучшение harness",
  plan_draft: "Черновик плана",
  task_draft: "Новая задача",
  escalation: "Эскалация",
  intake_triage: "Разбор Intake",
};

function renderRationaleLine(
  text: string,
  onOpenTask?: (taskKey: string) => void,
): React.ReactNode {
  if (!onOpenTask) return text;
  const parts = text.split(TASK_KEY_PATTERN);
  if (parts.length <= 1) return text;
  return parts.map((segment, idx) =>
    idx % 2 === 1 ? (
      <button
        key={`${segment}-${idx}`}
        type="button"
        onClick={() => onOpenTask(segment)}
        className="mx-0.5 inline-flex items-center gap-0.5 font-mono text-[11px] font-medium text-foreground underline decoration-border-strong underline-offset-2 hover:decoration-foreground cursor-pointer"
      >
        {segment}
        <ExternalLink className="size-2.5" />
      </button>
    ) : (
      <React.Fragment key={idx}>{segment}</React.Fragment>
    ),
  );
}

interface ActionCardDecisionProps {
  card: CoordinatorActionCardView;
  isPending: boolean;
  isExpired: boolean;
  isBusy: boolean;
  enabled: boolean;
  expectedDigest?: string;
  busyAction: string | null;
  onDecide: (
    id: number,
    req: CoordinatorCardDecideRequest,
  ) => Promise<unknown> | void;
  onRebuildExpired?: (
    card: CoordinatorActionCardView,
  ) => Promise<unknown> | void;
}

interface ActionCardHeaderProps extends ActionCardDecisionProps {
  riskMeta: { label: string; variant: DiceStatusVariant };
  statusMeta: { label: string; variant: DiceStatusVariant };
  kindLabel: string;
  isHighRisk: boolean;
  isPrivate: boolean;
  onOpenTask?: (taskKey: string) => void;
}

function ActionCardDecisionButtons({
  card,
  isPending,
  isExpired,
  isBusy,
  enabled,
  expectedDigest,
  busyAction,
  onDecide,
  onRebuildExpired,
}: ActionCardDecisionProps) {
  return (
    <div className="flex flex-wrap items-center gap-1.5 shrink-0">
      {isExpired && onRebuildExpired ? (
        <Button
          variant="outline"
          size="xs"
          data-action-card-rebuild={card.id}
          disabled={!enabled || isBusy}
          onClick={() => void onRebuildExpired(card)}
        >
          <RefreshCw
            className={cn(
              "size-3",
              busyAction === "chief-wake" && "animate-spin",
            )}
          />
          Пересобрать
        </Button>
      ) : isPending ? (
        <>
          <Button
            variant="success"
            size="xs"
            data-action-card-accept={card.id}
            disabled={!enabled || isBusy}
            onClick={() =>
              void onDecide(card.id, {
                decision: "accept",
                expected_state_digest: expectedDigest,
              })
            }
          >
            <Check className="size-3" />
            Принять
          </Button>
          <Button
            variant="ghost"
            size="xs"
            data-action-card-reject={card.id}
            disabled={!enabled || isBusy}
            onClick={() =>
              void onDecide(card.id, {
                decision: "reject",
                expected_state_digest: expectedDigest,
              })
            }
          >
            <X className="size-3" />
            Отклонить
          </Button>
        </>
      ) : null}
    </div>
  );
}

function ActionCardHeader(props: ActionCardHeaderProps) {
  const {
    card,
    riskMeta,
    statusMeta,
    kindLabel,
    isHighRisk,
    isPending,
    isExpired,
    isPrivate,
    onOpenTask,
  } = props;
  return (
    <div className="flex flex-wrap items-start justify-between gap-2">
      <div className="min-w-0 space-y-1">
        <div className="flex flex-wrap items-center gap-2 text-[11px] text-muted-foreground">
          <span className="font-mono font-medium text-muted-foreground">
            {kindLabel}
          </span>
          {card.task_key &&
            (onOpenTask ? (
              <button
                type="button"
                data-action-card-source={card.task_key}
                onClick={() => onOpenTask(card.task_key!)}
                className="inline-flex items-center gap-0.5 font-mono text-[11px] font-semibold text-foreground hover:underline cursor-pointer"
              >
                {card.task_key}
                <ExternalLink className="size-2.5 text-muted-foreground" />
              </button>
            ) : (
              <span
                data-action-card-source={card.task_key}
                className="font-mono text-[11px] font-semibold text-foreground"
              >
                {card.task_key}
              </span>
            ))}
          {card.part_key && (
            <span className="font-mono text-[10.5px] text-muted-foreground">
              {card.part_key}
            </span>
          )}
          {isHighRisk && (
            <Badge variant="danger" className="h-4 px-1.5 py-0 text-[10px]">
              <ShieldAlert className="size-2.5" />
              {riskMeta.label}
            </Badge>
          )}
          {!isHighRisk &&
            (card.risk_level || "").toLowerCase() === "medium" && (
              <Badge variant="warning" className="h-4 px-1.5 py-0 text-[10px]">
                {riskMeta.label}
              </Badge>
            )}
          {isPrivate && (
            <Badge
              variant="warning"
              mono
              data-action-card-private={card.id}
              className="h-4 gap-1 px-1.5 py-0 text-[10px]"
            >
              <Lock className="size-2.5" />
              private
            </Badge>
          )}
          {(isExpired || !isPending) && (
            <Status variant={isExpired ? "warning" : statusMeta.variant}>
              {isExpired ? "Устарело (409)" : statusMeta.label}
            </Status>
          )}
        </div>
        <div className="text-[13px] font-medium text-foreground leading-snug">
          {card.title}
        </div>
      </div>

      <ActionCardDecisionButtons {...props} />
    </div>
  );
}

function ActionCardBody({
  card,
  rationale,
  foilText,
  isHighRisk,
  isPending,
  isExpired,
  expiredReason,
  onOpenTask,
}: {
  card: CoordinatorActionCardView;
  rationale: string[];
  foilText: string;
  isHighRisk: boolean;
  isPending: boolean;
  isExpired: boolean;
  expiredReason?: string;
  onOpenTask?: (taskKey: string) => void;
}) {
  return (
    <>
      {card.summary && (
        <p className="text-[12px] leading-relaxed text-foreground-secondary">
          {card.summary}
        </p>
      )}

      {rationale.length > 0 && (
        <div className="space-y-1 rounded-lg border border-border-subtle/80 bg-surface-subtle/40 px-2.5 py-2">
          <div className="text-[10.5px] font-medium uppercase tracking-wider text-muted-foreground">
            Обоснование и первоисточники
          </div>
          <ul className="space-y-1 text-[11.5px] text-foreground-secondary">
            {rationale.map((line, idx) => (
              <li key={idx} className="flex items-start gap-1.5 leading-snug">
                <span className="mt-1.5 size-1 shrink-0 rounded-full bg-muted-foreground/70" />
                <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">
                  {renderRationaleLine(line, onOpenTask)}
                </span>
              </li>
            ))}
          </ul>
        </div>
      )}

      {foilText ? (
        <div
          data-action-card-foil={card.id}
          className="rounded-lg border border-warning-border/80 bg-warning-bg/35 px-2.5 py-2 text-[11.5px] text-warning-fg space-y-1"
        >
          <div className="flex items-center gap-1.5 text-[10.5px] font-semibold uppercase tracking-wider">
            <Scale className="size-3 shrink-0" />
            <span>На что обратить внимание</span>
          </div>
          <p className="leading-snug text-foreground-secondary">{foilText}</p>
        </div>
      ) : isHighRisk && isPending ? (
        <div
          data-action-card-foil={card.id}
          className="flex items-center gap-1.5 rounded-lg border border-warning-border/70 bg-warning-bg/25 px-2.5 py-1.5 text-[11px] text-warning-fg"
        >
          <Scale className="size-3 shrink-0" />
          <span>
            Высокий риск — проверьте последствия и первоисточники перед
            подтверждением.
          </span>
        </div>
      ) : null}

      {isExpired && (
        <div
          role="alert"
          data-action-card-expired={card.id}
          className="flex items-start gap-1.5 rounded-lg border border-warning-border bg-warning-bg/55 px-2.5 py-1.5 text-[11px] text-warning-fg"
        >
          <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
          <span>
            {expiredReason ||
              "Состояние проекта изменилось с момента расчёта карточки. Нажмите «Пересобрать», чтобы Шеф пересчитал предложение."}
          </span>
        </div>
      )}

      {card.decision_note && !isPending && (
        <div className="text-[11px] text-muted-foreground">
          Итог решения: {card.decision_note}
        </div>
      )}
    </>
  );
}

interface ActionCardItemProps {
  card: CoordinatorActionCardView;
  stateDigest?: string;
  expiredReason?: string;
  enabled: boolean;
  busyAction: string | null;
  onDecide: (
    id: number,
    req: CoordinatorCardDecideRequest,
  ) => Promise<unknown> | void;
  onRebuildExpired?: (
    card: CoordinatorActionCardView,
  ) => Promise<unknown> | void;
  onOpenTask?: (taskKey: string) => void;
}

function ActionCardItem({
  card,
  stateDigest,
  expiredReason,
  enabled,
  busyAction,
  onDecide,
  onRebuildExpired,
  onOpenTask,
}: ActionCardItemProps) {
  const riskKey = (card.risk_level || "low").toLowerCase();
  const riskMeta = RISK_META[riskKey] ?? {
    label: card.risk_level || "Риск",
    variant: "neutral" as const,
  };
  const statusMeta = CARD_STATUS_META[(card.status || "").toLowerCase()] ?? {
    label: card.status,
    variant: "neutral" as const,
  };
  const kindLabel = CARD_KIND_LABELS[card.kind] ?? card.kind;
  const isHighRisk = riskKey === "high";
  const isMediumRisk = riskKey === "medium";
  const isPending = card.status === "pending";
  const isExpired = Boolean(expiredReason) || card.status === "expired";
  const isPrivate =
    (card.confidentiality || "").trim().toLowerCase() === "private" ||
    Boolean(
      (card as CoordinatorActionCardView & { private?: boolean }).private,
    );
  const foilText = (card.foil || "").trim();
  const rationale = Array.isArray(card.rationale) ? card.rationale : [];
  const expectedDigest = card.state_digest || stateDigest || undefined;

  return (
    <Card
      data-action-card={card.id}
      data-action-card-risk={riskKey}
      data-action-card-status={isExpired ? "expired" : card.status}
      className={cn(
        "p-3 text-[12px] space-y-2.5 transition-colors",
        isExpired
          ? "border-warning-border bg-warning-bg/25 opacity-90"
          : isHighRisk
            ? "border-danger-border/75 bg-danger-bg/15"
            : isMediumRisk
              ? "border-warning-border/65"
              : "border-border",
      )}
    >
      <ActionCardHeader
        card={card}
        riskMeta={riskMeta}
        statusMeta={statusMeta}
        kindLabel={kindLabel}
        isHighRisk={isHighRisk}
        isPending={isPending}
        isExpired={isExpired}
        isPrivate={isPrivate}
        isBusy={Boolean(busyAction)}
        enabled={enabled}
        expectedDigest={expectedDigest}
        busyAction={busyAction}
        onDecide={onDecide}
        onRebuildExpired={onRebuildExpired}
        onOpenTask={onOpenTask}
      />

      <ActionCardBody
        card={card}
        rationale={rationale}
        foilText={foilText}
        isHighRisk={isHighRisk}
        isPending={isPending}
        isExpired={isExpired}
        expiredReason={expiredReason}
        onOpenTask={onOpenTask}
      />
    </Card>
  );
}

export function CoordinatorActionCards({
  cards,
  stateDigest,
  expiredCardIds = {},
  enabled,
  busyAction,
  compact = false,
  onDecide,
  onRebuildExpired,
  onOpenTask,
}: CoordinatorActionCardsProps) {
  const [filter, setFilter] = React.useState<"pending" | "all">("pending");
  const pendingCards = React.useMemo(
    () =>
      cards.filter(
        (c) => c.status === "pending" || Boolean(expiredCardIds[c.id]),
      ),
    [cards, expiredCardIds],
  );
  const visible = compact
    ? cards
    : filter === "pending" && pendingCards.length > 0
      ? pendingCards
      : cards;

  return (
    <section data-coordinator-action-cards="true" className="space-y-2.5">
      {!compact && (
        <div className="flex flex-wrap items-center justify-between gap-2 px-0.5">
          <div className="flex items-center gap-2">
            <span className="text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">
              Карточки решений
            </span>
            <span className="font-mono text-[11px] text-muted-foreground">
              {pendingCards.length} активн.
            </span>
          </div>
          {cards.length > pendingCards.length && (
            <div className="flex items-center gap-1">
              <Button
                variant={filter === "pending" ? "secondary" : "ghost"}
                size="xs"
                onClick={() => setFilter("pending")}
              >
                Активные ({pendingCards.length})
              </Button>
              <Button
                variant={filter === "all" ? "secondary" : "ghost"}
                size="xs"
                onClick={() => setFilter("all")}
              >
                Все ({cards.length})
              </Button>
            </div>
          )}
        </div>
      )}

      {visible.length === 0 ? (
        <div className="rounded-xl border border-dashed border-border bg-surface/65 px-4 py-6 text-center text-[12px] text-muted-foreground">
          Новых карточек решений нет. Напишите инструкцию Шеф-Координатору,
          чтобы получить предложения.
        </div>
      ) : (
        <div className="space-y-2">
          {visible.map((card) => (
            <ActionCardItem
              key={card.id}
              card={card}
              stateDigest={stateDigest}
              expiredReason={expiredCardIds[card.id]}
              enabled={enabled}
              busyAction={busyAction}
              onDecide={onDecide}
              onRebuildExpired={onRebuildExpired}
              onOpenTask={onOpenTask}
            />
          ))}
        </div>
      )}
    </section>
  );
}
