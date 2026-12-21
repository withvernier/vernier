import { CheckCircle2, Flame, Layers, Plus } from "lucide-react";
import * as React from "react";
import { getOptimizationMetrics } from "@/api/generated/desk";
import type { FrictionRow } from "@/api/generated/model/frictionRow";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import type { C4Node } from "@/data/mock-desk-types";
import { type ActivityFrictionInput, formatClockHM } from "@/lib/activity-timeline";
import { getLocale, type Locale, useLocale } from "@/lib/i18n";
import { extractAffectedPlanContext, type RealityGraph } from "@/lib/reality-graph";
import type { StreamEntity } from "@/lib/stream-items";

export type ShiftFrictionCategory =
  | "return" | "failed_run" | "test_guard" | "spec_test_conflict" | "waiver" | "pending_review" | "other";

export interface CoordinatorFrictionReport {
  id?: number; task_key?: string; part_key?: string; category: string;
  severity?: string; summary: string; suggestion?: string; created_at?: string; status?: string;
}

export interface FrictionC4Ref { id: string; label: string; }

export interface ShiftFrictionHotspot {
  id: string; category: ShiftFrictionCategory; c4Component: FrictionC4Ref | null;
  count: number; tasks: string[]; summaries: string[]; suggestions: string[]; latestTs: number;
}

export interface ShiftFrictionCategoryStat { category: ShiftFrictionCategory; count: number; share: number; }
export interface ShiftFrictionSummary { totalEvents: number; categories: ShiftFrictionCategoryStat[]; hotspots: ShiftFrictionHotspot[]; }
export interface FrictionTaskDraft { title: string; body: string; category: ShiftFrictionCategory; c4ComponentId?: string; tasks: string[]; }
export type ShiftFrictionC4Source = readonly C4Node[] | RealityGraph;

export interface FrictionCopy {
  title: string; emptyTitle: string; emptyDesc: string; createTask: string; topHotspots: string; unknownComponent: string;
  categories: Record<ShiftFrictionCategory, string>;
  recommendations: Record<ShiftFrictionCategory, string>;
  draftTitlePrefix: string; draftInComponent: string; draftCategory: string;
  draftComponent: string; draftTasks: string; draftSignals: string; draftRecommendation: string;
}

export const FRICTION_COPY: Record<Locale, FrictionCopy> = {
  en: {
    title: "Top shift friction sources", emptyTitle: "Clean shift",
    emptyDesc: "No returns, failed runs, or policy blocks recorded in this window.",
    createTask: "Create task", topHotspots: "Hotspots", unknownComponent: "Unmapped component",
    categories: { return: "Returns", failed_run: "Failed runs", test_guard: "Test-guard fails", spec_test_conflict: "Spec/test conflict", waiver: "Waivers", pending_review: "Pending reviews", other: "Agent friction" },
    recommendations: {
      return: "Clarify acceptance criteria and add pre-submit checks for recurring return reasons.",
      failed_run: "Inspect runner errors, stabilize failing commands, and reduce setup flakiness.",
      test_guard: "Fix failing or weakened assertions so test-guard passes without workarounds.",
      spec_test_conflict: "Reconcile OpenSpec requirements with automated tests before further edits.",
      waiver: "Replace temporary policy waivers with deterministic tests or updated rules.",
      pending_review: "Triage stale reviews and split oversized diffs into smaller reviewable parts.",
      other: "Remove the recurring workflow blocker reported by agents during the shift.",
    },
    draftTitlePrefix: "Reduce shift friction", draftInComponent: "in", draftCategory: "Category",
    draftComponent: "C4 component", draftTasks: "Affected tasks", draftSignals: "Observed signals", draftRecommendation: "Suggested fix",
  },
  ru: {
    title: "Топ источников трения смены", emptyTitle: "Спокойная смена",
    emptyDesc: "В этом окне нет возвратов, сбоев прогонов и блокировок проверок.",
    createTask: "Создать задачу", topHotspots: "Горячие точки", unknownComponent: "Без C4-компонента",
    categories: { return: "Возвраты", failed_run: "Сбои прогонов", test_guard: "Отказы test-guard", spec_test_conflict: "Конфликт спеки и тестов", waiver: "Исключения", pending_review: "Зависшие ревью", other: "Трение агентов" },
    recommendations: {
      return: "Уточните критерии приёмки и добавьте локальные проверки по частым причинам возвратов.",
      failed_run: "Разберите ошибки раннера, стабилизируйте падающие команды и подготовку окружения.",
      test_guard: "Устраните падения и ослабление проверок, чтобы test-guard проходил без обходов.",
      spec_test_conflict: "Синхронизируйте требования OpenSpec и автотесты до следующих изменений.",
      waiver: "Замените временные исключения устойчивыми тестами или обновлённым контрактом.",
      pending_review: "Разберите зависшие ревью и декомпозируйте крупные диффы на меньшие части.",
      other: "Устраните повторяющийся блокер процесса, о котором сообщили агенты.",
    },
    draftTitlePrefix: "Устранить трение смены", draftInComponent: "в", draftCategory: "Категория",
    draftComponent: "C4-компонент", draftTasks: "Затронутые задачи", draftSignals: "Наблюдаемые сигналы", draftRecommendation: "Рекомендация",
  },
  de: {
    title: "Top-Reibungspunkte der Schicht", emptyTitle: "Ruhige Schicht",
    emptyDesc: "Keine Rückgaben, fehlgeschlagenen Läufe oder Sperren in diesem Zeitfenster.",
    createTask: "Aufgabe erstellen", topHotspots: "Schwerpunkte", unknownComponent: "Ohne C4-Komponente",
    categories: { return: "Rückgaben", failed_run: "Fehlgeschlagene Läufe", test_guard: "Test-Guard-Fehler", spec_test_conflict: "Spec/Test-Konflikt", waiver: "Ausnahmen", pending_review: "Offene Reviews", other: "Agenten-Reibung" },
    recommendations: {
      return: "Akzeptanzkriterien präzisieren und Vorprüfungen für häufige Rückgaben ergänzen.",
      failed_run: "Runner-Fehler analysieren und instabile Kommandos stabilisieren.",
      test_guard: "Fehlschlagende Prüfungen beheben, damit test-guard sauber durchläuft.",
      spec_test_conflict: "OpenSpec-Anforderungen und automatisierte Tests wieder abgleichen.",
      waiver: "Temporäre Ausnahmen durch deterministische Tests oder aktualisierte Regeln ersetzen.",
      pending_review: "Offene Reviews priorisieren und große Diffs kleiner aufteilen.",
      other: "Wiederkehrende Workflow-Blocker aus Agentenberichten beseitigen.",
    },
    draftTitlePrefix: "Schichtreibung reduzieren", draftInComponent: "in", draftCategory: "Kategorie",
    draftComponent: "C4-Komponente", draftTasks: "Betroffene Aufgaben", draftSignals: "Beobachtete Signale", draftRecommendation: "Empfohlene Maßnahme",
  },
  es: {
    title: "Principales fuentes de fricción del turno", emptyTitle: "Turno limpio",
    emptyDesc: "No hay devoluciones, ejecuciones fallidas ni bloqueos en esta ventana.",
    createTask: "Crear tarea", topHotspots: "Puntos críticos", unknownComponent: "Sin componente C4",
    categories: { return: "Devoluciones", failed_run: "Ejecuciones fallidas", test_guard: "Fallos de test-guard", spec_test_conflict: "Conflicto spec/tests", waiver: "Excepciones", pending_review: "Revisiones pendientes", other: "Fricción de agentes" },
    recommendations: {
      return: "Aclara los criterios de aceptación y añade comprobaciones previas al envío.",
      failed_run: "Revisa los errores del runner y estabiliza los comandos que fallan.",
      test_guard: "Corrige las pruebas fallidas para que test-guard pase sin atajos.",
      spec_test_conflict: "Alinea los requisitos de OpenSpec con las pruebas automatizadas.",
      waiver: "Sustituye las excepciones temporales por pruebas deterministas.",
      pending_review: "Desbloquea revisiones estancadas y divide cambios grandes en partes menores.",
      other: "Elimina el bloqueo recurrente reportado por los agentes en el turno.",
    },
    draftTitlePrefix: "Reducir fricción del turno", draftInComponent: "en", draftCategory: "Categoría",
    draftComponent: "Componente C4", draftTasks: "Tareas afectadas", draftSignals: "Señales observadas", draftRecommendation: "Acción recomendada",
  },
  fr: {
    title: "Principales sources de friction du poste", emptyTitle: "Poste fluide",
    emptyDesc: "Aucun retour, échec d'exécution ni blocage sur cette période.",
    createTask: "Créer une tâche", topHotspots: "Points chauds", unknownComponent: "Sans composant C4",
    categories: { return: "Retours", failed_run: "Exécutions en échec", test_guard: "Échecs test-guard", spec_test_conflict: "Conflit spec/tests", waiver: "Dérogations", pending_review: "Revues en attente", other: "Friction agents" },
    recommendations: {
      return: "Clarifiez les critères d'acceptation et ajoutez des contrôles avant soumission.",
      failed_run: "Analysez les erreurs du runner et stabilisez les commandes instables.",
      test_guard: "Corrigez les assertions en échec pour que test-guard passe sans contournement.",
      spec_test_conflict: "Réconciliez les exigences OpenSpec avec les tests automatisés.",
      waiver: "Remplacez les dérogations temporaires par des tests déterministes.",
      pending_review: "Traitez les revues bloquées et découpez les diffs volumineux.",
      other: "Supprimez le blocage récurrent signalé par les agents.",
    },
    draftTitlePrefix: "Réduire la friction", draftInComponent: "dans", draftCategory: "Catégorie",
    draftComponent: "Composant C4", draftTasks: "Tâches concernées", draftSignals: "Signaux observés", draftRecommendation: "Correctif suggéré",
  },
  ja: {
    title: "シフトの主な摩擦要因", emptyTitle: "安定したシフト",
    emptyDesc: "この期間に差し戻し、実行失敗、検証ブロックはありません。",
    createTask: "タスクを作成", topHotspots: "ホットスポット", unknownComponent: "C4未紐付け",
    categories: { return: "差し戻し", failed_run: "実行失敗", test_guard: "test-guard失敗", spec_test_conflict: "仕様とテストの不整合", waiver: "例外承認", pending_review: "滞留レビュー", other: "エージェント摩擦" },
    recommendations: {
      return: "受け入れ基準を明確化し、頻発する差し戻し向けの事前チェックを追加します。",
      failed_run: "ランナーエラーを確認し、失敗するコマンドや環境構築を安定化します。",
      test_guard: "失敗・弱体化した検証を修正し、回避策なしで test-guard を通します。",
      spec_test_conflict: "OpenSpec 要件と自動テストの食い違いを先に解消します。",
      waiver: "一時的な例外承認を再現性のあるテストやルール更新に置き換えます。",
      pending_review: "滞留レビューを整理し、大きな差分をレビューしやすい単位に分割します。",
      other: "エージェントから報告された反復的なブロッカーを取り除きます。",
    },
    draftTitlePrefix: "シフト摩擦の解消", draftInComponent: "対象", draftCategory: "カテゴリ",
    draftComponent: "C4コンポーネント", draftTasks: "影響タスク", draftSignals: "観測シグナル", draftRecommendation: "推奨アクション",
  },
  ko: {
    title: "교대 주요 마찰 요인", emptyTitle: "안정적인 교대",
    emptyDesc: "이 구간에서 반려, 실행 실패 또는 정책 차단이 기록되지 않았습니다.",
    createTask: "작업 만들기", topHotspots: "핫스팟", unknownComponent: "C4 미연결",
    categories: { return: "반려", failed_run: "실행 실패", test_guard: "test-guard 실패", spec_test_conflict: "명세/테스트 충돌", waiver: "예외 승인", pending_review: "지연된 리뷰", other: "에이전트 마찰" },
    recommendations: {
      return: "인수 기준을 명확히 하고 반복 반려 원인에 대한 사전 검사를 추가하세요.",
      failed_run: "러너 오류를 점검하고 실패하는 명령과 실행 환경을 안정화하세요.",
      test_guard: "우회 없이 test-guard를 통과하도록 실패한 검증을 수정하세요.",
      spec_test_conflict: "추가 변경 전에 OpenSpec 요구사항과 자동화 테스트를 일치시키세요.",
      waiver: "임시 예외를 결정적 테스트나 갱신된 규칙으로 대체하세요.",
      pending_review: "지연된 리뷰를 정리하고 큰 변경을 작은 단위로 분할하세요.",
      other: "에이전트가 보고한 반복 워크플로 장애 요인을 제거하세요.",
    },
    draftTitlePrefix: "교대 마찰 해소", draftInComponent: "대상", draftCategory: "카테고리",
    draftComponent: "C4 컴포넌트", draftTasks: "영향 작업", draftSignals: "관측 신호", draftRecommendation: "권장 조치",
  },
  "pt-BR": {
    title: "Principais fontes de atrito do turno", emptyTitle: "Turno limpo",
    emptyDesc: "Sem devoluções, execuções com falha ou bloqueios nesta janela.",
    createTask: "Criar tarefa", topHotspots: "Pontos críticos", unknownComponent: "Sem componente C4",
    categories: { return: "Devoluções", failed_run: "Execuções com falha", test_guard: "Falhas de test-guard", spec_test_conflict: "Conflito spec/testes", waiver: "Exceções", pending_review: "Revisões pendentes", other: "Atrito de agentes" },
    recommendations: {
      return: "Esclareça os critérios de aceite e adicione checagens antes do envio.",
      failed_run: "Investigue erros do runner e estabilize comandos com falha.",
      test_guard: "Corrija as verificações quebradas para o test-guard passar sem desvios.",
      spec_test_conflict: "Alinhe os requisitos do OpenSpec com os testes automatizados.",
      waiver: "Substitua exceções temporárias por testes determinísticos.",
      pending_review: "Desbloqueie revisões paradas e divida diffs grandes em partes menores.",
      other: "Remova o bloqueio recorrente relatado pelos agentes no turno.",
    },
    draftTitlePrefix: "Reduzir atrito do turno", draftInComponent: "em", draftCategory: "Categoria",
    draftComponent: "Componente C4", draftTasks: "Tarefas afetadas", draftSignals: "Sinais observados", draftRecommendation: "Ação recomendada",
  },
  "zh-CN": {
    title: "班次主要摩擦来源", emptyTitle: "班次顺畅",
    emptyDesc: "该时间窗口内没有退回、运行失败或策略拦截记录。",
    createTask: "创建任务", topHotspots: "热点问题", unknownComponent: "未关联 C4 组件",
    categories: { return: "退回", failed_run: "运行失败", test_guard: "test-guard 失败", spec_test_conflict: "规范与测试冲突", waiver: "豁免", pending_review: "滞留评审", other: "代理摩擦" },
    recommendations: {
      return: "明确验收标准，并针对高频退回原因补充提交前检查。",
      failed_run: "排查执行器错误，稳定失败命令与运行环境。",
      test_guard: "修复失败或被削弱的断言，让 test-guard 无需绕过即可通过。",
      spec_test_conflict: "在继续修改前对齐 OpenSpec 需求与自动化测试。",
      waiver: "用确定性测试或更新后的规则替代临时豁免。",
      pending_review: "清理滞留评审，并将过大的变更拆分为更小的评审单元。",
      other: "消除代理在班次中反复反馈的流程阻塞。",
    },
    draftTitlePrefix: "消除班次摩擦", draftInComponent: "涉及", draftCategory: "分类",
    draftComponent: "C4 组件", draftTasks: "涉及任务", draftSignals: "观察到的信号", draftRecommendation: "建议处理",
  },
};

const CATEGORY_PRIORITY: Record<ShiftFrictionCategory, number> = {
  failed_run: 0, test_guard: 1, spec_test_conflict: 2, return: 3, waiver: 4, pending_review: 5, other: 6,
};

const CATEGORY_ORDER: readonly ShiftFrictionCategory[] = [
  "failed_run", "test_guard", "spec_test_conflict", "return", "waiver", "pending_review", "other",
];

function normalizeFrictionCategory(raw: string): ShiftFrictionCategory | null {
  const cleaned = raw.trim().toLowerCase();
  if (!cleaned || cleaned === "none") return null;
  if (cleaned === "return" || cleaned === "returns") return "return";
  if (cleaned === "failed_run" || cleaned === "failed_runs") return "failed_run";
  if (cleaned === "test_guard" || cleaned === "test_guard_fail" || cleaned === "test_guard_fails") return "test_guard";
  if (cleaned === "spec_test_conflict") return "spec_test_conflict";
  if (cleaned === "waiver" || cleaned === "waivers") return "waiver";
  if (cleaned === "pending_review" || cleaned === "pending_reviews") return "pending_review";
  return "other";
}

function isRealityGraph(source?: ShiftFrictionC4Source): source is RealityGraph {
  return Boolean(source && !Array.isArray(source) && "nodesById" in source && "c4Nodes" in source);
}

function normalizePath(raw: string): string {
  return raw.trim().replace(/^\.?\//, "").replace(/\/+$/, "");
}

function matchPathsToC4(paths: readonly string[], c4Nodes: readonly C4Node[]): FrictionC4Ref | null {
  let bestNode: C4Node | null = null;
  let bestLen = -1;
  for (const rawPath of paths) {
    const norm = normalizePath(rawPath);
    if (!norm) continue;
    for (const node of c4Nodes) {
      for (const cp of node.codePaths ?? []) {
        const normCp = normalizePath(cp);
        if (!normCp) continue;
        const matches = norm === normCp || norm.startsWith(`${normCp}/`) || normCp.startsWith(`${norm}/`);
        if (matches && normCp.length > bestLen) {
          bestLen = normCp.length;
          bestNode = node;
        }
      }
    }
  }
  return bestNode ? { id: bestNode.id, label: bestNode.label || bestNode.id } : null;
}

function resolveC4FromGraphAnchor(taskCode: string, graph: RealityGraph): FrictionC4Ref | null {
  for (const anchorId of [`task:${taskCode}`, `plan:${taskCode}`, `diff:${taskCode}`]) {
    for (const edge of graph.adjByNodeId.get(anchorId) ?? []) {
      const other = graph.nodesById.get(edge.from === anchorId ? edge.to : edge.from);
      if (other?.kind === "c4_component") {
        const id = other.id.replace(/^c4:/, "");
        return { id, label: other.meta?.c4Node?.label || other.title || id };
      }
    }
  }
  return null;
}

function resolveC4ForTask(
  taskCode: string,
  entityByCode: ReadonlyMap<string, StreamEntity>,
  c4Source?: ShiftFrictionC4Source,
): FrictionC4Ref | null {
  if (!taskCode || !c4Source) return null;
  const upper = taskCode.toUpperCase();
  const entity = entityByCode.get(upper);
  if (isRealityGraph(c4Source)) {
    if (entity) {
      const affected = extractAffectedPlanContext(entity, c4Source).c4;
      if (affected.length > 0) return { id: affected[0].id, label: affected[0].label };
    }
    return resolveC4FromGraphAnchor(upper, c4Source);
  }
  if (!entity || c4Source.length === 0) return null;
  const byId = new Map(c4Source.map((node) => [node.id.toLowerCase(), node]));
  for (const compId of entity.oobCommit?.affectedC4 ?? []) {
    const found = byId.get(compId.trim().toLowerCase());
    if (found) return { id: found.id, label: found.label || found.id };
  }
  const allPaths = [...entity.paths, ...entity.parts.flatMap((p) => p.paths ?? []), ...(entity.oobCommit?.files ?? [])];
  const matched = matchPathsToC4(allPaths, c4Source);
  if (matched) return matched;
  const area = entity.systemArea?.trim().toLowerCase();
  if (!area) return null;
  const found = c4Source.find((n) => n.id.toLowerCase() === area || n.label.toLowerCase() === area);
  return found ? { id: found.id, label: found.label || found.id } : null;
}

interface NormalizedFrictionEvent {
  category: ShiftFrictionCategory; rawKind: string; task: string; summary: string; suggestion: string; ts: number;
}

function parseIsoTs(raw?: string): number {
  const ms = raw ? Date.parse(raw) : Number.NaN;
  return Number.isFinite(ms) ? Math.floor(ms / 1000) : 0;
}

function collectEvents(
  friction: ActivityFrictionInput | null | undefined,
  reports?: readonly CoordinatorFrictionReport[],
): NormalizedFrictionEvent[] {
  const events: NormalizedFrictionEvent[] = [];
  const seen = new Set<string>();
  for (const item of friction?.items ?? []) {
    const category = normalizeFrictionCategory(item.kind);
    if (!category) continue;
    const task = (item.task ?? "").trim().toUpperCase();
    const summary = (item.summary ?? "").trim();
    events.push({ category, rawKind: item.kind.trim(), task, summary, suggestion: "", ts: item.ts || 0 });
    seen.add(`${category}|${task}|${summary.toLowerCase()}`);
  }
  for (const report of reports ?? []) {
    const category = normalizeFrictionCategory(report.category);
    if (!category) continue;
    const task = (report.task_key ?? "").trim().toUpperCase();
    const summary = (report.summary ?? "").trim();
    const dedupeKey = `${category}|${task}|${summary.toLowerCase()}`;
    if (seen.has(dedupeKey)) continue;
    seen.add(dedupeKey);
    events.push({
      category, rawKind: report.category.trim(), task, summary,
      suggestion: (report.suggestion ?? "").trim(), ts: parseIsoTs(report.created_at),
    });
  }
  return events;
}

function isInformativeSummary(summary: string, rawKind: string, category: ShiftFrictionCategory): boolean {
  if (!summary) return false;
  const lower = summary.toLowerCase();
  return lower !== rawKind.toLowerCase() && lower !== category;
}

function addDeltaHotspots(
  friction: ActivityFrictionInput | null | undefined,
  categoryTotals: Map<ShiftFrictionCategory, number>,
  groups: Map<string, ShiftFrictionHotspot>,
): void {
  if (!friction) return;
  const counterPairs: Array<[ShiftFrictionCategory, number]> = [
    ["return", friction.returns], ["failed_run", friction.failed_runs], ["test_guard", friction.test_guard_fails],
    ["waiver", friction.waivers], ["pending_review", friction.pending_reviews],
  ];
  for (const [category, reportedCount] of counterPairs) {
    const safeCount = Math.max(0, Math.floor(reportedCount || 0));
    const current = categoryTotals.get(category) ?? 0;
    if (safeCount <= current) continue;
    categoryTotals.set(category, safeCount);
    const key = `${category}::`;
    const existing = groups.get(key);
    if (existing) existing.count += safeCount - current;
    else groups.set(key, { id: key, category, c4Component: null, count: safeCount - current, tasks: [], summaries: [], suggestions: [], latestTs: 0 });
  }
}

export function aggregateShiftFriction(
  friction: ActivityFrictionInput | null | undefined,
  entities?: readonly StreamEntity[],
  c4Nodes?: ShiftFrictionC4Source,
  reports?: readonly CoordinatorFrictionReport[],
): ShiftFrictionSummary {
  const entityByCode = new Map<string, StreamEntity>();
  for (const entity of entities ?? []) {
    if (entity.code) entityByCode.set(entity.code.trim().toUpperCase(), entity);
  }
  const groups = new Map<string, ShiftFrictionHotspot>();
  const categoryTotals = new Map<ShiftFrictionCategory, number>();
  for (const ev of collectEvents(friction, reports)) {
    categoryTotals.set(ev.category, (categoryTotals.get(ev.category) ?? 0) + 1);
    const c4 = resolveC4ForTask(ev.task, entityByCode, c4Nodes);
    const key = `${ev.category}::${c4?.id ?? ""}`;
    let group = groups.get(key);
    if (!group) {
      group = { id: key, category: ev.category, c4Component: c4, count: 0, tasks: [], summaries: [], suggestions: [], latestTs: 0 };
      groups.set(key, group);
    }
    group.count += 1;
    if (ev.ts > group.latestTs) group.latestTs = ev.ts;
    if (ev.task && !group.tasks.includes(ev.task)) group.tasks.push(ev.task);
    if (isInformativeSummary(ev.summary, ev.rawKind, ev.category) && !group.summaries.includes(ev.summary)) group.summaries.push(ev.summary);
    if (ev.suggestion && !group.suggestions.includes(ev.suggestion)) group.suggestions.push(ev.suggestion);
  }
  addDeltaHotspots(friction, categoryTotals, groups);

  let totalEvents = 0;
  for (const count of categoryTotals.values()) totalEvents += count;
  const categories = CATEGORY_ORDER
    .filter((category) => (categoryTotals.get(category) ?? 0) > 0)
    .map((category) => {
      const count = categoryTotals.get(category) ?? 0;
      return { category, count, share: totalEvents > 0 ? count / totalEvents : 0 };
    })
    .sort((a, b) => b.count - a.count || CATEGORY_PRIORITY[a.category] - CATEGORY_PRIORITY[b.category]);
  const hotspots = Array.from(groups.values()).sort(
    (a, b) => b.count - a.count || CATEGORY_PRIORITY[a.category] - CATEGORY_PRIORITY[b.category] || b.latestTs - a.latestTs || a.id.localeCompare(b.id),
  );
  return { totalEvents, categories, hotspots };
}

export function buildFrictionTaskDraft(group: ShiftFrictionHotspot, locale?: Locale): FrictionTaskDraft {
  const copy = FRICTION_COPY[locale ?? getLocale()] ?? FRICTION_COPY.en;
  const catLabel = copy.categories[group.category];
  const compTitle = group.c4Component ? ` ${copy.draftInComponent} ${group.c4Component.id}` : "";
  const title = `${copy.draftTitlePrefix}: ${catLabel}${compTitle}`.slice(0, 140);
  const lines: string[] = [
    `${copy.draftCategory}: ${catLabel} (${group.count})`,
    `${copy.draftComponent}: ${group.c4Component ? `${group.c4Component.label} (${group.c4Component.id})` : copy.unknownComponent}`,
  ];
  if (group.tasks.length > 0) lines.push(`${copy.draftTasks}: ${group.tasks.join(", ")}`);
  if (group.summaries.length > 0) lines.push("", `${copy.draftSignals}:`, ...group.summaries.slice(0, 5).map((s) => `- ${s}`));
  lines.push("", `${copy.draftRecommendation}: ${group.suggestions[0] || copy.recommendations[group.category]}`);
  return { title, body: lines.join("\n"), category: group.category, c4ComponentId: group.c4Component?.id, tasks: [...group.tasks] };
}

function categoryBadgeVariant(category: ShiftFrictionCategory): "danger" | "warning" | "info" | "neutral" {
  if (category === "failed_run" || category === "test_guard") return "danger";
  if (category === "return" || category === "spec_test_conflict" || category === "waiver") return "warning";
  return category === "pending_review" ? "info" : "neutral";
}

function categoryBarColorVar(category: ShiftFrictionCategory): string {
  if (category === "failed_run" || category === "test_guard") return "var(--danger-fg)";
  if (category === "return" || category === "spec_test_conflict" || category === "waiver") return "var(--warning-fg)";
  return category === "pending_review" ? "var(--info-fg)" : "var(--muted-foreground)";
}

function mapOptimizationRows(rows: readonly FrictionRow[] | null | undefined): CoordinatorFrictionReport[] {
  const out: CoordinatorFrictionReport[] = [];
  for (const row of rows ?? []) {
    const rawCat = row.code?.trim() || row.kind?.trim() || "";
    if (!rawCat || row.events <= 0) continue;
    const summary = [row.target, row.code].map((s) => (s ?? "").trim()).filter(Boolean).join(" · ") || rawCat;
    out.push({ category: rawCat, summary });
  }
  return out;
}

function useLiveFrictionReports(isLive: boolean): CoordinatorFrictionReport[] {
  const [reports, setReports] = React.useState<CoordinatorFrictionReport[]>([]);
  React.useEffect(() => {
    if (!isLive) {
      setReports([]);
      return;
    }
    const controller = new AbortController();
    let active = true;
    getOptimizationMetrics({ window: "24h" }, { signal: controller.signal })
      .then((res) => { if (active) setReports(mapOptimizationRows(res?.top_friction)); })
      .catch(() => { /* Fail-safe: silently fall back to timeline.friction. */ });
    return () => { active = false; controller.abort(); };
  }, [isLive]);
  return reports;
}

function FrictionHotspotRow(props: {
  group: ShiftFrictionHotspot; copy: FrictionCopy; locale: Locale;
  onSelectTask: (code: string) => void; onCreateFrictionTask?: (draft: FrictionTaskDraft) => void;
}) {
  const { group, copy, locale, onSelectTask, onCreateFrictionTask } = props;
  return (
    <li data-friction-hotspot={group.id} className="rounded-xl border border-border-subtle/80 bg-surface-subtle/40 px-3 py-2.5 text-[11.5px]">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 flex-wrap items-center gap-1.5">
          <Badge variant={categoryBadgeVariant(group.category)} className="text-[10px]">
            {copy.categories[group.category]}
          </Badge>
          {group.c4Component && (
            <span data-friction-c4={group.c4Component.id} className="inline-flex h-5 items-center gap-1 rounded-md border border-c4-border bg-c4-bg px-1.5 font-mono text-[10.5px] font-medium text-c4-fg">
              <Layers className="size-2.5 shrink-0" />
              {group.c4Component.label}
            </span>
          )}
          <Badge variant="neutral" mono className="text-[10.5px]">{group.count}</Badge>
        </div>
        <Button
          variant="outline" size="xs" data-friction-create-task={group.id}
          disabled={!onCreateFrictionTask}
          onClick={() => onCreateFrictionTask?.(buildFrictionTaskDraft(group, locale))}
          className="h-6 gap-1 px-2 text-[11px]"
        >
          <Plus className="size-3" />
          {copy.createTask}
        </Button>
      </div>
      {(group.tasks.length > 0 || group.latestTs > 0) && (
        <div className="mt-1.5 flex items-center justify-between gap-2">
          <div className="flex min-w-0 flex-wrap gap-1">
            {group.tasks.map((taskKey) => (
              <button
                key={taskKey} type="button" onClick={() => onSelectTask(taskKey)}
                className="rounded border border-border-subtle bg-surface px-1.5 py-0 font-mono text-[10.5px] font-medium text-info-fg hover:bg-surface-hover cursor-pointer"
              >
                {taskKey}
              </button>
            ))}
          </div>
          {group.latestTs > 0 && (
            <span className="shrink-0 font-mono text-[10.5px] text-muted-foreground">{formatClockHM(group.latestTs)}</span>
          )}
        </div>
      )}
      {group.summaries[0] && (
        <div className="mt-1 line-clamp-2 text-[11px] text-muted-foreground">{group.summaries[0]}</div>
      )}
    </li>
  );
}

export interface TodayShiftFrictionProps {
  friction: ActivityFrictionInput;
  isLive?: boolean;
  entities?: readonly StreamEntity[];
  realityGraph?: RealityGraph;
  c4Nodes?: readonly C4Node[];
  reports?: readonly CoordinatorFrictionReport[];
  onSelectTask: (code: string) => void;
  onCreateFrictionTask?: (draft: FrictionTaskDraft) => void;
}

export function TodayShiftFriction({
  friction, isLive = false, entities, realityGraph, c4Nodes, reports, onSelectTask, onCreateFrictionTask,
}: TodayShiftFrictionProps) {
  const [locale] = useLocale();
  const copy = FRICTION_COPY[locale] ?? FRICTION_COPY.en;
  const liveReports = useLiveFrictionReports(isLive);
  const mergedReports = React.useMemo(
    () => (reports && reports.length > 0 ? [...reports, ...liveReports] : liveReports),
    [reports, liveReports],
  );
  const c4Source = realityGraph ?? c4Nodes;
  const summary = React.useMemo(
    () => aggregateShiftFriction(friction, entities, c4Source, mergedReports),
    [friction, entities, c4Source, mergedReports],
  );

  return (
    <section data-today-friction-card="true" className="rounded-2xl border border-border-subtle bg-surface/90 p-4">
      <div className="mb-3 flex items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-2">
          <Flame className="size-4 shrink-0 text-muted-foreground" />
          <h3 className="truncate text-[13.5px] font-semibold tracking-tight text-foreground">{copy.title}</h3>
        </div>
        <Badge variant={summary.totalEvents > 0 ? "warning" : "success"} mono className="text-[11px]">
          {summary.totalEvents}
        </Badge>
      </div>
      {summary.totalEvents === 0 ? (
        <div data-friction-empty="true" className="flex items-start gap-2.5 rounded-xl border border-border-subtle bg-surface-subtle/60 px-3 py-2.5">
          <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-success-fg" />
          <div className="min-w-0">
            <div className="text-[12px] font-medium text-foreground">{copy.emptyTitle}</div>
            <p className="mt-0.5 text-[11.5px] text-muted-foreground">{copy.emptyDesc}</p>
          </div>
        </div>
      ) : (
        <div className="space-y-3">
          <div data-friction-bar="true" className="flex h-1.5 w-full overflow-hidden rounded-full bg-surface-subtle">
            {summary.categories.map((stat) => (
              <div
                key={stat.category}
                title={`${copy.categories[stat.category]}: ${stat.count}`}
                style={{ width: `${Math.max(4, Math.round(stat.share * 100))}%`, backgroundColor: categoryBarColorVar(stat.category) }}
                className="h-full first:rounded-l-full last:rounded-r-full"
              />
            ))}
          </div>
          <div className="grid grid-cols-2 gap-1.5 text-[11.5px]">
            {summary.categories.map((stat) => (
              <div key={stat.category} data-friction-category={stat.category} className="flex items-center justify-between gap-2 rounded-lg border border-border-subtle bg-surface-subtle/60 px-2.5 py-1.5">
                <span className="inline-flex min-w-0 items-center gap-1.5 text-muted-foreground">
                  <span aria-hidden="true" style={{ backgroundColor: categoryBarColorVar(stat.category) }} className="size-1.5 shrink-0 rounded-full" />
                  <span className="truncate">{copy.categories[stat.category]}</span>
                </span>
                <span className="font-mono font-semibold tabular-nums text-foreground">{stat.count}</span>
              </div>
            ))}
          </div>
          <div className="space-y-2">
            <div className="text-[11px] font-medium text-muted-foreground">{copy.topHotspots}</div>
            <ul data-friction-hotspots="true" className="space-y-2">
              {summary.hotspots.slice(0, 6).map((group) => (
                <FrictionHotspotRow
                  key={group.id} group={group} copy={copy} locale={locale}
                  onSelectTask={onSelectTask} onCreateFrictionTask={onCreateFrictionTask}
                />
              ))}
              {summary.hotspots.length > 6 && (
                <li className="pt-0.5"><Badge variant="neutral" mono className="text-[10px]">+{summary.hotspots.length - 6}</Badge></li>
              )}
            </ul>
          </div>
        </div>
      )}
    </section>
  );
}
