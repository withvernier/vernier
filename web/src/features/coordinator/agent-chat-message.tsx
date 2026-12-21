import {
  Bot,
  ChevronDown,
  ChevronRight,
  FileCode2,
  User,
} from "lucide-react";
import * as React from "react";
import { Badge } from "@/components/ui/badge";
import { MarkdownProse } from "@/components/ui/markdown";
import { formatTime, t, useT } from "@/lib/i18n";
import type {
  CoordinatorAutonomyOverrideRequest,
  CoordinatorAutonomyStatus,
} from "./autonomy-api";
import { ChatActionCardList } from "./chat-action-card-message";
import type {
  ChiefChatEntry,
  CoordinatorActionCardView,
  CoordinatorCardDecideRequest,
} from "./types";
import { fetchTurnRawOutput } from "./use-chief-chat-history";

export type ChatTimelineItem =
  | {
      kind: "entry";
      key: string;
      entry: ChiefChatEntry;
      turnCards: CoordinatorActionCardView[];
    }
  | { kind: "card"; key: string; card: CoordinatorActionCardView };

const parseTs = (iso?: string) => (iso ? Date.parse(iso) : Number.NaN);
const EMPTY_CARDS: CoordinatorActionCardView[] = [];

export function buildChatTimeline(
  chatEntries: ChiefChatEntry[],
  cards: CoordinatorActionCardView[],
): ChatTimelineItem[] {
  const visible = new Set(
    chatEntries.flatMap((e) =>
      e.role === "chief" && e.turn?.id ? [e.turn.id] : [],
    ),
  );
  const byTurn = new Map<number, CoordinatorActionCardView[]>();
  const orphans: CoordinatorActionCardView[] = [];
  for (const c of cards) {
    if (c.turn_id && visible.has(c.turn_id)) {
      const list = byTurn.get(c.turn_id);
      if (list) list.push(c);
      else byTurn.set(c.turn_id, [c]);
    } else orphans.push(c);
  }
  return [
    ...chatEntries.map((entry, order) => ({
      item: {
        kind: "entry" as const,
        key: `entry:${entry.id}`,
        entry,
        turnCards:
          entry.role === "chief" && entry.turn?.id
            ? (byTurn.get(entry.turn.id) ?? EMPTY_CARDS)
            : EMPTY_CARDS,
      },
      ms: parseTs(entry.timestamp),
      order,
    })),
    ...orphans.map((card, i) => ({
      item: { kind: "card" as const, key: `card:${card.id}`, card },
      ms: parseTs(card.created_at || card.updated_at),
      order: chatEntries.length + i,
    })),
  ]
    .sort((a, b) =>
      Number.isFinite(a.ms) && Number.isFinite(b.ms) && a.ms !== b.ms
        ? a.ms - b.ms
        : a.order - b.order,
    )
    .map((r) => r.item);
}

function formatChatTime(iso?: string): string {
  const ms = parseTs(iso);
  return Number.isFinite(ms) ? formatTime(ms) : "";
}

function TurnRawOutputDrawer({ sha256 }: { sha256: string }) {
  const [open, setOpen] = React.useState(false);
  const [st, setSt] = React.useState<{
    loading: boolean;
    content: string | null;
    error: string | null;
  }>({ loading: false, content: null, error: null });
  const Chevron = open ? ChevronDown : ChevronRight;
  const toggle = async () => {
    const next = !open;
    setOpen(next);
    if (!next || st.content !== null || st.loading) return;
    setSt({ loading: true, content: null, error: null });
    try {
      setSt({
        loading: false,
        content: await fetchTurnRawOutput(sha256),
        error: null,
      });
    } catch (err) {
      const msg =
        err instanceof Error ? err.message : t("coordinator.chatRawOutputError");
      setSt({ loading: false, content: null, error: msg });
    }
  };
  return (
    <div className="pt-1">
      <button
        type="button"
        data-agent-chat-raw-toggle={sha256}
        onClick={() => void toggle()}
        className="inline-flex items-center gap-1 font-mono text-[10.5px] text-muted-foreground hover:text-foreground cursor-pointer"
      >
        <Chevron className="size-3" />
        <FileCode2 className="size-3" />
        <span>{t("coordinator.chatRawOutput", { sha: sha256.slice(0, 8) })}</span>
      </button>
      {open && (
        <div
          data-agent-chat-raw-content={sha256}
          className="mt-1.5 rounded-xl border border-border-subtle bg-surface-subtle/50 p-3"
        >
          {st.loading ? (
            <div className="text-[11.5px] text-muted-foreground">
              {t("coordinator.chatRawOutputLoading")}
            </div>
          ) : st.error ? (
            <div className="text-[11.5px] text-danger-fg">{st.error}</div>
          ) : (
            <pre className="max-h-64 overflow-auto whitespace-pre-wrap break-words font-mono text-[11px] leading-relaxed text-foreground-secondary">
              {st.content || t("coordinator.chatRawOutputEmpty")}
            </pre>
          )}
        </div>
      )}
    </div>
  );
}

export interface AgentChatMessageItemProps {
  entry: ChiefChatEntry;
  turnCards: CoordinatorActionCardView[];
  partialStreamedText?: string;
  cardsStateDigest?: string;
  expiredCardIds?: Record<number, string>;
  isLatestTurn?: boolean;
  enabled: boolean;
  busyAction: string | null;
  autonomy?: CoordinatorAutonomyStatus | null;
  onDecideCard: (
    id: number,
    req: CoordinatorCardDecideRequest,
  ) => Promise<unknown> | void;
  onOverrideGateDecision?: (
    req: CoordinatorAutonomyOverrideRequest,
  ) => Promise<unknown> | void;
  onVetoMerge?: (id: number, reason?: string) => Promise<unknown> | void;
  onUndoMerge?: (id: number, reason?: string) => Promise<unknown> | void;
  onRebuildExpiredCard?: (
    card: CoordinatorActionCardView,
  ) => Promise<unknown> | void;
  onOpenTask?: (taskKey: string) => void;
}

function ChiefTurnMessageCard({
  entry,
  partialStreamedText,
  timeStr,
}: {
  entry: ChiefChatEntry;
  partialStreamedText?: string;
  timeStr: string;
}) {
  const tr = useT();
  const rawSha = entry.turn?.raw_output_blob_sha256;
  const turnStatus = entry.turn?.status;
  const isCancelled = turnStatus === "cancelled";
  const isFailed = turnStatus === "failed" || turnStatus === "timed_out";
  const bodyText = isCancelled
    ? entry.turn?.turn_summary?.trim() ||
      partialStreamedText?.trim() ||
      (entry.text && entry.text !== entry.turn?.error_message
        ? entry.text.trim()
        : "")
    : entry.text;

  return (
    <div className="rounded-xl border border-border-subtle bg-surface/92 px-4 py-3.5 coss-panel space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-muted-foreground">
        <span className="inline-flex items-center gap-1.5 font-medium text-foreground">
          <Bot className="size-3.5 text-foreground-secondary" />
          {tr("coordinator.agentCoordinator")}
        </span>
        <div className="flex items-center gap-2 font-mono text-[10.5px]">
          {entry.turn?.id ? (
            <span>{tr("coordinator.turnNum", { id: entry.turn.id })}</span>
          ) : null}
          {isCancelled && (
            <Badge
              variant="neutral"
              mono
              data-agent-chat-cancelled-badge="true"
              className="h-4 px-1.5 py-0 text-[9.5px]"
            >
              {tr("coordinator.chatCancelledBadge")}
            </Badge>
          )}
          {isFailed && (
            <Badge variant="danger" mono className="h-4 px-1.5 py-0 text-[9.5px]">
              {tr("coordinator.chatErrorBadge")}
            </Badge>
          )}
          {timeStr && <span>{timeStr}</span>}
        </div>
      </div>
      {isCancelled && !bodyText ? (
        <p
          data-agent-chat-cancelled-note="true"
          className="text-[12.5px] leading-relaxed text-muted-foreground"
        >
          {tr("coordinator.chatCancelledEmpty")}
        </p>
      ) : (
        <MarkdownProse content={bodyText} className="text-[13.5px] leading-[1.65]" />
      )}
      {!isCancelled &&
        entry.turn?.error_message &&
        entry.turn.error_message !== bodyText && (
          <div className="rounded-lg border border-danger-border/70 bg-danger-bg/50 px-3 py-2 text-[12px] text-danger-fg">
            {entry.turn.error_message}
          </div>
        )}
      {entry.deferredCount ? (
        <div className="text-[11px] text-muted-foreground">
          {tr("coordinator.deferredBudget", { count: entry.deferredCount })}
        </div>
      ) : null}
      {rawSha && <TurnRawOutputDrawer sha256={rawSha} />}
    </div>
  );
}

const CONTENT_VISIBILITY_CLS =
  "[content-visibility:auto] [contain-intrinsic-size:auto_120px]";

function AgentChatMessageItemInner(p: AgentChatMessageItemProps) {
  const tr = useT();
  const { entry, turnCards, cardsStateDigest, expiredCardIds } = p;
  const timeStr = formatChatTime(entry.timestamp);

  if (entry.role === "system") {
    return (
      <div
        data-agent-chat-entry="system"
        className={`flex justify-center py-1 ${CONTENT_VISIBILITY_CLS}`}
      >
        <span className="rounded-full border border-border-subtle bg-surface/80 px-3 py-0.5 text-[11px] text-muted-foreground">
          {entry.text}
          {timeStr ? ` · ${timeStr}` : ""}
        </span>
      </div>
    );
  }

  if (entry.role === "operator") {
    return (
      <div
        data-agent-chat-entry="operator"
        className={`flex justify-end ${CONTENT_VISIBILITY_CLS}`}
      >
        <div className="max-w-[85%] sm:max-w-[78%] rounded-xl border border-border bg-surface px-4 py-2.5 coss-panel space-y-1">
          <div className="flex items-center justify-between gap-3 text-[10.5px] text-muted-foreground">
            <span className="inline-flex items-center gap-1 font-medium text-foreground-secondary">
              <User className="size-3" />
              {tr("coordinator.roleYou")}
            </span>
            {timeStr && <span className="font-mono">{timeStr}</span>}
          </div>
          <p className="whitespace-pre-wrap text-[13.5px] leading-[1.6] text-foreground [overflow-wrap:anywhere]">
            {entry.text}
          </p>
        </div>
      </div>
    );
  }

  return (
    <article
      data-agent-chat-entry="chief"
      data-agent-chat-turn={entry.turn?.id}
      data-agent-chat-turn-status={entry.turn?.status}
      className={`space-y-2.5 ${CONTENT_VISIBILITY_CLS}`}
    >
      <ChiefTurnMessageCard
        entry={entry}
        partialStreamedText={p.partialStreamedText}
        timeStr={timeStr}
      />
      {turnCards.length > 0 && (
        <div data-agent-chat-inline-cards={entry.turn?.id}>
          <ChatActionCardList
            cards={turnCards}
            stateDigest={cardsStateDigest}
            expiredCardIds={expiredCardIds}
            isLatestTurn={p.isLatestTurn}
            enabled={p.enabled}
            busyAction={p.busyAction}
            autonomy={p.autonomy}
            onDecide={p.onDecideCard}
            onOverrideGateDecision={p.onOverrideGateDecision}
            onVetoMerge={p.onVetoMerge}
            onUndoMerge={p.onUndoMerge}
            onRebuildExpired={p.onRebuildExpiredCard}
            onOpenTask={p.onOpenTask}
          />
        </div>
      )}
    </article>
  );
}

function areTurnCardsEqual(
  prev: CoordinatorActionCardView[],
  next: CoordinatorActionCardView[],
): boolean {
  if (prev === next) return true;
  if (prev.length !== next.length) return false;
  for (let i = 0; i < prev.length; i += 1) {
    if (prev[i] !== next[i]) return false;
  }
  return true;
}

function areChatMessagePropsEqual(
  prev: AgentChatMessageItemProps,
  next: AgentChatMessageItemProps,
): boolean {
  if (
    prev.entry !== next.entry ||
    prev.partialStreamedText !== next.partialStreamedText ||
    prev.isLatestTurn !== next.isLatestTurn ||
    !areTurnCardsEqual(prev.turnCards, next.turnCards)
  ) {
    return false;
  }
  if (next.turnCards.length === 0) return true;
  return (
    prev.enabled === next.enabled &&
    prev.busyAction === next.busyAction &&
    prev.cardsStateDigest === next.cardsStateDigest &&
    prev.expiredCardIds === next.expiredCardIds &&
    prev.autonomy === next.autonomy &&
    prev.onDecideCard === next.onDecideCard &&
    prev.onOverrideGateDecision === next.onOverrideGateDecision &&
    prev.onVetoMerge === next.onVetoMerge &&
    prev.onUndoMerge === next.onUndoMerge &&
    prev.onRebuildExpiredCard === next.onRebuildExpiredCard &&
    prev.onOpenTask === next.onOpenTask
  );
}

export const AgentChatMessageItem = React.memo(
  AgentChatMessageItemInner,
  areChatMessagePropsEqual,
);
