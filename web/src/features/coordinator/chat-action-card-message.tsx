import {
  AlertTriangle,
  Bot,
  Check,
  ChevronDown,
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
import { formatTime, type MessageKey, t, useT } from "@/lib/i18n";
import type {
  CoordinatorActionCardView,
  CoordinatorCardDecideRequest,
  DiceStatusVariant,
} from "./types";

const CHIP = "h-4 px-1.5 py-0 text-[10px]";
const LINK =
  "mx-0.5 inline-flex items-center gap-0.5 font-mono text-[11px] font-medium text-foreground underline decoration-border-strong underline-offset-2 hover:decoration-foreground cursor-pointer";
const SRC =
  "inline-flex shrink-0 items-center gap-0.5 font-mono text-[11px] font-semibold text-foreground";
const WARN =
  "rounded-xl border border-warning-border/75 bg-warning-bg/30 px-3 py-2 text-[11.5px] text-warning-fg";
const ST_KEYS: Record<string, [MessageKey, DiceStatusVariant]> = {
  accepted: ["coordinator.cardStatusAccepted", "success"],
  rejected: ["coordinator.cardStatusRejected", "neutral"],
  executed: ["coordinator.cardStatusExecuted", "success"],
};
const KIND_KEYS: Record<string, MessageKey> = {
  dispatch_batch: "coordinator.cardKind.dispatch_batch",
  plan_proposal: "coordinator.cardKind.plan_proposal",
  triage_intake: "coordinator.cardKind.triage_intake",
  unblock_conflict: "coordinator.cardKind.unblock_conflict",
  recovery_action: "coordinator.cardKind.recovery_action",
  escalation_l3: "coordinator.cardKind.escalation_l3",
  harness_improvement: "coordinator.cardKind.harness_improvement",
  plan_draft: "coordinator.cardKind.plan_draft",
  task_draft: "coordinator.cardKind.task_draft",
  escalation: "coordinator.cardKind.escalation",
  intake_triage: "coordinator.cardKind.intake_triage",
};

export interface ChatActionCardMessageProps {
  card: CoordinatorActionCardView;
  stateDigest?: string;
  expiredReason?: string;
  enabled: boolean;
  busyAction: string | null;
  initialExpanded?: boolean;
  onDecide: (id: number, req: CoordinatorCardDecideRequest) => unknown;
  onRebuildExpired?: (card: CoordinatorActionCardView) => unknown;
  onOpenTask?: (taskKey: string) => void;
}
type Props = ChatActionCardMessageProps;

function renderLinks(text: string, onOpen?: (k: string) => void) {
  const parts = onOpen ? text.split(/\b([A-Z]{2,10}-\d+)\b/g) : [];
  if (parts.length <= 1 || !onOpen) return text;
  return parts.map((s, i) =>
    i % 2 ? (
      <button
        key={`${s}-${i}`}
        type="button"
        onClick={() => onOpen(s)}
        className={LINK}
      >
        {s}
        <ExternalLink className="size-2.5" />
      </button>
    ) : (
      s
    ),
  );
}

function resolveCard(c: CoordinatorActionCardView, expiredReason?: string) {
  const risk = (c.risk_level || "low").toLowerCase();
  const isExp = Boolean(expiredReason) || c.status === "expired";
  const isPend = c.status === "pending" && !isExp;
  const stEntry = ST_KEYS[(c.status || "").toLowerCase()];
  const rawL = stEntry ? t(stEntry[0]) : c.status;
  const rawV: DiceStatusVariant = stEntry ? stEntry[1] : "neutral";
  const bg = isPend
    ? `${risk === "high" ? "border-danger-border/75 bg-danger-bg/15" : `${risk === "medium" ? "border-warning-border/65" : "border-border"} bg-surface/95`} px-4 py-3 space-y-2.5`
    : `${isExp ? "border-warning-border/75 bg-warning-bg/15" : "border-border-subtle bg-surface/80"} px-3.5 py-2.5`;
  const ts = Date.parse(c.created_at || c.updated_at || "");
  return {
    risk,
    isExp,
    isPend,
    isPriv:
      (c.confidentiality || "").trim().toLowerCase() === "private" ||
      Boolean((c as { private?: boolean }).private),
    time: Number.isFinite(ts) ? formatTime(ts) : "",
    stLabel: isExp ? t("coordinator.cardStatusExpired409") : rawL,
    stVar: (isExp ? "warning" : rawV) as DiceStatusVariant,
    tone: `rounded-2xl border coss-panel transition-colors ${bg}`,
    kind: KIND_KEYS[c.kind] ? t(KIND_KEYS[c.kind]) : c.kind,
  };
}
type Meta = ReturnType<typeof resolveCard>;

function CardBody({ p, m }: { p: Props; m: Meta }) {
  const { card, onOpenTask } = p;
  const rat = Array.isArray(card.rationale) ? card.rationale : [];
  const foil = (card.foil || "").trim();
  const box = m.isPend
    ? "space-y-2"
    : "mt-2.5 space-y-2 border-t border-border-subtle/70 pt-2.5";
  return (
    <div
      data-chat-card-details={m.isPend ? undefined : card.id}
      className={box}
    >
      {card.summary && (
        <p className="text-[12.5px] leading-relaxed text-foreground-secondary">
          {card.summary}
        </p>
      )}
      {rat.length > 0 && (
        <div className="space-y-1 rounded-xl border border-border-subtle/80 bg-surface-subtle/40 px-3 py-2 text-[11.5px] text-foreground-secondary">
          <div className="text-[10.5px] font-medium uppercase tracking-wider text-muted-foreground">
            {t("coordinator.cardRationale")}
          </div>
          {rat.map((line, i) => (
            <div key={i} className="leading-snug [overflow-wrap:anywhere]">
              · {renderLinks(line, onOpenTask)}
            </div>
          ))}
        </div>
      )}
      {(foil || (m.risk === "high" && m.isPend)) && (
        <div data-action-card-foil={card.id} className={`space-y-1 ${WARN}`}>
          <div className="flex items-center gap-1.5 text-[10.5px] font-semibold uppercase tracking-wider">
            <Scale className="size-3 shrink-0" />
            <span>{foil ? t("coordinator.cardWhatToCheck") : t("risk.high.label")}</span>
          </div>
          <p className="leading-snug text-foreground-secondary">
            {foil || t("coordinator.cardHighRiskHint")}
          </p>
        </div>
      )}
      {card.decision_note && !m.isPend && (
        <div className="text-[11px] text-muted-foreground">
          {t("coordinator.cardDecisionNote", { note: card.decision_note })}
        </div>
      )}
    </div>
  );
}

function CardHeader(a: {
  p: Props;
  m: Meta;
  exp: boolean;
  toggle: () => void;
}) {
  const { card, enabled, busyAction, onRebuildExpired, onOpenTask } = a.p;
  const { m, exp } = a;
  const spin = busyAction === "chief-wake" ? "size-3 animate-spin" : "size-3";
  const k = card.task_key;
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-muted-foreground">
      <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2 gap-y-1">
        {m.isPend ? (
          <span className="inline-flex items-center gap-1.5 font-medium text-foreground">
            <Bot className="size-3.5 text-foreground-secondary" />
            {t("coordinator.agentCoordinator")} · {m.kind}
          </span>
        ) : (
          <>
            <Status variant={m.stVar}>{m.stLabel}</Status>
            <span className="shrink-0 font-mono">{m.kind}</span>
          </>
        )}
        {k && (
          <button
            type="button"
            disabled={!onOpenTask}
            data-action-card-source={k}
            onClick={onOpenTask ? () => onOpenTask(k) : undefined}
            className={
              onOpenTask ? `${SRC} hover:underline cursor-pointer` : SRC
            }
          >
            {k}
            {onOpenTask && (
              <ExternalLink className="size-2.5 text-muted-foreground" />
            )}
          </button>
        )}
        {m.isPend && card.part_key && (
          <span className="font-mono text-[10.5px]">{card.part_key}</span>
        )}
        {m.isPend && (m.risk === "high" || m.risk === "medium") && (
          <Badge
            variant={m.risk === "high" ? "danger" : "warning"}
            className={CHIP}
          >
            {m.risk === "high" && <ShieldAlert className="size-2.5" />}
            {m.risk === "high" ? t("risk.high.label") : t("risk.medium.label")}
          </Badge>
        )}
        {!m.isPend && (
          <span
            className="min-w-0 flex-1 truncate text-[11.5px] font-medium text-foreground-secondary"
            title={card.title}
          >
            {card.title}
          </span>
        )}
        {m.isPriv && (
          <Badge
            variant="warning"
            mono
            data-action-card-private={card.id}
            className={`${CHIP} gap-1`}
          >
            <Lock className="size-2.5" />
            private
          </Badge>
        )}
      </div>
      <div className="flex shrink-0 items-center gap-1.5">
        {m.time && (
          <span className="shrink-0 font-mono text-[10.5px]">{m.time}</span>
        )}
        {!m.isPend && m.isExp && onRebuildExpired && (
          <Button
            variant="outline"
            size="xs"
            data-action-card-rebuild={card.id}
            disabled={!enabled || Boolean(busyAction)}
            onClick={() => void onRebuildExpired(card)}
          >
            <RefreshCw className={spin} />
            {t("coordinator.cardRebuild")}
          </Button>
        )}
        {!m.isPend && (
          <Button
            variant="ghost"
            size="xs"
            aria-expanded={exp}
            data-chat-card-toggle={card.id}
            onClick={a.toggle}
          >
            {exp ? t("common.collapse") : t("coordinator.cardDetails")}
            <ChevronDown className={exp ? "size-3 rotate-180" : "size-3"} />
          </Button>
        )}
      </div>
    </div>
  );
}

export function ChatActionCardMessage(p: Props) {
  const tr = useT();
  const [exp, setExp] = React.useState(Boolean(p.initialExpanded));
  const m = resolveCard(p.card, p.expiredReason);
  const dis = !p.enabled || Boolean(p.busyAction);
  const digest = p.card.state_digest || p.stateDigest || undefined;
  const act = [
    ["accept", "primary", Check, tr("coordinator.cardAccept")],
    ["reject", "outline", X, tr("coordinator.cardDismiss")],
  ] as const;
  return (
    <article
      data-action-card={p.card.id}
      data-action-card-risk={m.risk}
      data-action-card-status={m.isExp ? "expired" : p.card.status}
      data-chat-card-collapsed={m.isPend ? undefined : exp ? "false" : "true"}
      className={m.tone}
    >
      <CardHeader p={p} m={m} exp={exp} toggle={() => setExp((v) => !v)} />
      {m.isExp && (
        <div
          role="alert"
          data-action-card-expired={p.card.id}
          className={`mt-2 flex items-start gap-1.5 ${WARN}`}
        >
          <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
          <span className="[overflow-wrap:anywhere]">
            {p.expiredReason?.trim() || tr("coordinator.cardFallback409")}
          </span>
        </div>
      )}
      {m.isPend && (
        <h4 className="text-[13.5px] font-semibold leading-snug text-foreground">
          {p.card.title}
        </h4>
      )}
      {(m.isPend || exp) && <CardBody p={p} m={m} />}
      {m.isPend && (
        <div className="flex flex-wrap items-center gap-2 border-t border-border-subtle/70 pt-2.5">
          {act.map(([d, v, Icon, label]) => (
            <Button
              key={d}
              variant={v}
              size="xs"
              disabled={dis}
              className={
                d === "accept"
                  ? "border-primary bg-primary text-primary-foreground hover:border-primary-hover hover:bg-primary-hover dark:border-primary dark:bg-primary dark:text-primary-foreground dark:hover:border-primary-hover dark:hover:bg-primary-hover"
                  : undefined
              }
              {...{ [`data-action-card-${d}`]: p.card.id }}
              onClick={() =>
                void p.onDecide(p.card.id, {
                  decision: d,
                  expected_state_digest: digest,
                })
              }
            >
              <Icon className="size-3" />
              {label}
            </Button>
          ))}
        </div>
      )}
    </article>
  );
}

export function ChatActionCardList(
  p: Omit<Props, "card" | "expiredReason" | "initialExpanded"> & {
    cards: CoordinatorActionCardView[];
    expiredCardIds?: Record<number, string>;
    className?: string;
  },
) {
  const { cards, expiredCardIds = {}, className, ...rest } = p;
  return cards.length === 0 ? null : (
    <div className={className ? `space-y-2.5 ${className}` : "space-y-2.5"}>
      {cards.map((c) => (
        <ChatActionCardMessage
          key={c.id}
          card={c}
          expiredReason={expiredCardIds[c.id]}
          {...rest}
        />
      ))}
    </div>
  );
}
