import type { ClaimView } from "@/api/generated/model";
import type { C4Node, KnowledgeDoc } from "@/data/mock-desk-types";
import { normalizeSpecSlug } from "@/lib/nav-graph";
import {
  entityStateMeta,
  parsePriorityPrefix,
  type StreamEntity,
} from "@/lib/stream-items";
import { type GraphNode, type SheetTarget } from "./types";
import { isEntityArchived, isStaleClaimState } from "./rules";
import type { GraphBuildInputs, GraphWriter } from "./graph-writer";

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
  if (targets.taskCodes[0]) {
    const code = targets.taskCodes[0];
    return { sheetId: `entity:${code}`, sheetTarget: { kind: "entity", code } };
  }
  if (targets.c4Ids[0]) {
    const nodeId = targets.c4Ids[0];
    return { sheetId: `c4:${nodeId}`, sheetTarget: { kind: "c4", nodeId } };
  }
  if (targets.adrCodes[0]) {
    const adrCode = targets.adrCodes[0];
    const adrNode = nodesById.get(`adr:${adrCode}`);
    return {
      sheetId: adrNode?.sheetId ?? `doc:${adrCode.toLowerCase()}`,
      sheetTarget: adrNode?.sheetTarget ?? { kind: "doc", docQuery: adrCode },
    };
  }
  if (targets.capSlugs[0]) {
    const slug = targets.capSlugs[0];
    const specNode = nodesById.get(`spec:${slug}`);
    return {
      sheetId: specNode?.sheetId ?? `doc:${slug}`,
      sheetTarget: specNode?.sheetTarget ?? { kind: "doc", docQuery: slug },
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
    const taskNodeId = `task:${code}`;
    entityById.set(code, ent);
    if (ent.taskItem?.id) {
      entityByTaskUuid.set(ent.taskItem.id, ent);
    }
    if (typeof ent.liveRef?.letterId === "number" && ent.liveRef.letterId > 0) {
      entityByMessageId.set(ent.liveRef.letterId, ent);
    }
    for (const letter of ent.letters ?? []) {
      if (typeof letter.id === "number" && letter.id > 0) {
        entityByMessageId.set(letter.id, ent);
      }
    }
    for (const letter of ent.taskItem?.letters ?? []) {
      if (typeof letter.id === "number" && letter.id > 0) {
        entityByMessageId.set(letter.id, ent);
      }
    }

    const isExternal =
      ent.origin === "external_human" || ent.origin === "external_ai";
    const humanTitle = parsePriorityPrefix(
      ent.taskItem?.title || ent.title,
    ).cleanTitle;
    addNode({
      id: taskNodeId,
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

    const hasPlan = ent.parts.length > 0 || ent.openspecFiles.length > 0;
    if (hasPlan && !isExternal) {
      addNode({
        id: `plan:${code}`,
        kind: "plan",
        layer: "work",
        badge: `План · ${code}`,
        title: `План и критерии ${code}`,
        subtitle: ent.openspecChange || `${ent.parts.length} критериев`,
        tone: "l2",
        sheetId: `spec:${code}`,
        sheetTarget: { kind: "spec", code },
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

    if (ent.hasDiff && !isExternal) {
      addNode({
        id: `diff:${code}`,
        kind: "diff",
        layer: "proof",
        badge: `Дифф · ${code}`,
        title: `Изменения и проверки ${code}`,
        subtitle:
          ent.paths.length > 0
            ? `${ent.paths.length} файлов · ${ent.branch || "main"}`
            : ent.branch || "main",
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
  }
  return { entityById, entityByTaskUuid, entityByMessageId };
}

type EntityIndex = ReturnType<typeof registerEntities>;

function resolveClaimScope(
  cl: ClaimView,
  { entityById, entityByTaskUuid, entityByMessageId }: EntityIndex,
  c4NodeById: ReadonlyMap<string, C4Node>,
  nodesById: ReadonlyMap<string, GraphNode>,
): ResolvedClaimTargets {
  const scope = (
    cl.scope && typeof cl.scope === "object" ? cl.scope : {}
  ) as Record<string, unknown>;

  const taskCodes: string[] = [];
  const c4Ids: string[] = [];
  const adrCodes: string[] = [];
  const capSlugs: string[] = [];

  const pushUnique = (arr: string[], val: string | null | undefined) => {
    if (val && !arr.includes(val)) arr.push(val);
  };

  if (Array.isArray(scope.task_ids)) {
    for (const tid of scope.task_ids) {
      if (typeof tid !== "string" || !tid.trim()) continue;
      const resolved =
        entityByTaskUuid.get(tid)?.code?.toUpperCase() ??
        entityById.get(tid.trim().toUpperCase())?.code?.toUpperCase() ??
        (/^VRN-\d+$/i.test(tid.trim()) ? tid.trim().toUpperCase() : null);
      pushUnique(taskCodes, resolved);
    }
  }
  if (Array.isArray(scope.c4_components)) {
    for (const comp of scope.c4_components) {
      if (typeof comp === "string" && comp.trim()) {
        pushUnique(c4Ids, comp.trim());
      }
    }
  }
  if (Array.isArray(scope.adrs)) {
    for (const adr of scope.adrs) {
      if (typeof adr === "string" && adr.trim()) {
        pushUnique(adrCodes, adr.trim().toUpperCase());
      }
    }
  }
  if (Array.isArray(scope.capabilities)) {
    for (const cap of scope.capabilities) {
      if (typeof cap === "string" && cap.trim()) {
        pushUnique(capSlugs, normalizeSpecSlug(cap));
      }
    }
  }

  // Fallback linking via origin_message_id / topic_key when scope is empty so newly created claims stay connected
  const hasScopeTargets =
    taskCodes.length > 0 ||
    c4Ids.length > 0 ||
    adrCodes.length > 0 ||
    capSlugs.length > 0;
  if (!hasScopeTargets) {
    if (typeof cl.origin_message_id === "number" && cl.origin_message_id > 0) {
      const originEnt = entityByMessageId.get(cl.origin_message_id);
      if (originEnt) {
        pushUnique(taskCodes, originEnt.code.toUpperCase());
      }
    }
    if (typeof cl.topic_key === "string" && cl.topic_key.trim()) {
      const rawTopic = cl.topic_key.trim();
      const taskMatch = rawTopic.match(/\b(VRN-\d+)\b/i);
      if (taskMatch) {
        pushUnique(taskCodes, taskMatch[1].toUpperCase());
      } else {
        const directEnt = entityById.get(rawTopic.toUpperCase());
        if (directEnt) pushUnique(taskCodes, directEnt.code.toUpperCase());
      }
      const adrMatch = rawTopic.match(/\b(ADR-\d{3,4})\b/i);
      if (adrMatch) {
        pushUnique(adrCodes, adrMatch[1].toUpperCase());
      }
      const c4Candidate = rawTopic.toLowerCase().replace(/^c4:/, "");
      if (c4NodeById.has(c4Candidate)) {
        pushUnique(c4Ids, c4Candidate);
      }
      const specCandidate = normalizeSpecSlug(rawTopic);
      if (nodesById.has(`spec:${specCandidate}`)) {
        pushUnique(capSlugs, specCandidate);
      }
    }
  }

  return { taskCodes, c4Ids, adrCodes, capSlugs };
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
      title: cl.statement.slice(0, 120),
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
}: Pick<GraphBuildInputs, "entities" | "docs" | "claims"> &
  Pick<GraphWriter, "nodesById" | "addNode">) {
  const { c4Doc, c4Nodes, c4NodeById } = registerC4Nodes(docs, addNode);
  registerDocNodes(docs, addNode);
  const entitiesByKey = registerEntities(entities, addNode);
  const { entityById, entityByTaskUuid } = entitiesByKey;
  const resolveClaimTargets = (claim: ClaimView) =>
    resolveClaimScope(claim, entitiesByKey, c4NodeById, nodesById);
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
