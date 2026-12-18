import type { RiskLevel } from "@/data/mock-desk-types";

export type DecisionLevel = "L1" | "L2" | "L3" | "L4";

export interface LevelStyle {
  code: DecisionLevel;
  short: string;
  label: string;
  description: string;
  pill: string;
  dot: string;
  bar: string;
  ring: string;
}

/**
 * Unified OKLCH color-coding across Inbox rows, Pinned rail tasks,
 * Filter chips, Reader headers, Review badges, and Timelines.
 *
 * Per ADR-0002:
 * L1 (Sky)     — Уточнение (human question / clarification; plan unchanged)
 * L2 (Violet)  — План и приёмка части (CP1 plan approval & CP2 part review)
 * L3 (Amber)   — Критический гейт / эскалация (explicit critical deviation or guard waiver)
 * L4 (Emerald) — Интеграция / слияние (verified merge into target branch)
 */
export const LEVEL_TOOLTIP: Record<DecisionLevel, string> = {
  L1: "L1 · Уточнение: ответ остаётся в переписке, действующий план сохраняется",
  L2: "L2 · План и приёмка части (CP1/CP2): утверждение плана, предложения или результата конкретной части",
  L3: "L3 · Критический гейт / эскалация: явное подтверждение критического изменения или исключения проверки",
  L4: "L4 · Интеграция / слияние: перенос верифицированной ветки в целевую ветку",
};

export const LEVEL_COLOR: Record<DecisionLevel, LevelStyle> = {
  L1: {
    code: "L1",
    short: "Уточнение",
    label: "L1 · Уточнение",
    description: LEVEL_TOOLTIP.L1,
    pill: "border-l1-border bg-l1-bg text-l1-fg",
    dot: "bg-l1-bar",
    bar: "bg-l1-bar",
    ring: "ring-l1-border",
  },
  L2: {
    code: "L2",
    short: "План / приёмка",
    label: "L2 · План и приёмка",
    description: LEVEL_TOOLTIP.L2,
    pill: "border-l2-border bg-l2-bg text-l2-fg",
    dot: "bg-l2-bar",
    bar: "bg-l2-bar",
    ring: "ring-l2-border",
  },
  L3: {
    code: "L3",
    short: "Критичный гейт",
    label: "L3 · Критический гейт",
    description: LEVEL_TOOLTIP.L3,
    pill: "border-l3-border bg-l3-bg text-l3-fg",
    dot: "bg-l3-bar",
    bar: "bg-l3-bar",
    ring: "ring-l3-border",
  },
  L4: {
    code: "L4",
    short: "Слияние",
    label: "L4 · Интеграция",
    description: LEVEL_TOOLTIP.L4,
    pill: "border-l4-border bg-l4-bg text-l4-fg",
    dot: "bg-l4-bar",
    bar: "bg-l4-bar",
    ring: "ring-l4-border",
  },
};

export const RISK_COLOR: Record<
  RiskLevel,
  { label: string; short: string; variant: "success" | "warning" | "danger"; dot: string }
> = {
  low: { label: "Низкий риск", short: "Низкий", variant: "success", dot: "bg-success-fg" },
  medium: { label: "Средний риск", short: "Средний", variant: "warning", dot: "bg-warning-fg" },
  high: { label: "Высокий риск", short: "Высокий", variant: "danger", dot: "bg-danger-fg" },
};
