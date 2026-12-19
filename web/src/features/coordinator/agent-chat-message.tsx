import {
  Bot,
  ChevronDown,
  ChevronRight,
  FileCode2,
  Loader2,
  Square,
  User,
} from "lucide-react";
import * as React from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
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
      byTurn.set(c.turn_id, [...(byTurn.get(c.turn_id) ?? []), c]);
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
            ? (byTurn.get(entry.turn.id) ?? [])
            : [],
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
  cardsStateDigest?: string;
  expiredCardIds?: Record<number, string>;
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

export function AgentChatMessageItem(p: AgentChatMessageItemProps) {
  const tr = useT();
  const { entry, turnCards, cardsStateDigest, expiredCardIds } = p;
  const timeStr = formatChatTime(entry.timestamp);

  if (entry.role === "system") {
    return (
      <div data-agent-chat-entry="system" className="flex justify-center py-1">
        <span className="rounded-full border border-border-subtle bg-surface/80 px-3 py-0.5 text-[11px] text-muted-foreground">
          {entry.text}
          {timeStr ? ` · ${timeStr}` : ""}
        </span>
      </div>
    );
  }

  if (entry.role === "operator") {
    return (
      <div data-agent-chat-entry="operator" className="flex justify-end">
        <div className="max-w-[85%] sm:max-w-[78%] rounded-2xl border border-border bg-surface px-4 py-2.5 coss-panel space-y-1">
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

  const rawSha = entry.turn?.raw_output_blob_sha256;
  const isFailed = entry.turn?.status === "failed";
  return (
    <article
      data-agent-chat-entry="chief"
      data-agent-chat-turn={entry.turn?.id}
      className="space-y-2.5"
    >
      <div className="rounded-2xl border border-border-subtle bg-surface/92 px-4 py-3.5 coss-panel space-y-2">
        <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-muted-foreground">
          <span className="inline-flex items-center gap-1.5 font-medium text-foreground">
            <Bot className="size-3.5 text-foreground-secondary" />
            {tr("coordinator.agentCoordinator")}
          </span>
          <div className="flex items-center gap-2 font-mono text-[10.5px]">
            {entry.turn?.id ? <span>{tr("coordinator.turnNum", { id: entry.turn.id })}</span> : null}
            {isFailed && (
              <Badge
                variant="danger"
                mono
                className="h-4 px-1.5 py-0 text-[9.5px]"
              >
                {tr("coordinator.chatErrorBadge")}
              </Badge>
            )}
            {timeStr && <span>{timeStr}</span>}
          </div>
        </div>
        <MarkdownProse
          content={entry.text}
          className="text-[13.5px] leading-[1.65]"
        />
        {entry.turn?.error_message &&
          entry.turn.error_message !== entry.text && (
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
      {turnCards.length > 0 && (
        <div data-agent-chat-inline-cards={entry.turn?.id}>
          <ChatActionCardList
            cards={turnCards}
            stateDigest={cardsStateDigest}
            expiredCardIds={expiredCardIds}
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

export function AgentChatRunningIndicator({
  startedAtMs,
  onAbort,
}: {
  startedAtMs: number | null;
  onAbort?: () => void;
}) {
  const tr = useT();
  const [elapsedSec, setElapsedSec] = React.useState(0);

  React.useEffect(() => {
    if (!startedAtMs) return setElapsedSec(0);
    const update = () =>
      setElapsedSec(Math.max(0, Math.floor((Date.now() - startedAtMs) / 1000)));
    update();
    const timer = setInterval(update, 1000);
    return () => clearInterval(timer);
  }, [startedAtMs]);

  return (
    <div
      data-agent-chat-running="true"
      className="flex items-center justify-between gap-3 rounded-2xl border border-border bg-surface/90 px-4 py-2.5 text-[12px] text-foreground-secondary coss-panel"
    >
      <span className="inline-flex items-center gap-2">
        <Loader2 className="size-3.5 animate-spin text-foreground" />
        <span>{tr("coordinator.chatAnalyzing")}</span>
        <span className="font-mono text-[11px] text-muted-foreground tabular-nums">
          {elapsedSec}s
        </span>
      </span>
      {onAbort && (
        <Button variant="destructive-outline" size="xs" onClick={onAbort}>
          <Square className="size-2.5 fill-current" />
          {tr("common.stop")}
        </Button>
      )}
    </div>
  );
}
