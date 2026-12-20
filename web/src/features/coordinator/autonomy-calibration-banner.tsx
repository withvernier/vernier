import { ArrowDownRight, ArrowUpRight, Sparkles, X } from "lucide-react";
import * as React from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/cn";
import { t, useT } from "@/lib/i18n";
import {
  CONTROL_LEVELS,
  type ControlLevel,
  controlLevelRank,
  type CoordinatorAutonomyStatus,
  resolveEffectiveControlLevel,
} from "./autonomy-api";

export interface CalibrationSuggestion {
  key: string;
  currentLevel: ControlLevel;
  suggestedLevel: ControlLevel;
  isUpgrade: boolean;
  delegatedCount: number;
  overrideCount: number;
  agreementPct: number;
  reason: string;
}

const VALID_SUGGESTED_LEVELS = new Set<string>(["a0", "a1", "a2", "a3", "a4"]);

export function resolveCalibrationSuggestion(
  autonomy?: CoordinatorAutonomyStatus | null,
): CalibrationSuggestion | null {
  const cal = autonomy?.calibration;
  if (!cal || !cal.suggested_level) return null;
  const rawSuggested = cal.suggested_level.trim().toLowerCase();
  if (!VALID_SUGGESTED_LEVELS.has(rawSuggested)) return null;
  const suggestedLevel = rawSuggested as ControlLevel;
  const currentLevel = resolveEffectiveControlLevel(autonomy);
  if (suggestedLevel === currentLevel) return null;

  const isUpgrade = controlLevelRank(suggestedLevel) > controlLevelRank(currentLevel);
  const overrideRate = Math.min(1, Math.max(0, cal.override_rate ?? 0));
  const agreementPct = Math.round((1 - overrideRate) * 100);
  const targetCode = CONTROL_LEVELS[suggestedLevel].code;
  const reason =
    cal.suggestion_reason?.trim() ||
    (isUpgrade
      ? t("coordinator.calibrationUpgradeReason", {
          count: cal.delegated_count,
          level: targetCode,
        })
      : t("coordinator.calibrationDowngradeReason", {
          rate: Math.round(overrideRate * 100),
          level: targetCode,
        }));

  return {
    key: `${currentLevel}->${suggestedLevel}:${cal.delegated_count}:${cal.override_count}`,
    currentLevel,
    suggestedLevel,
    isUpgrade,
    delegatedCount: cal.delegated_count,
    overrideCount: cal.override_count,
    agreementPct,
    reason,
  };
}

export interface AutonomyCalibrationBannerProps {
  autonomy: CoordinatorAutonomyStatus | null | undefined;
  enabled: boolean;
  busyAction: string | null;
  onApplyLevel: (level: ControlLevel) => Promise<unknown> | void;
  className?: string;
}

export function AutonomyCalibrationBanner({
  autonomy,
  enabled,
  busyAction,
  onApplyLevel,
  className,
}: AutonomyCalibrationBannerProps) {
  const tr = useT();
  const [dismissedKey, setDismissedKey] = React.useState<string | null>(null);
  const suggestion = resolveCalibrationSuggestion(autonomy);

  if (!enabled || !suggestion || dismissedKey === suggestion.key) {
    return null;
  }

  const targetMeta = CONTROL_LEVELS[suggestion.suggestedLevel];
  const DirectionIcon = suggestion.isUpgrade ? ArrowUpRight : ArrowDownRight;

  return (
    <div
      role="status"
      data-calibration-banner="true"
      data-calibration-direction={suggestion.isUpgrade ? "upgrade" : "downgrade"}
      data-calibration-suggested={suggestion.suggestedLevel}
      className={cn(
        "flex flex-wrap items-center justify-between gap-2.5 rounded-xl border px-3 py-2 text-[11.5px]",
        suggestion.isUpgrade
          ? "border-info-border/75 bg-info-bg/35 text-foreground"
          : "border-warning-border/75 bg-warning-bg/35 text-foreground",
        className,
      )}
    >
      <div className="min-w-0 flex-1 space-y-0.5">
        <div className="flex flex-wrap items-center gap-1.5">
          <Sparkles
            className={cn(
              "size-3.5 shrink-0",
              suggestion.isUpgrade ? "text-info-fg" : "text-warning-fg",
            )}
          />
          <span className="font-semibold text-foreground">
            {tr("coordinator.calibrationTitle")}
          </span>
          <Badge variant={targetMeta.variant} mono className="h-4 px-1.5 py-0 text-[10px]">
            {CONTROL_LEVELS[suggestion.currentLevel].code} → {targetMeta.code}
          </Badge>
          <span className="font-mono text-[10.5px] text-muted-foreground">
            {tr("coordinator.calibrationStats", {
              delegated: suggestion.delegatedCount,
              overrides: suggestion.overrideCount,
              agreement: suggestion.agreementPct,
            })}
          </span>
        </div>
        <p className="text-[11px] leading-snug text-foreground-secondary">
          {suggestion.reason}
        </p>
      </div>
      <div className="flex shrink-0 items-center gap-1.5">
        <Button
          type="button"
          variant={suggestion.isUpgrade ? "primary" : "outline"}
          size="xs"
          disabled={Boolean(busyAction)}
          data-calibration-apply={suggestion.suggestedLevel}
          onClick={() => void onApplyLevel(suggestion.suggestedLevel)}
        >
          <DirectionIcon className="size-3" />
          {tr("coordinator.calibrationApplyBtn", { level: targetMeta.code })}
        </Button>
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          aria-label={tr("coordinator.calibrationDismissBtn")}
          data-calibration-dismiss="true"
          onClick={() => setDismissedKey(suggestion.key)}
          className="h-6 w-6 text-muted-foreground hover:text-foreground"
        >
          <X className="size-3" />
        </Button>
      </div>
    </div>
  );
}
