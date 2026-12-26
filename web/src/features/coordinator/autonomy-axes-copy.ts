import type { CoordinatorAutonomyUpdateRequest } from "@/api/generated/model";
import { getLocale, type Locale } from "@/lib/i18n";

export type AutoStage = "manual" | "triage" | "review" | "merge";
export type MaxAutoRisk = "low" | "standard" | "elevated" | "all";
export type MergeTargetMode = "main" | "shift_branch";
export type HedwigPolicy = "off" | "warn" | "pause";
export type LeaseDurationKey = "off" | "2h" | "8h";
export type AutonomyPresetId = "manual" | "at_desk" | "night_shift";
export type LegacyControlLevel = "a0" | "a1" | "a2" | "a3" | "a4";

export const AUTO_STAGE_ORDER: readonly AutoStage[] = ["manual", "triage", "review", "merge"];
export const MAX_AUTO_RISK_ORDER: readonly MaxAutoRisk[] = ["low", "standard", "elevated", "all"];
export const MERGE_TARGET_ORDER: readonly MergeTargetMode[] = ["main", "shift_branch"];
export const HEDWIG_POLICY_ORDER: readonly HedwigPolicy[] = ["off", "warn", "pause"];
export const LEASE_DURATION_ORDER: readonly LeaseDurationKey[] = ["off", "2h", "8h"];

export interface AutonomyAxesState {
  autoStage: AutoStage;
  maxAutoRisk: MaxAutoRisk;
  mergeTargetMode: MergeTargetMode;
  hedwigPolicy: HedwigPolicy;
  leaseUntil: string | null;
  leaseExpired: boolean;
}

export interface AutonomyPresetSpec {
  id: AutonomyPresetId;
  autoStage: AutoStage;
  maxAutoRisk: MaxAutoRisk;
  mergeTargetMode: MergeTargetMode;
  leaseDuration: LeaseDurationKey;
  dotClass: string;
}

export const AUTONOMY_PRESETS: readonly AutonomyPresetSpec[] = [
  {
    id: "manual",
    autoStage: "manual",
    maxAutoRisk: "low",
    mergeTargetMode: "main",
    leaseDuration: "off",
    dotClass: "bg-muted-foreground",
  },
  {
    id: "at_desk",
    autoStage: "review",
    maxAutoRisk: "standard",
    mergeTargetMode: "main",
    leaseDuration: "off",
    dotClass: "bg-l2-bar",
  },
  {
    id: "night_shift",
    autoStage: "merge",
    maxAutoRisk: "standard",
    mergeTargetMode: "shift_branch",
    leaseDuration: "8h",
    dotClass: "bg-l4-bar",
  },
];

export const AUTO_STAGE_DOT_CLASS: Record<AutoStage, string> = {
  manual: "bg-muted-foreground",
  triage: "bg-l1-bar",
  review: "bg-l2-bar",
  merge: "bg-l4-bar",
};

export const MAX_AUTO_RISK_DOT_CLASS: Record<MaxAutoRisk, string> = {
  low: "bg-success-fg",
  standard: "bg-info-fg",
  elevated: "bg-warning-fg",
  all: "bg-l3-bar",
};

function normalizeEnum<T extends string>(
  raw: string | null | undefined,
  values: readonly T[],
): T | null {
  const normalized = (raw ?? "").trim().toLowerCase();
  return values.find((value) => value === normalized) ?? null;
}

function enumRank<T extends string>(value: T, order: readonly T[]): number {
  return Math.max(0, order.indexOf(value));
}

export function normalizeAutoStage(raw?: string | null): AutoStage | null {
  return normalizeEnum(raw, AUTO_STAGE_ORDER);
}

export function normalizeMaxAutoRisk(raw?: string | null): MaxAutoRisk | null {
  return normalizeEnum(raw, MAX_AUTO_RISK_ORDER);
}

export function normalizeMergeTargetMode(raw?: string | null): MergeTargetMode | null {
  return normalizeEnum(raw, MERGE_TARGET_ORDER);
}

export function normalizeHedwigPolicy(raw?: string | null): HedwigPolicy | null {
  return normalizeEnum(raw, HEDWIG_POLICY_ORDER);
}

export function autoStageRank(stage: AutoStage): number {
  return enumRank(stage, AUTO_STAGE_ORDER);
}

export function maxAutoRiskRank(risk: MaxAutoRisk): number {
  return enumRank(risk, MAX_AUTO_RISK_ORDER);
}

/**
 * Bidirectional mapping aligned with internal/desk/coord/autonomy_orthogonal.go.
 */
export function controlLevelToAxes(
  level?: string | null,
): { autoStage: AutoStage; maxAutoRisk: MaxAutoRisk } {
  const val = (level ?? "").trim().toLowerCase();
  if (val === "a1") return { autoStage: "triage", maxAutoRisk: "low" };
  if (val === "a2" || val === "semi_auto") {
    return { autoStage: "review", maxAutoRisk: "standard" };
  }
  if (val === "a3") return { autoStage: "review", maxAutoRisk: "all" };
  if (val === "a4" || val === "green_autopilot") {
    return { autoStage: "merge", maxAutoRisk: "all" };
  }
  return { autoStage: "manual", maxAutoRisk: "low" };
}

export function axesToControlLevel(
  stage: AutoStage,
  risk: MaxAutoRisk,
): LegacyControlLevel {
  if (stage === "triage") return "a1";
  if (stage === "review") return risk === "all" ? "a3" : "a2";
  if (stage === "merge") return "a4";
  return "a0";
}

export function parseLeaseTimestampMs(leaseUntil?: string | null): number | null {
  if (!leaseUntil || !leaseUntil.trim()) return null;
  const ms = Date.parse(leaseUntil);
  return Number.isFinite(ms) ? ms : null;
}

export function resolveLeaseDurationKey(
  leaseUntil?: string | null,
  nowMs: number = Date.now(),
): LeaseDurationKey {
  const endMs = parseLeaseTimestampMs(leaseUntil);
  if (endMs === null || endMs <= nowMs) return "off";
  const remainingHours = (endMs - nowMs) / 3_600_000;
  return remainingHours <= 3 ? "2h" : "8h";
}

export function buildLeaseUpdate(
  duration: LeaseDurationKey,
  nowMs: number = Date.now(),
): Pick<CoordinatorAutonomyUpdateRequest, "lease_until" | "clear_lease"> {
  if (duration === "off") return { clear_lease: true };
  const hours = duration === "2h" ? 2 : 8;
  return { lease_until: new Date(nowMs + hours * 3_600_000).toISOString() };
}

export function buildPresetUpdateRequest(
  presetId: AutonomyPresetId,
  nowMs: number = Date.now(),
): CoordinatorAutonomyUpdateRequest {
  const spec = AUTONOMY_PRESETS.find((p) => p.id === presetId) ?? AUTONOMY_PRESETS[0];
  return {
    auto_stage: spec.autoStage,
    max_auto_risk: spec.maxAutoRisk,
    merge_target_mode: spec.mergeTargetMode,
    ...buildLeaseUpdate(spec.leaseDuration, nowMs),
  };
}

export function matchAutonomyPreset(
  axes: Pick<AutonomyAxesState, "autoStage" | "maxAutoRisk" | "mergeTargetMode" | "leaseUntil">,
  nowMs: number = Date.now(),
): AutonomyPresetId | null {
  const leaseEnd = parseLeaseTimestampMs(axes.leaseUntil);
  const hasActiveLease = leaseEnd !== null && leaseEnd > nowMs;
  if (
    axes.autoStage === "manual" &&
    axes.maxAutoRisk === "low" &&
    axes.mergeTargetMode === "main" &&
    !hasActiveLease
  ) {
    return "manual";
  }
  if (
    axes.autoStage === "review" &&
    axes.maxAutoRisk === "standard" &&
    axes.mergeTargetMode === "main" &&
    !hasActiveLease
  ) {
    return "at_desk";
  }
  if (
    axes.autoStage === "merge" &&
    axes.maxAutoRisk === "standard" &&
    axes.mergeTargetMode === "shift_branch" &&
    hasActiveLease
  ) {
    return "night_shift";
  }
  return null;
}

export interface AutonomyAxesCopy {
  title: string;
  presetsLabel: string;
  presets: Record<AutonomyPresetId, { label: string; summary: string }>;
  stageAxisLabel: string;
  stages: Record<AutoStage, { label: string; desc: string }>;
  riskAxisLabel: string;
  risks: Record<MaxAutoRisk, { label: string; desc: string }>;
  mergeTargetLabel: string;
  mergeTargets: Record<MergeTargetMode, string>;
  leaseLabel: string;
  leaseOptions: Record<LeaseDurationKey, string>;
  guardLabel: string;
  guardOptions: Record<HedwigPolicy, string>;
  advancedLabel: string;
  defaultBadge: string;
  customAxesLabel: string;
  updatedToast: string;
  hourUnit: string;
  minUnit: string;
}

type LabeledText = readonly [label: string, text: string];

type LocaleCopyRows = Pick<
  AutonomyAxesCopy,
  "title" | "advancedLabel" | "defaultBadge" | "customAxesLabel" | "updatedToast"
> & {
  presets: readonly [label: string, entries: Record<AutonomyPresetId, LabeledText>];
  stages: readonly [label: string, entries: Record<AutoStage, LabeledText>];
  risks: readonly [label: string, entries: Record<MaxAutoRisk, LabeledText>];
  mergeTarget: readonly [label: string, shiftBranch: string];
  lease: readonly [label: string, off: string, twoHours: string, eightHours: string];
  guard: readonly [label: string, off: string, warn: string, pause: string];
  timeUnits: readonly [hour: string, minute: string];
};

function expandLabels<K extends string, T>(
  rows: Record<K, LabeledText>,
  toEntry: (label: string, text: string) => T,
): Record<K, T> {
  const entries = Object.entries<LabeledText>(rows);
  return Object.fromEntries(
    entries.map(([key, [label, text]]) => [key, toEntry(label, text)]),
  ) as Record<K, T>;
}

function defineCopy(rows: LocaleCopyRows): AutonomyAxesCopy {
  const [presetsLabel, presets] = rows.presets;
  const [stageAxisLabel, stages] = rows.stages;
  const [riskAxisLabel, risks] = rows.risks;
  const [mergeTargetLabel, shiftBranch] = rows.mergeTarget;
  const [leaseLabel, noLeaseLimit, twoHours, eightHours] = rows.lease;
  const [guardLabel, off, warn, pause] = rows.guard;
  const [hourUnit, minUnit] = rows.timeUnits;
  return {
    title: rows.title,
    presetsLabel,
    presets: expandLabels(presets, (label, summary) => ({ label, summary })),
    stageAxisLabel,
    stages: expandLabels(stages, (label, desc) => ({ label, desc })),
    riskAxisLabel,
    risks: expandLabels(risks, (label, desc) => ({ label, desc })),
    mergeTargetLabel,
    mergeTargets: { main: "main", shift_branch: shiftBranch },
    leaseLabel,
    leaseOptions: { off: noLeaseLimit, "2h": twoHours, "8h": eightHours },
    guardLabel,
    guardOptions: { off, warn, pause },
    advancedLabel: rows.advancedLabel,
    defaultBadge: rows.defaultBadge,
    customAxesLabel: rows.customAxesLabel,
    updatedToast: rows.updatedToast,
    hourUnit,
    minUnit,
  };
}

const COPY_BY_LOCALE: Record<Locale, AutonomyAxesCopy> = {
  ru: defineCopy({
    title: "Автономность",
    presets: ["Пресеты", {
      manual: ["Ручной", "Только автопроверки; все решения за оператором"],
      at_desk: ["За столом", "Триаж и ревью (стандарт); слияние вручную"],
      night_shift: ["Ночная смена", "Автослияние (стандарт) в ветку смены на 8ч"],
    }],
    stages: ["Этап", {
      manual: ["Ручной", "Только автопроверки"],
      triage: ["Триаж", "Уточнения и локальные предложения"],
      review: ["Ревью", "Триаж, планы и приёмка зелёных результатов"],
      merge: ["Автослияние", "Ревью и автослияние с окном вето и откатом"],
    }],
    risks: ["Потолок риска", {
      low: ["Низкий", "Только низкий риск вне защищённого контура"],
      standard: ["Стандарт", "Низкий и средний риск (<= 350 LOC)"],
      elevated: ["Повышенный", "Включая крупные диффы и инженерный риск"],
      all: ["Все", "Любой класс риска, включая защищённый периметр и критичные изменения"],
    }],
    mergeTarget: ["Куда сливать", "Ветка смены"],
    lease: ["На время", "Бессрочно", "2ч", "8ч"],
    guard: ["Защита надёжности агентов", "Выкл", "Предупреждать", "Пауза"],
    advancedLabel: "Аудит и окно вето",
    defaultBadge: "Рекомендуемый",
    customAxesLabel: "Настроить оси",
    updatedToast: "Параметры автономности обновлены",
    timeUnits: ["ч", "м"],
  }),
  en: defineCopy({
    title: "Autonomy",
    presets: ["Presets", {
      manual: ["Manual", "Automated checks only; operator handles every decision"],
      at_desk: ["At desk", "Triage & review (standard); manual Git merge"],
      night_shift: ["Night shift", "Merge (standard) to shift branch for 8h"],
    }],
    stages: ["Stage", {
      manual: ["Manual", "Automated checks only"],
      triage: ["Triage", "Clarifications and safe local proposals"],
      review: ["Review", "Triage, plans, and green result approvals"],
      merge: ["Merge", "Review plus auto-merge with veto and Undo"],
    }],
    risks: ["Risk ceiling", {
      low: ["Low", "Low risk outside protected perimeter"],
      standard: ["Standard", "Low and medium risk (<= 350 LOC)"],
      elevated: ["Elevated", "Includes large diffs and higher engineering risk"],
      all: ["All", "Any risk tier, including protected perimeter and critical changes"],
    }],
    mergeTarget: ["Merge target", "Shift branch"],
    lease: ["Duration", "No limit", "2h", "8h"],
    guard: ["Agent reliability guard", "Off", "Warn", "Pause"],
    advancedLabel: "Audit & veto window",
    defaultBadge: "Default",
    customAxesLabel: "Configure axes",
    updatedToast: "Autonomy settings updated",
    timeUnits: ["h", "m"],
  }),
  "zh-CN": defineCopy({
    title: "自治控制",
    presets: ["预设", {
      manual: ["手动", "仅执行自动检查；所有决策由操作员确认"],
      at_desk: ["值守", "分诊与审查（标准）；手动合并 Git"],
      night_shift: ["夜班", "8 小时内自动合并（标准）到班次分支"],
    }],
    stages: ["阶段", {
      manual: ["手动", "仅自动检查"],
      triage: ["分诊", "澄清问答与本地安全提案"],
      review: ["审查", "分诊、计划和绿色结果验收"],
      merge: ["合并", "审查并自动合并（带否决窗口与撤销）"],
    }],
    risks: ["风险上限", {
      low: ["低", "仅受保护边界外的低风险变更"],
      standard: ["标准", "低至中风险（<= 350 行）"],
      elevated: ["较高", "包含大差异与较高工程风险"],
      all: ["全部", "所有风险等级，含受保护边界与关键变更"],
    }],
    mergeTarget: ["合并目标", "班次分支"],
    lease: ["时长", "无限制", "2小时", "8小时"],
    guard: ["代理可靠性保护", "关闭", "警告", "暂停"],
    advancedLabel: "抽检与否决窗口",
    defaultBadge: "默认",
    customAxesLabel: "自定义轴",
    updatedToast: "自治设置已更新",
    timeUnits: ["时", "分"],
  }),
  ja: defineCopy({
    title: "自律設定",
    presets: ["プリセット", {
      manual: ["手動", "自動チェックのみ。全判断をオペレーターが実行"],
      at_desk: ["デスク作業", "トリアージとレビュー（標準）。マージは手動"],
      night_shift: ["夜勤シフト", "8時間シフトブランチへ自動マージ（標準）"],
    }],
    stages: ["ステージ", {
      manual: ["手動", "自動チェックのみ"],
      triage: ["トリアージ", "確認応答と安全な提案の受理"],
      review: ["レビュー", "計画とグリーン結果の承認"],
      merge: ["マージ", "拒否ウィンドウと Undo 付きの自動マージ"],
    }],
    risks: ["リスク上限", {
      low: ["低", "保護境界外の低リスクのみ"],
      standard: ["標準", "低〜中リスク（350行以下）"],
      elevated: ["高", "大きな差分と高リスク変更を含む"],
      all: ["すべて", "保護境界と重要変更を含む全リスク"],
    }],
    mergeTarget: ["マージ先", "シフトブランチ"],
    lease: ["期間", "無期限", "2時間", "8時間"],
    guard: ["エージェント信頼性ガード", "オフ", "警告", "一時停止"],
    advancedLabel: "監査と拒否ウィンドウ",
    defaultBadge: "推奨",
    customAxesLabel: "軸を設定",
    updatedToast: "自律設定を更新しました",
    timeUnits: ["時間", "分"],
  }),
  de: defineCopy({
    title: "Autonomie",
    presets: ["Voreinstellungen", {
      manual: ["Manuell", "Nur automatische Prüfungen; alle Entscheidungen manuell"],
      at_desk: ["Am Platz", "Triage & Review (Standard); Merge manuell"],
      night_shift: ["Nachtschicht", "Merge (Standard) in Schicht-Branch für 8h"],
    }],
    stages: ["Stufe", {
      manual: ["Manuell", "Nur automatische Prüfungen"],
      triage: ["Triage", "Rückfragen und lokale Vorschläge"],
      review: ["Review", "Triage, Pläne und grüne Freigaben"],
      merge: ["Merge", "Review plus Auto-Merge mit Veto und Undo"],
    }],
    risks: ["Risikogrenze", {
      low: ["Niedrig", "Nur niedriges Risiko außerhalb des Perimeters"],
      standard: ["Standard", "Niedriges und mittleres Risiko (<= 350 LOC)"],
      elevated: ["Erhöht", "Einschließlich großer Diffs"],
      all: ["Alle", "Alle Risikoklassen inkl. Schutzperimeter und kritischer Änderungen"],
    }],
    mergeTarget: ["Merge-Ziel", "Schicht-Branch"],
    lease: ["Laufzeit", "Unbegrenzt", "2h", "8h"],
    guard: ["Agenten-Zuverlässigkeitsschutz", "Aus", "Warnen", "Pause"],
    advancedLabel: "Audit & Veto-Fenster",
    defaultBadge: "Standard",
    customAxesLabel: "Achsen anpassen",
    updatedToast: "Autonomie-Einstellungen aktualisiert",
    timeUnits: ["h", "m"],
  }),
  es: defineCopy({
    title: "Autonomía",
    presets: ["Perfiles", {
      manual: ["Manual", "Solo controles automáticos; tú decides cada paso"],
      at_desk: ["En mesa", "Triaje y revisión (estándar); fusión manual"],
      night_shift: ["Turno nocturno", "Fusión (estándar) a rama de turno por 8h"],
    }],
    stages: ["Etapa", {
      manual: ["Manual", "Solo verificaciones automáticas"],
      triage: ["Triaje", "Aclaraciones y propuestas locales"],
      review: ["Revisión", "Triaje, planes y resultados en verde"],
      merge: ["Fusión", "Revisión y autofusión con veto y Undo"],
    }],
    risks: ["Techo de riesgo", {
      low: ["Bajo", "Solo riesgo bajo fuera del perímetro"],
      standard: ["Estándar", "Riesgo bajo y medio (<= 350 LOC)"],
      elevated: ["Elevado", "Incluye diffs grandes y mayor riesgo"],
      all: ["Todos", "Cualquier riesgo, incluido perímetro protegido y cambios críticos"],
    }],
    mergeTarget: ["Destino de fusión", "Rama de turno"],
    lease: ["Vigencia", "Sin límite", "2h", "8h"],
    guard: ["Protección de fiabilidad de agentes", "Desact.", "Avisar", "Pausar"],
    advancedLabel: "Auditoría y ventana de veto",
    defaultBadge: "Predeterminado",
    customAxesLabel: "Configurar ejes",
    updatedToast: "Configuración de autonomía actualizada",
    timeUnits: ["h", "m"],
  }),
  fr: defineCopy({
    title: "Autonomie",
    presets: ["Préréglages", {
      manual: ["Manuel", "Contrôles automatiques seuls ; décisions manuelles"],
      at_desk: ["Au poste", "Tri et revue (standard) ; fusion manuelle"],
      night_shift: ["Équipe de nuit", "Fusion (standard) vers branche de quart 8h"],
    }],
    stages: ["Étape", {
      manual: ["Manuel", "Contrôles automatiques uniquement"],
      triage: ["Tri", "Clarifications et propositions locales"],
      review: ["Revue", "Tri, plans et validations vertes"],
      merge: ["Fusion", "Revue et fusion auto avec veto et Undo"],
    }],
    risks: ["Plafond de risque", {
      low: ["Faible", "Risque faible hors périmètre protégé"],
      standard: ["Standard", "Risque faible et moyen (<= 350 LOC)"],
      elevated: ["Élevé", "Inclut les diffs importants"],
      all: ["Tous", "Tous niveaux, périmètre protégé et changements critiques inclus"],
    }],
    mergeTarget: ["Cible de fusion", "Branche de quart"],
    lease: ["Durée", "Illimité", "2h", "8h"],
    guard: ["Garde de fiabilité des agents", "Off", "Alerter", "Pause"],
    advancedLabel: "Audit et fenêtre de veto",
    defaultBadge: "Par défaut",
    customAxesLabel: "Configurer les axes",
    updatedToast: "Autonomie mise à jour",
    timeUnits: ["h", "m"],
  }),
  ko: defineCopy({
    title: "자율 제어",
    presets: ["프리셋", {
      manual: ["수동", "자동 검사만 실행, 모든 결정은 직접 확인"],
      at_desk: ["데스크", "분류·리뷰(표준), 병합은 수동"],
      night_shift: ["야간 근무", "8시간 교대 브랜치로 자동 병합(표준)"],
    }],
    stages: ["단계", {
      manual: ["수동", "자동 검사만"],
      triage: ["분류", "질문 응답 및 로컬 제안"],
      review: ["리뷰", "분류, 계획 및 그린 결과 승인"],
      merge: ["병합", "거부 창 및 Undo 포함 자동 병합"],
    }],
    risks: ["위험 상한", {
      low: ["낮음", "보호 경계 외부의 낮은 위험만"],
      standard: ["표준", "낮음~보통 위험 (<= 350 LOC)"],
      elevated: ["높음", "대규모 변경 및 높은 공학 위험 포함"],
      all: ["전체", "보호 경계 및 핵심 변경 포함 모든 위험"],
    }],
    mergeTarget: ["병합 대상", "교대 브랜치"],
    lease: ["기간", "무제한", "2시간", "8시간"],
    guard: ["에이전트 신뢰성 가드", "끔", "경고", "일시정지"],
    advancedLabel: "감사 및 거부 창",
    defaultBadge: "기본",
    customAxesLabel: "축 직접 설정",
    updatedToast: "자율 설정이 업데이트되었습니다",
    timeUnits: ["시간", "분"],
  }),
  "pt-BR": defineCopy({
    title: "Autonomia",
    presets: ["Predefinições", {
      manual: ["Manual", "Apenas verificações automáticas; você decide tudo"],
      at_desk: ["Na mesa", "Triagem e revisão (padrão); merge manual"],
      night_shift: ["Turno noturno", "Merge (padrão) na branch de turno por 8h"],
    }],
    stages: ["Etapa", {
      manual: ["Manual", "Somente checagens automáticas"],
      triage: ["Triagem", "Esclarecimentos e propostas locais"],
      review: ["Revisão", "Triagem, planos e resultados verdes"],
      merge: ["Merge", "Revisão e auto-merge com veto e Undo"],
    }],
    risks: ["Teto de risco", {
      low: ["Baixo", "Apenas risco baixo fora do perímetro"],
      standard: ["Padrão", "Risco baixo e médio (<= 350 LOC)"],
      elevated: ["Elevado", "Inclui diffs grandes e risco elevado"],
      all: ["Todos", "Qualquer risco, incluindo perímetro protegido e mudanças críticas"],
    }],
    mergeTarget: ["Destino do merge", "Branch de turno"],
    lease: ["Prazo", "Sem limite", "2h", "8h"],
    guard: ["Proteção de confiabilidade dos agentes", "Desl.", "Avisar", "Pausar"],
    advancedLabel: "Auditoria e janela de veto",
    defaultBadge: "Padrão",
    customAxesLabel: "Configurar eixos",
    updatedToast: "Configurações de autonomia atualizadas",
    timeUnits: ["h", "m"],
  }),
};

export function getAutonomyAxesCopy(locale: Locale = getLocale()): AutonomyAxesCopy {
  return COPY_BY_LOCALE[locale] ?? COPY_BY_LOCALE.en;
}

export function formatRemainingLease(
  leaseUntil?: string | null,
  locale: Locale = getLocale(),
  nowMs: number = Date.now(),
): string | null {
  const endMs = parseLeaseTimestampMs(leaseUntil);
  if (endMs === null || endMs <= nowMs) return null;
  const copy = getAutonomyAxesCopy(locale);
  const totalMin = Math.max(1, Math.ceil((endMs - nowMs) / 60_000));
  const hours = Math.floor(totalMin / 60);
  const mins = totalMin % 60;
  if (hours <= 0) return `${mins}${copy.minUnit}`;
  if (mins === 0) return `${hours}${copy.hourUnit}`;
  return `${hours}${copy.hourUnit} ${mins}${copy.minUnit}`;
}

export function formatAutonomyCompactLabel(
  axes: AutonomyAxesState,
  locale: Locale = getLocale(),
  nowMs: number = Date.now(),
): { label: string; presetId: AutonomyPresetId | null; dotClass: string } {
  const copy = getAutonomyAxesCopy(locale);
  const presetId = matchAutonomyPreset(axes, nowMs);
  if (presetId) {
    const spec = AUTONOMY_PRESETS.find((p) => p.id === presetId)!;
    return { label: copy.presets[presetId].label, presetId, dotClass: spec.dotClass };
  }
  return {
    label: `${copy.stages[axes.autoStage].label} · ${copy.risks[axes.maxAutoRisk].label}`,
    presetId: null,
    dotClass: AUTO_STAGE_DOT_CLASS[axes.autoStage],
  };
}
