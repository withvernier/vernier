import type { Checklist } from "@/api/generated/model";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { extractEntityLinks, normalizeSpecSlug } from "@/lib/nav-graph";
import type { StreamEntity } from "@/lib/stream-items";
import { extractProposalADRs } from "./rules";
import type {
  AdrMediationFinding,
  AdrMediationSummary,
  GraphEdge,
  GraphNode,
} from "./types";

export interface AdrMediationIndex {
  adrGovernsSpecs: Map<string, Set<string>>;
  adrGovernsC4: Map<string, Set<string>>;
  specGovernedByAdrs: Map<string, Set<string>>;
  c4GovernedByAdrs: Map<string, Set<string>>;
}

export interface AdrMediationTracker {
  index: AdrMediationIndex;
  nodesById: ReadonlyMap<string, GraphNode>;
  linkedAdrsByCode: Map<string, Set<string>>;
  c4LinksTotal: number;
  c4LinksMediated: number;
  findings: AdrMediationFinding[];
  findingKeys: Set<string>;
}

function addMapSet(map: Map<string, Set<string>>, key: string, value: string): void {
  let set = map.get(key);
  if (!set) {
    set = new Set<string>();
    map.set(key, set);
  }
  set.add(value);
}

export function createAdrMediationTracker(
  docs: KnowledgeDoc[],
  nodesById: ReadonlyMap<string, GraphNode>,
): AdrMediationTracker {
  const adrGovernsSpecs = new Map<string, Set<string>>();
  const adrGovernsC4 = new Map<string, Set<string>>();
  const specGovernedByAdrs = new Map<string, Set<string>>();
  const c4GovernedByAdrs = new Map<string, Set<string>>();

  const registerAdrSpec = (adrId: string, specId: string) => {
    if (!nodesById.has(adrId) || !nodesById.has(specId)) return;
    addMapSet(adrGovernsSpecs, adrId, specId);
    addMapSet(specGovernedByAdrs, specId, adrId);
  };

  const registerAdrC4 = (adrId: string, c4Id: string) => {
    if (!nodesById.has(adrId) || !nodesById.has(c4Id)) return;
    addMapSet(adrGovernsC4, adrId, c4Id);
    addMapSet(c4GovernedByAdrs, c4Id, adrId);
  };

  for (const doc of docs) {
    if (doc.category === "adr") {
      const adrId = `adr:${doc.code.toUpperCase()}`;
      for (const compId of doc.affectsC4 ?? []) {
        registerAdrC4(adrId, `c4:${compId}`);
      }
      for (const cap of doc.capabilities ?? []) {
        const slug = normalizeSpecSlug(cap);
        if (slug) registerAdrSpec(adrId, `spec:${slug}`);
      }
    } else if (doc.category === "spec") {
      const slug = normalizeSpecSlug(doc.code);
      if (!slug) continue;
      const specId = `spec:${slug}`;
      const specBody = (doc.sections ?? []).map((s) => s.body).join("\n");
      const refs = extractEntityLinks(specBody);
      for (const refDoc of refs.docs) {
        const upper = refDoc.query.toUpperCase();
        if (/^ADR-\d{3,4}$/.test(upper)) {
          registerAdrSpec(`adr:${upper}`, specId);
        }
      }
    }
  }

  return {
    index: {
      adrGovernsSpecs,
      adrGovernsC4,
      specGovernedByAdrs,
      c4GovernedByAdrs,
    },
    nodesById,
    linkedAdrsByCode: new Map(),
    c4LinksTotal: 0,
    c4LinksMediated: 0,
    findings: [],
    findingKeys: new Set(),
  };
}

export function hasMediatingAdrForC4Spec(
  tracker: AdrMediationTracker,
  c4Id: string,
  specId: string,
): boolean {
  const specAdrs = tracker.index.specGovernedByAdrs.get(specId);
  if (!specAdrs || specAdrs.size === 0) return false;
  const c4Adrs = tracker.index.c4GovernedByAdrs.get(c4Id);
  if (!c4Adrs || c4Adrs.size === 0) return false;
  for (const adrId of specAdrs) {
    if (c4Adrs.has(adrId)) return true;
  }
  return false;
}

export function recordEntityLinkedAdr(
  tracker: AdrMediationTracker,
  entityCode: string,
  adrId: string,
): void {
  if (!tracker.nodesById.has(adrId)) return;
  addMapSet(tracker.linkedAdrsByCode, entityCode.toUpperCase(), adrId);
}

const ADR_PATH_RE = /(?:^|\/)docs\/adr\/(ADR-\d{3,4})(?=$|[^0-9])/i;

function extractAdrFromPath(rawPath: string): string | null {
  const match = rawPath.trim().replace(/\\/g, "/").match(ADR_PATH_RE);
  return match ? match[1].toUpperCase() : null;
}

export function indexEntityLinkedAdrs(
  tracker: AdrMediationTracker,
  entities: StreamEntity[],
  checklists: Record<string, Checklist>,
): void {
  for (const cl of Object.values(checklists)) {
    const code = cl.task?.toUpperCase();
    if (!code) continue;
    for (const adr of cl.adrs ?? []) {
      recordEntityLinkedAdr(tracker, code, `adr:${adr.toUpperCase()}`);
    }
  }
  for (const ent of entities) {
    const code = ent.code.toUpperCase();
    for (const f of ent.openspecFiles) {
      if (!f.path.endsWith("proposal.md")) continue;
      for (const adrCode of extractProposalADRs(f.body)) {
        recordEntityLinkedAdr(tracker, code, `adr:${adrCode}`);
      }
    }
    for (const rawAdr of ent.oobCommit?.affectedAdrs ?? []) {
      const adrCode = rawAdr.trim().toUpperCase();
      if (adrCode) recordEntityLinkedAdr(tracker, code, `adr:${adrCode}`);
    }
    for (const ev of ent.typedEvidenceCards ?? []) {
      if (ev.targetKind === "doc" && /^ADR-\d{3,4}$/i.test(ev.targetId)) {
        recordEntityLinkedAdr(tracker, code, `adr:${ev.targetId.toUpperCase()}`);
      }
    }
    const entityPaths = [
      ...(ent.paths ?? []),
      ...ent.parts.flatMap((p) => p.paths ?? []),
      ...(ent.oobCommit?.files ?? []),
    ];
    for (const rawPath of entityPaths) {
      const adrCode = extractAdrFromPath(rawPath);
      if (adrCode) recordEntityLinkedAdr(tracker, code, `adr:${adrCode}`);
    }
  }
}

export function getSpecGoverningAdrs(
  tracker: AdrMediationTracker,
  specId: string,
): string[] {
  return Array.from(tracker.index.specGovernedByAdrs.get(specId) ?? []);
}

export function findMediatingAdrsForEntitySpec(
  tracker: AdrMediationTracker,
  entityCode: string,
  specId: string,
  c4Ids?: Iterable<string>,
): string[] {
  const specAdrs = tracker.index.specGovernedByAdrs.get(specId);
  if (!specAdrs || specAdrs.size === 0) return [];
  const linked = tracker.linkedAdrsByCode.get(entityCode.toUpperCase());
  const direct: string[] = [];
  if (linked) {
    for (const adrId of linked) {
      if (specAdrs.has(adrId)) direct.push(adrId);
    }
  }
  if (direct.length > 0 || !c4Ids) return direct;
  const viaC4: string[] = [];
  for (const c4Id of c4Ids) {
    const c4Adrs = tracker.index.c4GovernedByAdrs.get(c4Id);
    if (!c4Adrs) continue;
    for (const adrId of specAdrs) {
      if (c4Adrs.has(adrId) && !viaC4.includes(adrId)) {
        viaC4.push(adrId);
      }
    }
  }
  return viaC4;
}

export function recordMediationFinding(
  tracker: AdrMediationTracker,
  finding: AdrMediationFinding,
): void {
  const key = `${finding.kind}|${finding.from}|${finding.to}`;
  if (tracker.findingKeys.has(key)) return;
  tracker.findingKeys.add(key);
  tracker.findings.push(finding);
}

export function makeUnmediatedWorkSpecEdge(
  from: string,
  to: string,
  opts: {
    kind: GraphEdge["kind"];
    forwardLabel?: string;
    provenance: GraphEdge["provenance"];
    integrity?: GraphEdge["integrity"];
    confidentiality?: GraphEdge["confidentiality"];
    weight?: number;
  },
): Omit<GraphEdge, "id"> {
  return {
    from,
    to,
    kind: opts.kind,
    forwardLabel: opts.forwardLabel ?? "Обход ADR: нет ADR для спецификации",
    reverseLabel: "Обход ADR: нет связующего ADR",
    tier: "conflict",
    tone: "warning",
    reason: "Обход ADR: нет ADR для спецификации",
    unmediatedAdrBypass: true,
    weight: opts.weight ?? 0.94,
    provenance: opts.provenance,
    integrity: opts.integrity ?? "trusted",
    confidentiality: opts.confidentiality ?? "public",
  };
}

export function finalizeAdrMediationSummary(
  tracker: AdrMediationTracker,
  nodesById: ReadonlyMap<string, GraphNode>,
  edgesById: ReadonlyMap<string, GraphEdge>,
): AdrMediationSummary {
  let specsTotal = 0;
  let specsGoverned = 0;
  for (const node of nodesById.values()) {
    if (node.kind !== "openspec") continue;
    specsTotal += 1;
    const adrs = tracker.index.specGovernedByAdrs.get(node.id);
    if (adrs && adrs.size > 0) {
      specsGoverned += 1;
    } else {
      recordMediationFinding(tracker, {
        from: node.id,
        to: node.id,
        kind: "spec_orphan",
      });
    }
  }

  let unmediatedEdges = 0;
  for (const edge of edgesById.values()) {
    const fromNode = nodesById.get(edge.from);
    const toNode = nodesById.get(edge.to);
    const touchesSpec =
      fromNode?.kind === "openspec" || toNode?.kind === "openspec";
    const touchesAdr = fromNode?.kind === "adr" || toNode?.kind === "adr";
    if (edge.unmediatedAdrBypass || (touchesSpec && !touchesAdr)) {
      unmediatedEdges += 1;
    }
  }

  return {
    specsTotal,
    specsGoverned,
    c4LinksTotal: tracker.c4LinksTotal,
    c4LinksMediated: tracker.c4LinksMediated,
    unmediatedEdges,
    findings: tracker.findings,
  };
}
