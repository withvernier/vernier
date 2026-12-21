import { useQuery } from "@tanstack/react-query";
import { Activity, AlertTriangle, Bot, Check, ChevronDown, ShieldCheck } from "lucide-react";
import * as React from "react";
import {
  getCoordinatorAutonomy,
  getGetCoordinatorAutonomyQueryKey,
} from "@/api/generated/desk";
import type { HedwigLiveSummary } from "@/api/generated/model";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Menu, MenuContent, MenuItem, MenuSeparator, MenuTrigger } from "@/components/ui/menu";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import { Tooltip } from "@/components/ui/tooltip";
import { cn } from "@/lib/cn";
import { t, useT } from "@/lib/i18n";
import {
  CONTROL_LEVEL_ORDER,
  CONTROL_LEVELS,
  type ControlLevel,
  type CoordinatorAutonomyStatus,
  countRecentAutoGateDecisions,
  resolveEffectiveControlLevel,
  useCoordinatorAutonomy,
} from "./autonomy-api";
import {
  getCoordinatorLiveMode,
  requestOpenAgentChat,
  subscribeCoordinatorLiveMode,
} from "./coordinator-events";
import { useChiefCoordinator } from "./use-chief-coordinator";

export interface ControlLevelSelectorProps {
  currentLevel: ControlLevel;
  disabled?: boolean;
  compact?: boolean;
  onSelectLevel: (level: ControlLevel) => Promise<unknown> | void;
}

export function ControlLevelSelector({
  currentLevel,
  disabled = false,
  compact = false,
  onSelectLevel,
}: ControlLevelSelectorProps) {
  const a0Note = t("coordinator.controlLevelA0MandatoryNote");

  return (
    <SegmentedTrack
      role="radiogroup"
      aria-label={t("coordinator.controlLevelAria")}
      data-control-level-selector="true"
      data-control-level-active={currentLevel}
    >
      {CONTROL_LEVEL_ORDER.map((lvl) => {
        const meta = CONTROL_LEVELS[lvl];
        const active = currentLevel === lvl;
        const tipText = `${meta.label} — ${meta.description} ${a0Note}`;
        return (
          <Tooltip
            key={lvl}
            content={
              <span className="flex flex-col gap-0.5 text-left">
                <span className="font-semibold text-foreground">{meta.label}</span>
                <span className="text-[11px] font-normal text-foreground-secondary">
                  {meta.autoLine}
                </span>
                <span className="text-[10.5px] font-normal text-muted-foreground">
                  {meta.humanLine}
                </span>
                <span className="mt-0.5 inline-flex items-center gap-1 text-[10.5px] font-medium text-success-fg">
                  <ShieldCheck className="size-2.5 shrink-0" />
                  {a0Note}
                </span>
              </span>
            }
          >
            <SegmentedItem
              active={active}
              role="radio"
              aria-checked={active}
              title={tipText}
              data-control-level={lvl}
              disabled={disabled}
              onClick={() => {
                if (!disabled && lvl !== currentLevel) {
                  void onSelectLevel(lvl);
                }
              }}
              className={cn(
                compact && "px-2 font-mono text-[11px] font-semibold",
              )}
            >
              <span className={cn("size-1.5 rounded-full shrink-0", meta.dotClass)} />
              <span>{compact ? meta.shortLabel : meta.label}</span>
            </SegmentedItem>
          </Tooltip>
        );
      })}
    </SegmentedTrack>
  );
}

export interface ControlLevelSwitcherViewProps {
  autonomy: CoordinatorAutonomyStatus | null;
  enabled: boolean;
  busyAction: string | null;
  autoDecisionsCount?: number;
  infoMenuOpen?: boolean;
  onSelectLevel: (level: ControlLevel) => Promise<unknown> | void;
  onOpenChat?: () => void;
}

export function ControlLevelInfoMenuBody({
  currentLevel,
  disabled,
  onSelectLevel,
}: {
  currentLevel: ControlLevel;
  disabled: boolean;
  onSelectLevel: (level: ControlLevel) => Promise<unknown> | void;
}) {
  return (
    <>
      <div className="flex items-center gap-1.5 px-2.5 py-1.5 text-[11px] font-semibold text-foreground">
        <ShieldCheck className="size-3.5 text-success-fg shrink-0" />
        <span>{t("coordinator.controlLevelLabel")}</span>
      </div>
      {CONTROL_LEVEL_ORDER.map((lvl) => {
        const meta = CONTROL_LEVELS[lvl];
        const active = currentLevel === lvl;
        return (
          <MenuItem
            key={lvl}
            data-control-level-menu-option={lvl}
            disabled={disabled}
            onClick={() => {
              if (!disabled && lvl !== currentLevel) void onSelectLevel(lvl);
            }}
            className="items-start py-1.5"
          >
            <span className={cn("mt-1.5 size-1.5 rounded-full shrink-0", meta.dotClass)} />
            <span className="flex min-w-0 flex-1 flex-col gap-0.5">
              <span className="text-[11.5px] font-medium text-foreground">{meta.label}</span>
              <span className="text-[10.5px] leading-snug text-foreground-secondary whitespace-normal">
                {meta.autoLine}
              </span>
              <span className="text-[10.5px] leading-snug text-muted-foreground whitespace-normal">
                {meta.humanLine}
              </span>
            </span>
            {active && <Check className="mt-0.5 size-3.5 shrink-0 text-foreground" />}
          </MenuItem>
        );
      })}
      <MenuSeparator />
      <div
        data-control-level-a0-mandatory="true"
        className="mx-1.5 my-1 flex items-start gap-1.5 rounded-lg bg-surface-subtle/60 px-2.5 py-2 text-[10.5px] leading-snug text-muted-foreground"
      >
        <ShieldCheck className="mt-0.5 size-3 shrink-0 text-success-fg" />
        <span>{t("coordinator.controlLevelA0MandatoryNote")}</span>
      </div>
    </>
  );
}

export type HedwigIndicatorStatus = "ok" | "elevated" | "degraded" | "insufficient";

export function resolveHedwigStatus(hedwig: HedwigLiveSummary): HedwigIndicatorStatus {
  if (hedwig.degraded) return "degraded";
  if (hedwig.decision_count <= 0) return "insufficient";
  if (hedwig.rubber_stamp_risk.trim().toLowerCase() === "elevated") return "elevated";
  return "ok";
}

function translateHedwigReason(code: string): string {
  switch (code) {
    case "rubber_stamp_high":
      return t("coordinator.hedwigReasonRubberStampHigh");
    case "cooldown_recommended":
      return t("coordinator.hedwigReasonCooldownRecommended");
    case "high_return_rate":
      return t("coordinator.hedwigReasonHighReturnRate");
    case "high_override_rate":
      return t("coordinator.hedwigReasonHighOverrideRate");
    default:
      return code;
  }
}

export function HedwigCalibrationIndicator({ hedwig }: { hedwig: HedwigLiveSummary }) {
  useT();
  const status = resolveHedwigStatus(hedwig);
  const variant =
    status === "degraded"
      ? "danger"
      : status === "elevated"
        ? "warning"
        : status === "ok"
          ? "success"
          : "neutral";
  const label =
    status === "degraded"
      ? t("coordinator.hedwigStatusDegraded")
      : status === "elevated"
        ? t("coordinator.hedwigStatusElevated")
        : status === "ok"
          ? t("coordinator.hedwigStatusOk")
          : t("coordinator.hedwigStatusInsufficient");
  const agreementPct = Math.round(hedwig.agreement_rate * 100);
  const rubberStampPct = Math.round(hedwig.rubber_stamp_rate * 100);
  const falsePositivePct = Math.round(hedwig.false_positive_rate * 100);
  const reasons = Array.isArray(hedwig.reasons) ? hedwig.reasons.filter(Boolean) : [];
  const tooltipSummary =
    hedwig.decision_count > 0
      ? `${t("coordinator.hedwigTooltipTitle")} — ${t("coordinator.hedwigDecisions", { count: hedwig.decision_count })}, ${t("coordinator.hedwigAgreementRate", { pct: agreementPct })}, ${t("coordinator.hedwigRubberStampRate", { pct: rubberStampPct })}`
      : `${t("coordinator.hedwigTooltipTitle")} — ${t("coordinator.hedwigNoDecisionsHint")}`;

  return (
    <Tooltip
      content={
        <span className="flex flex-col gap-0.5 text-left">
          <span className="font-semibold text-foreground">
            {t("coordinator.hedwigTooltipTitle")}
          </span>
          <span className="font-mono text-[10.5px] text-foreground-secondary tabular-nums">
            {t("coordinator.hedwigDecisions", { count: hedwig.decision_count })}
          </span>
          {hedwig.decision_count > 0 ? (
            <>
              <span className="font-mono text-[10.5px] text-foreground-secondary tabular-nums">
                {t("coordinator.hedwigAgreementRate", { pct: agreementPct })}
              </span>
              <span className="font-mono text-[10.5px] text-foreground-secondary tabular-nums">
                {t("coordinator.hedwigRubberStampRate", { pct: rubberStampPct })}
              </span>
              {falsePositivePct > 0 && (
                <span className="font-mono text-[10.5px] text-muted-foreground tabular-nums">
                  {t("coordinator.hedwigFalsePositiveRate", { pct: falsePositivePct })}
                </span>
              )}
            </>
          ) : (
            <span className="text-[10.5px] text-muted-foreground">
              {t("coordinator.hedwigNoDecisionsHint")}
            </span>
          )}
          {reasons.length > 0 && (
            <span className="mt-0.5 flex flex-col gap-0.5 text-[10.5px] text-danger-fg">
              {reasons.map((code) => (
                <span key={code}>{translateHedwigReason(code)}</span>
              ))}
            </span>
          )}
        </span>
      }
    >
      <span
        data-hedwig-indicator="true"
        data-hedwig-status={status}
        data-hedwig-decisions={hedwig.decision_count}
        title={tooltipSummary}
        className="inline-flex items-center"
      >
        <Badge variant={variant} mono className="h-5 gap-1 px-1.5 py-0 text-[10px] leading-none">
          {status === "degraded" || status === "elevated" ? (
            <AlertTriangle className="size-2.5 shrink-0" />
          ) : (
            <Activity className="size-2.5 shrink-0" />
          )}
          <span>{label}</span>
        </Badge>
      </span>
    </Tooltip>
  );
}

export function ControlLevelSwitcherView({
  autonomy,
  enabled,
  busyAction,
  autoDecisionsCount = 0,
  infoMenuOpen,
  onSelectLevel,
  onOpenChat,
}: ControlLevelSwitcherViewProps) {
  const currentLevel = enabled ? resolveEffectiveControlLevel(autonomy) : "a0";
  const disabled = !enabled || Boolean(busyAction);
  const currentMeta = CONTROL_LEVELS[currentLevel];
  const [uncontrolledOpen, setUncontrolledOpen] = React.useState(false);
  const triggerRef = React.useRef<HTMLButtonElement | null>(null);
  const effectiveOpen = infoMenuOpen ?? uncontrolledOpen;

  const handleOpenChange = React.useCallback((next: boolean) => {
    setUncontrolledOpen(next);
    if (!next) {
      requestAnimationFrame(() => triggerRef.current?.blur());
    }
  }, []);

  return (
    <span
      data-control-level-switcher="true"
      data-control-level-current={currentLevel}
      className="hidden md:inline-flex shrink-0 items-center gap-1"
    >
      <Menu open={effectiveOpen} onOpenChange={handleOpenChange}>
        <Tooltip
          content={`${currentMeta.label} — ${currentMeta.description}`}
          disabled={effectiveOpen}
        >
          <MenuTrigger
            render={
              <Button
                ref={triggerRef}
                variant="ghost"
                size="xs"
                aria-label={`${t("coordinator.controlLevelAria")}: ${currentMeta.label}`}
                data-control-level-trigger="true"
                data-control-level={currentLevel}
                className="h-7 gap-1.5 rounded-lg px-2 font-mono text-[11px] font-semibold text-foreground-secondary hover:text-foreground"
              >
                <span className={cn("size-1.5 rounded-full shrink-0", currentMeta.dotClass)} />
                <span>{currentMeta.shortLabel}</span>
                <ChevronDown className="size-3 shrink-0 text-muted-foreground" />
              </Button>
            }
          />
        </Tooltip>
        <MenuContent align="end" className="w-[310px]">
          <ControlLevelInfoMenuBody
            currentLevel={currentLevel}
            disabled={disabled}
            onSelectLevel={onSelectLevel}
          />
        </MenuContent>
      </Menu>
      {enabled && autonomy?.hedwig && (
        <HedwigCalibrationIndicator hedwig={autonomy.hedwig} />
      )}
      {enabled && autoDecisionsCount > 0 && (
        <Tooltip
          content={t("coordinator.controlLevelAutoDecisionsTooltip", {
            count: autoDecisionsCount,
          })}
        >
          <button
            type="button"
            data-control-level-auto-badge={autoDecisionsCount}
            onClick={() => {
              if (onOpenChat) onOpenChat();
              else requestOpenAgentChat();
            }}
            className="inline-flex items-center cursor-pointer"
          >
            <Badge variant="info" mono className="h-5 gap-1 px-1.5 py-0 text-[10px] leading-none">
              <Bot className="size-2.5" />
              {t("coordinator.controlLevelAutoDecisionsBadge", {
                count: autoDecisionsCount,
              })}
            </Badge>
          </button>
        </Tooltip>
      )}
    </span>
  );
}

export function ControlLevelSwitcher({
  enabled: enabledProp,
  onOpenChat,
}: {
  enabled?: boolean;
  onOpenChat?: () => void;
}) {
  useT();
  const liveFromStore = React.useSyncExternalStore(
    subscribeCoordinatorLiveMode,
    getCoordinatorLiveMode,
    () => true,
  );
  const enabled = enabledProp ?? liveFromStore;
  const autonomyCtl = useCoordinatorAutonomy(enabled);
  const hedwigQuery = useQuery<HedwigLiveSummary | null>({
    queryKey: [
      ...getGetCoordinatorAutonomyQueryKey(),
      "hedwig",
      autonomyCtl.autonomy?.rev ?? 0,
    ],
    queryFn: async ({ signal }) => {
      try {
        const raw = await getCoordinatorAutonomy({ signal });
        return raw?.hedwig ?? null;
      } catch {
        return null;
      }
    },
    enabled: enabled && autonomyCtl.autonomy !== null && !autonomyCtl.autonomy.hedwig,
    staleTime: 10_000,
    refetchOnWindowFocus: false,
  });
  const effectiveAutonomy = React.useMemo(() => {
    if (!autonomyCtl.autonomy) return null;
    if (autonomyCtl.autonomy.hedwig || !hedwigQuery.data) return autonomyCtl.autonomy;
    return { ...autonomyCtl.autonomy, hedwig: hedwigQuery.data };
  }, [autonomyCtl.autonomy, hedwigQuery.data]);
  const chief = useChiefCoordinator(enabled);
  const autoCount = React.useMemo(
    () => countRecentAutoGateDecisions(chief.cards, effectiveAutonomy),
    [chief.cards, effectiveAutonomy],
  );

  return (
    <ControlLevelSwitcherView
      autonomy={effectiveAutonomy}
      enabled={enabled}
      busyAction={autonomyCtl.busyAction}
      autoDecisionsCount={autoCount}
      onSelectLevel={autonomyCtl.setControlLevel}
      onOpenChat={onOpenChat}
    />
  );
}
