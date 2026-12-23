import type { ClaimView } from "@/api/generated/model";
import type { C4Node, KnowledgeDoc } from "@/data/mock-desk-types";
import { t } from "@/lib/i18n";
import { normalizeSpecSlug } from "@/lib/nav-graph";
import {
  entityStateMeta,
  parsePriorityPrefix,
  type StreamEntity,
} from "@/lib/stream-items";
import { stripMarkdownInline } from "@/lib/strip-markdown";
import { isTaskKey, taskKeyRegex } from "@/lib/task-prefix";
import type { GraphBuildInputs, GraphWriter } from "./graph-writer";
import { isEntityArchived, isStaleClaimState } from "./rules";
import { type GraphNode, type SheetTarget } from "./types";

interface ResolvedClaimTargets {
  taskCodes: string[];
  c4Ids: string[];
  adrCodes: string[];
  capSlugs: string[];
}

function registerDocNodes(
  docs: KnowledgeDoc[],
  addNode: GraphWriter["addNode"],
) {
  for (const doc of docs) {
    if (doc.category === "spec") {
      const slug = normalizeSpecSlug(doc.code);
      addNode({
        id: `spec:${slug}`,
        kind: "openspec",
        layer: "intent",
        badge: slug,
        title: doc.title,
        subtitle: doc.summary || doc.code,
        tone: "l2",
        sheetId: `doc:${doc.code.toLowerCase()}`,
        sheetTarget: { kind: "doc", docQuery: doc.code },
        status: doc.status,
        integrity: "trusted",
        confidentiality: "public",
        meta: { doc },
      });
    } else if (doc.category === "adr") {
      const code = doc.code.toUpperCase();
      addNode({
        id: `adr:${code}`,
        kind: "adr",
        layer: "intent",
        badge: code,
        title: doc.title,
        subtitle: doc.summary || "Архитектурное решение",
        tone: "l2",
        sheetId: `doc:${code.toLowerCase()}`,
        sheetTarget: { kind: "doc", docQuery: code },
        status: doc.status,
        integrity: "trusted",
        confidentiality: "public",
        meta: { doc },
      });
    }
  }
}

function resolveClaimSheetTarget(
  claimId: string,
  targets: ResolvedClaimTargets,
  nodesById: Map<string, GraphNode>,
): { sheetId: string; sheetTarget?: SheetTarget } {
  const taskCode = targets.taskCodes.find((code) =>
    nodesById.has(`task:${code}`),
  );
  if (taskCode) {
    return {
      sheetId: `entity:${taskCode}`,
      sheetTarget: { kind: "entity", code: taskCode },
    };
  }
  const c4Id = targets.c4Ids.find((nodeId) => nodesById.has(`c4:${nodeId}`));
  if (c4Id) {
    return { sheetId: `c4:${c4Id}`, sheetTarget: { kind: "c4", nodeId: c4Id } };
  }
  const adrCode = targets.adrCodes.find((code) => nodesById.has(`adr:${code}`));
  if (adrCode) {
    const adrNode = nodesById.get(`adr:${adrCode}`);
    return {
      sheetId: adrNode?.sheetId ?? `doc:${adrCode.toLowerCase()}`,
      sheetTarget: adrNode?.sheetTarget ?? { kind: "doc", docQuery: adrCode },
    };
  }
  const capSlug = targets.capSlugs.find((slug) =>
    nodesById.has(`spec:${slug}`),
  );
  if (capSlug) {
    const specNode = nodesById.get(`spec:${capSlug}`);
    return {
      sheetId: specNode?.sheetId ?? `doc:${capSlug}`,
      sheetTarget: specNode?.sheetTarget ?? { kind: "doc", docQuery: capSlug },
    };
  }
  return { sheetId: `claim:${claimId}` };
}

function registerC4Nodes(
  docs: KnowledgeDoc[],
  addNode: GraphWriter["addNode"],
) {
  const c4Doc = docs.find((d) => d.category === "c4");
  const c4Nodes: C4Node[] = c4Doc?.c4Nodes ?? [];
  const c4NodeById = new Map<string, C4Node>(c4Nodes.map((c) => [c.id, c]));
  for (const c of c4Nodes) {
    addNode({
      id: `c4:${c.id}`,
      kind: "c4_component",
      layer: "boundary",
      badge: `C4 · ${c.id}`,
      title: c.label,
      subtitle: c.tech || c.container || c.layer,
      tone: "c4",
      sheetId: `c4:${c.id}`,
      sheetTarget: { kind: "c4", nodeId: c.id },
      status: c.layer,
      integrity: "trusted",
      confidentiality: "public",
      meta: { c4Node: c },
    });
  }
  return { c4Doc, c4Nodes, c4NodeById };
}

function indexEntityLetters(
  ent: StreamEntity,
  entityByMessageId: Map<number, StreamEntity>,
): void {
  if (typeof ent.liveRef?.letterId === "number" && ent.liveRef.letterId > 0) {
    entityByMessageId.set(ent.liveRef.letterId, ent);
  }
  const letterGroups = [ent.letters, ent.taskItem?.letters];
  for (const letters of letterGroups) {
    for (const letter of letters ?? []) {
      if (typeof letter.id === "number" && letter.id > 0) {
        entityByMessageId.set(letter.id, ent);
      }
    }
  }
}

function registerEntityTaskNode(
  ent: StreamEntity,
  code: string,
  archived: boolean,
  isExternal: boolean,
  addNode: GraphWriter["addNode"],
): void {
  const humanTitle = parsePriorityPrefix(
    ent.taskItem?.title || ent.title,
  ).cleanTitle;
  addNode({
    id: `task:${code}`,
    kind: isExternal ? "signal" : "task",
    layer: isExternal ? "signal" : "work",
    badge: code,
    title: humanTitle,
    subtitle: entityStateMeta(ent).label,
    tone: ent.discrepancy ? "danger" : ent.isPending ? "l1" : "neutral",
    sheetId: `entity:${code}`,
    sheetTarget: { kind: "entity", code },
    status: ent.closedStatus || ent.state,
    isPending: ent.isPending,
    isArchived: archived,
    isMaintenanceHub: Boolean(ent.isKnowledgeMaintenance),
    level: ent.level,
    risk: ent.risk,
    lastActivityAt: ent.lastActivityAt,
    integrity: isExternal ? "untrusted" : "trusted",
    confidentiality: "public",
    meta: { entity: ent },
  });
}

function pluralRuWord(
  count: number,
  one: string,
  few: string,
  many: string,
): string {
  const mod100 = Math.abs(count) % 100;
  if (mod100 >= 11 && mod100 <= 14) return many;
  const mod10 = mod100 % 10;
  if (mod10 === 1) return one;
  if (mod10 >= 2 && mod10 <= 4) return few;
  return many;
}

function registerEntityDiffNode(
  ent: StreamEntity,
  code: string,
  archived: boolean,
  addNode: GraphWriter["addNode"],
): void {
  const hasDirScope = ent.paths.some((p) => p.trim().endsWith("/"));
  const branch = ent.branch?.trim();
  const countLabel =
    ent.paths.length > 0
      ? `${ent.paths.length} ${
          hasDirScope
            ? pluralRuWord(ent.paths.length, "путь", "пути", "путей")
            : pluralRuWord(ent.paths.length, "файл", "файла", "файлов")
        }`
      : "";
  const scopeSubtitle =
    countLabel && branch
      ? `${countLabel} · ${branch}`
      : countLabel || branch || "";
  addNode({
    id: `diff:${code}`,
    kind: "diff",
    layer: "proof",
    badge: t("nav.diffShort", { code }),
    title: `Изменения кода ${code}`,
    subtitle: scopeSubtitle,
    tone: "l1",
    sheetId: `diff:${code}`,
    sheetTarget: { kind: "diff", code },
    status: ent.state,
    isPending: ent.isPending,
    isArchived: archived,
    isMaintenanceHub: Boolean(ent.isKnowledgeMaintenance),
    level: ent.level,
    risk: ent.risk,
    lastActivityAt: ent.lastActivityAt,
    integrity: "trusted",
    confidentiality: "public",
    meta: { entity: ent },
  });
}

function registerEntities(
  entities: StreamEntity[],
  addNode: GraphWriter["addNode"],
) {
  const entityById = new Map<string, StreamEntity>();
  const entityByTaskUuid = new Map<string, StreamEntity>();
  const entityByMessageId = new Map<number, StreamEntity>();
  for (const ent of entities) {
    const code = ent.code.toUpperCase();
    const archived = isEntityArchived(ent);
    entityById.set(code, ent);
    if (ent.taskItem?.id) {
      entityByTaskUuid.set(ent.taskItem.id, ent);
    }
    indexEntityLetters(ent, entityByMessageId);

    const isExternal =
      ent.origin === "external_human" || ent.origin === "external_ai";
    registerEntityTaskNode(ent, code, archived, isExternal, addNode);

    if (ent.hasDiff && !isExternal) {
      registerEntityDiffNode(ent, code, archived, addNode);
    }
  }
  return { entityById, entityByTaskUuid, entityByMessageId };
}

type EntityIndex = ReturnType<typeof registerEntities>;

function pushUnique(arr: string[], val: string | null | undefined): void {
  if (val && !arr.includes(val)) arr.push(val);
}

function collectScopeValues(
  rawList: unknown,
  resolveValue: (raw: string, trimmed: string) => string | null | undefined,
): string[] {
  if (!Array.isArray(rawList)) return [];
  const result: string[] = [];
  for (const item of rawList) {
    if (typeof item !== "string") continue;
    const trimmed = item.trim();
    if (!trimmed) continue;
    pushUnique(result, resolveValue(item, trimmed));
  }
  return result;
}

function resolveScopedTaskId(
  raw: string,
  trimmed: string,
  entityById: EntityIndex["entityById"],
  entityByTaskUuid: EntityIndex["entityByTaskUuid"],
  taskPrefix?: string,
): string | null {
  const byUuid = entityByTaskUuid.get(raw)?.code?.toUpperCase();
  if (byUuid !== undefined) return byUuid;
  const byCode = entityById.get(trimmed.toUpperCase())?.code?.toUpperCase();
  if (byCode !== undefined) return byCode;
  if (!isTaskKey(trimmed, taskPrefix)) return null;
  const upper = trimmed.toUpperCase();
  if (!taskPrefix?.trim() && upper.startsWith("MAIL-")) return null;
  return upper;
}

function applyFallbackTopicTargets(
  rawTopic: string,
  targets: ResolvedClaimTargets,
  entityById: EntityIndex["entityById"],
  c4NodeById: ReadonlyMap<string, C4Node>,
  nodesById: ReadonlyMap<string, GraphNode>,
  taskPrefix?: string,
): void {
  const trimmedPrefix = taskPrefix?.trim();
  const taskMatch = rawTopic.match(taskKeyRegex(trimmedPrefix));
  const matchedTask = taskMatch?.find((token) => {
    if (trimmedPrefix) return true;
    const prefix = token.toUpperCase().split("-")[0];
    return prefix !== "ADR" && prefix !== "MAIL";
  });
  if (matchedTask) {
    pushUnique(targets.taskCodes, matchedTask.toUpperCase());
  } else {
    const directEnt = entityById.get(rawTopic.toUpperCase());
    if (directEnt) pushUnique(targets.taskCodes, directEnt.code.toUpperCase());
  }
  const adrMatch = rawTopic.match(/\b(ADR-\d{3,4})\b/i);
  if (adrMatch) {
    pushUnique(targets.adrCodes, adrMatch[1].toUpperCase());
  }
  const c4Candidate = rawTopic.toLowerCase().replace(/^c4:/, "");
  if (c4NodeById.has(c4Candidate)) {
    pushUnique(targets.c4Ids, c4Candidate);
  }
  const specCandidate = normalizeSpecSlug(rawTopic);
  if (nodesById.has(`spec:${specCandidate}`)) {
    pushUnique(targets.capSlugs, specCandidate);
  }
}

function applyFallbackClaimTargets(
  cl: ClaimView,
  targets: ResolvedClaimTargets,
  entities: EntityIndex,
  c4NodeById: ReadonlyMap<string, C4Node>,
  nodesById: ReadonlyMap<string, GraphNode>,
  taskPrefix?: string,
): void {
  if (typeof cl.origin_message_id === "number" && cl.origin_message_id > 0) {
    const originEnt = entities.entityByMessageId.get(cl.origin_message_id);
    if (originEnt) {
      pushUnique(targets.taskCodes, originEnt.code.toUpperCase());
    }
  }
  if (typeof cl.topic_key === "string" && cl.topic_key.trim()) {
    applyFallbackTopicTargets(
      cl.topic_key.trim(),
      targets,
      entities.entityById,
      c4NodeById,
      nodesById,
      taskPrefix,
    );
  }
}

function resolveClaimScope(
  cl: ClaimView,
  entities: EntityIndex,
  c4NodeById: ReadonlyMap<string, C4Node>,
  nodesById: ReadonlyMap<string, GraphNode>,
  taskPrefix?: string,
): ResolvedClaimTargets {
  const scope = (
    cl.scope && typeof cl.scope === "object" ? cl.scope : {}
  ) as Record<string, unknown>;

  const targets: ResolvedClaimTargets = {
    taskCodes: collectScopeValues(scope.task_ids, (raw, trimmed) =>
      resolveScopedTaskId(
        raw,
        trimmed,
        entities.entityById,
        entities.entityByTaskUuid,
        taskPrefix,
      ),
    ),
    c4Ids: collectScopeValues(scope.c4_components, (_, trimmed) => trimmed),
    adrCodes: collectScopeValues(scope.adrs, (_, trimmed) =>
      trimmed.toUpperCase(),
    ),
    capSlugs: collectScopeValues(scope.capabilities, (raw) =>
      normalizeSpecSlug(raw),
    ),
  };

  // Fallback linking via origin_message_id / topic_key when scope is empty so newly created claims stay connected
  const hasScopeTargets =
    targets.taskCodes.length > 0 ||
    targets.c4Ids.length > 0 ||
    targets.adrCodes.length > 0 ||
    targets.capSlugs.length > 0;
  if (!hasScopeTargets) {
    applyFallbackClaimTargets(
      cl,
      targets,
      entities,
      c4NodeById,
      nodesById,
      taskPrefix,
    );
  }

  return targets;
}

function registerClaims(
  claims: ClaimView[],
  nodesById: GraphWriter["nodesById"],
  addNode: GraphWriter["addNode"],
  resolveClaimTargets: (claim: ClaimView) => ResolvedClaimTargets,
) {
  const resolvedClaimTargetsById = new Map<
    string,
    ReturnType<typeof resolveClaimTargets>
  >();
  for (const cl of claims) {
    const targets = resolveClaimTargets(cl);
    resolvedClaimTargetsById.set(cl.id, targets);

    const { sheetId, sheetTarget } = resolveClaimSheetTarget(
      cl.id,
      targets,
      nodesById,
    );

    const isContradicted = cl.claim_state === "contradicted";
    const isVerified = cl.claim_state === "verified";
    const isStale = isStaleClaimState(cl.claim_state);
    addNode({
      id: `claim:${cl.id}`,
      kind: "claim",
      layer: "signal",
      badge: isContradicted
        ? "≠ Конфликт"
        : isVerified
          ? "✓ Факт"
          : isStale
            ? "◌ Устарело"
            : "? Утверждение",
      title: stripMarkdownInline(cl.statement).slice(0, 120),
      subtitle: cl.topic_key || cl.claim_state,
      tone: isContradicted ? "danger" : isVerified ? "success" : "neutral",
      sheetId,
      sheetTarget,
      status: cl.claim_state,
      lastActivityAt: cl.created_at,
      integrity: cl.integrity === "trusted" ? "trusted" : "untrusted",
      confidentiality: cl.confidentiality === "private" ? "private" : "public",
      meta: { claim: cl },
    });
  }
  return resolvedClaimTargetsById;
}

export function registerGraphNodes({
  entities,
  docs,
  claims,
  nodesById,
  addNode,
  taskPrefix,
}: Pick<GraphBuildInputs, "entities" | "docs" | "claims"> &
  Pick<GraphWriter, "nodesById" | "addNode"> & {
    taskPrefix?: string;
  }) {
  const { c4Doc, c4Nodes, c4NodeById } = registerC4Nodes(docs, addNode);
  registerDocNodes(docs, addNode);
  const entitiesByKey = registerEntities(entities, addNode);
  const { entityById, entityByTaskUuid } = entitiesByKey;
  const resolveClaimTargets = (claim: ClaimView) =>
    resolveClaimScope(claim, entitiesByKey, c4NodeById, nodesById, taskPrefix);
  const resolvedClaimTargetsById = registerClaims(
    claims,
    nodesById,
    addNode,
    resolveClaimTargets,
  );
  return {
    c4Doc,
    c4Nodes,
    c4NodeById,
    entityById,
    entityByTaskUuid,
    resolveClaimTargets,
    resolvedClaimTargetsById,
  };
}

export type GraphNodeIndex = ReturnType<typeof registerGraphNodes>;
