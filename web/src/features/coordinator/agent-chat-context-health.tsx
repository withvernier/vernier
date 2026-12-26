import { AlertTriangle, ChevronDown, RotateCcw } from "lucide-react";
import * as React from "react";
import { Status } from "@/components/dice/status";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { CopyChip } from "@/components/ui/copy-chip";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { Tooltip } from "@/components/ui/tooltip";
import { cn } from "@/lib/cn";
import { useLocale, useT } from "@/lib/i18n";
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
    return (
      <span
        data-agent-chat-context-health="healthy"
        data-context-utilization-pct={health.utilizationPct}
        aria-label={tr("coordinator.contextHealth.ariaLabel")}
        title={`${tr("coordinator.contextHealth.healthy")} · ${tooltipText}`}
        className={cn("sr-only", className)}
      >
        {`${health.turnCount}/${health.maxTurns}`}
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
      className={cn("inline-flex shrink-0 items-center gap-1", className)}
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
  initialPopoverOpen?: boolean;
  onResetSession: () => void;
}

export function SessionDetailsPopoverBody({
  session,
  statusText,
  turnsLabel,
  healthLabel,
  tokenPair,
  isViewingHistory,
  isRunning,
  enabled,
  disabled,
  onReset,
}: {
  session: CoordinatorSessionView;
  statusText: string;
  turnsLabel: string;
  healthLabel: string | null;
  tokenPair: string;
  isViewingHistory: boolean;
  isRunning: boolean;
  enabled: boolean;
  disabled: boolean;
  onReset: () => void;
}) {
  const tr = useT();
  const [locale] = useLocale();
  const isRu = locale === "ru";

  return (
    <div data-agent-chat-session-popover="true" className="space-y-2.5">
      <div className="flex items-center justify-between gap-2">
        <Status variant={isRunning ? "info" : "neutral"} ping={isRunning} className="whitespace-nowrap shrink-0">
          {statusText}
        </Status>
        {session.profile_id && (
          <Badge variant="neutral" mono className="h-5 px-1.5 text-[10.5px]">
            {session.profile_id}
          </Badge>
        )}
      </div>

      <dl className="divide-y divide-border-subtle/70 text-[11.5px]">
        {turnsLabel && (
          <div className="flex items-center justify-between gap-2 py-1.5">
            <dt className="text-muted-foreground">{isRu ? "Ходы" : "Turns"}</dt>
            <dd className="flex items-center gap-1.5 font-mono text-foreground tabular-nums">
              <span>{turnsLabel}</span>
              {healthLabel && (
                <span className="font-sans text-[10.5px] text-muted-foreground">
                  · {healthLabel}
                </span>
              )}
            </dd>
          </div>
        )}
        {tokenPair && (
          <div className="flex items-center justify-between gap-2 py-1.5">
            <dt className="text-muted-foreground">{isRu ? "Токены" : "Tokens"}</dt>
            <dd className="font-mono text-foreground tabular-nums">{tokenPair}</dd>
          </div>
        )}
        {session.cli_session_id && (
          <div className="flex items-center justify-between gap-2 py-1.5">
            <dt className="shrink-0 text-muted-foreground">
              {isRu ? "Сессия CLI" : "CLI session"}
            </dt>
            <dd className="min-w-0">
              <CopyChip
                value={session.cli_session_id}
                display={session.cli_session_id.slice(0, 18)}
              />
            </dd>
          </div>
        )}
      </dl>

      {!isViewingHistory && (
        <div className="border-t border-border-subtle/70 pt-2">
          <Button
            type="button"
            variant="outline"
            size="xs"
            disabled={!enabled || disabled}
            data-agent-chat-session-popover-reset="true"
            onClick={onReset}
            className="w-full justify-center gap-1.5"
          >
            <RotateCcw className="size-3 shrink-0" aria-hidden="true" />
            <span>{tr("coordinator.contextHealth.resetAction")}</span>
          </Button>
        </div>
      )}
    </div>
  );
}

function SessionStatusPopover({
  session,
  settings,
  statusText,
  isViewingHistory,
  isRunning,
  enabled,
  disabled,
  initialOpen = false,
  onResetSession,
}: {
  session: CoordinatorSessionView | null | undefined;
  settings?: Pick<CoordinatorChiefSettingsView, "max_turns_per_session"> | null;
  statusText: string;
  isViewingHistory: boolean;
  isRunning: boolean;
  enabled: boolean;
  disabled: boolean;
  initialOpen?: boolean;
  onResetSession: () => void;
}) {
  const tr = useT();
  const [open, setOpen] = React.useState(initialOpen);
  const health = React.useMemo(
    () => (isViewingHistory ? null : evaluateContextHealth(session, settings)),
    [isViewingHistory, session, settings],
  );

  const hasTokens = Boolean(session && (session.tokens_in > 0 || session.tokens_out > 0));
  const tokenPair = session && hasTokens ? formatTokenPair(session.tokens_in, session.tokens_out) : "";
  const turnsLabel = health
    ? `${health.turnCount}/${health.maxTurns}`
    : session
      ? formatSessionTurns(session.turn_count)
      : "";
  const cliRef = session?.cli_session_id ? `cli:${session.cli_session_id}` : "";
  const triggerTitle = [statusText, turnsLabel, tokenPair, cliRef].filter(Boolean).join(" · ");

  if (!session) {
    return (
      <Status
        variant={isRunning ? "info" : "neutral"}
        ping={isRunning}
        className="whitespace-nowrap shrink-0"
      >
        {statusText}
      </Status>
    );
  }

  const healthLabel = health
    ? health.status === "healthy"
      ? tr("coordinator.contextHealth.healthy")
      : health.status === "aging"
        ? tr("coordinator.contextHealth.aging", { pct: health.utilizationPct })
        : tr("coordinator.contextHealth.compactRecommended", { pct: health.utilizationPct })
    : null;

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        type="button"
        data-agent-chat-session-trigger="true"
        data-agent-chat-cli-session={cliRef || undefined}
        title={triggerTitle}
        aria-label={tr("coordinator.contextHealth.ariaLabel")}
        className="inline-flex shrink-0 whitespace-nowrap items-center rounded-md outline-none focus-visible:ring-2 focus-visible:ring-border-strong cursor-pointer"
      >
        <Status
          variant={isRunning ? "info" : "neutral"}
          ping={isRunning}
          className="whitespace-nowrap shrink-0 transition-colors hover:border-border-strong"
        >
          <span className="inline-flex items-center gap-1 whitespace-nowrap">
            <span>{statusText}</span>
            <ChevronDown
              className={cn("size-2.5 shrink-0 opacity-60 transition-transform", open && "rotate-180")}
              aria-hidden="true"
            />
          </span>
        </Status>
      </PopoverTrigger>
      <PopoverContent
        side="bottom"
        align="start"
        className="w-72 p-3"
      >
        <SessionDetailsPopoverBody
          session={session}
          statusText={statusText}
          turnsLabel={turnsLabel}
          healthLabel={healthLabel}
          tokenPair={tokenPair}
          isViewingHistory={isViewingHistory}
          isRunning={isRunning}
          enabled={enabled}
          disabled={disabled}
          onReset={() => {
            setOpen(false);
            onResetSession();
          }}
        />
      </PopoverContent>
    </Popover>
  );
}

export function AgentChatHeaderMeta({
  session,
  settings,
  selectedSessionId,
  isViewingHistory,
  isRunning,
  enabled,
  disabled,
  initialPopoverOpen = false,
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

  return (
    <>
      {statusText && (
        <SessionStatusPopover
          session={session}
          settings={settings}
          statusText={statusText}
          isViewingHistory={isViewingHistory}
          isRunning={isRunning}
          enabled={enabled}
          disabled={disabled}
          initialOpen={initialPopoverOpen}
          onResetSession={onResetSession}
        />
      )}
      {!isViewingHistory && (
        <AgentChatContextHealth
          session={session}
          settings={settings}
          isViewingHistory={isViewingHistory}
          enabled={enabled}
          disabled={disabled}
          onResetSession={onResetSession}
        />
      )}
    </>
  );
}
