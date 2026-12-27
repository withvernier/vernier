import {
  ChevronDown, History, Inbox, ListChecks, Maximize2, MessageSquare, Minimize2, Minus, Plus,
} from "lucide-react";
import * as React from "react";
import { AgentChatComposer } from "@/components/ui/agent-chat-composer";
import { Button } from "@/components/ui/button";
import { OverlayHeader } from "@/components/ui/overlay-shell";
import { Tooltip } from "@/components/ui/tooltip";
import { cn } from "@/lib/cn";
import { type MessageKey, useT } from "@/lib/i18n";
import { ScrollFade } from "@/lib/use-scroll-fade";
import { AgentChatHeaderMeta } from "./agent-chat-context-health";
import { AgentChatMessageItem, buildChatTimeline } from "./agent-chat-message";
import { ChatSessionsRail } from "./agent-chat-sessions-rail";
import {
  type ControlLevel, type CoordinatorAutonomyOverrideRequest,
  type CoordinatorAutonomyStatus, type CoordinatorAutonomyUpdateRequest,
  useCoordinatorAutonomy,
} from "./autonomy-api";
import { AutonomyCalibrationBanner } from "./autonomy-calibration-banner";
import { ChatActionCardMessage } from "./chat-action-card-message";
import { ChatLiveAgentsDock } from "./chat-live-agents-dock";
import type { ChatSettingsSection } from "./chat-settings-drawer";
import { requestOpenCoordinatorSettings } from "./coordinator-events";
import { CoordinatorIntakePanel, type CoordinatorIntakePanelProps } from "./coordinator-intake-panel";
import {
  ChiefLiveTurnBubble, isScrollNearBottom, resolveLiveChatTurn, useSmartChatAutoScroll,
} from "./chief-live-turn-bubble";
import {
  type ChiefChatEntry, type CoordinatorActionCardView, type CoordinatorCardDecideRequest,
  type CoordinatorChiefStatusResponse, type CoordinatorChiefWakeRequest, type CoordinatorIntakeJobView,
  type CoordinatorSessionView, type CoordinatorStatusResponse, type DetectedRunner,
  type DryRunResult, type LogsResponse, type ModeRequest, normalizeRunners,
  type ResumeRequest, type RunnersConfig,
} from "./types";
import { useChiefCoordinator } from "./use-chief-coordinator";
import type { ChiefLiveTurnState } from "./use-chief-stream";
import { type DispatchApprovalSelection, useCoordinator } from "./use-coordinator";

export { isScrollNearBottom };

const STARTER_KEYS: readonly MessageKey[] = [
  "coordinator.chatStarter1", "coordinator.chatStarter2",
  "coordinator.chatStarter3", "coordinator.chatStarter4",
];

export interface AgentChatOverlayViewProps {
  chiefStatus: CoordinatorChiefStatusResponse | null;
  historySession?: CoordinatorSessionView | null;
  sessions: CoordinatorSessionView[];
  selectedSessionId: number | null;
  onSelectSession: (id: number | null) => void;
  cards: CoordinatorActionCardView[];
  cardsStateDigest?: string;
  chatEntries: ChiefChatEntry[];
  intakeJobs?: CoordinatorIntakeJobView[];
  onEnqueueIntake?: CoordinatorIntakePanelProps["onEnqueue"];
  expiredCardIds?: Record<number, string>;
  coordStatus?: CoordinatorStatusResponse | null;
  coordIsError?: boolean;
  runners: DetectedRunner[];
  defaultProfile?: string;
  chiefProfile: string;
  intakeProfile?: string;
  onChangeChiefProfile: (profileId: string) => void;
  onChangeIntakeProfile?: (profileId: string) => void;
  enabled: boolean;
  busyAction: string | null;
  runningSinceMs?: number | null;
  liveTurn?: ChiefLiveTurnState | null;
  liveTurns?: Record<number, ChiefLiveTurnState>;
  historyLoading?: boolean;
  hasMoreHistory?: boolean;
  loadingMoreHistory?: boolean;
  onLoadOlderHistory?: () => Promise<unknown> | void;
  initialOnlyCards?: boolean; initialLayout?: "drawer" | "expanded";
  layout?: "drawer" | "expanded"; onLayoutChange?: (next: "drawer" | "expanded") => void;
  onSessionsOpenChange?: (open: boolean) => void;
  initialSettingsOpen?: boolean; initialSettingsSection?: ChatSettingsSection;
  initialDockExpanded?: boolean; initialLogDispatchId?: number | null; initialLogs?: LogsResponse | null;
  draft?: string; onDraftChange?: (next: string) => void;
  autonomy?: CoordinatorAutonomyStatus | null;
  onSetControlLevel?: (level: ControlLevel) => Promise<unknown> | void;
  onUpdateAutonomy?: (req: CoordinatorAutonomyUpdateRequest) => Promise<unknown> | void;
  onOverrideGateDecision?: (req: CoordinatorAutonomyOverrideRequest) => Promise<unknown> | void;
  onVetoMerge?: (id: number, reason?: string) => Promise<unknown> | void;
  onUndoMerge?: (id: number, reason?: string) => Promise<unknown> | void;
  onSetMode?: (req: ModeRequest) => Promise<unknown> | void;
  onRefreshPlan?: () => Promise<unknown> | void;
  onStopAll?: () => Promise<unknown> | void;
  onApproveDispatches?: (selections: DispatchApprovalSelection[]) => Promise<unknown> | void;
  onSkipDispatches?: (ids: number[]) => Promise<unknown> | void;
  onStopDispatch?: (id: number) => Promise<unknown> | void;
  onRetryDispatch?: (id: number, profileId?: string) => Promise<unknown> | void;
  onResumeDispatch?: (id: number, req?: ResumeRequest) => Promise<unknown> | void;
  onSaveRunners?: (cfg: RunnersConfig) => Promise<unknown> | void;
  onDryRun?: (id: string) => Promise<DryRunResult | null>;
  onWake: (req: CoordinatorChiefWakeRequest) => Promise<unknown> | void;
  onAbortWake?: () => void;
  onCancelTurn?: (turnId: number) => Promise<unknown> | void;
  onResetSession: (reason?: string) => Promise<unknown> | void;
  onDecideCard: (id: number, req: CoordinatorCardDecideRequest) => Promise<unknown> | void;
  onRebuildExpiredCard?: (card: CoordinatorActionCardView) => Promise<unknown> | void;
  onOpenSettings?: () => void; onOpenTask?: (taskKey: string) => void;
  onMinimize?: () => void; onStreamingChange?: (streaming: boolean) => void; onClose: () => void;
}
type ViewProps = AgentChatOverlayViewProps;

function useChatPrependScroll(params: {
  scrollFadeRef: (node: HTMLDivElement | null) => void;
  handleScroll: (e: React.UIEvent<HTMLDivElement>) => void;
  hasMoreHistory?: boolean; loadingMoreHistory?: boolean;
  onLoadOlderHistory?: () => Promise<unknown> | void; timelineLength: number;
}) {
  const { scrollFadeRef, handleScroll, hasMoreHistory, loadingMoreHistory, onLoadOlderHistory, timelineLength } = params;
  const scrollElRef = React.useRef<HTMLDivElement | null>(null);
  const pendingPrependRef = React.useRef<{ prevHeight: number; prevTop: number; prevCount: number } | null>(null);

  const mergedScrollRef = React.useCallback(
    (node: HTMLDivElement | null) => {
      scrollElRef.current = node;
      scrollFadeRef(node);
    },
    [scrollFadeRef],
  );

  const triggerLoadOlder = React.useCallback(() => {
    if (!hasMoreHistory || loadingMoreHistory || !onLoadOlderHistory) return;
    const el = scrollElRef.current;
    if (el) {
      pendingPrependRef.current = { prevHeight: el.scrollHeight, prevTop: el.scrollTop, prevCount: timelineLength };
    }
    void onLoadOlderHistory();
  }, [hasMoreHistory, loadingMoreHistory, onLoadOlderHistory, timelineLength]);

  const handleChatScroll = React.useCallback(
    (e: React.UIEvent<HTMLDivElement>) => {
      handleScroll(e);
      if (e.currentTarget.scrollTop <= 80 && hasMoreHistory && !loadingMoreHistory) {
        triggerLoadOlder();
      }
    },
    [handleScroll, hasMoreHistory, loadingMoreHistory, triggerLoadOlder],
  );

  React.useLayoutEffect(() => {
    const pending = pendingPrependRef.current;
    const el = scrollElRef.current;
    if (!pending || !el) return;
    if (timelineLength > pending.prevCount) {
      const delta = el.scrollHeight - pending.prevHeight;
      if (delta > 0) el.scrollTop = pending.prevTop + delta;
      pendingPrependRef.current = null;
    } else if (!loadingMoreHistory) {
      pendingPrependRef.current = null;
    }
  }, [timelineLength, loadingMoreHistory]);

  return { mergedScrollRef, handleChatScroll, triggerLoadOlder };
}

function useAgentChatController(p: ViewProps) {
  const tr = useT();
  const [localDraft, setLocalDraft] = React.useState(p.draft ?? "");
  const draft = p.draft !== undefined ? p.draft : localDraft;
  const setDraft = (next: string) => {
    if (p.draft === undefined) setLocalDraft(next);
    p.onDraftChange?.(next);
  };
  const [includeIntake, setIncludeIntake] = React.useState(true);
  const [intakeOpen, setIntakeOpen] = React.useState(false);
  const showIntake = intakeOpen && p.enabled && Boolean(p.onEnqueueIntake);
  const [sessionsOpen, setSessionsOpen] = React.useState(false);
  const [onlyCards, setOnlyCards] = React.useState(Boolean(p.initialOnlyCards));
  const [localLayout, setLocalLayout] = React.useState<"drawer" | "expanded">(p.initialLayout ?? "drawer");
  const chatLayout = p.layout ?? localLayout;
  const toggleChatLayout = React.useCallback(() => {
    const next = chatLayout === "drawer" ? "expanded" : "drawer";
    if (p.layout === undefined) setLocalLayout(next);
    p.onLayoutChange?.(next);
  }, [chatLayout, p.layout, p.onLayoutChange]);
  React.useEffect(() => { p.onSessionsOpenChange?.(sessionsOpen); }, [sessionsOpen, p.onSessionsOpenChange]);
  const textareaRef = React.useRef<HTMLTextAreaElement | null>(null);
  const sessionPromptCacheRef = React.useRef<Map<number, string>>(new Map());
  React.useEffect(() => {
    if (p.initialSettingsOpen) {
      requestOpenCoordinatorSettings(p.initialSettingsSection ?? "settings");
    }
  }, [p.initialSettingsOpen, p.initialSettingsSection]);

  const runnerList = normalizeRunners(p.runners);
  const activeSession = p.chiefStatus?.session ?? null;
  const isViewingHistory = p.selectedSessionId !== null && p.selectedSessionId !== activeSession?.id;
  const viewedSession = isViewingHistory ? p.historySession : activeSession;
  const pendingCardsCount = p.cards.filter((c) => c.status === "pending" || Boolean(p.expiredCardIds?.[c.id])).length;
  const sessionTitles = React.useMemo(() => {
    const cache = new Map(sessionPromptCacheRef.current);
    const fallbackSessionId = viewedSession?.id ?? p.selectedSessionId ?? activeSession?.id ?? null;
    for (const entry of p.chatEntries) {
      if (entry.role !== "operator") continue;
      const text = entry.text?.trim();
      if (!text) continue;
      const sid = entry.turn?.session_id ?? fallbackSessionId;
      if (sid && !cache.has(sid)) cache.set(sid, text);
    }
    sessionPromptCacheRef.current = cache;
    return cache;
  }, [p.chatEntries, viewedSession?.id, p.selectedSessionId, activeSession?.id]);
  const live = React.useMemo(
    () => resolveLiveChatTurn({ chatEntries: p.chatEntries, liveTurn: p.liveTurn, busyAction: p.busyAction, runningSinceMs: p.runningSinceMs, isViewingHistory }),
    [p.chatEntries, p.liveTurn, p.busyAction, p.runningSinceMs, isViewingHistory],
  );
  React.useEffect(() => { p.onStreamingChange?.(live.isRunning); }, [live.isRunning, p.onStreamingChange]);
  const isBusy = Boolean(p.busyAction) || live.isRunning;
  const timeline = React.useMemo(() => buildChatTimeline(live.visibleEntries, p.cards), [live.visibleEntries, p.cards]);
  const visibleTimeline = onlyCards ? timeline.filter((it) => it.kind === "card" || it.turnCards.length > 0) : timeline;
  const latestTurnId = React.useMemo(() => {
    if (isViewingHistory) return null;
    for (let i = timeline.length - 1; i >= 0; i -= 1) {
      const item = timeline[i];
      if (item.kind === "entry" && item.entry.role === "chief" && item.entry.turn?.id) return item.entry.turn.id;
    }
    return null;
  }, [timeline, isViewingHistory]);
  const { scrollEndRef, scrollFadeRef, handleScroll, pinToBottom } = useSmartChatAutoScroll({
    fadeSize: 26,
    isStreamingText: Boolean(live.activeLiveTurn?.streamedText),
    triggerKey: `${timeline.length}:${live.isRunning ? 1 : 0}:${live.activeLiveTurn?.streamedText.length ?? 0}:${live.activeLiveTurn?.steps.length ?? 0}`,
  });
  const { mergedScrollRef, handleChatScroll, triggerLoadOlder } = useChatPrependScroll({
    scrollFadeRef, handleScroll, hasMoreHistory: p.hasMoreHistory,
    loadingMoreHistory: p.loadingMoreHistory, onLoadOlderHistory: p.onLoadOlderHistory,
    timelineLength: timeline.length,
  });
  const sendInstruction = (raw: string) => {
    const trimmed = raw.trim();
    if (!p.enabled || isBusy || !trimmed) return;
    if (isViewingHistory) p.onSelectSession(null);
    pinToBottom();
    setDraft("");
    void p.onWake({ instruction: trimmed, include_intake: includeIntake, profile_id: p.chiefProfile || undefined });
  };
  const startNewSession = () => {
    p.onSelectSession(null);
    void p.onResetSession(tr("coordinator.chatNewSessionReason"));
  };
  const handleCancel = p.onCancelTurn
    ? (turnId?: number) => p.onCancelTurn?.(turnId ?? live.runningTurnId)
    : p.onAbortWake ? () => p.onAbortWake?.() : undefined;
  const onCloseRef = React.useRef(p.onClose);
  onCloseRef.current = p.onClose;
  const onOpenTaskRef = React.useRef(p.onOpenTask);
  onOpenTaskRef.current = p.onOpenTask;
  const hasOpenTask = Boolean(p.onOpenTask);
  const openTask = React.useMemo(
    () => (hasOpenTask ? (code: string) => { onCloseRef.current(); onOpenTaskRef.current?.(code); } : undefined),
    [hasOpenTask],
  );
  return {
    draft, setDraft, includeIntake, setIncludeIntake, showIntake, setIntakeOpen, sessionsOpen, setSessionsOpen,
    onlyCards, setOnlyCards, chatLayout, toggleChatLayout, scrollEndRef, scrollFadeRef: mergedScrollRef, handleScroll: handleChatScroll,
    triggerLoadOlder, textareaRef, runnerList, activeSession, viewedSession, pendingCardsCount, sessionTitles,
    latestTurnId, isRunning: live.isRunning, isBusy, isViewingHistory, activeLiveTurn: live.activeLiveTurn,
    runningTurnId: live.runningTurnId, runningStartedAtMs: live.runningStartedAtMs,
    handleCancel, timeline, visibleTimeline, sendInstruction, startNewSession, openTask,
  };
}
type Ctl = ReturnType<typeof useAgentChatController>;

function ChatEmptyState({ p, ctl }: { p: ViewProps; ctl: Ctl }) {
  const tr = useT();
  const starterCls =
    "rounded-xl border border-border bg-surface px-3 py-1.5 text-[12px] text-foreground-secondary coss-panel transition-colors hover:border-border-strong hover:text-foreground disabled:opacity-50 cursor-pointer";
  return (
    <div data-agent-chat-empty="true" className="flex min-h-[240px] flex-1 flex-col items-center justify-center gap-4 py-8 text-center">
      <div className="space-y-1.5 max-w-[440px]">
        <h3 className="text-[15px] font-semibold tracking-tight text-foreground">
          {p.enabled ? tr("coordinator.chatEmptyTitleLive") : tr("coordinator.chatEmptyTitleDemo")}
        </h3>
        <p className="text-[12.5px] leading-relaxed text-muted-foreground">
          {p.enabled ? tr("coordinator.chatEmptyDescLive") : tr("coordinator.chatEmptyDescDemo")}
        </p>
      </div>
      {p.enabled && (
        <div className="flex max-w-[620px] flex-wrap items-center justify-center gap-2">
          {STARTER_KEYS.map((key) => {
            const prompt = tr(key);
            return (
              <button key={key} type="button" disabled={ctl.isBusy} data-agent-chat-starter="true" onClick={() => ctl.sendInstruction(prompt)} className={starterCls}>
                {prompt}
              </button>
            );
          })}
        </div>
      )}
    </div>
  );
}

function ChatComposerToolbar({ p, ctl }: { p: ViewProps; ctl: Ctl }) {
  const tr = useT();
  const dis = !p.enabled || ctl.isBusy;
  const selCls =
    "h-6 appearance-none rounded-md border border-border-subtle bg-surface-subtle/60 pl-2 pr-6 font-mono text-[11px] text-foreground outline-none hover:border-border focus:border-border-strong cursor-pointer disabled:opacity-50";
  return (
    <>
      <span className="relative inline-flex items-center">
        <select aria-label={tr("coordinator.chatProfileAria")} data-agent-chat-profile-select="true" value={p.chiefProfile} disabled={dis} onChange={(e) => p.onChangeChiefProfile(e.target.value)} className={selCls}>
          <option value="">{tr("coordinator.chatProfileAuto")}</option>
          {ctl.runnerList.map((r) => (
            <option key={r.id} value={r.id}>{r.id}{r.available ? "" : tr("coordinator.chatProfileUnavailable")}</option>
          ))}
        </select>
        <ChevronDown className="pointer-events-none absolute right-1.5 size-3 text-muted-foreground" />
      </span>
      <label className="inline-flex items-center gap-1.5 text-[11px] text-muted-foreground hover:text-foreground-secondary cursor-pointer select-none">
        <input type="checkbox" checked={ctl.includeIntake} disabled={dis} data-agent-chat-intake-toggle="true" onChange={(e) => ctl.setIncludeIntake(e.target.checked)} className="size-3 rounded border-border accent-foreground" />
        <span>{tr("coordinator.chatIncludeIntake")}</span>
      </label>
    </>
  );
}

function AgentChatHeader({ p, ctl }: { p: ViewProps; ctl: Ctl }) {
  const tr = useT();
  const layoutLabel = ctl.chatLayout === "drawer" ? tr("coordinator.chatExpandLayout") : tr("coordinator.chatCollapseLayout");
  return (
    <OverlayHeader
      icon={<MessageSquare className="size-4 text-foreground" />}
      title={tr("nav.chatAgent")}
      meta={
        <AgentChatHeaderMeta
          session={ctl.viewedSession} settings={p.chiefStatus?.settings}
          selectedSessionId={p.selectedSessionId} isViewingHistory={ctl.isViewingHistory}
          isRunning={ctl.isRunning} enabled={p.enabled} disabled={ctl.isBusy}
          onResetSession={ctl.startNewSession}
        />
      }
      actions={
        <>
          <Button variant={ctl.sessionsOpen ? "secondary" : "ghost"} size="xs" aria-pressed={ctl.sessionsOpen} aria-label={tr("coordinator.chatSessionsTitle")} data-agent-chat-toggle-sessions="true" onClick={() => { ctl.setIntakeOpen(false); ctl.setSessionsOpen((v) => !v); }}>
            <History className="size-3" />
            <span className="hidden sm:inline">{tr("coordinator.chatSessionsTitle")}</span>
            {p.sessions.length > 0 && <span className="font-mono text-[10px] text-muted-foreground">{p.sessions.length}</span>}
          </Button>
          {!ctl.sessionsOpen && (
            <Tooltip content={tr("coordinator.chatNewSession")}>
              <Button variant="ghost" size="icon-sm" disabled={!p.enabled || ctl.isBusy} aria-label={tr("coordinator.chatNewSession")} data-agent-chat-new-session="true" onClick={ctl.startNewSession} className="size-7 rounded-lg">
                <Plus className="size-3.5" />
              </Button>
            </Tooltip>
          )}
          <Button variant={ctl.onlyCards ? "secondary" : "ghost"} size="xs" aria-pressed={ctl.onlyCards} aria-label={ctl.onlyCards ? tr("coordinator.chatOnlyDecisions") : tr("coordinator.chatDecisions")} data-agent-chat-cards-filter="true" onClick={() => { ctl.setIntakeOpen(false); ctl.setOnlyCards((v) => !v); }}>
            <ListChecks className="size-3" />
            <span className="hidden sm:inline">{ctl.onlyCards ? tr("coordinator.chatOnlyDecisions") : tr("coordinator.chatDecisions")}</span>
            {ctl.pendingCardsCount > 0 && <span className="font-mono text-[10px] text-info-fg">{ctl.pendingCardsCount}</span>}
          </Button>
          {p.enabled && p.onEnqueueIntake && (
            <Button variant={ctl.showIntake ? "secondary" : "ghost"} size="xs" aria-pressed={ctl.showIntake} aria-label={tr("coordinator.tabIntake")} data-agent-chat-toggle-intake="true" onClick={() => ctl.setIntakeOpen((open) => !open)}>
              <Inbox className="size-3" />
              <span className="hidden sm:inline">{tr("coordinator.tabIntake")}</span>
            </Button>
          )}
          <Tooltip content={layoutLabel}>
            <Button variant="ghost" size="icon-sm" aria-pressed={ctl.chatLayout === "expanded"} aria-label={layoutLabel} data-chat-layout-toggle="true" onClick={ctl.toggleChatLayout} className="size-7 rounded-lg">
              {ctl.chatLayout === "drawer" ? <Maximize2 className="size-3.5" /> : <Minimize2 className="size-3.5" />}
            </Button>
          </Tooltip>
          {p.onMinimize && (
            <Tooltip content={tr("common.collapse")}>
              <Button variant="ghost" size="icon-sm" aria-label={tr("common.collapse")} data-chat-minimize="true" onClick={p.onMinimize} className="size-7 rounded-lg">
                <Minus className="size-3.5" />
              </Button>
            </Tooltip>
          )}
        </>
      }
      onClose={p.onClose}
    />
  );
}

function AgentChatTimelineFeed({ p, ctl }: { p: ViewProps; ctl: Ctl }) {
  const tr = useT();
  if (ctl.timeline.length === 0 && !ctl.isRunning) return <ChatEmptyState p={p} ctl={ctl} />;
  if (ctl.onlyCards && ctl.visibleTimeline.length === 0) {
    return (
      <div data-agent-chat-cards-filter-empty="true" className="flex min-h-[200px] flex-col items-center justify-center gap-3 py-8 text-center text-[12.5px] text-muted-foreground">
        <span>{tr("coordinator.chatCardsFilterEmpty")}</span>
        <Button variant="outline" size="xs" onClick={() => ctl.setOnlyCards(false)}>{tr("coordinator.chatShowFullFeed")}</Button>
      </div>
    );
  }
  return (
    <>
      {ctl.visibleTimeline.map((item) =>
        item.kind === "entry" ? (
          <AgentChatMessageItem
            key={item.key} entry={item.entry} turnCards={item.turnCards}
            partialStreamedText={item.entry.turn?.id ? p.liveTurns?.[item.entry.turn.id]?.streamedText : undefined}
            cardsStateDigest={p.cardsStateDigest} expiredCardIds={p.expiredCardIds}
            isLatestTurn={
              !ctl.isViewingHistory &&
              ctl.latestTurnId !== null &&
              item.entry.turn?.id === ctl.latestTurnId
            }
            enabled={p.enabled} busyAction={p.busyAction} autonomy={p.autonomy}
            onDecideCard={p.onDecideCard} onOverrideGateDecision={p.onOverrideGateDecision}
            onVetoMerge={p.onVetoMerge} onUndoMerge={p.onUndoMerge}
            onRebuildExpiredCard={p.onRebuildExpiredCard} onOpenTask={ctl.openTask}
          />
        ) : (
          <div
            key={item.key}
            data-agent-chat-standalone-card={item.card.id}
            className="min-w-0 max-w-full"
          >
            <ChatActionCardMessage
              card={item.card} stateDigest={p.cardsStateDigest} expiredReason={p.expiredCardIds?.[item.card.id]}
              isLatestTurn={false}
              enabled={p.enabled} busyAction={p.busyAction} autonomy={p.autonomy}
              onDecide={p.onDecideCard} onOverrideGateDecision={p.onOverrideGateDecision}
              onVetoMerge={p.onVetoMerge} onUndoMerge={p.onUndoMerge}
              onRebuildExpired={p.onRebuildExpiredCard} onOpenTask={ctl.openTask}
            />
          </div>
        ),
      )}
    </>
  );
}

function AgentChatMainColumn({ p, ctl }: { p: ViewProps; ctl: Ctl }) {
  const tr = useT();
  const ph = p.enabled ? tr("coordinator.chatPlaceholderLive") : tr("coordinator.chatPlaceholderDemo");
  const openGlobalSettings = p.onOpenSettings ?? (() => requestOpenCoordinatorSettings());
  return (
    <div className="flex min-h-0 min-w-0 w-full flex-1 flex-col overflow-hidden bg-canvas/25">
      {p.onSetControlLevel && (
        <AutonomyCalibrationBanner
          autonomy={p.autonomy}
          enabled={p.enabled}
          busyAction={p.busyAction}
          onApplyLevel={p.onSetControlLevel}
          className="mx-auto mt-3 w-full max-w-[820px] shrink-0 px-4"
        />
      )}
      {ctl.isViewingHistory && (
        <div className="shrink-0 flex items-center justify-between gap-2 border-b border-border-subtle bg-surface-subtle/45 px-5 py-1.5 text-[11.5px] text-muted-foreground">
          <span>{tr("coordinator.chatViewingArchive", { id: p.selectedSessionId ?? 0 })}</span>
          <Button variant="outline" size="xs" onClick={() => p.onSelectSession(null)}>{tr("coordinator.chatBackToActive")}</Button>
        </div>
      )}
      <div ref={ctl.scrollFadeRef} onScroll={ctl.handleScroll} data-agent-chat-scroll="true" className="min-h-0 flex-1 overflow-y-auto overflow-x-hidden no-scrollbar px-4 sm:px-6 py-4">
        <div className="mx-auto flex w-full min-w-0 max-w-[820px] flex-col gap-3.5">
          {ctl.viewedSession?.compaction_summary && (
            <div className="min-w-0 rounded-xl border border-border-subtle bg-surface px-3.5 py-2 text-[11.5px] text-muted-foreground break-words [overflow-wrap:anywhere]">
              <span className="font-medium text-foreground-secondary">{tr("coordinator.chiefContextSummary")}</span>
              {ctl.viewedSession.compaction_summary}
            </div>
          )}
          {(p.hasMoreHistory || p.loadingMoreHistory) && (
            <div className="flex justify-center" data-agent-chat-load-older="true">
              <Button type="button" variant="ghost" size="xs" disabled={p.loadingMoreHistory} onClick={ctl.triggerLoadOlder}>
                {p.loadingMoreHistory ? tr("common.loading") : tr("coordinator.chatLoadOlder")}
              </Button>
            </div>
          )}
          <AgentChatTimelineFeed p={p} ctl={ctl} />
          {ctl.isRunning && (
            <ChiefLiveTurnBubble liveTurn={ctl.activeLiveTurn} fallbackTurnId={ctl.runningTurnId || null} startedAtMs={ctl.runningStartedAtMs} onCancel={ctl.handleCancel} />
          )}
          <div ref={ctl.scrollEndRef} />
        </div>
      </div>
      <div className="shrink-0 border-t border-border-subtle bg-surface/95 px-4 sm:px-6 py-3">
        <div className="mx-auto w-full max-w-[820px] space-y-2">
          <ChatLiveAgentsDock
            status={p.coordStatus ?? null} runners={ctl.runnerList} defaultProfile={p.defaultProfile}
            autonomy={p.autonomy} enabled={p.enabled} isError={p.coordIsError} busyAction={p.busyAction}
            initialExpanded={p.initialDockExpanded} initialLogDispatchId={p.initialLogDispatchId}
            initialLogs={p.initialLogs} onOpenSettings={openGlobalSettings}
            onOpenTask={ctl.openTask} onApprove={p.onApproveDispatches} onSkip={p.onSkipDispatches}
            onStopDispatch={p.onStopDispatch} onRetryDispatch={p.onRetryDispatch}
            onResumeDispatch={p.onResumeDispatch} onRefreshPlan={p.onRefreshPlan} onSetMode={p.onSetMode}
          />
          <AgentChatComposer
            value={ctl.draft} onChange={ctl.setDraft} onSubmit={() => ctl.sendInstruction(ctl.draft)}
            onAbort={ctl.handleCancel ? () => void ctl.handleCancel?.(ctl.runningTurnId) : undefined}
            running={ctl.isRunning} disabled={!p.enabled} textareaRef={ctl.textareaRef}
            placeholder={ph} leftToolbar={<ChatComposerToolbar p={p} ctl={ctl} />}
          />
        </div>
      </div>
    </div>
  );
}

export function AgentChatOverlayView(p: ViewProps) {
  const tr = useT();
  const ctl = useAgentChatController(p);
  const isStageHosted = p.layout !== undefined;
  return (
    <div
      role="dialog" aria-modal={ctl.chatLayout === "expanded" ? "true" : "false"} aria-label={tr("nav.chatAgent")}
      data-agent-chat-overlay="true"
      data-chat-layout={ctl.chatLayout}
      onClick={(e) => e.stopPropagation()}
      className={cn(
        "flex h-full w-full flex-col overflow-hidden transition-[max-width] duration-200",
        isStageHosted
          ? "w-full"
          : ctl.chatLayout === "drawer"
            ? cn("ml-auto border-l border-border-subtle/80 bg-surface", ctl.sessionsOpen ? "max-w-[980px]" : "max-w-[780px]")
            : cn("mx-auto", ctl.sessionsOpen ? "max-w-[1220px]" : "max-w-[1040px]"),
      )}
    >
      <AgentChatHeader p={p} ctl={ctl} />
      {ctl.showIntake && p.onEnqueueIntake && (
        <ScrollFade className="min-h-0 flex-1 overflow-y-auto bg-canvas/25 p-4 sm:p-5">
          <CoordinatorIntakePanel
            jobs={p.intakeJobs ?? []}
            enabled={p.enabled}
            busyAction={p.busyAction}
            onEnqueue={p.onEnqueueIntake}
            onOpenTask={ctl.openTask}
          />
        </ScrollFade>
      )}
      <div hidden={ctl.showIntake} className={cn(
        "min-h-0 min-w-0 flex-1 flex-col overflow-hidden lg:flex-row",
        !ctl.showIntake && "flex",
      )}>
        {ctl.sessionsOpen && (
          <ChatSessionsRail
            sessions={p.sessions}
            activeSessionId={ctl.activeSession?.id ?? null}
            selectedSessionId={p.selectedSessionId}
            sessionTitles={ctl.sessionTitles}
            onSelectSession={p.onSelectSession}
            onNewSession={ctl.startNewSession}
            newSessionDisabled={!p.enabled || ctl.isBusy}
          />
        )}
        <AgentChatMainColumn p={p} ctl={ctl} />
      </div>
    </div>
  );
}

export function AgentChatOverlay(p: {
  isLive: boolean; draft?: string; onDraftChange?: (next: string) => void;
  initialSettingsOpen?: boolean; initialSettingsSection?: ChatSettingsSection;
  layout?: "drawer" | "expanded"; onLayoutChange?: (next: "drawer" | "expanded") => void;
  onSessionsOpenChange?: (open: boolean) => void;
  onMinimize?: () => void; onStreamingChange?: (streaming: boolean) => void;
  onClose: () => void; onOpenEntity: (code: string) => void;
}) {
  const coord = useCoordinator(p.isLive);
  const chief = useChiefCoordinator(p.isLive, { streamEnabled: true, loadHistory: true, loadIntake: true });
  const autonomyCtl = useCoordinatorAutonomy(p.isLive);
  React.useEffect(() => { chief.markRead(); }, [chief.markRead]);
  return (
    <AgentChatOverlayView
      chiefStatus={chief.chiefStatus} historySession={chief.historySession} sessions={chief.sessions}
      selectedSessionId={chief.selectedSessionId} onSelectSession={chief.setSelectedSessionId}
      cards={chief.cards} cardsStateDigest={chief.cardsStateDigest} chatEntries={chief.chatEntries}
      intakeJobs={chief.intakeJobs} onEnqueueIntake={chief.enqueueIntake}
      expiredCardIds={chief.expiredCardIds} coordStatus={coord.status} coordIsError={coord.isError}
      runners={coord.runners} defaultProfile={coord.defaultProfile} chiefProfile={chief.chiefProfile}
      intakeProfile={chief.intakeProfile} onChangeChiefProfile={chief.setChiefProfile}
      onChangeIntakeProfile={chief.setIntakeProfile} enabled={p.isLive}
      busyAction={chief.busyAction || coord.busyAction || autonomyCtl.busyAction}
      runningSinceMs={chief.runningSinceMs} liveTurn={chief.liveTurn} liveTurns={chief.liveTurns}
      historyLoading={chief.historyLoading} hasMoreHistory={chief.hasMoreHistory}
      loadingMoreHistory={chief.loadingMoreHistory} onLoadOlderHistory={chief.loadOlderHistory}
      initialSettingsOpen={p.initialSettingsOpen}
      initialSettingsSection={p.initialSettingsSection} draft={p.draft} onDraftChange={p.onDraftChange}
      layout={p.layout} onLayoutChange={p.onLayoutChange} onSessionsOpenChange={p.onSessionsOpenChange}
      autonomy={autonomyCtl.autonomy} onSetControlLevel={autonomyCtl.setControlLevel}
      onUpdateAutonomy={autonomyCtl.updateAutonomy} onOverrideGateDecision={autonomyCtl.overrideDecision}
      onVetoMerge={autonomyCtl.vetoMerge} onUndoMerge={autonomyCtl.undoMerge}
      onSetMode={coord.setMode} onRefreshPlan={coord.refreshPlan} onStopAll={coord.stopAll}
      onApproveDispatches={coord.approveSelections} onSkipDispatches={coord.skipDispatches}
      onStopDispatch={coord.stopDispatch} onRetryDispatch={coord.retryDispatch}
      onResumeDispatch={chief.resumeDispatch} onSaveRunners={coord.saveRunners}
      onDryRun={coord.dryRunRunner} onWake={chief.wakeChief} onAbortWake={chief.abortWake}
      onCancelTurn={chief.cancelTurn} onResetSession={chief.resetSession}
      onDecideCard={chief.decideCard} onRebuildExpiredCard={chief.rebuildExpiredCard}
      onMinimize={p.onMinimize} onStreamingChange={p.onStreamingChange}
      onOpenTask={p.onOpenEntity} onClose={p.onClose}
    />
  );
}
