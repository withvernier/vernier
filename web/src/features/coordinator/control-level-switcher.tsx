import { Bot, ChevronDown, Clock, ShieldCheck, SlidersHorizontal } from "lucide-react";
import * as React from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import { Tooltip } from "@/components/ui/tooltip";
import { cn } from "@/lib/cn";
import { getLocale, t, useT } from "@/lib/i18n";
import {
  CONTROL_LEVEL_ORDER,
  CONTROL_LEVELS,
  type ControlLevel,
  type CoordinatorAutonomyStatus,
  type CoordinatorAutonomyUpdateRequest,
  countRecentAutoGateDecisions,
  resolveEffectiveAutonomyAxes,
  resolveEffectiveControlLevel,
  useCoordinatorAutonomy,
} from "./autonomy-api";
import {
  AUTO_STAGE_DOT_CLASS,
  AUTO_STAGE_ORDER,
  type AutonomyAxesCopy,
  type AutonomyAxesState,
  axesToControlLevel,
  buildLeaseUpdate,
  buildPresetUpdateRequest,
  formatRemainingLease,
  getAutonomyAxesCopy,
  HEDWIG_POLICY_ORDER,
  LEASE_DURATION_ORDER,
  MAX_AUTO_RISK_DOT_CLASS,
  MAX_AUTO_RISK_ORDER,
  MERGE_TARGET_ORDER,
  matchAutonomyPreset,
  resolveLeaseDurationKey,
} from "./autonomy-axes-copy";
import {
  applyAutonomyPreset,
  buildFallbackAutonomyAxes,
  buildHumanPresetCards,
  buildShiftTemplateChips,
  formatHumanAutonomyLabel,
  getHumanAutonomyPresetsCopy,
  resolveAutonomyPreset,
} from "./autonomy-presets";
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

/** Legacy 1D A0-A4 selector retained for compatibility with existing callers and tests. */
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
        return (
          <Tooltip
            key={lvl}
            content={
              <span className="flex flex-col gap-0.5 text-left">
                <span className="font-semibold text-foreground">{meta.label}</span>
                <span className="text-[11px] font-normal text-foreground-secondary">{meta.autoLine}</span>
                <span className="text-[10.5px] font-normal text-muted-foreground">{meta.humanLine}</span>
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
              title={`${meta.label} — ${meta.description} ${a0Note}`}
              data-control-level={lvl}
              disabled={disabled}
              onClick={() => { if (!disabled && lvl !== currentLevel) void onSelectLevel(lvl); }}
              className={cn(compact && "px-2 font-mono text-[11px] font-semibold")}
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

export interface AutonomyAxesControlProps {
  axes: AutonomyAxesState;
  disabled?: boolean;
  compact?: boolean;
  onUpdateAutonomy: (req: CoordinatorAutonomyUpdateRequest) => Promise<unknown> | void;
}

function renderOptionRow<T extends string>(opts: {
  label: React.ReactNode;
  ariaLabel: string;
  axisAttr: string;
  itemAttr: string;
  order: readonly T[];
  activeValue: T;
  labels: Record<T, string>;
  disabled: boolean;
  onSelect: (val: T) => void;
}) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-2">
      <span className="inline-flex items-center gap-1.5 text-[11px] font-medium text-foreground-secondary">
        {opts.label}
      </span>
      <SegmentedTrack role="radiogroup" aria-label={opts.ariaLabel} data-autonomy-axis={opts.axisAttr}>
        {opts.order.map((val) => {
          const active = opts.activeValue === val;
          return (
            <SegmentedItem
              key={val}
              active={active}
              role="radio"
              aria-checked={active}
              {...{ [opts.itemAttr]: val }}
              disabled={opts.disabled}
              onClick={() => { if (!opts.disabled && !active) opts.onSelect(val); }}
              className="px-2 text-[11px]"
            >
              {opts.labels[val]}
            </SegmentedItem>
          );
        })}
      </SegmentedTrack>
    </div>
  );
}

function renderAutonomyShiftOptions(
  axes: AutonomyAxesState,
  copy: AutonomyAxesCopy,
  leaseRemaining: string | null,
  disabled: boolean,
  onUpdateAutonomy: (req: CoordinatorAutonomyUpdateRequest) => Promise<unknown> | void,
) {
  return (
    <div data-autonomy-shift-options="true" className="space-y-2 border-t border-border-subtle/75 pt-2.5">
      {renderOptionRow({
        label: copy.mergeTargetLabel, ariaLabel: copy.mergeTargetLabel,
        axisAttr: "merge_target", itemAttr: "data-merge-target",
        order: MERGE_TARGET_ORDER, activeValue: axes.mergeTargetMode, labels: copy.mergeTargets,
        disabled, onSelect: (mode) => void onUpdateAutonomy({ merge_target_mode: mode }),
      })}
      {renderOptionRow({
        label: (
          <>
            <span>{copy.leaseLabel}</span>
            {leaseRemaining && (
              <span
                data-autonomy-lease-active="true"
                className="inline-flex items-center gap-0.5 rounded bg-surface-subtle px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground"
              >
                <Clock className="size-2.5 shrink-0" />
                {leaseRemaining}
              </span>
            )}
          </>
        ),
        ariaLabel: copy.leaseLabel, axisAttr: "lease", itemAttr: "data-lease-option",
        order: LEASE_DURATION_ORDER, activeValue: resolveLeaseDurationKey(axes.leaseUntil),
        labels: copy.leaseOptions, disabled,
        onSelect: (dur) => void onUpdateAutonomy(buildLeaseUpdate(dur)),
      })}
      {renderOptionRow({
        label: copy.guardLabel, ariaLabel: copy.guardLabel,
        axisAttr: "hedwig_policy", itemAttr: "data-hedwig-policy",
        order: HEDWIG_POLICY_ORDER, activeValue: axes.hedwigPolicy, labels: copy.guardOptions,
        disabled, onSelect: (pol) => void onUpdateAutonomy({ hedwig_policy: pol }),
      })}
    </div>
  );
}

function renderAxisSection<T extends string>(opts: {
  title: string;
  desc: string;
  axisAttr: string;
  itemAttr: string;
  order: readonly T[];
  activeValue: T;
  items: Record<T, { label: string; desc: string }>;
  dots: Record<T, string>;
  compact: boolean;
  disabled: boolean;
  onSelect: (val: T) => void;
}) {
  return (
    <div className="space-y-1.5">
      <div className="flex items-baseline justify-between gap-2">
        <span className="text-[11px] font-medium text-foreground-secondary">{opts.title}</span>
        <span className="truncate text-[10.5px] text-muted-foreground">{opts.desc}</span>
      </div>
      <SegmentedTrack role="radiogroup" aria-label={opts.title} data-autonomy-axis={opts.axisAttr} className="grid w-full grid-cols-4">
        {opts.order.map((val) => {
          const active = opts.activeValue === val;
          return (
            <SegmentedItem
              key={val}
              active={active}
              role="radio"
              aria-checked={active}
              title={opts.items[val].desc}
              {...{ [opts.itemAttr]: val }}
              disabled={opts.disabled}
              onClick={() => { if (!opts.disabled && !active) opts.onSelect(val); }}
              className={cn("min-w-0 px-1.5 text-[11px]", opts.compact && "px-1")}
            >
              <span className={cn("size-1.5 shrink-0 rounded-full", opts.dots[val])} />
              <span className="truncate">{opts.items[val].label}</span>
            </SegmentedItem>
          );
        })}
      </SegmentedTrack>
    </div>
  );
}

interface AutonomyAdvancedRulesPanelProps {
  axes: AutonomyAxesState;
  copy: AutonomyAxesCopy;
  humanCopy: ReturnType<typeof getHumanAutonomyPresetsCopy>;
  isCustom: boolean;
  advancedOpen: boolean;
  compact: boolean;
  disabled: boolean;
  locale: ReturnType<typeof getLocale>;
  onToggle: () => void;
  onUpdateAutonomy: (req: CoordinatorAutonomyUpdateRequest) => Promise<unknown> | void;
}

function renderAdvancedRulesPanel(p: AutonomyAdvancedRulesPanelProps) {
  const { axes, copy, humanCopy, isCustom, advancedOpen, compact, disabled, locale, onToggle, onUpdateAutonomy } = p;
  const shiftChips = buildShiftTemplateChips(matchAutonomyPreset(axes), locale);
  const leaseRemaining = formatRemainingLease(axes.leaseUntil, locale);
  return (
    <div className="rounded-lg border border-border-subtle/80 bg-surface-subtle/25">
      <button
        type="button"
        aria-expanded={advancedOpen}
        data-autonomy-advanced-toggle="true"
        onClick={onToggle}
        className="flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-[11px] font-medium text-foreground-secondary transition-colors hover:text-foreground cursor-pointer outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)]"
      >
        <span className="inline-flex min-w-0 items-center gap-1.5">
          <SlidersHorizontal className="size-3 shrink-0 text-muted-foreground" />
          <span className="truncate">{humanCopy.fineTuneLabel}</span>
          {isCustom && (
            <span data-autonomy-custom-badge="true" className="rounded border border-border-subtle/75 bg-surface px-1.5 py-0.5 text-[10px] font-medium text-foreground-secondary">
              {humanCopy.customBadge}
            </span>
          )}
        </span>
        <ChevronDown className={cn("size-3 shrink-0 text-muted-foreground transition-transform duration-150", advancedOpen && "rotate-180")} />
      </button>
      <SmoothCollapse open={advancedOpen}>
        <div
          data-autonomy-advanced-section="true"
          data-autonomy-advanced-open={advancedOpen ? "true" : "false"}
          className="space-y-2.5 border-t border-border-subtle/70 px-2.5 py-2.5"
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-[11px] font-medium text-foreground-secondary">{humanCopy.shiftTemplatesLabel}</span>
            <div className="inline-flex items-center gap-1.5">
              {shiftChips.map((chip) => (
                <Tooltip key={chip.id} content={chip.summary}>
                  <button
                    type="button"
                    aria-pressed={chip.active}
                    disabled={disabled}
                    data-autonomy-preset={chip.id}
                    onClick={() => { if (!disabled) void onUpdateAutonomy(buildPresetUpdateRequest(chip.id)); }}
                    className={cn(
                      "inline-flex h-6 items-center gap-1.5 rounded-md border px-2 text-[10.5px] font-medium transition-colors cursor-pointer outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)] disabled:pointer-events-none disabled:opacity-45",
                      chip.active ? "border-border-strong bg-surface text-foreground" : "border-border-subtle/80 bg-surface-subtle/40 text-foreground-secondary hover:border-border hover:bg-surface hover:text-foreground",
                    )}
                  >
                    <span className={cn("size-1.5 shrink-0 rounded-full", chip.dotClass)} />
                    <span>{chip.label}</span>
                  </button>
                </Tooltip>
              ))}
            </div>
          </div>
          {renderAxisSection({
            title: copy.stageAxisLabel, desc: copy.stages[axes.autoStage].desc,
            axisAttr: "stage", itemAttr: "data-auto-stage", order: AUTO_STAGE_ORDER,
            activeValue: axes.autoStage, items: copy.stages, dots: AUTO_STAGE_DOT_CLASS,
            compact, disabled, onSelect: (stage) => void onUpdateAutonomy({ auto_stage: stage }),
          })}
          {renderAxisSection({
            title: copy.riskAxisLabel, desc: copy.risks[axes.maxAutoRisk].desc,
            axisAttr: "risk", itemAttr: "data-max-auto-risk", order: MAX_AUTO_RISK_ORDER,
            activeValue: axes.maxAutoRisk, items: copy.risks, dots: MAX_AUTO_RISK_DOT_CLASS,
            compact, disabled, onSelect: (risk) => void onUpdateAutonomy({ max_auto_risk: risk }),
          })}
          {renderAutonomyShiftOptions(axes, copy, leaseRemaining, disabled, onUpdateAutonomy)}
        </div>
      </SmoothCollapse>
    </div>
  );
}

export function AutonomyAxesControl({
  axes,
  disabled = false,
  compact = false,
  onUpdateAutonomy,
}: AutonomyAxesControlProps) {
  useT();
  const locale = getLocale();
  const copy = getAutonomyAxesCopy(locale);
  const humanCopy = getHumanAutonomyPresetsCopy(locale);
  const activePreset = resolveAutonomyPreset(axes);
  const isCustom = activePreset === "custom";
  const presetCards = buildHumanPresetCards(activePreset, locale);

  const [userExpanded, setUserExpanded] = React.useState(false);
  const [userCollapsedCustom, setUserCollapsedCustom] = React.useState(false);
  React.useEffect(() => { if (!isCustom) setUserCollapsedCustom(false); }, [isCustom]);

  const advancedOpen = isCustom ? !userCollapsedCustom : userExpanded;
  const toggleAdvanced = () => {
    if (isCustom) setUserCollapsedCustom((prev) => !prev);
    else setUserExpanded((prev) => !prev);
  };

  return (
    <div
      data-autonomy-axes-control="true"
      data-autonomy-preset-active={activePreset}
      data-auto-stage={axes.autoStage}
      data-max-auto-risk={axes.maxAutoRisk}
      data-merge-target-mode={axes.mergeTargetMode}
      data-hedwig-policy-active={axes.hedwigPolicy}
      className="space-y-2.5"
    >
      <div data-autonomy-presets="true" className="space-y-1.5">
        {presetCards.map((card) => (
          <button
            key={card.id}
            type="button"
            aria-pressed={card.active}
            disabled={disabled}
            data-autonomy-preset={card.id}
            onClick={() => { if (!disabled) void onUpdateAutonomy(applyAutonomyPreset(card.id)); }}
            className={cn(
              "flex w-full items-start gap-2 rounded-lg border px-2.5 py-2 text-left transition-colors cursor-pointer outline-none",
              "focus-visible:ring-2 focus-visible:ring-[var(--ring)] disabled:pointer-events-none disabled:opacity-45",
              card.active
                ? "border-border-strong bg-surface text-foreground shadow-2xs"
                : "border-border-subtle/80 bg-surface-subtle/40 text-foreground-secondary hover:border-border hover:bg-surface hover:text-foreground",
            )}
          >
            <span className={cn("mt-1.5 size-1.5 shrink-0 rounded-full", card.dotClass)} />
            <span className="min-w-0 flex-1 space-y-0.5">
              <span className="block text-[11.5px] font-medium leading-tight text-foreground">{card.label}</span>
              <span className="block text-[10.5px] leading-snug text-muted-foreground">{card.description}</span>
            </span>
          </button>
        ))}
      </div>

      {renderAdvancedRulesPanel({
        axes, copy, humanCopy, isCustom, advancedOpen, compact, disabled,
        locale, onToggle: toggleAdvanced, onUpdateAutonomy,
      })}

      <div
        data-control-level-a0-mandatory="true"
        className="flex items-start gap-1.5 rounded-lg bg-surface-subtle/60 px-2.5 py-1.5 text-[10.5px] leading-snug text-muted-foreground"
      >
        <ShieldCheck className="mt-0.5 size-3 shrink-0 text-success-fg" />
        <span>{t("coordinator.controlLevelA0MandatoryNote")}</span>
      </div>
    </div>
  );
}

export interface ControlLevelSwitcherViewProps {
  autonomy: CoordinatorAutonomyStatus | null;
  enabled: boolean;
  busyAction: string | null;
  autoDecisionsCount?: number;
  infoMenuOpen?: boolean;
  onSelectLevel: (level: ControlLevel) => Promise<unknown> | void;
  onUpdateAutonomy?: (req: CoordinatorAutonomyUpdateRequest) => Promise<unknown> | void;
  onOpenChat?: () => void;
}

export function ControlLevelInfoMenuBody({
  currentLevel, autonomy, disabled, onSelectLevel, onUpdateAutonomy,
}: {
  currentLevel: ControlLevel; autonomy?: CoordinatorAutonomyStatus | null; disabled: boolean;
  onSelectLevel: (level: ControlLevel) => Promise<unknown> | void;
  onUpdateAutonomy?: (req: CoordinatorAutonomyUpdateRequest) => Promise<unknown> | void;
}) {
  const axes = autonomy ? resolveEffectiveAutonomyAxes(autonomy) : buildFallbackAutonomyAxes(currentLevel);
  const handleUpdate = (req: CoordinatorAutonomyUpdateRequest) => {
    if (onUpdateAutonomy) return onUpdateAutonomy(req);
    const nextStage = (req.auto_stage as AutonomyAxesState["autoStage"]) ?? axes.autoStage;
    const nextRisk = (req.max_auto_risk as AutonomyAxesState["maxAutoRisk"]) ?? axes.maxAutoRisk;
    return onSelectLevel(axesToControlLevel(nextStage, nextRisk));
  };

  return (
    <div data-autonomy-popover-body="true" className="space-y-2.5">
      <div className="flex items-center gap-1.5 text-[11.5px] font-semibold text-foreground">
        <ShieldCheck className="size-3.5 shrink-0 text-success-fg" />
        <span>{getAutonomyAxesCopy().title}</span>
      </div>
      <AutonomyAxesControl axes={axes} disabled={disabled} compact onUpdateAutonomy={handleUpdate} />
    </div>
  );
}

export function ControlLevelSwitcherView({
  autonomy,
  enabled,
  busyAction,
  autoDecisionsCount = 0,
  infoMenuOpen,
  onSelectLevel,
  onUpdateAutonomy,
  onOpenChat,
}: ControlLevelSwitcherViewProps) {
  useT();
  const locale = getLocale();
  const currentLevel = enabled ? resolveEffectiveControlLevel(autonomy) : "a0";
  const axes = enabled ? resolveEffectiveAutonomyAxes(autonomy) : buildFallbackAutonomyAxes("a0");
  const disabled = !enabled || Boolean(busyAction);
  const compactMeta = formatHumanAutonomyLabel(axes, locale);
  const leaseRemaining = enabled ? formatRemainingLease(axes.leaseUntil, locale) : null;
  const copy = getAutonomyAxesCopy(locale);
  const [uncontrolledOpen, setUncontrolledOpen] = React.useState(false);
  const triggerRef = React.useRef<HTMLButtonElement | null>(null);
  const effectiveOpen = infoMenuOpen ?? uncontrolledOpen;

  const handleOpenChange = React.useCallback((next: boolean) => {
    setUncontrolledOpen(next);
    if (!next) requestAnimationFrame(() => triggerRef.current?.blur());
  }, []);

  const tooltipSummary = `${copy.stages[axes.autoStage].label} · ${copy.risks[axes.maxAutoRisk].label}`;

  return (
    <span
      data-control-level-switcher="true"
      data-control-level-current={currentLevel}
      data-autonomy-preset-active={compactMeta.preset}
      data-auto-stage={axes.autoStage}
      data-max-auto-risk={axes.maxAutoRisk}
      className="hidden md:inline-flex shrink-0 items-center gap-1"
    >
      <Popover open={effectiveOpen} onOpenChange={handleOpenChange}>
        <Tooltip content={`${copy.title}: ${tooltipSummary}`} disabled={effectiveOpen}>
          <PopoverTrigger
            render={
              <Button
                ref={triggerRef}
                variant="ghost"
                size="xs"
                aria-label={`${copy.title}: ${compactMeta.label}`}
                data-control-level-trigger="true"
                data-control-level={currentLevel}
                className="h-7 gap-1.5 rounded-lg px-2 text-[11px] font-medium text-foreground-secondary hover:text-foreground"
              >
                <span className={cn("size-1.5 rounded-full shrink-0", compactMeta.dotClass)} />
                <span className="max-w-[148px] truncate">{compactMeta.label}</span>
                {leaseRemaining && (
                  <span
                    data-autonomy-lease-badge="true"
                    className="inline-flex items-center gap-0.5 rounded bg-surface-subtle px-1 py-0.5 font-mono text-[10px] text-muted-foreground"
                  >
                    <Clock className="size-2.5 shrink-0" />
                    {leaseRemaining}
                  </span>
                )}
                <ChevronDown className="size-3 shrink-0 text-muted-foreground" />
              </Button>
            }
          />
        </Tooltip>
        <PopoverContent align="end" className="w-[368px] p-3">
          <ControlLevelInfoMenuBody
            currentLevel={currentLevel}
            autonomy={autonomy}
            disabled={disabled}
            onSelectLevel={onSelectLevel}
            onUpdateAutonomy={onUpdateAutonomy}
          />
        </PopoverContent>
      </Popover>
      {enabled && autoDecisionsCount > 0 && (
        <Tooltip content={t("coordinator.controlLevelAutoDecisionsTooltip", { count: autoDecisionsCount })}>
          <button
            type="button"
            data-control-level-auto-badge={autoDecisionsCount}
            onClick={() => (onOpenChat ? onOpenChat() : requestOpenAgentChat())}
            className="inline-flex items-center cursor-pointer"
          >
            <Badge variant="info" mono className="h-5 gap-1 px-1.5 py-0 text-[10px] leading-none">
              <Bot className="size-2.5" />
              {t("coordinator.controlLevelAutoDecisionsBadge", { count: autoDecisionsCount })}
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
      onUpdateAutonomy={autonomyCtl.updateAutonomy}
      onOpenChat={onOpenChat}
    />
  );
}
