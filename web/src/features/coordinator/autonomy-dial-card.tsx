import { Clock, Minus, Plus, Save, ShieldCheck } from "lucide-react";
import * as React from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { DisclosureSection } from "@/components/ui/disclosure-section";
import { Input } from "@/components/ui/input";
import { cn } from "@/lib/cn";
import { getLocale, t, useT } from "@/lib/i18n";
import {
  type AutonomyMode,
  type ControlLevel,
  type CoordinatorAutonomyStatus,
  type CoordinatorAutonomyUpdateRequest,
  normalizeAutonomyMode,
  resolveEffectiveAutonomyAxes,
  resolveEffectiveControlLevel,
} from "./autonomy-api";
import {
  formatAutonomyCompactLabel,
  formatRemainingLease,
  getAutonomyAxesCopy,
} from "./autonomy-axes-copy";
import { AutonomyCalibrationBanner } from "./autonomy-calibration-banner";
import { AutonomyAxesControl } from "./control-level-switcher";

export const AUTONOMY_BOUNDS = {
  auditSamplePct: { min: 0, max: 50 },
  mergeVetoSeconds: { min: 0, max: 60 },
} as const;

export interface AutonomyParamsValidation {
  valid: boolean;
  auditSamplePct: number | null;
  mergeVetoSeconds: number | null;
  errors: { auditSamplePct?: string; mergeVetoSeconds?: string };
}

function parseLimitInt(raw: string | number): number | null {
  if (typeof raw === "number") return Number.isInteger(raw) ? raw : null;
  const s = raw.trim();
  if (!/^-?\d+$/.test(s)) return null;
  const n = Number.parseInt(s, 10);
  return Number.isSafeInteger(n) ? n : null;
}

export function validateAutonomyDraft(
  auditRaw: string | number,
  vetoRaw: string | number,
): AutonomyParamsValidation {
  const auditSamplePct = parseLimitInt(auditRaw);
  const mergeVetoSeconds = parseLimitInt(vetoRaw);
  const errors: AutonomyParamsValidation["errors"] = {};
  const { auditSamplePct: ap, mergeVetoSeconds: vs } = AUTONOMY_BOUNDS;
  if (auditSamplePct === null || auditSamplePct < ap.min || auditSamplePct > ap.max) {
    errors.auditSamplePct = t("coordinator.intRangeError", { min: ap.min, max: ap.max });
  }
  if (mergeVetoSeconds === null || mergeVetoSeconds < vs.min || mergeVetoSeconds > vs.max) {
    errors.mergeVetoSeconds = t("coordinator.intRangeError", { min: vs.min, max: vs.max });
  }
  return {
    valid: !errors.auditSamplePct && !errors.mergeVetoSeconds,
    auditSamplePct: errors.auditSamplePct ? null : auditSamplePct,
    mergeVetoSeconds: errors.mergeVetoSeconds ? null : mergeVetoSeconds,
    errors,
  };
}

export function buildAutonomyParamsRequest(
  current: Pick<CoordinatorAutonomyStatus, "audit_sample_pct" | "merge_veto_seconds"> | null | undefined,
  auditRaw: string | number,
  vetoRaw: string | number,
): CoordinatorAutonomyUpdateRequest | null {
  const check = validateAutonomyDraft(auditRaw, vetoRaw);
  if (!check.valid || check.auditSamplePct === null || check.mergeVetoSeconds === null) return null;
  if (
    current &&
    current.audit_sample_pct === check.auditSamplePct &&
    current.merge_veto_seconds === check.mergeVetoSeconds
  ) {
    return null;
  }
  return { audit_sample_pct: check.auditSamplePct, merge_veto_seconds: check.mergeVetoSeconds };
}

export interface CoordinatorAutonomyDialProps {
  autonomy: CoordinatorAutonomyStatus | null;
  enabled: boolean;
  busyAction: string | null;
  compact?: boolean;
  onUpdateAutonomy: (req: CoordinatorAutonomyUpdateRequest) => Promise<unknown> | void;
}

function AutonomyStepField({
  id,
  label,
  rangeHint,
  fieldKey,
  value,
  min,
  max,
  disabled,
  error,
  onChange,
  onStep,
}: {
  id: string;
  label: string;
  rangeHint: string;
  fieldKey: string;
  value: string;
  min: number;
  max: number;
  disabled: boolean;
  error?: string;
  onChange: (value: string) => void;
  onStep: (delta: number) => void;
}) {
  const num = Number.parseInt(value, 10);
  const canDec = !disabled && (!Number.isFinite(num) || num > min);
  const canInc = !disabled && (!Number.isFinite(num) || num < max);
  return (
    <div className="min-w-0 space-y-1">
      <div className="flex items-center justify-between gap-2">
        <label htmlFor={id} className="text-[11px] font-medium text-foreground-secondary">
          {label}
        </label>
        <span className="font-mono text-[10px] text-muted-foreground">{rangeHint}</span>
      </div>
      <div className="inline-flex items-center gap-1">
        <Button
          type="button"
          variant="outline"
          size="icon-sm"
          disabled={!canDec}
          aria-label={`- ${label}`}
          data-coordinator-limit-dec={fieldKey}
          onClick={() => onStep(-1)}
        >
          <Minus className="size-3" />
        </Button>
        <Input
          id={id}
          type="number"
          inputMode="numeric"
          min={min}
          max={max}
          step={1}
          value={value}
          disabled={disabled}
          aria-invalid={error ? "true" : undefined}
          data-autonomy-field={fieldKey}
          onChange={(e) => onChange(e.target.value)}
          className="h-7 w-16 px-2 text-center font-mono text-[12px] tabular-nums [appearance:textfield] [&::-webkit-inner-spin-button]:appearance-none [&::-webkit-outer-spin-button]:appearance-none"
        />
        <Button
          type="button"
          variant="outline"
          size="icon-sm"
          disabled={!canInc}
          aria-label={`+ ${label}`}
          data-coordinator-limit-inc={fieldKey}
          onClick={() => onStep(1)}
        >
          <Plus className="size-3" />
        </Button>
      </div>
      {error && (
        <p role="alert" data-coordinator-limit-error={fieldKey} className="text-[10.5px] text-danger-fg">
          {error}
        </p>
      )}
    </div>
  );
}

export function AutonomyAdvancedParamsDisclosure({
  autonomy,
  enabled,
  busyAction,
  defaultOpen = false,
  onUpdateAutonomy,
}: {
  autonomy: CoordinatorAutonomyStatus;
  enabled: boolean;
  busyAction: string | null;
  defaultOpen?: boolean;
  onUpdateAutonomy: (req: CoordinatorAutonomyUpdateRequest) => Promise<unknown> | void;
}) {
  const tr = useT();
  const copy = getAutonomyAxesCopy();
  const [draft, setDraft] = React.useState<{ auditPct: string; vetoSec: string } | null>(null);
  const idPrefix = React.useId();

  const auditText = draft?.auditPct ?? String(autonomy.audit_sample_pct);
  const vetoText = draft?.vetoSec ?? String(autonomy.merge_veto_seconds);
  const validation = validateAutonomyDraft(auditText, vetoText);
  const payload = buildAutonomyParamsRequest(autonomy, auditText, vetoText);
  const isBusy = Boolean(busyAction);
  const { auditSamplePct: ap, mergeVetoSeconds: vs } = AUTONOMY_BOUNDS;

  const updateField = (key: "auditPct" | "vetoSec", val: string) =>
    setDraft((prev) => ({
      auditPct: prev?.auditPct ?? String(autonomy.audit_sample_pct),
      vetoSec: prev?.vetoSec ?? String(autonomy.merge_veto_seconds),
      [key]: val,
    }));

  const stepField = (key: "auditPct" | "vetoSec", delta: number, min: number, max: number) =>
    setDraft((prev) => {
      const curA = prev?.auditPct ?? String(autonomy.audit_sample_pct);
      const curV = prev?.vetoSec ?? String(autonomy.merge_veto_seconds);
      const base = Number.parseInt(key === "auditPct" ? curA : curV, 10);
      const fb = key === "auditPct" ? autonomy.audit_sample_pct : autonomy.merge_veto_seconds;
      return {
        auditPct: curA,
        vetoSec: curV,
        [key]: String(Math.min(max, Math.max(min, (Number.isFinite(base) ? base : fb) + delta))),
      };
    });

  const handleSave = async () => {
    if (!enabled || isBusy || !payload) return;
    if ((await onUpdateAutonomy(payload)) !== null) setDraft(null);
  };

  return (
    <DisclosureSection
      title={copy.advancedLabel}
      collapsedSummary={`${autonomy.audit_sample_pct}% · ${autonomy.merge_veto_seconds}s`}
      defaultOpen={defaultOpen}
      variant="hairline"
      divided={false}
      data-autonomy-advanced-disclosure="true"
    >
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div className="flex flex-wrap items-start gap-x-4 gap-y-2">
          <AutonomyStepField
            id={`${idPrefix}-audit`}
            label={tr("coordinator.auditSampleLabel")}
            rangeHint={`${ap.min}-${ap.max}%`}
            fieldKey="audit_sample_pct"
            value={auditText}
            min={ap.min}
            max={ap.max}
            disabled={!enabled || isBusy}
            error={validation.errors.auditSamplePct}
            onChange={(v) => updateField("auditPct", v)}
            onStep={(d) => stepField("auditPct", d, ap.min, ap.max)}
          />
          <AutonomyStepField
            id={`${idPrefix}-veto`}
            label={tr("coordinator.vetoWindowA4Label")}
            rangeHint={`${vs.min}-${vs.max}s`}
            fieldKey="merge_veto_seconds"
            value={vetoText}
            min={vs.min}
            max={vs.max}
            disabled={!enabled || isBusy}
            error={validation.errors.mergeVetoSeconds}
            onChange={(v) => updateField("vetoSec", v)}
            onStep={(d) => stepField("vetoSec", d, vs.min, vs.max)}
          />
        </div>
        <div className="flex items-center gap-1.5">
          {draft !== null && (
            <Button
              type="button"
              variant="ghost"
              size="xs"
              disabled={isBusy}
              onClick={() => setDraft(null)}
            >
              {tr("coordinator.autonomyResetBtn")}
            </Button>
          )}
          <Button
            type="button"
            variant="success"
            size="xs"
            data-autonomy-save="true"
            disabled={!enabled || isBusy || !payload}
            onClick={() => void handleSave()}
          >
            <Save className="size-3" />
            {busyAction === "autonomy"
              ? tr("coordinator.autonomySavingBtn")
              : tr("coordinator.autonomySaveBtn")}
          </Button>
        </div>
      </div>
    </DisclosureSection>
  );
}

export function CoordinatorAutonomyDial({
  autonomy,
  enabled,
  busyAction,
  compact = false,
  onUpdateAutonomy,
}: CoordinatorAutonomyDialProps) {
  useT();
  if (!autonomy) return null;

  const locale = getLocale();
  const copy = getAutonomyAxesCopy(locale);
  const currentLevel: ControlLevel = resolveEffectiveControlLevel(autonomy);
  const axes = resolveEffectiveAutonomyAxes(autonomy);
  const compactMeta = formatAutonomyCompactLabel(axes, locale);
  const leaseRemaining = formatRemainingLease(axes.leaseUntil, locale);
  const currentMode: AutonomyMode = normalizeAutonomyMode(autonomy.autonomy_mode);
  const isBusy = Boolean(busyAction);

  const handleSelectLevel = (level: ControlLevel) => {
    if (!enabled || isBusy || level === currentLevel) return;
    void onUpdateAutonomy({ control_level: level });
  };

  return (
    <div
      data-autonomy-dial={compact ? "compact" : "full"}
      data-autonomy-active-mode={currentMode}
      data-autonomy-control-level={currentLevel}
      data-auto-stage={axes.autoStage}
      data-max-auto-risk={axes.maxAutoRisk}
      className={cn(
        "space-y-3 rounded-xl border border-border-subtle bg-surface-subtle/40 px-3.5 py-3",
        compact && "bg-surface/92 py-2.5",
      )}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-1.5 text-[12px] font-medium text-foreground">
          <ShieldCheck className="size-3.5 shrink-0 text-success-fg" />
          <span>{copy.title}</span>
          <Badge variant="outline" className="h-5 gap-1 px-1.5 py-0 text-[10.5px]">
            <span className={cn("size-1.5 rounded-full shrink-0", compactMeta.dotClass)} />
            <span>{compactMeta.label}</span>
          </Badge>
          {leaseRemaining && (
            <Badge
              variant="info"
              mono
              data-autonomy-lease-badge="true"
              className="h-5 gap-1 px-1.5 py-0 text-[10px]"
            >
              <Clock className="size-2.5 shrink-0" />
              {leaseRemaining}
            </Badge>
          )}
        </div>
      </div>

      <AutonomyAxesControl
        axes={axes}
        disabled={!enabled || isBusy}
        compact={compact}
        onUpdateAutonomy={onUpdateAutonomy}
      />

      <AutonomyCalibrationBanner
        autonomy={autonomy}
        enabled={enabled}
        busyAction={busyAction}
        onApplyLevel={handleSelectLevel}
      />

      {!compact && (
        <AutonomyAdvancedParamsDisclosure
          autonomy={autonomy}
          enabled={enabled}
          busyAction={busyAction}
          onUpdateAutonomy={onUpdateAutonomy}
        />
      )}
    </div>
  );
}
