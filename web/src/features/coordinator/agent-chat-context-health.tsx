import { AlertTriangle, RotateCcw } from "lucide-react";
import * as React from "react";
import { Status } from "@/components/dice/status";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { CopyChip } from "@/components/ui/copy-chip";
import { Tooltip } from "@/components/ui/tooltip";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import { formatSessionTurns } from "./agent-chat-sessions-rail";
import type { CoordinatorChiefSettingsView, CoordinatorSessionView } from "./types";

export const DEFAULT_CHIEF_MAX_TOKENS = 200_000;
export const DEFAULT_CHIEF_MAX_TURNS = 20;

export type ContextHealthStatus = "healthy" | "aging" | "compact_recommended";

export interface ContextHealthSummary {
  status: ContextHealthStatus;
  tokensUsed: number;
  maxTokens: number;
  tokenPct: number;
  turnCount: number;
  maxTurns: number;
  turnPct: number;
  utilizationPct: number;
}

export function formatTokenPair(tokensIn: number, tokensOut: number): string {
  const fmt = (n: number) => (n >= 1000 ? `${(n / 1000).toFixed(1)}k` : `${n}`);
  return `${fmt(tokensIn)}↑/${fmt(tokensOut)}↓`;
}

export function formatCompactTokenCount(tokens: number): string {
  const safe = Math.max(0, Math.round(tokens));
  if (safe >= 1000) return `${(safe / 1000).toFixed(safe >= 10_000 ? 0 : 1)}k`;
  return `${safe}`;
}

export function evaluateContextHealth(
  session: CoordinatorSessionView | null | undefined,
  settings?: Pick<CoordinatorChiefSettingsView, "max_turns_per_session"> | null,
  maxTokensOverride?: number,
): ContextHealthSummary | null {
  if (!session) return null;
  const tokensUsed = Math.max(0, (session.tokens_in ?? 0) + (session.tokens_out ?? 0));
  const maxTokens =
    maxTokensOverride && maxTokensOverride > 0 ? maxTokensOverride : DEFAULT_CHIEF_MAX_TOKENS;
  const turnCount = Math.max(0, session.turn_count ?? 0);
  const maxTurns =
    settings?.max_turns_per_session && settings.max_turns_per_session > 0
      ? settings.max_turns_per_session
      : DEFAULT_CHIEF_MAX_TURNS;

  const tokenPct = Math.min(100, Math.round((tokensUsed / maxTokens) * 100));
  const turnPct = Math.min(100, Math.round((turnCount / maxTurns) * 100));
  const utilizationPct = Math.max(tokenPct, turnPct);

  let status: ContextHealthStatus = "healthy";
  if (
    session.status === "compacted" ||
    utilizationPct >= 80 ||
    turnCount >= maxTurns ||
    tokensUsed >= maxTokens
  ) {
    status = "compact_recommended";
  } else if (utilizationPct >= 55) {
    status = "aging";
  }

  return {
    status,
    tokensUsed,
    maxTokens,
    tokenPct,
    turnCount,
    maxTurns,
    turnPct,
    utilizationPct,
  };
}

export interface AgentChatContextHealthProps {
  session: CoordinatorSessionView | null | undefined;
  settings?: Pick<CoordinatorChiefSettingsView, "max_turns_per_session"> | null;
  isViewingHistory?: boolean;
  enabled?: boolean;
  disabled?: boolean;
  maxTokens?: number;
  onResetSession?: () => void;
  className?: string;
}

export function AgentChatContextHealth({
  session,
  settings,
  isViewingHistory = false,
  enabled = true,
  disabled = false,
  maxTokens,
  onResetSession,
  className,
}: AgentChatContextHealthProps) {
  const tr = useT();
  const health = React.useMemo(
    () => (isViewingHistory ? null : evaluateContextHealth(session, settings, maxTokens)),
    [isViewingHistory, session, settings, maxTokens],
  );

  if (!health || !session) return null;

  const tooltipText = tr("coordinator.contextHealth.tooltip", {
    turns: health.turnCount,
    maxTurns: health.maxTurns,
    tokens: formatCompactTokenCount(health.tokensUsed),
    maxTokens: formatCompactTokenCount(health.maxTokens),
    pct: health.utilizationPct,
  });

  if (health.status === "healthy") {
    const compactText = [
      `${health.turnCount}/${health.maxTurns}`,
      health.tokensUsed > 0 ? formatTokenPair(session.tokens_in, session.tokens_out) : "",
    ]
      .filter(Boolean)
      .join(" · ");

    return (
      <span
        data-agent-chat-context-health="healthy"
        data-context-utilization-pct={health.utilizationPct}
        aria-label={tr("coordinator.contextHealth.ariaLabel")}
        title={`${tr("coordinator.contextHealth.healthy")} · ${tooltipText}`}
        className={cn(
          "hidden sm:inline-flex items-center gap-1.5 font-mono text-[11px] text-muted-foreground tabular-nums",
          className,
        )}
      >
        <span>{compactText}</span>
      </span>
    );
  }

  const isCompactRecommended = health.status === "compact_recommended";
  const badgeVariant = isCompactRecommended ? "danger" : "warning";
  const badgeLabel = isCompactRecommended
    ? tr("coordinator.contextHealth.compactRecommended", { pct: health.utilizationPct })
    : tr("coordinator.contextHealth.aging", { pct: health.utilizationPct });

  return (
    <span
      data-agent-chat-context-health={health.status}
      data-context-utilization-pct={health.utilizationPct}
      aria-label={tr("coordinator.contextHealth.ariaLabel")}
      className={cn("inline-flex items-center gap-1", className)}
    >
      <Tooltip content={tooltipText}>
        <Badge variant={badgeVariant} mono className="h-5 gap-1 px-1.5 text-[10.5px]">
          <AlertTriangle className="size-3 shrink-0" aria-hidden="true" />
          <span>{badgeLabel}</span>
          <span className="hidden md:inline opacity-80">
            {health.turnCount}/{health.maxTurns}
          </span>
        </Badge>
      </Tooltip>
      {onResetSession && (
        <Tooltip content={tr("coordinator.contextHealth.resetAction")}>
          <Button
            type="button"
            variant={isCompactRecommended ? "outline" : "ghost"}
            size="xs"
            disabled={!enabled || disabled}
            aria-label={tr("coordinator.contextHealth.resetAction")}
            data-agent-chat-context-reset="true"
            onClick={onResetSession}
            className="h-5 gap-1 rounded-md px-1.5 text-[10.5px]"
          >
            <RotateCcw className="size-3 shrink-0" aria-hidden="true" />
            <span className="hidden sm:inline">{tr("coordinator.contextHealth.resetAction")}</span>
          </Button>
        </Tooltip>
      )}
    </span>
  );
}

export interface AgentChatHeaderMetaProps {
  session: CoordinatorSessionView | null | undefined;
  settings?: Pick<CoordinatorChiefSettingsView, "max_turns_per_session"> | null;
  selectedSessionId: number | null;
  isViewingHistory: boolean;
  isRunning: boolean;
  enabled: boolean;
  disabled: boolean;
  onResetSession: () => void;
}

export function AgentChatHeaderMeta({
  session,
  settings,
  selectedSessionId,
  isViewingHistory,
  isRunning,
  enabled,
  disabled,
  onResetSession,
}: AgentChatHeaderMetaProps) {
  const tr = useT();
  const statusText = isViewingHistory
    ? tr("coordinator.chatStatusArchive", { id: selectedSessionId ?? 0 })
    : isRunning
      ? tr("coordinator.chatStatusThinking")
      : session?.status === "active"
        ? tr("coordinator.chiefSessionActive")
        : null;

  const historyMeta =
    isViewingHistory && session
      ? [
          formatSessionTurns(session.turn_count),
          session.tokens_in > 0 || session.tokens_out > 0
            ? formatTokenPair(session.tokens_in, session.tokens_out)
            : "",
        ]
          .filter(Boolean)
          .join(" · ")
      : "";

  return (
    <>
      {statusText && (
        <Status variant={isRunning ? "info" : "neutral"} ping={isRunning}>
          {statusText}
        </Status>
      )}
      {isViewingHistory ? (
        historyMeta ? (
          <span className="sr-only sm:not-sr-only font-mono text-[11px] text-muted-foreground">
            {historyMeta}
          </span>
        ) : null
      ) : (
        <AgentChatContextHealth
          session={session}
          settings={settings}
          isViewingHistory={isViewingHistory}
          enabled={enabled}
          disabled={disabled}
          onResetSession={onResetSession}
        />
      )}
      {session?.cli_session_id && (
        <CopyChip
          className="hidden xl:inline-flex"
          value={session.cli_session_id}
          display={`cli:${session.cli_session_id.slice(0, 14)}`}
        />
      )}
    </>
  );
}
