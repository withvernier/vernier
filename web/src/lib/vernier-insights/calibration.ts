import type { DaySummaryResponse, PlanCheck } from "@/api/generated/model";
import type { RealityGraph } from "@/lib/reality-graph";
import type { StreamEntity } from "@/lib/stream-items";
import { detectStreamCollisions } from "./collisions";
import { collectEntityPaths, pathsOverlap, pluralRu } from "./paths";
import type {
  CalibrationAxis,
  EntityCalibration,
  GreenBatchSummary,
  ShiftEvent,
  StreamCollision,
} from "./types";

const greenBatchCache = new WeakMap<StreamEntity[], GreenBatchSummary>();

function buildScopeAxis(
  entity: StreamEntity,
  planCheck: PlanCheck | null | undefined,
  activeCollisions: StreamCollision[],
  isCodeStage: boolean,
): CalibrationAxis | null {
  const declaredPaths = collectEntityPaths(entity).length;
  const outsideCount = planCheck?.outside?.length ?? 0;
  const mismatchCount = planCheck?.mismatches?.length ?? 0;

  if (planCheck) {
    const scopeCount = declaredPaths || planCheck.directories?.length || 0;
    return {
      id: "scope",
      label: "Границы",
      intent: `${pluralRu(scopeCount, "путь", "пути", "путей")} в плане`,
      reality:
        outsideCount + mismatchCount > 0
          ? `≠ Вне плана: ${outsideCount + mismatchCount}`
          : `✓ ${pluralRu(planCheck.changed ?? 0, "файл", "файла", "файлов")}`,
      status: outsideCount + mismatchCount > 0 ? "drift" : "aligned",
      target: "diff",
    };
  }
  if (activeCollisions.length > 0) {
    return {
      id: "scope",
      label: "Границы",
      intent: `${pluralRu(declaredPaths, "путь", "пути", "путей")} в плане`,
      reality: `≠ Коллизия (${activeCollisions.length})`,
      status: "drift",
      target: "spec",
    };
  }
  if (declaredPaths > 0 || isCodeStage) {
    return {
      id: "scope",
      label: "Границы",
      intent:
        declaredPaths > 0
          ? `${pluralRu(declaredPaths, "путь", "пути", "путей")} в плане`
          : "сверка diff с планом",
      reality: "Не проверено",
      status: "pending",
      target: "spec",
    };
  }
  return null;
}

function buildEvidenceAxis(entity: StreamEntity, isCodeStage: boolean): CalibrationAxis | null {
  const historyEvidence = entity.history.flatMap((h) => h.evidence ?? []);
  const evidence =
    entity.reviewItem?.evidence?.length
      ? entity.reviewItem.evidence
      : entity.liveRef?.evidence?.length
        ? entity.liveRef.evidence
        : historyEvidence;
  const passedEv = evidence.filter((e) => e.status === "passed").length;
  const failedEv = evidence.filter((e) => e.status === "failed" || (e.required && e.status === "missing")).length;
  const isL4Merge = entity.level === "L4" || entity.kind === "merge" || Boolean(entity.liveRef?.merge);

  if (!(evidence.length > 0 || (isCodeStage && entity.isPending) || isL4Merge)) {
    return null;
  }
  const allEvPassed = evidence.length > 0 && failedEv === 0 && passedEv === evidence.length;
  return {
    id: "evidence",
    label: "Сценарии",
    intent:
      evidence.length > 0
        ? pluralRu(evidence.length, "проверка", "проверки", "проверок")
        : "подтверждения",
    reality:
      failedEv > 0
        ? `≠ Провал: ${failedEv}`
        : allEvPassed
          ? `✓ ${passedEv}/${evidence.length}`
          : evidence.length > 0
            ? `· ${passedEv}/${evidence.length}`
            : "Нет доказательств",
    status: failedEv > 0 ? "drift" : allEvPassed ? "aligned" : "pending",
    target: "diff",
  };
}

export function computeEntityCalibration(params: {
  entity: StreamEntity;
  allEntities: StreamEntity[];
  graph?: RealityGraph;
  planCheck?: PlanCheck | null;
}): EntityCalibration {
  const { entity, allEntities, planCheck } = params;
  const allCollisions = detectStreamCollisions(allEntities).filter(
    (c) => c.aCode === entity.code || c.bCode === entity.code,
  );
  const activeCollisions = allCollisions.filter((c) => c.kind !== "planned_overlap");
  const plannedOverlaps = allCollisions.filter((c) => c.kind === "planned_overlap");

  const axes: CalibrationAxis[] = [];
  const isCodeStage =
    Boolean(entity.liveRef?.merge) ||
    entity.level === "L4" ||
    entity.kind === "merge" ||
    Boolean(entity.part) ||
    entity.runs.length > 0 ||
    Boolean(entity.oobCommit);

  const scopeAxis = buildScopeAxis(entity, planCheck, activeCollisions, isCodeStage);
  if (scopeAxis) axes.push(scopeAxis);

  const evidenceAxis = buildEvidenceAxis(entity, isCodeStage);
  if (evidenceAxis) axes.push(evidenceAxis);

  const failedGuard = entity.parts.find((p) => p.testGuardPassed === false);
  const passedGuard = entity.parts.some((p) => p.testGuardPassed === true);
  if (failedGuard || passedGuard) {
    axes.push({
      id: "test_guard",
      label: "test-guard",
      intent: "контроль ослабления тестов",
      reality: failedGuard ? `≠ Ослаблен (${failedGuard.key})` : "✓ Без ослаблений",
      status: failedGuard ? "drift" : "aligned",
      target: "spec",
    });
  }

  if (entity.oobCommit) {
    axes.push({
      id: "reflexion",
      label: "Reflexion",
      intent: "соответствие C4 и кода",
      reality:
        entity.oobCommit.reflexionOk === true
          ? "✓ Совпадает"
          : entity.oobCommit.reflexionOk === false
            ? "≠ Расхождение C4"
            : "Не проверено",
      status:
        entity.oobCommit.reflexionOk === true
          ? "aligned"
          : entity.oobCommit.reflexionOk === false
            ? "drift"
            : "pending",
      target: "c4",
    });
  }

  const trustBroken = Boolean(entity.quarantined || entity.discrepancy || (entity.auditFindings?.length ?? 0) > 0);
  axes.push({
    id: "trust",
    label: "Доверие",
    intent: "источник и аудит",
    reality: entity.quarantined
      ? "≠ Карантин"
      : entity.discrepancy
        ? "≠ Расхождение"
        : entity.auditFindings?.length
          ? `≠ Аудит (${entity.auditFindings.length})`
          : "✓ Подтверждён",
    status: trustBroken ? "drift" : "aligned",
  });

  const driftCount = axes.filter((a) => a.status === "drift").length;
  const rawPendingCount = axes.filter((a) => a.status === "pending").length;
  const verifiedChecksCount = axes.filter((a) => a.id !== "trust" && a.status === "aligned").length;
  const hasUnverifiedGap = driftCount === 0 && rawPendingCount === 0 && verifiedChecksCount === 0;
  const pendingCount = hasUnverifiedGap ? 1 : rawPendingCount;
  const status: EntityCalibration["status"] =
    driftCount > 0 ? "drift" : pendingCount > 0 ? "pending" : "calibrated";
  const vernierOffset = driftCount > 0 ? Math.min(1, 0.32 + driftCount * 0.22) : pendingCount > 0 ? 0.14 : 0;

  return {
    status,
    axes,
    driftCount,
    pendingCount,
    vernierOffset,
    activeCollisions,
    plannedOverlaps,
  };
}

export function computeShiftInsights(entities: StreamEntity[], summary?: DaySummaryResponse) {
  const collisions = detectStreamCollisions(entities);
  const activeCollisions = collisions.filter((c) => c.kind !== "planned_overlap");
  const pending = entities.filter((e) => e.isPending);

  let nextBestMove: { entity: StreamEntity; colCount: number; unblockCount: number } | null = null;
  if (pending.length > 0) {
    const scored = pending.map((e) => {
      const colCount = activeCollisions.filter((c) => c.aCode === e.code || c.bCode === e.code).length;
      const unblockCount = e.unblocks.length;
      const levelScore = e.level === "L4" ? 5 : e.level === "L1" ? 4 : e.level === "L3" ? 3 : 2;
      return { entity: e, colCount, unblockCount, score: colCount * 10 + unblockCount * 6 + levelScore };
    });
    scored.sort((a, b) => b.score - a.score);
    nextBestMove = scored[0];
  }

  // Chronological day events sorted by real epoch ms
  const events: ShiftEvent[] = [];
  const byCode = new Map(entities.map((e) => [e.code, e]));

  for (const m of summary?.merges?.recent ?? []) {
    const ent = byCode.get(m.task);
    events.push({
      id: `merge-${m.sha}`,
      at: m.recorded_at,
      kind: "merge",
      code: m.task,
      title: ent?.taskItem?.title || ent?.title || `Слияние ${m.branch}`,
      detail: m.branch
        ? `Слито в main · ${m.branch} · ${m.sha.slice(0, 7)}`
        : `Слито в main · ${m.sha.slice(0, 7)}`,
      tone: "good",
    });
  }

  for (const e of entities) {
    if (e.closedStatus) continue;
    for (const h of e.history.slice(0, 2)) {
      const ts = h.rawAt || h.at;
      if (!ts || !Date.parse(ts)) continue;
      events.push({
        id: `hist-${e.code}-${h.id}`,
        at: ts,
        kind: "decision",
        code: e.code,
        title: e.taskItem?.title || e.title,
        detail:
          h.decision === "approve"
            ? h.key ? `Принята ${h.key}` : "Утверждён план"
            : h.decision === "return"
              ? `Возвращено: ${h.key || "план"}`
              : `На ревью: ${h.key || "план"}`,
        tone: h.decision === "approve" ? "good" : h.decision === "return" ? "danger" : "focus",
      });
    }
  }
  events.sort((a, b) => (Date.parse(b.at) || 0) - (Date.parse(a.at) || 0));

  // ADR-0012 Intervention Budget
  let l0 = 0;
  for (const e of entities) {
    const ev = e.reviewItem?.evidence ?? e.liveRef?.evidence ?? [];
    l0 += ev.filter((x) => x.status === "passed").length;
    l0 += e.parts.filter((p) => p.testGuardPassed === true).length;
  }
  const humanOpen = pending.length;
  const ratioPercent = Math.round((humanOpen / Math.max(12, l0 + humanOpen)) * 100);

  return {
    nextBestMove,
    activeCollisions,
    events: events.slice(0, 18),
    budget: { l0, humanOpen, ratioPercent, overload: ratioPercent > 22 },
  };
}

export function buildShiftMarkdownDigest(
  entities: StreamEntity[],
  summary?: DaySummaryResponse,
): string {
  const merged = (summary?.merges?.recent ?? []).map((m) => `- ✓ ${m.task} (${m.sha.slice(0, 7)})`);
  const waiting = entities
    .filter((e) => e.isPending)
    .map((e) => `- [${e.level}] ${e.code}: ${e.title}`);
  const runs = (summary?.active_runs ?? []).map((r) => `- ▸ ${r.task} ${r.part} (${r.holder})`);
  const cols = detectStreamCollisions(entities).filter((c) => c.kind !== "planned_overlap");

  return [
    `## Vernier — Итоги смены (${summary?.date || new Date().toISOString().slice(0, 10)})`,
    merged.length ? `\n### В main (${summary?.merges?.completed_count ?? merged.length})\n${merged.join("\n")}` : "",
    waiting.length ? `\n### Ждут решения (${waiting.length})\n${waiting.join("\n")}` : "\n### Очередь решений: пусто",
    runs.length ? `\n### Активные запуски (${runs.length})\n${runs.join("\n")}` : "",
    cols.length ? `\n### Активные коллизии (${cols.length})\n${cols.map((c) => `- ${c.aCode} ≠ ${c.bCode}: ${c.sharedPaths.join(", ")}`).join("\n")}` : "",
  ]
    .filter(Boolean)
    .join("\n");
}

export function computeGreenBatch(entities: StreamEntity[]): GreenBatchSummary {
  const cached = greenBatchCache.get(entities);
  if (cached) return cached;

  const pending = entities.filter((e) => e.isPending && !e.closedStatus && e.origin === "internal");
  if (pending.length === 0) {
    const empty: GreenBatchSummary = { compatible: [], heldBack: [], nextInQueue: null };
    greenBatchCache.set(entities, empty);
    return empty;
  }

  const collisions = detectStreamCollisions(entities).filter((c) => c.kind !== "planned_overlap");
  const activeColCodes = new Set<string>();
  for (const c of collisions) {
    activeColCodes.add(c.aCode);
    activeColCodes.add(c.bCode);
  }

  const compatible: StreamEntity[] = [];
  const heldBack: Array<{ entity: StreamEntity; reason: string }> = [];
  const batchPaths: string[] = [];

  for (const e of pending) {
    if (e.level === "L3" || e.discrepancy || e.quarantined) {
      heldBack.push({ entity: e, reason: e.level === "L3" ? "Критично A3" : "Расхождение ≠" });
      continue;
    }
    if (e.risk === "high" || e.resultRisk?.tier === "high") {
      heldBack.push({ entity: e, reason: "Высокий риск" });
      continue;
    }
    if (e.level === "L4" || e.kind === "merge") {
      heldBack.push({ entity: e, reason: "Слияние A4" });
      continue;
    }
    if (activeColCodes.has(e.code)) {
      heldBack.push({ entity: e, reason: "Коллизия путей" });
      continue;
    }
    const cal = computeEntityCalibration({ entity: e, allEntities: entities });
    if (cal.status !== "calibrated") {
      heldBack.push({
        entity: e,
        reason:
          cal.status === "drift"
            ? `Дрифт Δ ≠${cal.driftCount}`
            : `Не проверено (?${cal.pendingCount})`,
      });
      continue;
    }
    // Ensure mutual path independence inside the green batch
    const ePaths = collectEntityPaths(e);
    const overlapsBatch = ePaths.some((p) => batchPaths.some((bp) => pathsOverlap(p, bp)));
    if (overlapsBatch) {
      heldBack.push({ entity: e, reason: "Пересекается внутри пачки" });
      continue;
    }
    compatible.push(e);
    batchPaths.push(...ePaths);
  }

  const insights = computeShiftInsights(entities);
  const summary: GreenBatchSummary = {
    compatible,
    heldBack,
    nextInQueue: insights.nextBestMove?.entity ?? pending[0] ?? null,
  };
  greenBatchCache.set(entities, summary);
  return summary;
}
