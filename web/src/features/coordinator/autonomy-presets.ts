import type { CoordinatorAutonomyUpdateRequest } from "@/api/generated/model";
import { getLocale, type Locale } from "@/lib/i18n";
import {
  AUTONOMY_PRESETS,
  type AutonomyAxesState,
  type AutonomyPresetId,
  type AutoStage,
  controlLevelToAxes,
  formatAutonomyCompactLabel,
  getAutonomyAxesCopy,
  type MaxAutoRisk,
  type MergeTargetMode,
  normalizeAutoStage,
  normalizeMaxAutoRisk,
  normalizeMergeTargetMode,
  parseLeaseTimestampMs,
} from "./autonomy-axes-copy";
import {
  type ControlLevel,
  type CoordinatorAutonomyStatus,
  resolveEffectiveAutonomyAxes,
} from "./autonomy-api";

export type HumanAutonomyPresetId = "manual" | "desk" | "safe_auto";
export type ResolvedAutonomyPreset = HumanAutonomyPresetId | "custom";

export interface HumanAutonomyPresetSpec {
  id: HumanAutonomyPresetId;
  /** Canonical ADR-0046 backend stage ("review" accepts green verified parts while keeping Git merge manual). */
  autoStage: AutoStage;
  maxAutoRisk: MaxAutoRisk;
  mergeTargetMode: MergeTargetMode;
  dotClass: string;
}

export const HUMAN_AUTONOMY_PRESETS: readonly HumanAutonomyPresetSpec[] = [
  {
    id: "manual",
    autoStage: "manual",
    maxAutoRisk: "low",
    mergeTargetMode: "main",
    dotClass: "bg-muted-foreground",
  },
  {
    id: "desk",
    autoStage: "review",
    maxAutoRisk: "low",
    mergeTargetMode: "main",
    dotClass: "bg-l2-bar",
  },
  {
    id: "safe_auto",
    autoStage: "merge",
    maxAutoRisk: "low",
    mergeTargetMode: "main",
    dotClass: "bg-success-fg",
  },
];

export type AutonomyPresetInput =
  | AutonomyAxesState
  | Partial<CoordinatorAutonomyStatus>
  | {
      auto_stage?: string | null;
      max_auto_risk?: string | null;
      merge_target_mode?: string | null;
      lease_until?: string | null;
      autoStage?: string | null;
      maxAutoRisk?: string | null;
      mergeTargetMode?: string | null;
      leaseUntil?: string | null;
    }
  | null
  | undefined;

function normalizeHumanStage(raw?: string | null): AutoStage | null {
  const trimmed = (raw ?? "").trim().toLowerCase();
  if (trimmed === "accept") return "review";
  return normalizeAutoStage(trimmed);
}

/**
 * Resolves the active orthogonal ADR-0046 axes to one of the 3 calm human presets
 * (`manual` | `desk` | `safe_auto`), or `"custom"` when shifted to non-default risk,
 * triage stage, shift branch, or an active temporary lease.
 */
export function resolveAutonomyPreset(
  autonomy: AutonomyPresetInput,
  nowMs: number = Date.now(),
): ResolvedAutonomyPreset {
  if (!autonomy) return "manual";

  const rec = autonomy as Record<string, unknown>;
  const hasCamelAxes =
    typeof rec.autoStage === "string" || typeof rec.maxAutoRisk === "string";

  let autoStage: AutoStage;
  let maxAutoRisk: MaxAutoRisk;
  let mergeTargetMode: MergeTargetMode;
  let leaseUntil: string | null;

  if (hasCamelAxes) {
    autoStage = normalizeHumanStage(rec.autoStage as string | null) ?? "manual";
    maxAutoRisk = normalizeMaxAutoRisk(rec.maxAutoRisk as string | null) ?? "low";
    mergeTargetMode =
      normalizeMergeTargetMode(rec.mergeTargetMode as string | null) ?? "main";
    leaseUntil = typeof rec.leaseUntil === "string" ? rec.leaseUntil : null;
  } else {
    const rawStage = typeof rec.auto_stage === "string" ? rec.auto_stage : null;
    const rawRisk = typeof rec.max_auto_risk === "string" ? rec.max_auto_risk : null;
    const resolved = resolveEffectiveAutonomyAxes(
      autonomy as Partial<CoordinatorAutonomyStatus>,
      nowMs,
    );
    autoStage = normalizeHumanStage(rawStage) ?? resolved.autoStage;
    maxAutoRisk = normalizeMaxAutoRisk(rawRisk) ?? resolved.maxAutoRisk;
    mergeTargetMode = resolved.mergeTargetMode;
    leaseUntil = resolved.leaseUntil;
  }

  const leaseEnd = parseLeaseTimestampMs(leaseUntil);
  const hasActiveLease = leaseEnd !== null && leaseEnd > nowMs;

  if (hasActiveLease || mergeTargetMode !== "main" || maxAutoRisk !== "low") {
    return "custom";
  }
  if (autoStage === "manual") return "manual";
  if (autoStage === "review") return "desk";
  if (autoStage === "merge") return "safe_auto";
  return "custom";
}

/**
 * Builds an orthogonal ADR-0046 update payload for one of the 3 human presets
 * without breaking the Coordinator Autonomy API.
 */
export function applyAutonomyPreset(
  preset: HumanAutonomyPresetId,
): CoordinatorAutonomyUpdateRequest {
  const spec =
    HUMAN_AUTONOMY_PRESETS.find((item) => item.id === preset) ??
    HUMAN_AUTONOMY_PRESETS[0];
  return {
    auto_stage: spec.autoStage,
    max_auto_risk: spec.maxAutoRisk,
    merge_target_mode: spec.mergeTargetMode,
    clear_lease: true,
  };
}

export interface HumanAutonomyPresetCopy {
  presets: Record<HumanAutonomyPresetId, { label: string; description: string }>;
  fineTuneLabel: string;
  customBadge: string;
  shiftTemplatesLabel: string;
}

const HUMAN_COPY_BY_LOCALE: Record<Locale, HumanAutonomyPresetCopy> = {
  ru: {
    presets: {
      manual: {
        label: "Ручной",
        description: "Все решения подтверждаете вы",
      },
      desk: {
        label: "За столом",
        description:
          "Мелкие проверенные части принимаются автоматически, слияние остаётся за вами",
      },
      safe_auto: {
        label: "Авто для безопасных",
        description:
          "Зелёные низкорисковые части принимаются и вливаются сами, высокий риск и периметр всегда ждут вас",
      },
    },
    fineTuneLabel: "Тонкая настройка",
    customBadge: "Свои правила",
    shiftTemplatesLabel: "Сменные шаблоны",
  },
  en: {
    presets: {
      manual: {
        label: "Manual",
        description: "You confirm every decision",
      },
      desk: {
        label: "At the desk",
        description:
          "Small verified parts are accepted automatically; Git merge stays with you",
      },
      safe_auto: {
        label: "Auto for low risk",
        description:
          "Green low-risk parts are accepted and merged automatically; high risk and perimeter always wait for you",
      },
    },
    fineTuneLabel: "Fine-tune rules",
    customBadge: "Custom rules",
    shiftTemplatesLabel: "Shift templates",
  },
  "zh-CN": {
    presets: {
      manual: {
        label: "手动",
        description: "所有决策均由你确认",
      },
      desk: {
        label: "值守",
        description: "已验证的小改动自动验收，合并仍由你确认",
      },
      safe_auto: {
        label: "安全自动",
        description: "绿色低风险部分自动验收并合并，高风险与保护边界始终等待你",
      },
    },
    fineTuneLabel: "精细规则",
    customBadge: "自定义规则",
    shiftTemplatesLabel: "班次模板",
  },
  ja: {
    presets: {
      manual: {
        label: "手動",
        description: "すべての判断をあなたが確認します",
      },
      desk: {
        label: "デスク作業",
        description: "検証済みの小さな変更は自動承認、マージはあなたが確認します",
      },
      safe_auto: {
        label: "安全な変更を自動",
        description: "グリーンの低リスク変更は自動承認・マージ、高リスクと保護境界は常に待機します",
      },
    },
    fineTuneLabel: "詳細ルール",
    customBadge: "カスタム",
    shiftTemplatesLabel: "シフトテンプレート",
  },
  de: {
    presets: {
      manual: {
        label: "Manuell",
        description: "Du bestätigst jede Entscheidung",
      },
      desk: {
        label: "Am Platz",
        description: "Kleine geprüfte Teile werden automatisch akzeptiert; Merge bleibt bei dir",
      },
      safe_auto: {
        label: "Auto für niedriges Risiko",
        description:
          "Grüne Teile mit niedrigem Risiko werden akzeptiert und gemergt; hohes Risiko wartet immer auf dich",
      },
    },
    fineTuneLabel: "Regeln feinabstimmen",
    customBadge: "Eigene Regeln",
    shiftTemplatesLabel: "Schicht-Vorlagen",
  },
  es: {
    presets: {
      manual: {
        label: "Manual",
        description: "Confirmas cada decisión",
      },
      desk: {
        label: "En la mesa",
        description: "Las partes pequeñas verificadas se aceptan solas; la fusión sigue en tus manos",
      },
      safe_auto: {
        label: "Auto para riesgo bajo",
        description:
          "Las partes verdes de bajo riesgo se aceptan y fusionan solas; riesgo alto y perímetro siempre te esperan",
      },
    },
    fineTuneLabel: "Ajuste fino",
    customBadge: "Reglas propias",
    shiftTemplatesLabel: "Plantillas de turno",
  },
  fr: {
    presets: {
      manual: {
        label: "Manuel",
        description: "Vous validez chaque décision",
      },
      desk: {
        label: "Au poste",
        description: "Les petites parties vérifiées sont acceptées ; la fusion reste manuelle",
      },
      safe_auto: {
        label: "Auto risque faible",
        description:
          "Les parties vertes à faible risque sont acceptées et fusionnées ; risque élevé et périmètre vous attendent",
      },
    },
    fineTuneLabel: "Réglages fins",
    customBadge: "Règles personnalisées",
    shiftTemplatesLabel: "Modèles de quart",
  },
  ko: {
    presets: {
      manual: {
        label: "수동",
        description: "모든 결정을 직접 확인합니다",
      },
      desk: {
        label: "데스크 작업",
        description: "검증된 작은 부분은 자동 승인되며 병합은 직접 진행합니다",
      },
      safe_auto: {
        label: "저위험 자동",
        description: "그린 저위험 부분은 자동 승인·병합되며 고위험과 보호 경계는 항상 대기합니다",
      },
    },
    fineTuneLabel: "세부 규칙 설정",
    customBadge: "사용자 규칙",
    shiftTemplatesLabel: "교대 템플릿",
  },
  "pt-BR": {
    presets: {
      manual: {
        label: "Manual",
        description: "Você confirma cada decisão",
      },
      desk: {
        label: "Na mesa",
        description: "Partes pequenas verificadas são aceitas; o merge continua com você",
      },
      safe_auto: {
        label: "Auto para risco baixo",
        description:
          "Partes verdes de baixo risco são aceitas e mescladas; risco alto e perímetro sempre aguardam você",
      },
    },
    fineTuneLabel: "Ajuste fino",
    customBadge: "Regras próprias",
    shiftTemplatesLabel: "Modelos de turno",
  },
};

export function getHumanAutonomyPresetsCopy(
  locale: Locale = getLocale(),
): HumanAutonomyPresetCopy {
  return HUMAN_COPY_BY_LOCALE[locale] ?? HUMAN_COPY_BY_LOCALE.en;
}

const COMPACT_MERGE_LABELS: Partial<Record<Locale, Record<MaxAutoRisk, string>>> = {
  ru: {
    low: "Авто · безопасные",
    standard: "Авто · стандарт",
    elevated: "Авто · повышенный",
    all: "Авто · все",
  },
  en: {
    low: "Auto · low risk",
    standard: "Auto · standard",
    elevated: "Auto · elevated",
    all: "Auto · all",
  },
};

function getCompactMergeLabels(locale: Locale): Record<MaxAutoRisk, string> | undefined {
  if (locale in COMPACT_MERGE_LABELS) return COMPACT_MERGE_LABELS[locale];
  return locale in HUMAN_COPY_BY_LOCALE ? undefined : COMPACT_MERGE_LABELS.en;
}

/**
 * Formats a calm human-readable label for the TopBar trigger and dial card header
 * without exposing raw internal A0..A4 codes.
 */
export function formatHumanAutonomyLabel(
  axes: AutonomyAxesState,
  locale: Locale = getLocale(),
  nowMs: number = Date.now(),
): { label: string; preset: ResolvedAutonomyPreset; dotClass: string } {
  const preset = resolveAutonomyPreset(axes, nowMs);
  const mergeLabels = getCompactMergeLabels(locale);
  if (preset !== "custom") {
    const spec = HUMAN_AUTONOMY_PRESETS.find((item) => item.id === preset)!;
    const copy = getHumanAutonomyPresetsCopy(locale);
    const label =
      preset === "safe_auto" && mergeLabels
        ? mergeLabels.low
        : copy.presets[preset].label;
    return {
      label,
      preset,
      dotClass: spec.dotClass,
    };
  }
  const fallback = formatAutonomyCompactLabel(axes, locale, nowMs);
  if (!fallback.presetId && axes.autoStage === "merge" && mergeLabels) {
    return {
      label: mergeLabels[axes.maxAutoRisk],
      preset: "custom",
      dotClass: fallback.dotClass,
    };
  }
  return {
    label: fallback.label,
    preset: "custom",
    dotClass: fallback.dotClass,
  };
}

export function buildFallbackAutonomyAxes(level: ControlLevel = "a0"): AutonomyAxesState {
  return {
    ...controlLevelToAxes(level),
    mergeTargetMode: "main",
    hedwigPolicy: "pause",
    leaseUntil: null,
    leaseExpired: false,
  };
}

export interface HumanPresetCardModel {
  id: HumanAutonomyPresetId;
  active: boolean;
  label: string;
  description: string;
  dotClass: string;
}

export function buildHumanPresetCards(
  activePreset: ResolvedAutonomyPreset,
  locale: Locale = getLocale(),
): HumanPresetCardModel[] {
  const copy = getHumanAutonomyPresetsCopy(locale);
  return HUMAN_AUTONOMY_PRESETS.map((spec) => ({
    id: spec.id,
    active: activePreset === spec.id,
    label: copy.presets[spec.id].label,
    description: copy.presets[spec.id].description,
    dotClass: spec.dotClass,
  }));
}

export interface ShiftTemplateChipModel {
  id: AutonomyPresetId;
  active: boolean;
  label: string;
  summary: string;
  dotClass: string;
}

export function buildShiftTemplateChips(
  activeLegacyPreset: AutonomyPresetId | null,
  locale: Locale = getLocale(),
): ShiftTemplateChipModel[] {
  const copy = getAutonomyAxesCopy(locale);
  return AUTONOMY_PRESETS.filter((spec) => spec.id !== "manual").map((spec) => ({
    id: spec.id,
    active: activeLegacyPreset === spec.id,
    label: copy.presets[spec.id].label,
    summary: copy.presets[spec.id].summary,
    dotClass: spec.dotClass,
  }));
}
