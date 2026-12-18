import { extractEntityLinks, normalizeSpecSlug } from "@/lib/nav-graph";
import {
  type C4ContractStatus,
  type ExtendedReflexionEdge,
  type ExtendedReflexionReport,
  type EpistemicTier,
  type GraphEdge,
} from "./types";
import { extractReflexionSignals, classifyUnobservedC4Relation } from "./rules";
import type { GraphBuildInputs, GraphWriter } from "./graph-writer";
import type { GraphNodeIndex } from "./graph-nodes";

type ArchitectureEdgeInputs = Pick<
  GraphBuildInputs,
  "docs" | "reflexion" | "checklists"
> &
  Pick<GraphWriter, "nodesById" | "addEdge"> &
  Pick<GraphNodeIndex, "c4Doc" | "c4Nodes" | "c4NodeById">;

type DeclaredDependencies = Pick<
  ArchitectureEdgeInputs,
  "c4Doc" | "c4NodeById" | "nodesById" | "addEdge"
>;

function indexReflexionPairs(
  edges: ExtendedReflexionEdge[] | null | undefined,
) {
  return new Map(
    (edges ?? []).map((edge) => [`${edge.from}->${edge.to}`, edge]),
  );
}

function addDeclaredDependencies(
  { c4Doc, c4NodeById, nodesById, addEdge }: DeclaredDependencies,
  reflexion: ExtendedReflexionReport | null,
) {
  const containerRelPairs = new Set<string>();
  for (const rel of c4Doc?.relations ?? []) {
    if (!c4NodeById.has(rel.from) || !c4NodeById.has(rel.to)) {
      containerRelPairs.add(`${rel.from}->${rel.to}`);
    }
  }

  const convergedByPair = indexReflexionPairs(reflexion?.convergences);
  const uninstrumentedByPair = indexReflexionPairs(reflexion?.uninstrumented);
  const absencesByPair = indexReflexionPairs(reflexion?.absences);

  const declaredC4Pairs = new Set<string>();
  for (const rel of c4Doc?.relations ?? []) {
    const pairKey = `${rel.from}->${rel.to}`;
    const fromId = `c4:${rel.from}`;
    const toId = `c4:${rel.to}`;
    if (!nodesById.has(fromId) || !nodesById.has(toId)) continue;
    declaredC4Pairs.add(pairKey);

    const conv = convergedByPair.get(pairKey);
    const uninst = uninstrumentedByPair.get(pairKey);
    const abs = absencesByPair.get(pairKey);

    let c4Status: C4ContractStatus = "declared";
    let tier: EpistemicTier = "declared";
    let signals: string[] | undefined;
    let locator: string | undefined;
    let source: GraphEdge["provenance"]["source"] = "architecture.yaml";

    if (conv) {
      c4Status = "verified";
      tier = "verified";
      signals = extractReflexionSignals(conv);
      locator = conv.samples?.[0] ?? undefined;
      source = "reflexion_ast";
    } else if (uninst) {
      c4Status = "runtime";
      tier = "declared";
      signals = extractReflexionSignals(uninst);
      locator = uninst.samples?.[0] ?? undefined;
      source = "architecture.yaml";
    } else if (abs) {
      c4Status = classifyUnobservedC4Relation(
        c4NodeById.get(rel.from),
        c4NodeById.get(rel.to),
        rel.label || abs.label,
        containerRelPairs,
      );
      tier = "declared";
      signals = extractReflexionSignals(abs);
      locator = abs.samples?.[0] ?? undefined;
      source = "reflexion_ast";
    }

    addEdge({
      from: fromId,
      to: toId,
      kind: "c4_depends_on",
      forwardLabel: rel.label
        ? `зависит · ${rel.label}`
        : "зависит от компонента",
      reverseLabel: rel.label
        ? `используется · ${rel.label}`
        : "используется в компоненте",
      tier,
      c4Status,
      typescript: conv?.typescript,
      signals,
      weight: 0.9,
      provenance: { source, locator },
      integrity: "trusted",
      confidentiality: "public",
    });
  }
  return declaredC4Pairs;
}

function addReflexionFindings(
  extReflexion: ExtendedReflexionReport | null,
  declaredC4Pairs: Set<string>,
  addEdge: GraphWriter["addEdge"],
): void {
  for (const div of extReflexion?.divergences ?? []) {
    addEdge({
      from: `c4:${div.from}`,
      to: `c4:${div.to}`,
      kind: "c4_divergence",
      forwardLabel: "≠ незадекларированный импорт",
      reverseLabel: "≠ импортируется вопреки C4",
      tier: "conflict",
      c4Status: "divergence",
      signals: extractReflexionSignals(div),
      typescript: div.typescript,
      weight: 1.0,
      provenance: {
        source: "reflexion_ast",
        locator: div.samples?.[0] ?? undefined,
      },
      integrity: "trusted",
      confidentiality: "public",
    });
  }
  for (const abs of extReflexion?.absences ?? []) {
    const pairKey = `${abs.from}->${abs.to}`;
    if (declaredC4Pairs.has(pairKey)) continue;
    addEdge({
      from: `c4:${abs.from}`,
      to: `c4:${abs.to}`,
      kind: "c4_absence",
      forwardLabel: "связь C4 не найдена в коде",
      reverseLabel: "ожидаемый вызов отсутствует",
      tier: "declared",
      c4Status: "missing",
      signals: extractReflexionSignals(abs),
      weight: 0.85,
      provenance: { source: "reflexion_ast" },
      integrity: "trusted",
      confidentiality: "public",
    });
  }
}

function addCapabilityImplementations(
  c4Nodes: GraphNodeIndex["c4Nodes"],
  addEdge: GraphWriter["addEdge"],
): void {
  for (const c of c4Nodes) {
    for (const cap of c.capabilities ?? []) {
      const slug = normalizeSpecSlug(cap);
      addEdge({
        from: `c4:${c.id}`,
        to: `spec:${slug}`,
        kind: "implements_capability",
        forwardLabel: "реализует спецификацию",
        reverseLabel: "реализовано в компоненте",
        tier: "declared",
        weight: 0.9,
        provenance: { source: "architecture.yaml" },
        integrity: "trusted",
        confidentiality: "public",
      });
    }
  }
}

function addDocumentRelations(
  docs: GraphBuildInputs["docs"],
  addEdge: GraphWriter["addEdge"],
): void {
  for (const doc of docs) {
    if (doc.category === "adr") {
      const adrId = `adr:${doc.code.toUpperCase()}`;
      for (const compId of doc.affectsC4 ?? []) {
        addEdge({
          from: adrId,
          to: `c4:${compId}`,
          kind: "governs_component",
          forwardLabel: "регулирует компонент",
          reverseLabel: "регулируется решением",
          tier: "declared",
          weight: 0.95,
          provenance: { source: "adr_frontmatter", locator: doc.filePath },
          integrity: "trusted",
          confidentiality: "public",
        });
      }
      for (const cap of doc.capabilities ?? []) {
        const slug = normalizeSpecSlug(cap);
        addEdge({
          from: adrId,
          to: `spec:${slug}`,
          kind: "governs_capability",
          forwardLabel: "задаёт правила для",
          reverseLabel: "обосновано решением",
          tier: "declared",
          weight: 0.92,
          provenance: { source: "adr_frontmatter", locator: doc.filePath },
          integrity: "trusted",
          confidentiality: "public",
        });
      }
      // ADR -> ADR references inside ADR markdown body
      const adrBody = (doc.sections ?? []).map((s) => s.body).join("\n");
      const refs = extractEntityLinks(adrBody);
      for (const refDoc of refs.docs) {
        const upper = refDoc.query.toUpperCase();
        if (/^ADR-\d{3,4}$/.test(upper) && `adr:${upper}` !== adrId) {
          addEdge({
            from: adrId,
            to: `adr:${upper}`,
            kind: "adr_relates_to",
            forwardLabel: "ссылается на ADR",
            reverseLabel: "развивается в ADR",
            tier: "declared",
            weight: 0.72,
            provenance: { source: "adr_frontmatter", locator: doc.filePath },
            integrity: "trusted",
            confidentiality: "public",
          });
        }
      }
    } else if (doc.category === "spec") {
      const specId = `spec:${normalizeSpecSlug(doc.code)}`;
      const specBody = (doc.sections ?? []).map((s) => s.body).join("\n");
      const refs = extractEntityLinks(specBody);
      for (const refDoc of refs.docs) {
        const upper = refDoc.query.toUpperCase();
        if (/^ADR-\d{3,4}$/.test(upper)) {
          addEdge({
            from: `adr:${upper}`,
            to: specId,
            kind: "governs_capability",
            forwardLabel: "задаёт правила для",
            reverseLabel: "ссылается на ADR",
            tier: "declared",
            weight: 0.8,
            provenance: { source: "openspec_spec" },
            integrity: "trusted",
            confidentiality: "public",
          });
        }
      }
    }
  }
}

function addChecklistRelations({
  checklists,
  nodesById,
  addEdge,
}: Pick<ArchitectureEdgeInputs, "checklists" | "nodesById" | "addEdge">): void {
  for (const [slug, cl] of Object.entries(checklists)) {
    const code = cl.task?.toUpperCase();
    if (!code) continue;
    const taskId = `task:${code}`;
    const planId = nodesById.has(`plan:${code}`) ? `plan:${code}` : taskId;
    for (const adr of cl.adrs ?? []) {
      addEdge({
        from: planId,
        to: `adr:${adr.toUpperCase()}`,
        kind: "references_adr",
        forwardLabel: "опирается на ADR",
        reverseLabel: "применяется в задаче",
        tier: "declared",
        weight: 0.92,
        provenance: {
          source: "proposal_frontmatter",
          locator: `openspec/changes/${slug}/proposal.md`,
        },
        integrity: "trusted",
        confidentiality: "public",
      });
    }
    for (const cap of cl.capabilities ?? []) {
      addEdge({
        from: planId,
        to: `spec:${normalizeSpecSlug(cap)}`,
        kind: "modifies_capability",
        forwardLabel: "меняет спецификацию",
        reverseLabel: "изменяется в плане",
        tier: "declared",
        weight: 0.94,
        provenance: {
          source: "proposal_frontmatter",
          locator: `openspec/changes/${slug}`,
        },
        integrity: "trusted",
        confidentiality: "public",
      });
    }
  }
}

export function addArchitectureEdges(inputs: ArchitectureEdgeInputs): void {
  const { reflexion, c4Nodes, docs, addEdge } = inputs;
  const extReflexion = reflexion as ExtendedReflexionReport | null;
  const declaredC4Pairs = addDeclaredDependencies(inputs, extReflexion);
  addReflexionFindings(extReflexion, declaredC4Pairs, addEdge);
  addCapabilityImplementations(c4Nodes, addEdge);
  addDocumentRelations(docs, addEdge);
  addChecklistRelations(inputs);
}
