import { MessageSquare } from "lucide-react";
import * as React from "react";
import { Badge } from "@/components/ui/badge";
import { Kbd } from "@/components/ui/kbd";
import { Tooltip } from "@/components/ui/tooltip";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import { getTotalActiveRuns } from "./types";
import { useCoordinatorUIStore } from "./ui-store";
import { useChiefCoordinatorBadge } from "./use-chief-coordinator";
import { useCoordinator } from "./use-coordinator";

export interface FloatingChatFabViewProps {
  visible?: boolean;
  minimized?: boolean;
  activeRunsCount: number;
  stalledCount?: number;
  hasError?: boolean;
  isBreakerPaused?: boolean;
  pendingDecisionsCount: number;
  isStreaming?: boolean;
  onClick: () => void;
  className?: string;
}

export function FloatingChatFabView({
  visible = true,
  minimized = false,
  activeRunsCount,
  stalledCount = 0,
  hasError = false,
  isBreakerPaused = false,
  pendingDecisionsCount,
  isStreaming = false,
  onClick,
  className,
}: FloatingChatFabViewProps) {
  const t = useT();
  if (!visible) return null;

  const liveVariant = hasError
    ? "danger"
    : stalledCount > 0 || isBreakerPaused
      ? "warning"
      : "success";
  const dotClass = hasError
    ? "bg-danger-fg"
    : stalledCount > 0 || isBreakerPaused
      ? "bg-warning-fg"
      : "bg-success-fg";
  const tooltipParts = [t("nav.chatAgentTooltip")];
  if (activeRunsCount > 0) {
    tooltipParts.push(t("nav.chatActiveRunsTooltip", { count: activeRunsCount }));
  }
  if (isStreaming) {
    tooltipParts.push(t("coordinator.chatStatusThinking"));
  }

  return (
    <div
      data-floating-chat-fab-wrap="true"
      className={cn(
        "pointer-events-none fixed bottom-4 right-4 sm:bottom-5 sm:right-5 z-30 flex items-center",
        className,
      )}
    >
      <Tooltip content={tooltipParts.join(" · ")}>
        <button
          type="button"
          aria-label={t("nav.chatAgent")}
          aria-pressed={minimized}
          data-floating-chat-fab="true"
          data-floating-chat-fab-minimized={minimized ? "true" : "false"}
          data-floating-chat-fab-streaming={isStreaming ? "true" : "false"}
          onClick={onClick}
          className={cn(
            "pointer-events-auto inline-flex h-11 items-center gap-2 rounded-full px-3.5",
            "border border-border-strong/75 bg-surface/95 text-[12.5px] font-medium text-foreground",
            "backdrop-blur-md shadow-[0_12px_32px_-10px_oklch(0_0_0/24%),0_2px_8px_-2px_oklch(0_0_0/10%)]",
            "dark:bg-surface/90 dark:shadow-[0_16px_40px_-10px_oklch(0_0_0/70%),0_2px_10px_-2px_oklch(0_0_0/45%)]",
            "transition-[transform,box-shadow,border-color,background-color] duration-150 cursor-pointer outline-none",
            "hover:border-border-strong hover:bg-surface hover:shadow-[0_16px_38px_-10px_oklch(0_0_0/30%)]",
            "focus-visible:ring-2 focus-visible:ring-[var(--ring)] active:scale-[0.97]",
            minimized && "border-info-fg/60 ring-1 ring-info-fg/25",
          )}
        >
          <span className="relative inline-flex items-center justify-center">
            <MessageSquare className="size-4 shrink-0 text-foreground" />
            {isStreaming && (
              <span
                aria-hidden="true"
                data-floating-chat-fab-stream-dot="true"
                className="absolute -right-1 -top-1 size-2 rounded-full bg-info-fg animate-pulse ring-2 ring-surface"
              />
            )}
          </span>
          <span className="whitespace-nowrap">{t("nav.chat")}</span>
          {isStreaming && (
            <Badge
              variant="info"
              data-floating-chat-fab-stream-badge="true"
              className="h-5 gap-1 px-1.5 py-0 text-[10px] leading-none"
            >
              <span aria-hidden="true" className="size-1.5 rounded-full bg-info-fg animate-pulse" />
              <span className="hidden sm:inline">{t("coordinator.chatStatusThinking")}</span>
            </Badge>
          )}
          {activeRunsCount > 0 && (
            <Badge
              variant={liveVariant}
              mono
              data-floating-chat-fab-runs={activeRunsCount}
              className="h-5 gap-1 px-1.5 py-0 text-[10.5px] leading-none"
            >
              <span
                aria-hidden="true"
                className={cn(
                  "size-1.5 rounded-full",
                  dotClass,
                  !hasError && !isBreakerPaused && "animate-pulse",
                )}
              />
              {activeRunsCount}
            </Badge>
          )}
          {pendingDecisionsCount > 0 && (
            <Badge
              variant="info"
              mono
              data-floating-chat-fab-decisions={pendingDecisionsCount}
              className="h-5 px-1.5 py-0 text-[10.5px] leading-none"
            >
              {pendingDecisionsCount}
            </Badge>
          )}
          <Kbd className="hidden sm:inline-flex ml-0.5">M</Kbd>
        </button>
      </Tooltip>
    </div>
  );
}

export interface FloatingChatFabProps {
  isLive: boolean;
  activeRunsCount: number;
  isOpen: boolean;
  minimized: boolean;
  isStreaming?: boolean;
  onOpen: () => void;
}

export function FloatingChatFab({
  isLive,
  activeRunsCount,
  isOpen,
  minimized,
  isStreaming = false,
  onOpen,
}: FloatingChatFabProps) {
  const chiefUnreadCount = useCoordinatorUIStore((s) => s.chiefUnreadCount);
  const coord = useCoordinator(isLive, { loadRunners: false });
  const chief = useChiefCoordinatorBadge(isLive);

  const visible = !isOpen || minimized;
  const totalActiveRuns = Math.max(activeRunsCount, getTotalActiveRuns(coord.status));
  const pendingDecisionsCount = Math.max(chiefUnreadCount, chief.pendingCards);
  const stalledCount = coord.status?.stalled_count ?? 0;
  const hasError = Boolean(isLive && (coord.isError || coord.status?.config_error?.trim()));
  const isBreakerPaused = Boolean(isLive && coord.status?.paused_by_breaker);
  const effectiveStreaming = Boolean(
    isStreaming || (isLive && chief.chiefStatus?.latest_turn?.status === "running"),
  );

  return (
    <FloatingChatFabView
      visible={visible}
      minimized={minimized}
      activeRunsCount={totalActiveRuns}
      stalledCount={stalledCount}
      hasError={hasError}
      isBreakerPaused={isBreakerPaused}
      pendingDecisionsCount={pendingDecisionsCount}
      isStreaming={effectiveStreaming}
      onClick={onOpen}
    />
  );
}
