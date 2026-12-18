import * as React from "react";
import {
  CheckCircle2, ChevronDown, FlaskConical, Gauge, Minus, Pencil, Plus, Save, ShieldCheck, Star, X, XCircle,
} from "lucide-react";
import { Status } from "@/components/dice/status";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import { cn } from "@/lib/cn";
import {
  AUTONOMY_MODE_ORDER, AUTONOMY_MODES, normalizeAutonomyMode,
  type AutonomyMode, type CoordinatorAutonomyStatus, type CoordinatorAutonomyUpdateRequest,
} from "./coordinator-header-pill";
import {
  getHookStatusMeta, type CoordinatorStatusResponse, type DetectedRunner,
  type DryRunResult, type ModeRequest, type RunnerProfile, type RunnersConfig,
} from "./types";

export const WAVE_LIMITS_BOUNDS = {
  maxParallel: { min: 1, max: 32 },
  waveBudget: { min: 0, max: 500 },
} as const;

export const AUTONOMY_BOUNDS = {
  auditSamplePct: { min: 0, max: 50 },
  mergeVetoSeconds: { min: 0, max: 60 },
} as const;

export interface WaveLimitsValidation {
  valid: boolean; maxParallel: number | null; waveBudget: number | null;
  errors: { maxParallel?: string; waveBudget?: string };
}

export interface AutonomyParamsValidation {
  valid: boolean; auditSamplePct: number | null; mergeVetoSeconds: number | null;
  errors: { auditSamplePct?: string; mergeVetoSeconds?: string };
}

function parseLimitInt(raw: string | number): number | null {
  if (typeof raw === "number") return Number.isInteger(raw) ? raw : null;
  const t = raw.trim();
  if (!/^-?\d+$/.test(t)) return null;
  const n = Number.parseInt(t, 10);
  return Number.isSafeInteger(n) ? n : null;
}

export function validateLimitsDraft(maxParallelRaw: string | number, waveBudgetRaw: string | number): WaveLimitsValidation {
  const maxParallel = parseLimitInt(maxParallelRaw);
  const waveBudget = parseLimitInt(waveBudgetRaw);
  const errors: WaveLimitsValidation["errors"] = {};
  const { maxParallel: mp, waveBudget: wb } = WAVE_LIMITS_BOUNDS;
  if (maxParallel === null || maxParallel < mp.min || maxParallel > mp.max) errors.maxParallel = `Введите целое от ${mp.min} до ${mp.max}`;
  if (waveBudget === null || waveBudget < wb.min || waveBudget > wb.max) errors.waveBudget = `Введите целое от ${wb.min} до ${wb.max}`;
  return { valid: !errors.maxParallel && !errors.waveBudget, maxParallel: errors.maxParallel ? null : maxParallel, waveBudget: errors.waveBudget ? null : waveBudget, errors };
}

export function buildLimitsModeRequest(
  current: Pick<CoordinatorStatusResponse, "max_parallel" | "wave_budget"> | null | undefined,
  maxParallelRaw: string | number,
  waveBudgetRaw: string | number,
): ModeRequest | null {
  const check = validateLimitsDraft(maxParallelRaw, waveBudgetRaw);
  if (!check.valid || check.maxParallel === null || check.waveBudget === null) return null;
  if (current && current.max_parallel === check.maxParallel && current.wave_budget === check.waveBudget) return null;
  return { max_parallel: check.maxParallel, wave_budget: check.waveBudget };
}

export function validateAutonomyDraft(auditRaw: string | number, vetoRaw: string | number): AutonomyParamsValidation {
  const auditSamplePct = parseLimitInt(auditRaw);
  const mergeVetoSeconds = parseLimitInt(vetoRaw);
  const errors: AutonomyParamsValidation["errors"] = {};
  const { auditSamplePct: ap, mergeVetoSeconds: vs } = AUTONOMY_BOUNDS;
  if (auditSamplePct === null || auditSamplePct < ap.min || auditSamplePct > ap.max) errors.auditSamplePct = `Введите целое от ${ap.min} до ${ap.max}`;
  if (mergeVetoSeconds === null || mergeVetoSeconds < vs.min || mergeVetoSeconds > vs.max) errors.mergeVetoSeconds = `Введите целое от ${vs.min} до ${vs.max}`;
  return { valid: !errors.auditSamplePct && !errors.mergeVetoSeconds, auditSamplePct: errors.auditSamplePct ? null : auditSamplePct, mergeVetoSeconds: errors.mergeVetoSeconds ? null : mergeVetoSeconds, errors };
}

export function buildAutonomyParamsRequest(
  current: Pick<CoordinatorAutonomyStatus, "audit_sample_pct" | "merge_veto_seconds"> | null | undefined,
  auditRaw: string | number,
  vetoRaw: string | number,
): CoordinatorAutonomyUpdateRequest | null {
  const check = validateAutonomyDraft(auditRaw, vetoRaw);
  if (!check.valid || check.auditSamplePct === null || check.mergeVetoSeconds === null) return null;
  if (current && current.audit_sample_pct === check.auditSamplePct && current.merge_veto_seconds === check.mergeVetoSeconds) return null;
  return { audit_sample_pct: check.auditSamplePct, merge_veto_seconds: check.mergeVetoSeconds };
}

export interface CoordinatorRunnersPanelProps {
  runners: DetectedRunner[]; defaultProfile: string; chiefProfile?: string; intakeProfile?: string;
  enabled: boolean; busyAction: string | null; status?: CoordinatorStatusResponse | null;
  autonomy?: CoordinatorAutonomyStatus | null; initialDryRuns?: Record<string, DryRunResult>;
  onSaveRunners: (cfg: RunnersConfig) => Promise<unknown> | void;
  onChangeChiefProfile?: (profileId: string) => void;
  onChangeIntakeProfile?: (profileId: string) => void;
  onDryRun: (id: string) => Promise<DryRunResult | null>;
  onUpdateLimits?: (req: ModeRequest) => Promise<unknown> | void;
  onUpdateAutonomy?: (req: CoordinatorAutonomyUpdateRequest) => Promise<unknown> | void;
}

export interface CoordinatorLimitsEditorProps {
  status: CoordinatorStatusResponse | null; enabled: boolean; busyAction: string | null;
  variant?: "inline" | "card"; initialDraft?: { maxParallel: string; waveBudget: string } | null;
  onSaveLimits: (req: ModeRequest) => Promise<unknown> | void; onCancel?: () => void;
}

export interface CoordinatorAutonomyDialProps {
  autonomy: CoordinatorAutonomyStatus | null; enabled: boolean; busyAction: string | null;
  compact?: boolean; onUpdateAutonomy: (req: CoordinatorAutonomyUpdateRequest) => Promise<unknown> | void;
}

function StepNumberField({
  id, label, rangeHint, fieldAttr, value, min, max, disabled, error, onChange, onStep,
}: {
  id: string; label: string; rangeHint: string; fieldAttr: Record<string, string>;
  value: string; min: number; max: number; disabled: boolean; error?: string;
  onChange: (value: string) => void; onStep: (delta: number) => void;
}) {
  const num = Number.parseInt(value, 10);
  const canDec = !disabled && (!Number.isFinite(num) || num > min);
  const canInc = !disabled && (!Number.isFinite(num) || num < max);
  const fieldKey = fieldAttr["data-coordinator-limit"] || fieldAttr["data-autonomy-field"] || "";
  return (
    <div className="min-w-0 space-y-1">
      <div className="flex items-center justify-between gap-2">
        <label htmlFor={id} className="text-[11px] font-medium text-foreground-secondary">{label}</label>
        <span className="font-mono text-[10px] text-muted-foreground">{rangeHint}</span>
      </div>
      <div className="inline-flex items-center gap-1">
        <Button type="button" variant="outline" size="icon-sm" disabled={!canDec} aria-label={`Уменьшить ${label.toLowerCase()}`} data-coordinator-limit-dec={fieldKey} onClick={() => onStep(-1)}>
          <Minus className="size-3" />
        </Button>
        <Input
          id={id} type="number" inputMode="numeric" min={min} max={max} step={1} value={value} disabled={disabled}
          aria-invalid={error ? "true" : undefined} {...fieldAttr} onChange={(e) => onChange(e.target.value)}
          className="h-7 w-16 px-2 text-center font-mono text-[12px] tabular-nums [appearance:textfield] [&::-webkit-inner-spin-button]:appearance-none [&::-webkit-outer-spin-button]:appearance-none"
        />
        <Button type="button" variant="outline" size="icon-sm" disabled={!canInc} aria-label={`Увеличить ${label.toLowerCase()}`} data-coordinator-limit-inc={fieldKey} onClick={() => onStep(1)}>
          <Plus className="size-3" />
        </Button>
      </div>
      {error && <p role="alert" data-coordinator-limit-error={fieldKey} className="text-[10.5px] text-danger-fg">{error}</p>}
    </div>
  );
}

export function AutonomyModeSelector({
  currentMode, disabled, onSelectMode,
}: {
  currentMode: AutonomyMode; disabled: boolean; onSelectMode: (mode: AutonomyMode) => void;
}) {
  return (
    <SegmentedTrack role="radiogroup" aria-label="Регулятор автономии">
      {AUTONOMY_MODE_ORDER.map((mode) => {
        const meta = AUTONOMY_MODES[mode];
        const active = currentMode === mode;
        return (
          <SegmentedItem key={mode} active={active} role="radio" aria-checked={active} data-autonomy-mode={mode} disabled={disabled} onClick={() => onSelectMode(mode)}>
            <span className={cn("size-1.5 rounded-full", meta.dotClass)} />
            {meta.label}
          </SegmentedItem>
        );
      })}
    </SegmentedTrack>
  );
}

export function CoordinatorAutonomyDial({
  autonomy, enabled, busyAction, compact = false, onUpdateAutonomy,
}: CoordinatorAutonomyDialProps) {
  const [draft, setDraft] = React.useState<{ auditPct: string; vetoSec: string } | null>(null);
  const idPrefix = React.useId();
  if (!autonomy) return null;

  const currentMode: AutonomyMode = normalizeAutonomyMode(autonomy.autonomy_mode);
  const modeMeta = AUTONOMY_MODES[currentMode];
  const auditText = draft?.auditPct ?? String(autonomy.audit_sample_pct);
  const vetoText = draft?.vetoSec ?? String(autonomy.merge_veto_seconds);
  const validation = validateAutonomyDraft(auditText, vetoText);
  const payload = buildAutonomyParamsRequest(autonomy, auditText, vetoText);
  const isBusy = Boolean(busyAction);
  const { auditSamplePct: ap, mergeVetoSeconds: vs } = AUTONOMY_BOUNDS;

  const updateField = (key: "auditPct" | "vetoSec", val: string) =>
    setDraft((prev) => ({ auditPct: prev?.auditPct ?? String(autonomy.audit_sample_pct), vetoSec: prev?.vetoSec ?? String(autonomy.merge_veto_seconds), [key]: val }));
  const stepField = (key: "auditPct" | "vetoSec", delta: number, min: number, max: number) =>
    setDraft((prev) => {
      const curA = prev?.auditPct ?? String(autonomy.audit_sample_pct);
      const curV = prev?.vetoSec ?? String(autonomy.merge_veto_seconds);
      const base = Number.parseInt(key === "auditPct" ? curA : curV, 10);
      const fb = key === "auditPct" ? autonomy.audit_sample_pct : autonomy.merge_veto_seconds;
      return { auditPct: curA, vetoSec: curV, [key]: String(Math.min(max, Math.max(min, (Number.isFinite(base) ? base : fb) + delta))) };
    });

  const handleSelectMode = (mode: AutonomyMode) => {
    if (!enabled || isBusy || mode === currentMode) return;
    void onUpdateAutonomy({ autonomy_mode: mode });
  };
  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!enabled || isBusy || !payload) return;
    if ((await onUpdateAutonomy(payload)) !== null) setDraft(null);
  };

  return (
    <form
      onSubmit={(e) => void handleSubmit(e)}
      data-autonomy-dial={compact ? "compact" : "full"}
      data-autonomy-active-mode={currentMode}
      className={cn("rounded-xl border border-border-subtle bg-surface-subtle/40 px-3.5 py-2.5", compact && "bg-surface/92 py-2")}
    >
      <div className="flex flex-wrap items-center justify-between gap-2.5">
        <div className="min-w-0 space-y-0.5">
          <div className="flex flex-wrap items-center gap-1.5 text-[12px] font-medium text-foreground">
            <ShieldCheck className="size-3.5 text-success-fg shrink-0" />
            <span>Регулятор автономии</span>
            <Badge variant={modeMeta.variant} className="h-4 px-1.5 py-0 text-[10px]">{modeMeta.label}</Badge>
          </div>
          <p className="text-[11px] text-muted-foreground">{modeMeta.description}</p>
        </div>
        <AutonomyModeSelector currentMode={currentMode} disabled={!enabled || isBusy} onSelectMode={handleSelectMode} />
      </div>
      {!compact && (
        <div className="mt-2.5 flex flex-wrap items-end justify-between gap-3 border-t border-border-subtle/70 pt-2.5">
          <div className="flex flex-wrap items-start gap-x-4 gap-y-2">
            <StepNumberField
              id={`${idPrefix}-audit`} label="Выборочный аудит (%)" rangeHint={`${ap.min}–${ap.max}%`}
              fieldAttr={{ "data-autonomy-field": "audit_sample_pct" }} value={auditText} min={ap.min} max={ap.max}
              disabled={!enabled || isBusy} error={validation.errors.auditSamplePct}
              onChange={(v) => updateField("auditPct", v)} onStep={(d) => stepField("auditPct", d, ap.min, ap.max)}
            />
            <StepNumberField
              id={`${idPrefix}-veto`} label="Окно вето L4 (с)" rangeHint={`${vs.min}–${vs.max}с`}
              fieldAttr={{ "data-autonomy-field": "merge_veto_seconds" }} value={vetoText} min={vs.min} max={vs.max}
              disabled={!enabled || isBusy} error={validation.errors.mergeVetoSeconds}
              onChange={(v) => updateField("vetoSec", v)} onStep={(d) => stepField("vetoSec", d, vs.min, vs.max)}
            />
          </div>
          <div className="flex items-center gap-1.5">
            {draft !== null && <Button type="button" variant="ghost" size="xs" disabled={isBusy} onClick={() => setDraft(null)}>Сбросить</Button>}
            <Button type="submit" variant="success" size="xs" data-autonomy-save="true" disabled={!enabled || isBusy || !payload}>
              <Save className="size-3" />{busyAction === "autonomy" ? "Сохранение…" : "Сохранить"}
            </Button>
          </div>
        </div>
      )}
    </form>
  );
}

export function CoordinatorLimitsEditor({
  status, enabled, busyAction, variant = "card", initialDraft = null, onSaveLimits, onCancel,
}: CoordinatorLimitsEditorProps) {
  const [draft, setDraft] = React.useState<{ maxParallel: string; waveBudget: string } | null>(() => initialDraft);
  const lastPositiveBudgetRef = React.useRef(status && status.wave_budget > 0 ? String(status.wave_budget) : "6");
  const idPrefix = React.useId();
  if (!status) return null;

  const maxParallelText = draft?.maxParallel ?? String(status.max_parallel);
  const waveBudgetText = draft?.waveBudget ?? String(status.wave_budget);
  const isUnlimited = waveBudgetText.trim() === "0";
  const validation = validateLimitsDraft(maxParallelText, waveBudgetText);
  const payload = buildLimitsModeRequest(status, maxParallelText, waveBudgetText);
  const isDirty = draft !== null && (maxParallelText !== String(status.max_parallel) || waveBudgetText !== String(status.wave_budget));
  const isBusy = Boolean(busyAction);
  const isSaving = busyAction === "limits";
  const { maxParallel: mp, waveBudget: wb } = WAVE_LIMITS_BOUNDS;

  const updateField = (key: "maxParallel" | "waveBudget", value: string) =>
    setDraft((prev) => ({ maxParallel: prev?.maxParallel ?? String(status.max_parallel), waveBudget: prev?.waveBudget ?? String(status.wave_budget), [key]: value }));
  const stepField = (key: "maxParallel" | "waveBudget", delta: number, min: number, max: number) =>
    setDraft((prev) => {
      const curMp = prev?.maxParallel ?? String(status.max_parallel);
      const curWb = prev?.waveBudget ?? String(status.wave_budget);
      const base = Number.parseInt(key === "maxParallel" ? curMp : curWb, 10);
      const fallback = key === "maxParallel" ? status.max_parallel : status.wave_budget;
      return { maxParallel: curMp, waveBudget: curWb, [key]: String(Math.min(max, Math.max(min, (Number.isFinite(base) ? base : fallback) + delta))) };
    });
  const handleToggleUnlimited = (checked: boolean) => {
    if (checked) {
      const cur = Number.parseInt(waveBudgetText, 10);
      if (Number.isFinite(cur) && cur > 0) lastPositiveBudgetRef.current = String(cur);
      updateField("waveBudget", "0");
    } else updateField("waveBudget", lastPositiveBudgetRef.current || "6");
  };
  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!enabled || isBusy || !payload) return;
    if ((await onSaveLimits(payload)) !== null) { setDraft(null); onCancel?.(); }
  };
  const waveSummary = status.wave_budget === 0 ? `волна без лимита (${status.wave_used})` : `волна ${status.wave_used}/${status.wave_budget}`;

  return (
    <form
      onSubmit={(e) => void handleSubmit(e)}
      onKeyDown={(e) => { if (e.key === "Escape" && onCancel) { e.stopPropagation(); setDraft(null); onCancel(); } }}
      data-coordinator-limits-editor={variant}
      className={cn("rounded-xl border border-border-subtle bg-surface-subtle/40 px-3.5 py-2.5", variant === "inline" && "bg-surface/95 shadow-sm")}
    >
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div className="flex flex-wrap items-start gap-x-4 gap-y-2.5">
          <div className="w-full sm:w-auto sm:min-w-[140px] space-y-0.5 self-center">
            <div className="flex items-center gap-1.5 text-[12px] font-medium text-foreground">
              <Gauge className="size-3.5 text-muted-foreground" /><span>Лимиты координатора</span>
            </div>
            <div className="font-mono text-[10.5px] text-muted-foreground">{waveSummary} · парал. {status.max_parallel}</div>
          </div>
          <StepNumberField
            id={`${idPrefix}-mp`} label="Макс. агентов" rangeHint={`${mp.min}–${mp.max}`}
            fieldAttr={{ "data-coordinator-limit": "max_parallel" }} value={maxParallelText} min={mp.min} max={mp.max}
            disabled={!enabled || isBusy} error={validation.errors.maxParallel}
            onChange={(v) => updateField("maxParallel", v)} onStep={(d) => stepField("maxParallel", d, mp.min, mp.max)}
          />
          <div className="min-w-0 space-y-1.5">
            <StepNumberField
              id={`${idPrefix}-wb`} label="Бюджет волны" rangeHint={`${wb.min}–${wb.max}`}
              fieldAttr={{ "data-coordinator-limit": "wave_budget" }} value={waveBudgetText} min={wb.min} max={wb.max}
              disabled={!enabled || isBusy} error={validation.errors.waveBudget}
              onChange={(v) => updateField("waveBudget", v)} onStep={(d) => stepField("waveBudget", d, wb.min, wb.max)}
            />
            <label className="inline-flex items-center gap-1.5 text-[11px] text-foreground-secondary cursor-pointer select-none">
              <input type="checkbox" checked={isUnlimited} disabled={!enabled || isBusy} data-coordinator-wave-unlimited="true" onChange={(e) => handleToggleUnlimited(e.target.checked)} className="rounded border-border" />
              Без лимита волны (0)
            </label>
          </div>
        </div>
        <div className="flex items-center gap-1.5">
          {onCancel ? (
            <Button type="button" variant="ghost" size="xs" disabled={isBusy} onClick={() => { setDraft(null); onCancel(); }}><X className="size-3" />Отмена</Button>
          ) : isDirty ? (
            <Button type="button" variant="ghost" size="xs" disabled={isBusy} onClick={() => setDraft(null)}>Сбросить</Button>
          ) : null}
          <Button type="submit" variant="success" size="xs" data-coordinator-limits-save="true" disabled={!enabled || isBusy || !payload}>
            <Save className="size-3" />{isSaving ? "Сохранение…" : "Сохранить"}
          </Button>
        </div>
      </div>
    </form>
  );
}

interface RunnerDraft {
  id: string; label: string; binary: string; argsText: string; parser: string;
  promptMode: string; idleTimeout: string; maxRuntime: string; enabled: boolean;
}

function runnerToDraft(runner: DetectedRunner): RunnerDraft {
  const args = Array.isArray(runner.profile.args) ? runner.profile.args : [];
  return {
    id: runner.id, label: runner.profile.label || runner.label || runner.id, binary: runner.profile.binary || runner.binary,
    argsText: args.join(" "), parser: runner.profile.parser || "text", promptMode: runner.profile.prompt_mode || "stdin",
    idleTimeout: runner.profile.idle_timeout || "", maxRuntime: runner.profile.max_runtime || "", enabled: runner.profile.enabled !== false,
  };
}

export function buildRunnersConfigForSave(runners: DetectedRunner[], defaultProfile: string, updated?: { id: string; profile: RunnerProfile }): RunnersConfig {
  const profiles: Record<string, RunnerProfile> = {};
  for (const r of runners) profiles[r.id] = { ...r.profile, binary: r.profile.binary || r.binary, label: r.profile.label || r.label };
  if (updated) profiles[updated.id] = updated.profile;
  return { default_profile: defaultProfile || undefined, profiles };
}

function draftToProfile(draft: RunnerDraft, base?: RunnerProfile): RunnerProfile {
  return {
    ...base, label: draft.label.trim() || draft.id, binary: draft.binary.trim(),
    args: draft.argsText.trim().split(/\s+/).filter(Boolean), parser: draft.parser, prompt_mode: draft.promptMode,
    idle_timeout: draft.idleTimeout.trim() || undefined, max_runtime: draft.maxRuntime.trim() || undefined, enabled: draft.enabled,
  };
}

function RunnerEditorOptionsGrid({ draft, onChange }: { draft: RunnerDraft; onChange: (next: RunnerDraft) => void }) {
  const selectCls = "h-7 w-full appearance-none rounded-lg border border-border-subtle bg-surface pl-2 pr-6 font-mono text-[11px] text-foreground outline-none hover:border-border focus:border-border-strong cursor-pointer";
  return (
    <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
      <label className="space-y-1">
        <span className="text-[10.5px] font-medium text-muted-foreground">Парсер</span>
        <span className="relative flex items-center">
          <select aria-label="Парсер вывода" value={draft.parser} onChange={(e) => onChange({ ...draft, parser: e.target.value })} className={selectCls}>
            <option value="codex_jsonl">codex_jsonl</option><option value="claude_jsonl">claude_jsonl</option><option value="text">text</option>
          </select>
          <ChevronDown className="pointer-events-none absolute right-1.5 size-3 text-muted-foreground" />
        </span>
      </label>
      <label className="space-y-1">
        <span className="text-[10.5px] font-medium text-muted-foreground">Промпт</span>
        <span className="relative flex items-center">
          <select aria-label="Способ передачи промпта" value={draft.promptMode} onChange={(e) => onChange({ ...draft, promptMode: e.target.value })} className={selectCls}>
            <option value="stdin">stdin</option><option value="arg">arg</option>
          </select>
          <ChevronDown className="pointer-events-none absolute right-1.5 size-3 text-muted-foreground" />
        </span>
      </label>
      <label className="space-y-1">
        <span className="text-[10.5px] font-medium text-muted-foreground">Idle timeout</span>
        <Input value={draft.idleTimeout} onChange={(e) => onChange({ ...draft, idleTimeout: e.target.value })} placeholder="5m" className="h-7 px-2 font-mono text-[11px]" />
      </label>
      <label className="space-y-1">
        <span className="text-[10.5px] font-medium text-muted-foreground">Max runtime</span>
        <Input value={draft.maxRuntime} onChange={(e) => onChange({ ...draft, maxRuntime: e.target.value })} placeholder="45m" className="h-7 px-2 font-mono text-[11px]" />
      </label>
    </div>
  );
}

function RunnerEditorForm({
  draft, isNew, saving, onChange, onSave, onCancel,
}: {
  draft: RunnerDraft; isNew?: boolean; saving: boolean; onChange: (next: RunnerDraft) => void; onSave: () => void; onCancel: () => void;
}) {
  const canSave = Boolean(draft.id.trim() && draft.binary.trim());
  return (
    <div data-runner-editor={draft.id || "new"} className="mt-2.5 space-y-2 rounded-lg border border-border bg-canvas/85 p-2.5 text-[11.5px]">
      <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
        {isNew && (
          <label className="space-y-1">
            <span className="text-[10.5px] font-medium text-muted-foreground">ID профиля</span>
            <Input value={draft.id} onChange={(e) => onChange({ ...draft, id: e.target.value })} placeholder="my-agent" className="h-7 px-2 font-mono text-[11.5px]" />
          </label>
        )}
        <label className="space-y-1">
          <span className="text-[10.5px] font-medium text-muted-foreground">Название</span>
          <Input value={draft.label} onChange={(e) => onChange({ ...draft, label: e.target.value })} placeholder="Codex CLI" className="h-7 px-2 text-[11.5px]" />
        </label>
        <label className="space-y-1">
          <span className="text-[10.5px] font-medium text-muted-foreground">Бинарник</span>
          <Input value={draft.binary} onChange={(e) => onChange({ ...draft, binary: e.target.value })} placeholder="codex" className="h-7 px-2 font-mono text-[11.5px]" />
        </label>
      </div>
      <label className="block space-y-1">
        <span className="text-[10.5px] font-medium text-muted-foreground">Аргументы запуска</span>
        <Input value={draft.argsText} onChange={(e) => onChange({ ...draft, argsText: e.target.value })} placeholder="exec --full-auto --json -" className="h-7 px-2 font-mono text-[11px]" />
      </label>
      <RunnerEditorOptionsGrid draft={draft} onChange={onChange} />
      <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
        <label className="inline-flex items-center gap-1.5 text-[11.5px] text-foreground-secondary cursor-pointer">
          <input type="checkbox" checked={draft.enabled} onChange={(e) => onChange({ ...draft, enabled: e.target.checked })} className="rounded border-border" />
          Профиль включён
        </label>
        <div className="flex items-center gap-1.5">
          <Button variant="ghost" size="xs" onClick={onCancel} disabled={saving}><X className="size-3" />Отмена</Button>
          <Button variant="success" size="xs" data-runner-save={draft.id || "new"} disabled={saving || !canSave} onClick={onSave}><Save className="size-3" />Сохранить</Button>
        </div>
      </div>
    </div>
  );
}

function DryRunResultBox({ result }: { result: DryRunResult }) {
  const argsPreview = Array.isArray(result.args) ? result.args.join(" ") : "";
  return (
    <div data-runner-dryrun-result={result.profile_id} className={cn("mt-2 rounded-lg border px-2.5 py-1.5 text-[11px] space-y-1", result.available ? "border-success-border/75 bg-success-bg/45 text-success-fg" : "border-danger-border/75 bg-danger-bg/50 text-danger-fg")}>
      <div className="flex items-center gap-1.5 font-medium">
        {result.available ? <CheckCircle2 className="size-3.5 shrink-0" /> : <XCircle className="size-3.5 shrink-0" />}
        <span>{result.available ? "Готов к запуску" : result.error || "Проверка не пройдена"}</span>
      </div>
      <div className="font-mono text-[10.5px] opacity-90 [overflow-wrap:anywhere]">{result.resolved_path || result.binary} {argsPreview}</div>
      {result.version && <div className="font-mono text-[10.5px] opacity-85">Версия: {result.version}</div>}
    </div>
  );
}

function RunnerProfileCard({
  runner, dryResult, isEditing, draft, enabled, isBusy, isDryRunning, isSaving,
  onDryRun, onToggleEdit, onChangeDraft, onSaveDraft, onCancelEdit,
}: {
  runner: DetectedRunner; dryResult?: DryRunResult; isEditing: boolean; draft: RunnerDraft | null;
  enabled: boolean; isBusy: boolean; isDryRunning: boolean; isSaving: boolean;
  onDryRun: () => void; onToggleEdit: () => void; onChangeDraft: (next: RunnerDraft) => void; onSaveDraft: () => void; onCancelEdit: () => void;
}) {
  const hookMeta = getHookStatusMeta(runner.hook_status);
  const argsList = Array.isArray(runner.profile.args) ? runner.profile.args : [];
  return (
    <Card data-runner-profile-card={runner.id} className="p-3 text-[12px]">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0 space-y-1">
          <div className="flex flex-wrap items-center gap-1.5">
            <Status variant={runner.available ? "success" : "neutral"}>{runner.available ? "Доступен" : "Не найден"}</Status>
            <span className="font-mono text-[12px] font-semibold text-foreground">{runner.id}</span>
            <span className="text-[11.5px] text-foreground-secondary">{runner.label}</span>
            {runner.default && <Badge variant="info"><Star className="size-2.5" />По умолчанию</Badge>}
            <Status variant={hookMeta.variant} data-runner-hook-status={runner.hook_status}>{hookMeta.label}</Status>
          </div>
          <div className="font-mono text-[10.5px] text-muted-foreground [overflow-wrap:anywhere]">
            {runner.resolved_path || runner.binary}{argsList.length > 0 ? ` ${argsList.join(" ")}` : ""}
          </div>
        </div>
        <div className="flex items-center gap-1.5 shrink-0">
          <Button variant="outline" size="xs" data-runner-dryrun={runner.id} disabled={!enabled || isBusy} onClick={onDryRun}>
            <FlaskConical className="size-3" />{isDryRunning ? "Проверка…" : "Dry-run"}
          </Button>
          <Button variant={isEditing ? "secondary" : "ghost"} size="xs" data-runner-edit={runner.id} disabled={!enabled || isBusy} onClick={onToggleEdit}>
            <Pencil className="size-3" />Настроить
          </Button>
        </div>
      </div>
      {dryResult && <DryRunResultBox result={dryResult} />}
      <SmoothCollapse open={isEditing && draft !== null}>
        {draft && <RunnerEditorForm draft={draft} saving={isSaving} onChange={onChangeDraft} onSave={onSaveDraft} onCancel={onCancelEdit} />}
      </SmoothCollapse>
    </Card>
  );
}

function RunnersPanelToolbar({
  runners, defaultProfile, chiefProfile, intakeProfile, disabled, onDefaultChange, onChiefChange, onIntakeChange, onAddNew,
}: {
  runners: DetectedRunner[]; defaultProfile: string; chiefProfile: string; intakeProfile: string; disabled: boolean;
  onDefaultChange: (value: string) => void; onChiefChange?: (value: string) => void; onIntakeChange?: (value: string) => void; onAddNew: () => void;
}) {
  const selectors = [
    { key: "chief", label: "Шеф-Координатор", aria: "Профиль Шеф-Координатора", attr: { "data-coordinator-chief-profile": "true" }, value: chiefProfile, onChange: onChiefChange },
    { key: "intake", label: "Intake Spoke", aria: "Профиль Intake Spoke", attr: { "data-coordinator-intake-profile": "true" }, value: intakeProfile, onChange: onIntakeChange },
    { key: "workers", label: "Воркеры", aria: "Профиль CLI-агента по умолчанию", attr: { "data-coordinator-default-profile": "true" }, value: defaultProfile, onChange: onDefaultChange },
  ];
  return (
    <div className="flex flex-wrap items-end justify-between gap-2.5 rounded-xl border border-border-subtle bg-surface-subtle/40 px-3 py-2.5">
      <div className="grid flex-1 grid-cols-1 gap-2 sm:grid-cols-3">
        {selectors.map((sel) => (
          <label key={sel.key} className="space-y-1 text-[11px] text-foreground-secondary">
            <span className="block font-medium">{sel.label}</span>
            <span className="relative flex items-center">
              <select aria-label={sel.aria} {...sel.attr} disabled={disabled || !sel.onChange} value={sel.value} onChange={(e) => sel.onChange?.(e.target.value)} className="h-7 w-full appearance-none rounded-lg border border-border-subtle bg-surface pl-2.5 pr-6 font-mono text-[11.5px] font-medium text-foreground outline-none hover:border-border focus:border-border-strong cursor-pointer">
                <option value="">Автовыбор</option>
                {runners.map((r) => <option key={r.id} value={r.id}>{r.id}{!r.available ? " (не найден)" : ""}</option>)}
              </select>
              <ChevronDown className="pointer-events-none absolute right-1.5 size-3 text-muted-foreground" />
            </span>
          </label>
        ))}
      </div>
      <Button variant="outline" size="xs" disabled={disabled} onClick={onAddNew}><Plus className="size-3" />Добавить профиль</Button>
    </div>
  );
}

export function CoordinatorRunnersPanel({
  runners, defaultProfile, chiefProfile = "", intakeProfile = "", enabled, busyAction, status = null, autonomy = null, initialDryRuns,
  onSaveRunners, onChangeChiefProfile, onChangeIntakeProfile, onDryRun, onUpdateLimits, onUpdateAutonomy,
}: CoordinatorRunnersPanelProps) {
  const [editingId, setEditingId] = React.useState<string | null>(null);
  const [draft, setDraft] = React.useState<RunnerDraft | null>(null);
  const [addingNew, setAddingNew] = React.useState(false);
  const [dryRuns, setDryRuns] = React.useState<Record<string, DryRunResult>>(() => initialDryRuns ?? {});
  const isBusy = Boolean(busyAction);

  const handleDryRun = async (id: string) => {
    const res = await onDryRun(id);
    if (res) setDryRuns((prev) => ({ ...prev, [id]: res }));
  };
  const handleSaveDraft = async () => {
    if (!draft) return;
    const base = runners.find((r) => r.id === draft.id)?.profile;
    await onSaveRunners(buildRunnersConfigForSave(runners, defaultProfile, { id: draft.id.trim(), profile: draftToProfile(draft, base) }));
    setEditingId(null); setAddingNew(false); setDraft(null);
  };

  return (
    <div data-coordinator-runners-panel="true" className="space-y-3">
      {autonomy && onUpdateAutonomy && (
        <CoordinatorAutonomyDial autonomy={autonomy} enabled={enabled} busyAction={busyAction} onUpdateAutonomy={onUpdateAutonomy} />
      )}
      {status && onUpdateLimits && (
        <CoordinatorLimitsEditor status={status} enabled={enabled} busyAction={busyAction} variant="card" onSaveLimits={onUpdateLimits} />
      )}
      <RunnersPanelToolbar
        runners={runners} defaultProfile={defaultProfile} chiefProfile={chiefProfile} intakeProfile={intakeProfile} disabled={!enabled || isBusy}
        onDefaultChange={(nextDefault) => void onSaveRunners(buildRunnersConfigForSave(runners, nextDefault))}
        onChiefChange={onChangeChiefProfile} onIntakeChange={onChangeIntakeProfile}
        onAddNew={() => { setEditingId(null); setAddingNew(true); setDraft({ id: "", label: "", binary: "", argsText: "", parser: "text", promptMode: "stdin", idleTimeout: "5m", maxRuntime: "45m", enabled: true }); }}
      />
      <SmoothCollapse open={addingNew && draft !== null}>
        {addingNew && draft && (
          <RunnerEditorForm draft={draft} isNew saving={busyAction === "save-runners"} onChange={setDraft} onSave={() => void handleSaveDraft()} onCancel={() => { setAddingNew(false); setDraft(null); }} />
        )}
      </SmoothCollapse>
      <div className="space-y-2">
        {runners.map((runner) => (
          <RunnerProfileCard
            key={runner.id} runner={runner} dryResult={dryRuns[runner.id]} isEditing={editingId === runner.id} draft={editingId === runner.id ? draft : null}
            enabled={enabled} isBusy={isBusy} isDryRunning={busyAction === `dry-run:${runner.id}`} isSaving={busyAction === "save-runners"}
            onDryRun={() => void handleDryRun(runner.id)}
            onToggleEdit={() => { setAddingNew(false); if (editingId === runner.id) { setEditingId(null); setDraft(null); } else { setEditingId(runner.id); setDraft(runnerToDraft(runner)); } }}
            onChangeDraft={setDraft} onSaveDraft={() => void handleSaveDraft()} onCancelEdit={() => { setEditingId(null); setDraft(null); }}
          />
        ))}
      </div>
    </div>
  );
}
