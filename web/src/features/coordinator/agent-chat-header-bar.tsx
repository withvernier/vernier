import {
  History,
  Inbox,
  ListChecks,
  Maximize2,
  MessageSquare,
  Minimize2,
  Minus,
  Plus,
} from "lucide-react";
import * as React from "react";
import { Button } from "@/components/ui/button";
import { OverlayHeader } from "@/components/ui/overlay-shell";
import { Tooltip } from "@/components/ui/tooltip";
import { useT } from "@/lib/i18n";
import { AgentChatHeaderMeta } from "./agent-chat-context-health";
import type {
  CoordinatorChiefStatusResponse,
  CoordinatorSessionView,
} from "./types";

export interface AgentChatHeaderBarProps {
  viewedSession: CoordinatorSessionView | null | undefined;
  chiefSettings?: CoordinatorChiefStatusResponse["settings"] | null;
  selectedSessionId: number | null;
  sessionsCount: number;
  sessionsOpen: boolean;
  onToggleSessions: () => void;
  onlyCards: boolean;
  onToggleOnlyCards: () => void;
  pendingCardsCount: number;
  showIntake: boolean;
  canShowIntake: boolean;
  onToggleIntake: () => void;
  chatLayout: "drawer" | "expanded";
  onToggleChatLayout: () => void;
  isViewingHistory: boolean;
  isRunning: boolean;
  isBusy: boolean;
  enabled: boolean;
  onStartNewSession: () => void;
  onMinimize?: () => void;
  onClose: () => void;
}

const ACTION_TRANSITION_CLS =
  "transition-colors duration-150 motion-reduce:transition-none";

function HeaderFeedControls(
  p: Pick<
    AgentChatHeaderBarProps,
    | "sessionsCount"
    | "sessionsOpen"
    | "onToggleSessions"
    | "onlyCards"
    | "onToggleOnlyCards"
    | "pendingCardsCount"
    | "showIntake"
    | "canShowIntake"
    | "onToggleIntake"
    | "isBusy"
    | "enabled"
    | "onStartNewSession"
  >,
) {
  const tr = useT();
  const decisionsLabel = p.onlyCards
    ? tr("coordinator.chatOnlyDecisions")
    : tr("coordinator.chatDecisions");

  return (
    <>
      <Button
        variant={p.sessionsOpen ? "secondary" : "ghost"}
        size="xs"
        aria-pressed={p.sessionsOpen}
        aria-label={tr("coordinator.chatSessionsTitle")}
        data-agent-chat-toggle-sessions="true"
        onClick={p.onToggleSessions}
        className={ACTION_TRANSITION_CLS}
      >
        <History className="size-3" />
        <span className="hidden sm:inline">
          {tr("coordinator.chatSessionsTitle")}
        </span>
        {p.sessionsCount > 0 && (
          <span className="font-mono text-[10px] text-muted-foreground tabular-nums">
            {p.sessionsCount}
          </span>
        )}
      </Button>
      {!p.sessionsOpen && (
        <Tooltip content={tr("coordinator.chatNewSession")}>
          <Button
            variant="ghost"
            size="icon-sm"
            disabled={!p.enabled || p.isBusy}
            aria-label={tr("coordinator.chatNewSession")}
            data-agent-chat-new-session="true"
            onClick={p.onStartNewSession}
            className={`size-7 rounded-lg ${ACTION_TRANSITION_CLS}`}
          >
            <Plus className="size-3.5" />
          </Button>
        </Tooltip>
      )}
      <Button
        variant={p.onlyCards ? "secondary" : "ghost"}
        size="xs"
        aria-pressed={p.onlyCards}
        aria-label={decisionsLabel}
        data-agent-chat-cards-filter="true"
        onClick={p.onToggleOnlyCards}
        className={ACTION_TRANSITION_CLS}
      >
        <ListChecks className="size-3" />
        <span className="hidden sm:inline">{decisionsLabel}</span>
        {p.pendingCardsCount > 0 && (
          <span className="font-mono text-[10px] text-info-fg tabular-nums">
            {p.pendingCardsCount}
          </span>
        )}
      </Button>
      {p.canShowIntake && (
        <Button
          variant={p.showIntake ? "secondary" : "ghost"}
          size="xs"
          aria-pressed={p.showIntake}
          aria-label={tr("coordinator.tabIntake")}
          data-agent-chat-toggle-intake="true"
          onClick={p.onToggleIntake}
          className={ACTION_TRANSITION_CLS}
        >
          <Inbox className="size-3" />
          <span className="hidden sm:inline">{tr("coordinator.tabIntake")}</span>
        </Button>
      )}
    </>
  );
}

function HeaderWindowControls(
  p: Pick<
    AgentChatHeaderBarProps,
    "chatLayout" | "onToggleChatLayout" | "onMinimize"
  >,
) {
  const tr = useT();
  const layoutLabel =
    p.chatLayout === "drawer"
      ? tr("coordinator.chatExpandLayout")
      : tr("coordinator.chatCollapseLayout");

  return (
    <>
      <span
        aria-hidden="true"
        className="hidden sm:inline-block mx-0.5 h-3.5 w-px bg-border-subtle"
      />
      <Tooltip content={layoutLabel}>
        <Button
          variant="ghost"
          size="icon-sm"
          aria-pressed={p.chatLayout === "expanded"}
          aria-label={layoutLabel}
          data-chat-layout-toggle="true"
          onClick={p.onToggleChatLayout}
          className={`size-7 rounded-lg ${ACTION_TRANSITION_CLS}`}
        >
          {p.chatLayout === "drawer" ? (
            <Maximize2 className="size-3.5" />
          ) : (
            <Minimize2 className="size-3.5" />
          )}
        </Button>
      </Tooltip>
      {p.onMinimize && (
        <Tooltip content={tr("common.collapse")}>
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={tr("common.collapse")}
            data-chat-minimize="true"
            onClick={p.onMinimize}
            className={`size-7 rounded-lg ${ACTION_TRANSITION_CLS}`}
          >
            <Minus className="size-3.5" />
          </Button>
        </Tooltip>
      )}
    </>
  );
}

export function AgentChatHeaderBar(p: AgentChatHeaderBarProps) {
  const tr = useT();
  return (
    <OverlayHeader
      icon={<MessageSquare className="size-4 text-foreground" />}
      title={tr("nav.chatAgent")}
      meta={
        <AgentChatHeaderMeta
          session={p.viewedSession}
          settings={p.chiefSettings}
          selectedSessionId={p.selectedSessionId}
          isViewingHistory={p.isViewingHistory}
          isRunning={p.isRunning}
          enabled={p.enabled}
          disabled={p.isBusy}
          onResetSession={p.onStartNewSession}
        />
      }
      actions={
        <>
          <HeaderFeedControls {...p} />
          <HeaderWindowControls {...p} />
        </>
      }
      onClose={p.onClose}
    />
  );
}

export function AgentChatArchiveBanner({
  selectedSessionId,
  onBackToActive,
}: {
  selectedSessionId: number | null;
  onBackToActive: () => void;
}) {
  const tr = useT();
  return (
    <div
      data-agent-chat-archive-banner="true"
      className="shrink-0 flex items-center justify-between gap-2 border-b border-border-subtle bg-surface-subtle/45 px-5 py-1.5 text-[11.5px] text-muted-foreground desk-flow-enter motion-reduce:animate-none"
    >
      <span>
        {tr("coordinator.chatViewingArchive", { id: selectedSessionId ?? 0 })}
      </span>
      <Button variant="outline" size="xs" onClick={onBackToActive}>
        {tr("coordinator.chatBackToActive")}
      </Button>
    </div>
  );
}
