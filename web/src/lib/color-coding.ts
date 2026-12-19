import type { RiskLevel } from "@/data/mock-desk-types";
import { t } from "@/lib/i18n";

export type DecisionLevel = "L1" | "L2" | "L3" | "L4";
export type GateCode = "A1" | "A2" | "A3" | "A4";

export interface LevelStyle {
  code: DecisionLevel;
  gateCode: GateCode;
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
 * L1 (Sky)     — Clarification (human question / clarification; plan unchanged)
 * L2 (Violet)  — Plan & part review (CP1 plan approval & CP2 part review)
 * L3 (Amber)   — Critical gate / escalation (explicit critical deviation or guard waiver)
 * L4 (Emerald) — Integration / merge (verified merge into target branch)
 */
export const LEVEL_TOOLTIP: Record<DecisionLevel, string> = {
  get L1() { return t("level.L1.tooltip"); },
  get L2() { return t("level.L2.tooltip"); },
  get L3() { return t("level.L3.tooltip"); },
  get L4() { return t("level.L4.tooltip"); },
};

export const LEVEL_COLOR: Record<DecisionLevel, LevelStyle> = {
  L1: {
    code: "L1",
    gateCode: "A1",
    get short() { return t("level.L1.short"); },
    get label() { return t("level.L1.label"); },
    get description() { return t("level.L1.tooltip"); },
    pill: "border-l1-border bg-l1-bg text-l1-fg",
    dot: "bg-l1-bar",
    bar: "bg-l1-bar",
    ring: "ring-l1-border",
  },
  L2: {
    code: "L2",
    gateCode: "A2",
    get short() { return t("level.L2.short"); },
    get label() { return t("level.L2.label"); },
    get description() { return t("level.L2.tooltip"); },
    pill: "border-l2-border bg-l2-bg text-l2-fg",
    dot: "bg-l2-bar",
    bar: "bg-l2-bar",
    ring: "ring-l2-border",
  },
  L3: {
    code: "L3",
    gateCode: "A3",
    get short() { return t("level.L3.short"); },
    get label() { return t("level.L3.label"); },
    get description() { return t("level.L3.tooltip"); },
    pill: "border-l3-border bg-l3-bg text-l3-fg",
    dot: "bg-l3-bar",
    bar: "bg-l3-bar",
    ring: "ring-l3-border",
  },
  L4: {
    code: "L4",
    gateCode: "A4",
    get short() { return t("level.L4.short"); },
    get label() { return t("level.L4.label"); },
    get description() { return t("level.L4.tooltip"); },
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
  low: {
    get label() { return t("risk.low.label"); },
    get short() { return t("risk.low.short"); },
    variant: "success",
    dot: "bg-success-fg",
  },
  medium: {
    get label() { return t("risk.medium.label"); },
    get short() { return t("risk.medium.short"); },
    variant: "warning",
    dot: "bg-warning-fg",
  },
  high: {
    get label() { return t("risk.high.label"); },
    get short() { return t("risk.high.short"); },
    variant: "danger",
    dot: "bg-danger-fg",
  },
};
