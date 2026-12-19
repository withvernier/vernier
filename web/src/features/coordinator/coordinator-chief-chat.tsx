import {
  Bot,
  MessageSquare,
  RotateCcw,
  Send,
  Sparkles,
  User,
} from "lucide-react";
import * as React from "react";
import { Status } from "@/components/dice/status";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { CopyChip } from "@/components/ui/copy-chip";
import { Input } from "@/components/ui/input";
import { MarkdownProse } from "@/components/ui/markdown";
import { t, useT } from "@/lib/i18n";
import { useScrollFadeCallback } from "@/lib/use-scroll-fade";
import { buildChatTimeline } from "./agent-chat-message";
import type {
  ControlLevel,
  CoordinatorAutonomyOverrideRequest,
  CoordinatorAutonomyStatus,
} from "./autonomy-api";
import { AutonomyCalibrationBanner } from "./autonomy-calibration-banner";
import { ChatActionCardMessage } from "./chat-action-card-message";
import {
  ChiefLiveTurnBubble,
  isScrollNearBottom,
  resolveLiveChatTurn,
} from "./chief-live-turn-bubble";
import type { ChiefLiveTurnState } from "./use-chief-stream";
import type {
  ChiefChatEntry,
  CoordinatorActionCardView,
  CoordinatorCardDecideRequest,
  CoordinatorChiefStatusResponse,
  CoordinatorChiefWakeRequest,
} from "./types";

export interface CoordinatorChiefChatProps {
  chiefStatus: CoordinatorChiefStatusResponse | null;
  cards: CoordinatorActionCardView[];
  cardsStateDigest?: string;
  chatEntries: ChiefChatEntry[];
  expiredCardIds?: Record<number, string>;
  chiefProfile?: string;
  enabled: boolean;
  busyAction: string | null;
  runningSinceMs?: number | null;
  liveTurn?: ChiefLiveTurnState | null;
  liveTurns?: Record<number, ChiefLiveTurnState>;
  autonomy?: CoordinatorAutonomyStatus | null;
  onSetControlLevel?: (level: ControlLevel) => Promise<unknown> | void;
  onOverrideGateDecision?: (
    req: CoordinatorAutonomyOverrideRequest,
  ) => Promise<unknown> | void;
  onVetoMerge?: (id: number, reason?: string) => Promise<unknown> | void;
  onUndoMerge?: (id: number, reason?: string) => Promise<unknown> | void;
  onWake: (req: CoordinatorChiefWakeRequest) => Promise<unknown> | void;
  onAbortWake?: () => void;
  onCancelTurn?: (turnId: number) => Promise<unknown> | void;
  onResetSession: (reason?: string) => Promise<unknown> | void;
  onDecideCard: (
    id: number,
    req: CoordinatorCardDecideRequest,
  ) => Promise<unknown> | void;
  onRebuildExpiredCard?: (
    card: CoordinatorActionCardView,
  ) => Promise<unknown> | void;
  onOpenTask?: (taskKey: string) => void;
}

const MONO = "font-mono text-[10.5px] text-muted-foreground";
const ROLE_TONE = {
  operator: "ml-6 border-border bg-surface-subtle/75",
  system:
    "border-dashed border-border-subtle bg-surface/60 text-muted-foreground",
  chief: "mr-4 border-border-subtle bg-surface/95",
} as const;

function ChiefSessionBar(p: CoordinatorChiefChatProps) {
  const tr = useT();
  const st = p.chiefStatus?.session;
  const set = p.chiefStatus?.settings;
  const prof = st?.profile_id || p.chiefProfile || set?.chief_profile || tr("coordinator.chiefAuto");
  const act = st?.status === "active";
  const maxT = set?.max_turns_per_session ?? 0;
  const tok =
    st && (st.tokens_in > 0 || st.tokens_out > 0)
      ? tr("coordinator.chiefTokens", { inCount: st.tokens_in, outCount: st.tokens_out })
      : "";
  const spin =
    p.busyAction === "chief-reset" ? "size-3 animate-spin" : "size-3";
  return (
    <Card
      data-chief-session-bar="true"
      className="flex flex-wrap items-center justify-between gap-2.5 px-3.5 py-2.5 text-[11.5px] bg-surface/92"
    >
      <div className="flex flex-wrap items-center gap-2 min-w-0">
        <Status
          variant={act ? "success" : "neutral"}
          ping={p.busyAction === "chief-wake"}
        >
          {act ? tr("coordinator.chiefSessionActive") : st?.status || tr("coordinator.idle")}
        </Status>
        <Badge variant="outline" mono className="text-[10.5px]">
          {tr("coordinator.chiefProfile", { profile: prof })}
        </Badge>
        {st?.cli_session_id ? (
          <CopyChip
            value={st.cli_session_id}
            display={`cli:${st.cli_session_id.slice(0, 14)}`}
          />
        ) : (
          <span className={MONO}>{tr("coordinator.chiefSessionNew")}</span>
        )}
        {st && (
          <span className={MONO}>
            {tr("coordinator.chiefTurns", {
              count: st.turn_count,
              max: maxT > 0 ? `/${maxT}` : "",
              tokens: tok,
            })}
          </span>
        )}
      </div>
      <Button
        variant="outline"
        size="xs"
        data-chief-session-reset="true"
        disabled={!p.enabled || Boolean(p.busyAction)}
        onClick={() => void p.onResetSession(tr("coordinator.chiefResetReason"))}
      >
        <RotateCcw className={spin} />
        {tr("coordinator.chiefResetBtn")}
      </Button>
    </Card>
  );
}

function ChatTimelineEntry({
  entry,
  partialStreamedText,
}: {
  entry: ChiefChatEntry;
  partialStreamedText?: string;
}) {
  const r = entry.role;
  const Icon = r === "operator" ? User : r === "system" ? Sparkles : Bot;
  const lbl =
    r === "operator"
      ? t("coordinator.roleOperator")
      : r === "system"
        ? t("coordinator.roleSystem")
        : t("coordinator.roleChief");
  const st = entry.turn?.status;
  const isCancelled = st === "cancelled";
  const bodyText = isCancelled
    ? entry.turn?.turn_summary?.trim() ||
      partialStreamedText?.trim() ||
      (entry.text && entry.text !== entry.turn?.error_message
        ? entry.text.trim()
        : "")
    : entry.text;
  return (
    <div
      data-chief-chat-entry={r}
      data-chief-chat-turn-status={st}
      className={`rounded-xl border px-3 py-2 text-[12px] space-y-1 ${ROLE_TONE[r]}`}
    >
      <div className="flex flex-wrap items-center justify-between gap-2 text-[10.5px] text-muted-foreground">
        <span className="inline-flex items-center gap-1.5 font-medium text-foreground-secondary">
          <Icon className={r === "chief" ? "size-3 text-info-fg" : "size-3"} />
          {lbl}
        </span>
        <div className="flex items-center gap-1.5 font-mono">
          {entry.turn?.id ? <span>{t("coordinator.turnNum", { id: entry.turn.id })}</span> : null}
          {st && (
            <Badge
              variant={st === "failed" ? "danger" : "neutral"}
              mono
              className="text-[9.5px]"
            >
              {isCancelled ? t("coordinator.chatCancelledBadge") : st}
            </Badge>
          )}
        </div>
      </div>
      {isCancelled && !bodyText ? (
        <p className="text-[12px] leading-relaxed text-muted-foreground">
          {t("coordinator.chatCancelledEmpty")}
        </p>
      ) : r === "chief" ? (
        <MarkdownProse content={bodyText} className="text-[12px] leading-relaxed" />
      ) : (
        <p className="whitespace-pre-wrap leading-relaxed text-foreground [overflow-wrap:anywhere]">
          {bodyText}
        </p>
      )}
      {!isCancelled &&
        entry.turn?.error_message &&
        entry.turn.error_message !== bodyText && (
          <div className="rounded-md border border-danger-border/70 bg-danger-bg/50 px-2 py-1 text-[11px] text-danger-fg">
            {entry.turn.error_message}
          </div>
        )}
      {entry.deferredCount ? (
        <div className="text-[10.5px] text-muted-foreground">
          {t("coordinator.deferredBudget", { count: entry.deferredCount })}
        </div>
      ) : null}
    </div>
  );
}

function ChiefChatComposer(p: CoordinatorChiefChatProps) {
  const tr = useT();
  const [text, setText] = React.useState("");
  const [intake, setIntake] = React.useState(true);
  const busy = Boolean(p.busyAction);
  const onSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    const trimmed = text.trim();
    if (!p.enabled || busy || !trimmed) return;
    setText("");
    void p.onWake({
      instruction: trimmed,
      include_intake: intake,
      profile_id: p.chiefProfile || undefined,
    });
  };
  return (
    <form
      onSubmit={onSubmit}
      data-chief-chat-form="true"
      className="shrink-0 space-y-2 border-t border-border-subtle bg-surface px-3 py-2.5"
    >
      <div className="flex items-center gap-2">
        <Input
          value={text}
          onChange={(e) => setText(e.target.value)}
          disabled={busy}
          data-chief-chat-input="true"
          placeholder={tr("coordinator.chiefInputPlaceholder")}
          className="h-8 flex-1 text-[12px]"
        />
        <Button
          type="submit"
          variant="primary"
          size="sm"
          data-chief-chat-send="true"
          disabled={busy || !text.trim()}
        >
          <Send className="size-3.5" />
          {p.busyAction === "chief-wake" ? tr("coordinator.chiefThinking") : tr("common.send")}
        </Button>
      </div>
      <label className="inline-flex items-center gap-1.5 text-[11px] text-muted-foreground cursor-pointer">
        <input
          type="checkbox"
          checked={intake}
          onChange={(e) => setIntake(e.target.checked)}
          className="rounded border-border"
        />
        {tr("coordinator.chiefIncludeIntake")}
      </label>
    </form>
  );
}

function ChiefChatEmptyState({
  disabled,
  onQuickWake,
}: {
  disabled: boolean;
  onQuickWake: () => void;
}) {
  const tr = useT();
  return (
    <div className="flex h-full min-h-[180px] flex-col items-center justify-center gap-2 text-center text-[12px] text-muted-foreground">
      <MessageSquare className="size-5 text-muted-foreground/70" />
      <span>{tr("coordinator.chiefEmptyPrompt")}</span>
      <Button
        variant="outline"
        size="xs"
        data-chief-quick-wake="true"
        disabled={disabled}
        onClick={onQuickWake}
      >
        <Sparkles className="size-3" />
        {tr("coordinator.chiefCheckNow")}
      </Button>
    </div>
  );
}

function ChiefChatTimelineFeed({
  p,
  timeline,
  isRunning,
  activeLiveTurn,
  runningTurnId,
  runningStartedAtMs,
  onCancel,
}: {
  p: CoordinatorChiefChatProps;
  timeline: ReturnType<typeof buildChatTimeline>;
  isRunning: boolean;
  activeLiveTurn: ChiefLiveTurnState | null;
  runningTurnId: number;
  runningStartedAtMs: number | null;
  onCancel?: (turnId?: number) => Promise<unknown> | void;
}) {
  const tr = useT();
  if (timeline.length === 0 && !isRunning) {
    return (
      <ChiefChatEmptyState
        disabled={Boolean(p.busyAction) || isRunning}
        onQuickWake={() =>
          void p.onWake({
            instruction: tr("coordinator.chiefQuickInstruction"),
            include_intake: true,
          })
        }
      />
    );
  }
  const renderCard = (card: CoordinatorActionCardView) => (
    <ChatActionCardMessage
      key={card.id}
      card={card}
      stateDigest={p.cardsStateDigest}
      expiredReason={p.expiredCardIds?.[card.id]}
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
  );
  return (
    <>
      {timeline.map((item) =>
        item.kind === "entry" ? (
          <div key={item.key} className="space-y-2">
            <ChatTimelineEntry
              entry={item.entry}
              partialStreamedText={
                item.entry.turn?.id
                  ? p.liveTurns?.[item.entry.turn.id]?.streamedText
                  : undefined
              }
            />
            {item.turnCards.length > 0 && (
              <div
                className="space-y-2"
                data-agent-chat-inline-cards={item.entry.turn?.id}
              >
                {item.turnCards.map(renderCard)}
              </div>
            )}
          </div>
        ) : (
          renderCard(item.card)
        ),
      )}
      {isRunning && (
        <ChiefLiveTurnBubble
          liveTurn={activeLiveTurn}
          fallbackTurnId={runningTurnId || null}
          startedAtMs={runningStartedAtMs}
          compact
          onCancel={onCancel}
        />
      )}
    </>
  );
}

export function CoordinatorChiefChat(p: CoordinatorChiefChatProps) {
  const tr = useT();
  const live = React.useMemo(
    () =>
      resolveLiveChatTurn({
        chatEntries: p.chatEntries,
        liveTurn: p.liveTurn,
        busyAction: p.busyAction,
        runningSinceMs: p.runningSinceMs,
      }),
    [p.chatEntries, p.liveTurn, p.busyAction, p.runningSinceMs],
  );
  const timeline = React.useMemo(
    () => buildChatTimeline(live.visibleEntries, p.cards),
    [live.visibleEntries, p.cards],
  );
  const scrollEndRef = React.useRef<HTMLDivElement | null>(null);
  const scrollContainerRef = React.useRef<HTMLDivElement | null>(null);
  const isNearBottomRef = React.useRef(true);
  const scrollFadeRef = useScrollFadeCallback<HTMLDivElement>("y", { fadeSize: 26 }, scrollContainerRef);
  const handleScroll = React.useCallback((e: React.UIEvent<HTMLDivElement>) => {
    isNearBottomRef.current = isScrollNearBottom(e.currentTarget, 120);
  }, []);
  const isStreamingText = Boolean(live.activeLiveTurn?.streamedText);
  const triggerKey = `${timeline.length}:${live.isRunning ? 1 : 0}:${live.activeLiveTurn?.streamedText.length ?? 0}:${live.activeLiveTurn?.steps.length ?? 0}`;
  React.useEffect(() => {
    if (!isNearBottomRef.current) return;
    scrollEndRef.current?.scrollIntoView({
      behavior: isStreamingText ? "auto" : "smooth",
      block: "end",
    });
  }, [triggerKey, isStreamingText]);
  const handleCancel = p.onCancelTurn
    ? (turnId?: number) => p.onCancelTurn?.(turnId ?? live.runningTurnId)
    : p.onAbortWake
      ? () => p.onAbortWake?.()
      : undefined;
  if (!p.enabled) {
    return (
      <div className="rounded-2xl border border-dashed border-border bg-surface/75 px-5 py-10 text-center text-[12.5px] text-muted-foreground">
        {tr("coordinator.chiefLiveOnly")}
      </div>
    );
  }
  const summary = p.chiefStatus?.session?.compaction_summary;
  return (
    <div
      data-coordinator-chief-chat="true"
      className="flex min-w-0 flex-1 flex-col gap-2.5 lg:min-h-0"
    >
      <ChiefSessionBar {...p} />
      {p.onSetControlLevel && (
        <AutonomyCalibrationBanner
          autonomy={p.autonomy}
          enabled={p.enabled}
          busyAction={p.busyAction}
          onApplyLevel={p.onSetControlLevel}
        />
      )}
      <Card className="flex min-h-[300px] flex-1 flex-col overflow-hidden bg-surface/92">
        <div
          ref={scrollFadeRef}
          onScroll={handleScroll}
          className="flex-1 space-y-2.5 overflow-y-auto px-3.5 py-3 no-scrollbar"
        >
          {summary && (
            <div className="rounded-lg border border-border-subtle bg-surface-subtle/50 px-3 py-2 text-[11px] text-muted-foreground">
              {tr("coordinator.chiefContextSummary")}
              {summary}
            </div>
          )}
          <ChiefChatTimelineFeed
            p={p}
            timeline={timeline}
            isRunning={live.isRunning}
            activeLiveTurn={live.activeLiveTurn}
            runningTurnId={live.runningTurnId}
            runningStartedAtMs={live.runningStartedAtMs}
            onCancel={handleCancel}
          />
          <div ref={scrollEndRef} />
        </div>
        <ChiefChatComposer {...p} />
      </Card>
    </div>
  );
}
