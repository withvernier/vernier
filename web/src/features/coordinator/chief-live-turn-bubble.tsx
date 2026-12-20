import {
  AlertCircle,
  Bot,
  Check,
  ChevronDown,
  ChevronRight,
  Loader2,
  Sparkles,
  Square,
  Wrench,
} from "lucide-react";
import * as React from "react";
import remend, { isWithinCodeBlock, type RemendHandler } from "remend";
import { Button } from "@/components/ui/button";
import { MarkdownProse } from "@/components/ui/markdown";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import { cn } from "@/lib/cn";
import { t, useT } from "@/lib/i18n";
import { useScrollFadeCallback } from "@/lib/use-scroll-fade";
import type {
  ChiefLivePhase,
  ChiefLiveStep,
  ChiefLiveTurnState,
  ChiefLiveUsage,
} from "./chief-stream-reducer";
import type { ChiefChatEntry } from "./types";

export function isScrollNearBottom(
  el: Pick<HTMLElement, "scrollHeight" | "scrollTop" | "clientHeight">,
  thresholdPx = 120,
): boolean {
  return el.scrollHeight - el.scrollTop - el.clientHeight < thresholdPx;
}

export function resolveLiveChatTurn(params: {
  chatEntries: ChiefChatEntry[];
  liveTurn?: ChiefLiveTurnState | null;
  busyAction: string | null;
  runningSinceMs?: number | null;
  isViewingHistory?: boolean;
}) {
  const {
    chatEntries,
    liveTurn,
    busyAction,
    runningSinceMs,
    isViewingHistory = false,
  } = params;
  const runningDbEntry = !isViewingHistory
    ? chatEntries.find(
        (e) => e.role === "chief" && e.turn?.status === "running",
      )
    : undefined;
  const liveCandidate =
    !isViewingHistory && liveTurn && liveTurn.phase !== "done"
      ? liveTurn
      : null;
  const liveSettled = liveCandidate
    ? chatEntries.some(
        (e) =>
          e.role === "chief" &&
          e.turn?.id === liveCandidate.turnId &&
          e.turn.status !== "running",
      )
    : false;
  const activeLiveTurn = liveSettled ? null : liveCandidate;
  const isRunning =
    !isViewingHistory &&
    (busyAction === "chief-wake" ||
      Boolean(activeLiveTurn) ||
      Boolean(runningDbEntry));
  const runningTurnId =
    activeLiveTurn?.turnId ?? runningDbEntry?.turn?.id ?? 0;
  const runningStartedAtMs =
    activeLiveTurn?.startedAtMs ??
    (runningDbEntry?.turn?.started_at
      ? Date.parse(runningDbEntry.turn.started_at)
      : null) ??
    runningSinceMs ??
    null;
  const visibleEntries = isViewingHistory
    ? chatEntries
    : chatEntries.filter(
        (e) => !(e.role === "chief" && e.turn?.status === "running"),
      );
  return {
    activeLiveTurn,
    runningTurnId,
    runningStartedAtMs,
    isRunning,
    visibleEntries,
  };
}

export function useSmartChatAutoScroll(options: {
  fadeSize?: number;
  isStreamingText: boolean;
  triggerKey: string;
}) {
  const scrollEndRef = React.useRef<HTMLDivElement | null>(null);
  const scrollContainerRef = React.useRef<HTMLDivElement | null>(null);
  const isNearBottomRef = React.useRef(true);
  const scrollFadeRef = useScrollFadeCallback<HTMLDivElement>(
    "y",
    options.fadeSize ? { fadeSize: options.fadeSize } : undefined,
    scrollContainerRef,
  );
  const handleScroll = React.useCallback(
    (e: React.UIEvent<HTMLDivElement>) => {
      isNearBottomRef.current = isScrollNearBottom(e.currentTarget, 120);
    },
    [],
  );
  const pinToBottom = React.useCallback(() => {
    isNearBottomRef.current = true;
  }, []);
  React.useEffect(() => {
    if (!isNearBottomRef.current) return;
    scrollEndRef.current?.scrollIntoView({
      behavior: options.isStreamingText ? "auto" : "smooth",
      block: "end",
    });
  }, [options.triggerKey, options.isStreamingText]);
  return { scrollEndRef, scrollFadeRef, handleScroll, pinToBottom };
}

export interface ChiefLiveTurnBubbleProps {
  liveTurn: ChiefLiveTurnState | null;
  fallbackTurnId?: number | null;
  startedAtMs?: number | null;
  cancelling?: boolean;
  compact?: boolean;
  initialStepsOpen?: boolean;
  onCancel?: (turnId: number) => Promise<unknown> | void;
}

function fmtCompactCount(n: number): string {
  return n >= 1000 ? `${(n / 1000).toFixed(1)}k` : String(n);
}

function formatUsageLabel(usage: ChiefLiveUsage | null): string {
  if (!usage) return "";
  const parts: string[] = [];
  if (usage.model?.trim()) parts.push(usage.model.trim());
  if (usage.inputTokens > 0 || usage.outputTokens > 0) {
    parts.push(
      t("coordinator.chatLiveTokens", {
        inCount: fmtCompactCount(usage.inputTokens),
        outCount: fmtCompactCount(usage.outputTokens),
      }),
    );
  }
  return parts.join(" · ");
}

function formatStepHeadline(
  step: ChiefLiveStep | null,
  phase: ChiefLivePhase,
): string {
  if (phase === "cards_generating") {
    return t("coordinator.chatLiveStepCardsGenerating");
  }
  if (!step) return t("coordinator.chatAnalyzing");
  if (step.kind === "cards_generating") {
    return t("coordinator.chatLiveStepCardsGenerating");
  }
  if (step.kind === "tool") {
    const toolLabel = step.toolName
      ? t("coordinator.chatLiveStepTool", { tool: step.toolName })
      : step.summary;
    if (step.summary && step.summary !== step.toolName) {
      return `${toolLabel} · ${step.summary}`;
    }
    return toolLabel || t("coordinator.chatLiveStepProgress");
  }
  if (step.kind === "thinking") {
    return step.summary || t("coordinator.chatLiveStepThinking");
  }
  return step.summary || t("coordinator.chatLiveStepProgress");
}

function StepStatusIcon({ step }: { step: ChiefLiveStep }) {
  if (step.status === "running") {
    if (step.kind === "cards_generating") {
      return <Sparkles className="size-3 shrink-0 text-info-fg animate-pulse" />;
    }
    return (
      <Loader2 className="size-3 shrink-0 animate-spin text-info-fg" />
    );
  }
  if (step.status === "error") {
    return <AlertCircle className="size-3 shrink-0 text-danger-fg" />;
  }
  return <Check className="size-3 shrink-0 text-success-fg" />;
}

function LiveStepsStrip({
  steps,
  phase,
  open,
  onToggle,
}: {
  steps: ChiefLiveStep[];
  phase: ChiefLivePhase;
  open: boolean;
  onToggle: () => void;
}) {
  const tr = useT();
  const activeStep =
    [...steps].reverse().find((s) => s.status === "running") ??
    steps[steps.length - 1] ??
    null;
  const headline = formatStepHeadline(activeStep, phase);
  const Chevron = open ? ChevronDown : ChevronRight;
  const hasRunning =
    phase === "cards_generating" ||
    steps.some((s) => s.status === "running");

  return (
    <div
      data-chief-live-steps="true"
      className="border-b border-border-subtle/60 pb-2"
    >
      <button
        type="button"
        aria-expanded={open}
        aria-label={tr("coordinator.chatStepsExpandAria")}
        data-chief-live-steps-toggle="true"
        onClick={onToggle}
        className="flex w-full items-center justify-between gap-2 rounded-lg py-0.5 text-left text-[11.5px] text-muted-foreground transition-colors hover:text-foreground cursor-pointer"
      >
        <span className="flex min-w-0 items-center gap-1.5">
          <Chevron className="size-3 shrink-0 text-muted-foreground" />
          <span
            className={cn(
              "size-1.5 shrink-0 rounded-full",
              activeStep?.status === "error"
                ? "bg-danger-fg"
                : hasRunning
                  ? "bg-info-fg animate-pulse"
                  : "bg-success-fg",
            )}
          />
          <span className="truncate text-foreground-secondary">{headline}</span>
        </span>
        {steps.length > 0 && (
          <span className="shrink-0 font-mono text-[10.5px] text-muted-foreground tabular-nums">
            {tr("coordinator.chatLiveSteps", { count: steps.length })}
          </span>
        )}
      </button>

      <SmoothCollapse open={open}>
        <ul
          data-chief-live-steps-list="true"
          className="mt-1.5 space-y-1 pl-4 text-[11.5px]"
        >
          {steps.map((step) => (
            <li
              key={step.id}
              data-chief-live-step={step.id}
              data-chief-live-step-kind={step.kind}
              data-chief-live-step-status={step.status}
              className="flex items-start gap-1.5 leading-snug text-muted-foreground"
            >
              <span className="mt-0.5">
                <StepStatusIcon step={step} />
              </span>
              <span className="min-w-0 flex-1 break-words">
                {step.kind === "tool" && step.toolName ? (
                  <>
                    <span className="inline-flex items-center gap-1 font-mono text-[11px] font-medium text-foreground-secondary">
                      <Wrench className="size-2.5" />
                      {step.toolName}
                    </span>
                    {step.summary && step.summary !== step.toolName && (
                      <span className="ml-1.5 text-muted-foreground">
                        {step.summary}
                      </span>
                    )}
                  </>
                ) : step.kind === "cards_generating" ? (
                  <span className="text-foreground-secondary">
                    {tr("coordinator.chatLiveStepCardsGenerating")}
                  </span>
                ) : step.kind === "thinking" ? (
                  <>
                    <span className="font-medium text-foreground-secondary">
                      {tr("coordinator.chatLiveStepThinking")}
                    </span>
                    {step.summary && (
                      <span className="ml-1.5 text-muted-foreground">
                        {step.summary}
                      </span>
                    )}
                  </>
                ) : (
                  <span
                    className={
                      step.status === "error"
                        ? "text-danger-fg"
                        : "text-foreground-secondary"
                    }
                  >
                    {step.summary}
                  </span>
                )}
              </span>
            </li>
          ))}
        </ul>
      </SmoothCollapse>
    </div>
  );
}

function LiveBubbleHeader({
  turnId,
  usageLabel,
  elapsedSec,
  isCancelling,
  onCancel,
}: {
  turnId: number;
  usageLabel: string;
  elapsedSec: number;
  isCancelling: boolean;
  onCancel?: (turnId: number) => Promise<unknown> | void;
}) {
  const tr = useT();
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-muted-foreground">
      <div className="flex flex-wrap items-center gap-1.5 min-w-0">
        <Bot className="size-3.5 shrink-0 text-foreground-secondary" />
        <span className="font-medium text-foreground">
          {tr("coordinator.agentCoordinator")}
        </span>
        {turnId > 0 && (
          <span className="font-mono text-[10.5px]">
            {tr("coordinator.turnNum", { id: turnId })}
          </span>
        )}
        <Loader2 className="size-3 shrink-0 animate-spin text-info-fg" />
      </div>

      <div className="flex flex-wrap items-center gap-2">
        {usageLabel && (
          <span
            data-chief-live-usage="true"
            className="rounded-md bg-surface-subtle/80 px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground tabular-nums"
          >
            {usageLabel}
          </span>
        )}
        <span
          data-chief-live-elapsed="true"
          className="font-mono text-[10.5px] text-muted-foreground tabular-nums"
        >
          {elapsedSec}s
        </span>
        {onCancel && (
          <Button
            type="button"
            variant="destructive-outline"
            size="xs"
            disabled={isCancelling}
            data-chief-live-stop="true"
            onClick={() => void onCancel(turnId)}
          >
            <Square className="size-2.5 fill-current" />
            {isCancelling ? tr("coordinator.chatLiveCancelling") : tr("common.stop")}
          </Button>
        )}
      </div>
    </div>
  );
}

const closeCodeFenceHandler: RemendHandler = {
  name: "code-fence",
  priority: 90,
  handle: (text) =>
    text.length > 0 && isWithinCodeBlock(text, text.length)
      ? `${text}${text.endsWith("\n") ? "" : "\n"}\`\`\``
      : text,
};

export function healStreamingMarkdown(text: string): string {
  if (!text) return text;
  return remend(text, { handlers: [closeCodeFenceHandler] });
}

function LiveBubbleBody({
  streamedText,
  phase,
  isCancelling,
  compact,
}: {
  streamedText: string;
  phase: ChiefLivePhase;
  isCancelling: boolean;
  compact: boolean;
}) {
  const tr = useT();
  const isStreaming = phase !== "done";
  const markdownContent = React.useMemo(
    () => (isStreaming ? healStreamingMarkdown(streamedText) : streamedText),
    [isStreaming, streamedText],
  );
  const fallbackStatus = isCancelling
    ? tr("coordinator.chatLiveCancellingStatus")
    : phase === "cards_generating"
      ? tr("coordinator.chatLiveStepCardsGenerating")
      : tr("coordinator.chatAnalyzing");

  return (
    <div data-chief-live-body="true" className="space-y-1.5">
      {streamedText.trim().length > 0 ? (
        <>
          <MarkdownProse
            content={markdownContent}
            className={
              compact
                ? "text-[12.5px] leading-[1.6]"
                : "text-[13.5px] leading-[1.65]"
            }
          />
          {phase !== "done" && (
            <div
              data-chief-live-caret="true"
              className="inline-flex items-center gap-1.5 text-[11px] text-muted-foreground"
            >
              <span className="inline-block h-2.5 w-1.5 rounded-[1px] bg-foreground/70 animate-pulse" />
              <span>
                {isCancelling
                  ? tr("coordinator.chatLiveCancelling")
                  : phase === "cards_generating"
                    ? tr("coordinator.chatLiveStepCardsGenerating")
                    : tr("coordinator.chatLiveStreaming")}
              </span>
            </div>
          )}
        </>
      ) : (
        <div
          data-chief-live-status="true"
          className="text-[12.5px] leading-relaxed text-muted-foreground"
        >
          {fallbackStatus}
        </div>
      )}
    </div>
  );
}

export function ChiefLiveTurnBubble({
  liveTurn,
  fallbackTurnId = null,
  startedAtMs = null,
  cancelling = false,
  compact = false,
  initialStepsOpen = false,
  onCancel,
}: ChiefLiveTurnBubbleProps) {
  const [stepsOpen, setStepsOpen] = React.useState(initialStepsOpen);
  const [elapsedSec, setElapsedSec] = React.useState(0);

  const effectiveStartedAt = liveTurn?.startedAtMs ?? startedAtMs ?? null;
  const effectiveTurnId = liveTurn?.turnId ?? fallbackTurnId ?? 0;
  const phase: ChiefLivePhase = cancelling
    ? "cancelling"
    : (liveTurn?.phase ?? "thinking");
  const isCancelling = phase === "cancelling";
  const steps = liveTurn?.steps ?? [];
  const streamedText = liveTurn?.streamedText ?? "";
  const usageLabel = formatUsageLabel(liveTurn?.usage ?? null);
  const showStepsStrip = steps.length > 0 || phase === "cards_generating";

  React.useEffect(() => {
    if (!effectiveStartedAt) {
      setElapsedSec(0);
      return;
    }
    const update = () =>
      setElapsedSec(
        Math.max(0, Math.floor((Date.now() - effectiveStartedAt) / 1000)),
      );
    update();
    const timer = setInterval(update, 1000);
    return () => clearInterval(timer);
  }, [effectiveStartedAt]);

  return (
    <article
      data-agent-chat-entry="chief-live"
      data-chief-live-bubble="true"
      data-chief-live-turn={effectiveTurnId > 0 ? effectiveTurnId : undefined}
      data-chief-live-phase={phase}
      className="space-y-2"
    >
      <div
        className={cn(
          "border border-border bg-surface/92 coss-panel",
          compact
            ? "rounded-xl px-3 py-2.5 space-y-2"
            : "rounded-2xl px-4 py-3.5 space-y-2.5",
        )}
      >
        <LiveBubbleHeader
          turnId={effectiveTurnId}
          usageLabel={usageLabel}
          elapsedSec={elapsedSec}
          isCancelling={isCancelling}
          onCancel={onCancel}
        />
        {showStepsStrip && (
          <LiveStepsStrip
            steps={steps}
            phase={phase}
            open={stepsOpen}
            onToggle={() => setStepsOpen((v) => !v)}
          />
        )}
        <LiveBubbleBody
          streamedText={streamedText}
          phase={phase}
          isCancelling={isCancelling}
          compact={compact}
        />
      </div>
    </article>
  );
}
