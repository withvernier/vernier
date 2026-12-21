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

export function normalizeAutoStage(raw?: string | null): AutoStage | null {
  const val = (raw ?? "").trim().toLowerCase();
  if (val === "manual" || val === "triage" || val === "review" || val === "merge") {
    return val;
  }
  return null;
}

export function normalizeMaxAutoRisk(raw?: string | null): MaxAutoRisk | null {
  const val = (raw ?? "").trim().toLowerCase();
  if (val === "low" || val === "standard" || val === "elevated" || val === "all") {
    return val;
  }
  return null;
}

export function normalizeMergeTargetMode(raw?: string | null): MergeTargetMode | null {
  const val = (raw ?? "").trim().toLowerCase();
  if (val === "main" || val === "shift_branch") {
    return val;
  }
  return null;
}

export function normalizeHedwigPolicy(raw?: string | null): HedwigPolicy | null {
  const val = (raw ?? "").trim().toLowerCase();
  if (val === "off" || val === "warn" || val === "pause") {
    return val;
  }
  return null;
}

export function autoStageRank(stage: AutoStage): number {
  if (stage === "triage") return 1;
  if (stage === "review") return 2;
  if (stage === "merge") return 3;
  return 0;
}

export function maxAutoRiskRank(risk: MaxAutoRisk): number {
  if (risk === "standard") return 1;
  if (risk === "elevated") return 2;
  if (risk === "all") return 3;
  return 0;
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

const COPY_BY_LOCALE: Record<Locale, AutonomyAxesCopy> = {
  ru: {
    title: "Автономность",
    presetsLabel: "Пресеты",
    presets: {
      manual: { label: "Ручной", summary: "Только проверки A0; все решения за оператором" },
      at_desk: { label: "За столом", summary: "Триаж и ревью (стандарт); слияние вручную" },
      night_shift: { label: "Ночная смена", summary: "Мерж (стандарт) в ветку смены на 8ч" },
    },
    stageAxisLabel: "Этап",
    stages: {
      manual: { label: "Ручной", desc: "Только машинные проверки A0" },
      triage: { label: "Триаж", desc: "Уточнения и локальные предложения" },
      review: { label: "Ревью", desc: "Триаж, планы и приёмка зелёных результатов" },
      merge: { label: "Мерж", desc: "Ревью и автослияние с окном вето и Undo" },
    },
    riskAxisLabel: "Потолок риска",
    risks: {
      low: { label: "Низкий", desc: "Только низкий риск вне защищённого контура" },
      standard: { label: "Стандарт", desc: "Низкий и средний риск (<= 350 LOC)" },
      elevated: { label: "Повышенный", desc: "Включая крупные диффы и инженерный риск" },
      all: { label: "Все", desc: "Любой класс риска, включая периметр и A3" },
    },
    mergeTargetLabel: "Куда сливать",
    mergeTargets: { main: "main", shift_branch: "Ветка смены" },
    leaseLabel: "Аренда",
    leaseOptions: { off: "Бессрочно", "2h": "2ч", "8h": "8ч" },
    guardLabel: "Защита надёжности агентов",
    guardOptions: { off: "Выкл", warn: "Предупреждать", pause: "Пауза" },
    advancedLabel: "Аудит и окно вето",
    defaultBadge: "Рекомендуемый",
    customAxesLabel: "Настроить оси",
    updatedToast: "Параметры автономности обновлены",
    hourUnit: "ч",
    minUnit: "м",
  },
  en: {
    title: "Autonomy",
    presetsLabel: "Presets",
    presets: {
      manual: { label: "Manual", summary: "A0 checks only; operator handles every decision" },
      at_desk: { label: "At desk", summary: "Triage & review (standard); manual Git merge" },
      night_shift: { label: "Night shift", summary: "Merge (standard) to shift branch for 8h" },
    },
    stageAxisLabel: "Stage",
    stages: {
      manual: { label: "Manual", desc: "A0 machine checks only" },
      triage: { label: "Triage", desc: "Clarifications and safe local proposals" },
      review: { label: "Review", desc: "Triage, plans, and green result approvals" },
      merge: { label: "Merge", desc: "Review plus auto-merge with veto and Undo" },
    },
    riskAxisLabel: "Risk ceiling",
    risks: {
      low: { label: "Low", desc: "Low risk outside protected perimeter" },
      standard: { label: "Standard", desc: "Low and medium risk (<= 350 LOC)" },
      elevated: { label: "Elevated", desc: "Includes large diffs and higher engineering risk" },
      all: { label: "All", desc: "Any risk tier, including perimeter and A3" },
    },
    mergeTargetLabel: "Merge target",
    mergeTargets: { main: "main", shift_branch: "Shift branch" },
    leaseLabel: "Lease",
    leaseOptions: { off: "No limit", "2h": "2h", "8h": "8h" },
    guardLabel: "Agent reliability guard",
    guardOptions: { off: "Off", warn: "Warn", pause: "Pause" },
    advancedLabel: "Audit & veto window",
    defaultBadge: "Default",
    customAxesLabel: "Configure axes",
    updatedToast: "Autonomy settings updated",
    hourUnit: "h",
    minUnit: "m",
  },
  "zh-CN": {
    title: "自治控制",
    presetsLabel: "预设",
    presets: {
      manual: { label: "手动", summary: "仅执行 A0 检查；所有决策由操作员确认" },
      at_desk: { label: "值守", summary: "分诊与审查（标准）；手动合并 Git" },
      night_shift: { label: "夜班", summary: "8 小时内自动合并（标准）到班次分支" },
    },
    stageAxisLabel: "阶段",
    stages: {
      manual: { label: "手动", desc: "仅 A0 机器检查" },
      triage: { label: "分诊", desc: "澄清问答与本地安全提案" },
      review: { label: "审查", desc: "分诊、计划和绿色结果验收" },
      merge: { label: "合并", desc: "审查并自动合并（带否决窗口与撤销）" },
    },
    riskAxisLabel: "风险上限",
    risks: {
      low: { label: "低", desc: "仅受保护边界外的低风险变更" },
      standard: { label: "标准", desc: "低至中风险（<= 350 行）" },
      elevated: { label: "较高", desc: "包含大差异与较高工程风险" },
      all: { label: "全部", desc: "所有风险等级，含保护边界与 A3" },
    },
    mergeTargetLabel: "合并目标",
    mergeTargets: { main: "main", shift_branch: "班次分支" },
    leaseLabel: "租期",
    leaseOptions: { off: "无限制", "2h": "2小时", "8h": "8小时" },
    guardLabel: "代理可靠性保护",
    guardOptions: { off: "关闭", warn: "警告", pause: "暂停" },
    advancedLabel: "抽检与否决窗口",
    defaultBadge: "默认",
    customAxesLabel: "自定义轴",
    updatedToast: "自治设置已更新",
    hourUnit: "时",
    minUnit: "分",
  },
  ja: {
    title: "自律設定",
    presetsLabel: "プリセット",
    presets: {
      manual: { label: "手動", summary: "A0 チェックのみ。全判断をオペレーターが実行" },
      at_desk: { label: "デスク作業", summary: "トリアージとレビュー（標準）。マージは手動" },
      night_shift: { label: "夜勤シフト", summary: "8時間シフトブランチへ自動マージ（標準）" },
    },
    stageAxisLabel: "ステージ",
    stages: {
      manual: { label: "手動", desc: "A0 自動チェックのみ" },
      triage: { label: "トリアージ", desc: "確認応答と安全な提案の受理" },
      review: { label: "レビュー", desc: "計画とグリーン結果の承認" },
      merge: { label: "マージ", desc: "拒否ウィンドウと Undo 付きの自動マージ" },
    },
    riskAxisLabel: "リスク上限",
    risks: {
      low: { label: "低", desc: "保護境界外の低リスクのみ" },
      standard: { label: "標準", desc: "低〜中リスク（350行以下）" },
      elevated: { label: "高", desc: "大きな差分と高リスク変更を含む" },
      all: { label: "すべて", desc: "保護境界と A3 を含む全リスク" },
    },
    mergeTargetLabel: "マージ先",
    mergeTargets: { main: "main", shift_branch: "シフトブランチ" },
    leaseLabel: "リース",
    leaseOptions: { off: "無期限", "2h": "2時間", "8h": "8時間" },
    guardLabel: "エージェント信頼性ガード",
    guardOptions: { off: "オフ", warn: "警告", pause: "一時停止" },
    advancedLabel: "監査と拒否ウィンドウ",
    defaultBadge: "推奨",
    customAxesLabel: "軸を設定",
    updatedToast: "自律設定を更新しました",
    hourUnit: "時間",
    minUnit: "分",
  },
  de: {
    title: "Autonomie",
    presetsLabel: "Voreinstellungen",
    presets: {
      manual: { label: "Manuell", summary: "Nur A0-Prüfungen; alle Entscheidungen manuell" },
      at_desk: { label: "Am Platz", summary: "Triage & Review (Standard); Merge manuell" },
      night_shift: { label: "Nachtschicht", summary: "Merge (Standard) in Schicht-Branch für 8h" },
    },
    stageAxisLabel: "Stufe",
    stages: {
      manual: { label: "Manuell", desc: "Nur A0-Maschinenprüfungen" },
      triage: { label: "Triage", desc: "Rückfragen und lokale Vorschläge" },
      review: { label: "Review", desc: "Triage, Pläne und grüne Freigaben" },
      merge: { label: "Merge", desc: "Review plus Auto-Merge mit Veto und Undo" },
    },
    riskAxisLabel: "Risikogrenze",
    risks: {
      low: { label: "Niedrig", desc: "Nur niedriges Risiko außerhalb des Perimeters" },
      standard: { label: "Standard", desc: "Niedriges und mittleres Risiko (<= 350 LOC)" },
      elevated: { label: "Erhöht", desc: "Einschließlich großer Diffs" },
      all: { label: "Alle", desc: "Alle Risikoklassen inkl. Perimeter und A3" },
    },
    mergeTargetLabel: "Merge-Ziel",
    mergeTargets: { main: "main", shift_branch: "Schicht-Branch" },
    leaseLabel: "Laufzeit",
    leaseOptions: { off: "Unbegrenzt", "2h": "2h", "8h": "8h" },
    guardLabel: "Agenten-Zuverlässigkeitsschutz",
    guardOptions: { off: "Aus", warn: "Warnen", pause: "Pause" },
    advancedLabel: "Audit & Veto-Fenster",
    defaultBadge: "Standard",
    customAxesLabel: "Achsen anpassen",
    updatedToast: "Autonomie-Einstellungen aktualisiert",
    hourUnit: "h",
    minUnit: "m",
  },
  es: {
    title: "Autonomía",
    presetsLabel: "Perfiles",
    presets: {
      manual: { label: "Manual", summary: "Solo controles A0; tú decides cada paso" },
      at_desk: { label: "En mesa", summary: "Triaje y revisión (estándar); fusión manual" },
      night_shift: { label: "Turno nocturno", summary: "Fusión (estándar) a rama de turno por 8h" },
    },
    stageAxisLabel: "Etapa",
    stages: {
      manual: { label: "Manual", desc: "Solo verificaciones A0" },
      triage: { label: "Triaje", desc: "Aclaraciones y propuestas locales" },
      review: { label: "Revisión", desc: "Triaje, planes y resultados en verde" },
      merge: { label: "Fusión", desc: "Revisión y autofusión con veto y Undo" },
    },
    riskAxisLabel: "Techo de riesgo",
    risks: {
      low: { label: "Bajo", desc: "Solo riesgo bajo fuera del perímetro" },
      standard: { label: "Estándar", desc: "Riesgo bajo y medio (<= 350 LOC)" },
      elevated: { label: "Elevado", desc: "Incluye diffs grandes y mayor riesgo" },
      all: { label: "Todos", desc: "Cualquier riesgo, incluido perímetro y A3" },
    },
    mergeTargetLabel: "Destino de fusión",
    mergeTargets: { main: "main", shift_branch: "Rama de turno" },
    leaseLabel: "Vigencia",
    leaseOptions: { off: "Sin límite", "2h": "2h", "8h": "8h" },
    guardLabel: "Protección de fiabilidad de agentes",
    guardOptions: { off: "Desact.", warn: "Avisar", pause: "Pausar" },
    advancedLabel: "Auditoría y ventana de veto",
    defaultBadge: "Predeterminado",
    customAxesLabel: "Configurar ejes",
    updatedToast: "Configuración de autonomía actualizada",
    hourUnit: "h",
    minUnit: "m",
  },
  fr: {
    title: "Autonomie",
    presetsLabel: "Préréglages",
    presets: {
      manual: { label: "Manuel", summary: "Contrôles A0 seuls ; décisions manuelles" },
      at_desk: { label: "Au poste", summary: "Tri et revue (standard) ; fusion manuelle" },
      night_shift: { label: "Équipe de nuit", summary: "Fusion (standard) vers branche de quart 8h" },
    },
    stageAxisLabel: "Étape",
    stages: {
      manual: { label: "Manuel", desc: "Contrôles machine A0 uniquement" },
      triage: { label: "Tri", desc: "Clarifications et propositions locales" },
      review: { label: "Revue", desc: "Tri, plans et validations vertes" },
      merge: { label: "Fusion", desc: "Revue et fusion auto avec veto et Undo" },
    },
    riskAxisLabel: "Plafond de risque",
    risks: {
      low: { label: "Faible", desc: "Risque faible hors périmètre protégé" },
      standard: { label: "Standard", desc: "Risque faible et moyen (<= 350 LOC)" },
      elevated: { label: "Élevé", desc: "Inclut les diffs importants" },
      all: { label: "Tous", desc: "Tous niveaux, périmètre et A3 inclus" },
    },
    mergeTargetLabel: "Cible de fusion",
    mergeTargets: { main: "main", shift_branch: "Branche de quart" },
    leaseLabel: "Durée",
    leaseOptions: { off: "Illimité", "2h": "2h", "8h": "8h" },
    guardLabel: "Garde de fiabilité des agents",
    guardOptions: { off: "Off", warn: "Alerter", pause: "Pause" },
    advancedLabel: "Audit et fenêtre de veto",
    defaultBadge: "Par défaut",
    customAxesLabel: "Configurer les axes",
    updatedToast: "Autonomie mise à jour",
    hourUnit: "h",
    minUnit: "m",
  },
  ko: {
    title: "자율 제어",
    presetsLabel: "프리셋",
    presets: {
      manual: { label: "수동", summary: "A0 검사만 실행, 모든 결정은 직접 확인" },
      at_desk: { label: "데스크", summary: "분류·리뷰(표준), 병합은 수동" },
      night_shift: { label: "야간 근무", summary: "8시간 교대 브랜치로 자동 병합(표준)" },
    },
    stageAxisLabel: "단계",
    stages: {
      manual: { label: "수동", desc: "A0 자동 검사만" },
      triage: { label: "분류", desc: "질문 응답 및 로컬 제안" },
      review: { label: "리뷰", desc: "분류, 계획 및 그린 결과 승인" },
      merge: { label: "병합", desc: "거부 창 및 Undo 포함 자동 병합" },
    },
    riskAxisLabel: "위험 상한",
    risks: {
      low: { label: "낮음", desc: "보호 경계 외부의 낮은 위험만" },
      standard: { label: "표준", desc: "낮음~보통 위험 (<= 350 LOC)" },
      elevated: { label: "높음", desc: "대규모 변경 및 높은 공학 위험 포함" },
      all: { label: "전체", desc: "보호 경계 및 A3 포함 모든 위험" },
    },
    mergeTargetLabel: "병합 대상",
    mergeTargets: { main: "main", shift_branch: "교대 브랜치" },
    leaseLabel: "임대 기간",
    leaseOptions: { off: "무제한", "2h": "2시간", "8h": "8시간" },
    guardLabel: "에이전트 신뢰성 가드",
    guardOptions: { off: "끔", warn: "경고", pause: "일시정지" },
    advancedLabel: "감사 및 거부 창",
    defaultBadge: "기본",
    customAxesLabel: "축 직접 설정",
    updatedToast: "자율 설정이 업데이트되었습니다",
    hourUnit: "시간",
    minUnit: "분",
  },
  "pt-BR": {
    title: "Autonomia",
    presetsLabel: "Predefinições",
    presets: {
      manual: { label: "Manual", summary: "Apenas verificações A0; você decide tudo" },
      at_desk: { label: "Na mesa", summary: "Triagem e revisão (padrão); merge manual" },
      night_shift: { label: "Turno noturno", summary: "Merge (padrão) na branch de turno por 8h" },
    },
    stageAxisLabel: "Etapa",
    stages: {
      manual: { label: "Manual", desc: "Somente checagens automáticas A0" },
      triage: { label: "Triagem", desc: "Esclarecimentos e propostas locais" },
      review: { label: "Revisão", desc: "Triagem, planos e resultados verdes" },
      merge: { label: "Merge", desc: "Revisão e auto-merge com veto e Undo" },
    },
    riskAxisLabel: "Teto de risco",
    risks: {
      low: { label: "Baixo", desc: "Apenas risco baixo fora do perímetro" },
      standard: { label: "Padrão", desc: "Risco baixo e médio (<= 350 LOC)" },
      elevated: { label: "Elevado", desc: "Inclui diffs grandes e risco elevado" },
      all: { label: "Todos", desc: "Qualquer risco, incluindo perímetro e A3" },
    },
    mergeTargetLabel: "Destino do merge",
    mergeTargets: { main: "main", shift_branch: "Branch de turno" },
    leaseLabel: "Prazo",
    leaseOptions: { off: "Sem limite", "2h": "2h", "8h": "8h" },
    guardLabel: "Proteção de confiabilidade dos agentes",
    guardOptions: { off: "Desl.", warn: "Avisar", pause: "Pausar" },
    advancedLabel: "Auditoria e janela de veto",
    defaultBadge: "Padrão",
    customAxesLabel: "Configurar eixos",
    updatedToast: "Configurações de autonomia atualizadas",
    hourUnit: "h",
    minUnit: "m",
  },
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
