import { Bot, Check, ChevronDown, ShieldCheck } from "lucide-react";
import * as React from "react";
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
  const chief = useChiefCoordinator(enabled);
  const autoCount = React.useMemo(
    () => countRecentAutoGateDecisions(chief.cards, autonomyCtl.autonomy),
    [chief.cards, autonomyCtl.autonomy],
  );

  return (
    <ControlLevelSwitcherView
      autonomy={autonomyCtl.autonomy}
      enabled={enabled}
      busyAction={autonomyCtl.busyAction}
      autoDecisionsCount={autoCount}
      onSelectLevel={autonomyCtl.setControlLevel}
      onOpenChat={onOpenChat}
    />
  );
}
