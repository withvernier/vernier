import type { PlanCheck } from "@/api/generated/model";
import type { RealityGraph } from "@/lib/reality-graph";
import type { StreamEntity } from "@/lib/stream-items";
import { detectStreamCollisions } from "./collisions";
import { collectEntityPaths, pluralRu } from "./paths";
import type {
  CalibrationAxis,
  EntityCalibration,
  StreamCollision,
} from "./types";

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
