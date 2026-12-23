import { describe, expect, it } from "bun:test";
import type { ClaimView } from "@/api/generated/model";
import type {
  C4Node,
  DeskOobCommit,
  KnowledgeDoc,
} from "@/data/mock-desk-types";
import type { StreamEntity } from "@/lib/stream-items";
import { makeEntity } from "../../../test/helpers/graph-test-fixtures";
import { extractAffectedPlanContext } from "./affected-plan";
import { buildRealityGraph } from "./build-graph";
import { ALL_NODE_KINDS } from "./query";
import {
  classifyUnobservedC4Relation,
  detectC4RuntimeLanguage,
  extractProposalADRs,
  KNOWN_DOTFILES,
  nodeLayerForKind,
  normalizeCollisionPath,
  normalizeReportedOverlapPath,
  sheetToGraphNodeId,
} from "./rules";
import { ALL_CONTEXT_LAYERS, type ContextLayer } from "./types";

const NOW = "2026-12-15T10:00:00Z";

function createRng(seed: number): () => number {
  let state = seed >>> 0;
  return () => {
    state = (state + 0x6d2b79f5) >>> 0;
    let t = Math.imul(state ^ (state >>> 15), 1 | state);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

function shuffleWithRng<T>(items: readonly T[], rng: () => number): T[] {
  const copy = [...items];
  for (let i = copy.length - 1; i > 0; i -= 1) {
    const j = Math.floor(rng() * (i + 1));
    [copy[i], copy[j]] = [copy[j], copy[i]];
  }
  return copy;
}

const makeTask = (n = 1, overrides: Partial<StreamEntity> = {}) =>
  makeEntity({
    code: overrides.code ?? `VRN-${n}`,
    number: n,
    state: "active",
    branch: "release",
    ...overrides,
  });

const makeComp = (
  id: string,
  path = "",
  more: Partial<C4Node> = {},
): C4Node => ({
  id,
  label: id,
  layer: "core",
  tech: "TypeScript",
  codePaths: path ? [path] : [],
  ...more,
});

const makeDoc = (
  category: KnowledgeDoc["category"],
  code: string,
  more: Partial<KnowledgeDoc> = {},
): KnowledgeDoc => ({
  id: code,
  category,
  code,
  title: code,
  status: "live",
  updated: "2026-12-15",
  summary: "",
  ...more,
});

const makeOob = (overrides: Partial<DeskOobCommit> = {}): DeskOobCommit => ({
  id: 1,
  repo: "local",
  branch: "main",
  commitSha: "0011223344556677",
  author: "dev",
  committedAt: NOW,
  detectedAt: NOW,
  subject: "direct commit",
  files: [],
  affectedC4: [],
  affectedSpecs: [],
  affectedAdrs: [],
  activeTaskOverlaps: [],
  status: "pending",
  ...overrides,
});

const makeClaim = (
  scope: Record<string, unknown>,
  more: Partial<ClaimView> = {},
): ClaimView => ({
  id: "C",
  statement: "Факт по компоненту",
  claim_state: "verified",
  confidentiality: "public",
  created_at: NOW,
  evidence: [],
  integrity: "trusted",
  source_locator: {},
  scope,
  ...more,
});

const queryDoc = (
  graph: ReturnType<typeof buildRealityGraph>,
  docQuery: string,
) =>
  sheetToGraphNodeId({ id: `doc:${docQuery}`, kind: "doc", docQuery }, graph);

describe("affected plan context without optional graph", () => {
  it("extracts explicit OpenSpec delta capability identically with omitted or empty graph", () => {
    const entity = makeTask(1, {
      openspecFiles: [
        { path: "openspec/changes/x/specs/mail/spec.md", body: "## ADDED" },
      ],
    });
    const emptyGraph = buildRealityGraph({ entities: [], docs: [] });

    const withoutGraph = extractAffectedPlanContext(entity);
    const withEmptyGraph = extractAffectedPlanContext(entity, emptyGraph);

    expect(withoutGraph.specs.map((s) => s.slug)).toEqual(["mail"]);
    expect(withoutGraph).toEqual(withEmptyGraph);
  });
});

describe("document query resolution priority and empty-query safety", () => {
  it("prefers exact document id over substring code match regardless of document order", () => {
    const docs = [
      makeDoc("spec", "mailbox", { id: "box" }),
      makeDoc("spec", "other", { id: "mail" }),
    ];
    for (const order of [docs, [...docs].reverse()]) {
      const graph = buildRealityGraph({ entities: [], docs: order });
      expect(queryDoc(graph, "mail")).toBe("spec:other");
    }
  });

  it("returns null for empty or whitespace-only docQuery in any document order", () => {
    const docs = [
      makeDoc("adr", "ADR-0001", { status: "accepted" }),
      makeDoc("adr", "ADR-0002", { status: "accepted" }),
    ];
    for (const order of [docs, [...docs].reverse()]) {
      const graph = buildRealityGraph({ entities: [], docs: order });
      expect(queryDoc(graph, "")).toBeNull();
      expect(queryDoc(graph, "   ")).toBeNull();
      expect(queryDoc(graph, "ADR-0002")).toBe("adr:ADR-0002");
    }
  });
});

describe("claim sheet target resolution against existing graph nodes", () => {
  it("skips missing scoped C4 component ids and resolves to an existing connected component", () => {
    const c4Doc = makeDoc("c4", "c4", { c4Nodes: [makeComp("a")] });
    for (const c4Components of [
      ["x", "a"],
      ["a", "x"],
    ]) {
      const graph = buildRealityGraph({
        entities: [],
        docs: [c4Doc],
        claims: [makeClaim({ c4_components: c4Components })],
      });
      const node = graph.nodesById.get("claim:C");
      expect(node?.sheetTarget).toEqual({ kind: "c4", nodeId: "a" });
      expect(
        node?.sheetTarget
          ? sheetToGraphNodeId({ ...node.sheetTarget, id: node.sheetId }, graph)
          : null,
      ).toBe("c4:a");
    }

    const dangling = buildRealityGraph({
      entities: [],
      docs: [c4Doc],
      claims: [makeClaim({ c4_components: ["missing-only"] })],
    });
    expect(dangling.nodesById.get("claim:C")?.sheetTarget).toBeUndefined();
    expect(dangling.nodesById.get("claim:C")?.sheetId).toBe("claim:C");
  });
});

describe("C4 runtime language detection for TypeScript files in internal directories", () => {
  it("classifies TypeScript files under internal/ as ts and marks cross-language Go calls as runtime", () => {
    const tsInternal = makeComp("a", "internal/client/index.ts");
    const tsSrc = makeComp("a", "src/client/index.ts");
    const uiNode = makeComp("ui", "web/ui.tsx");
    const goNode = makeComp("api", "internal/api/api.go", {
      tech: "Go",
      container: "server",
    });

    expect(detectC4RuntimeLanguage(tsInternal)).toBe("ts");
    expect(detectC4RuntimeLanguage(tsSrc)).toBe("ts");
    expect(
      classifyUnobservedC4Relation(tsInternal, goNode, "HTTP", new Set()),
    ).toBe("runtime");
    expect(classifyUnobservedC4Relation(tsSrc, goNode, "HTTP", new Set())).toBe(
      "runtime",
    );
    expect(
      classifyUnobservedC4Relation(uiNode, tsInternal, "HTTP", new Set()),
    ).toBe("missing");
    expect(classifyUnobservedC4Relation(uiNode, tsSrc, "HTTP", new Set())).toBe(
      "missing",
    );
  });
});

describe("collision normalization for dotfiles and deduplication of OOB delta overlaps", () => {
  it("detects concurrent edits on dotfiles while filtering out directories", () => {
    for (const filePath of [
      ".gitignore",
      ".editorconfig",
      ".env.example",
      "Makefile",
    ]) {
      expect(normalizeCollisionPath(filePath)).toBe(filePath);
      const graph = buildRealityGraph({
        entities: [
          makeTask(1, { paths: [filePath] }),
          makeTask(2, { paths: [filePath] }),
        ],
        docs: [],
      });
      const collisions = [...graph.edgesById.values()].filter(
        (e) => e.kind === "concurrent_touch",
      );
      expect(collisions).toHaveLength(1);
      expect(collisions[0].reason).toBe(`параллельная правка: ${filePath}`);
    }

    for (const dir of [
      ".git",
      ".github",
      ".vscode",
      "internal/desk",
      "src/",
      ".gitignore/",
    ]) {
      expect(normalizeCollisionPath(dir)).toBeNull();
    }
  });

  it("deduplicates OpenSpec delta file between path overlap and reported activeTaskOverlaps", () => {
    const delta = "openspec/changes/x/specs/mail/spec.md";
    for (const overlaps of [
      [{ taskKey: "VRN-2", overlappingPaths: [delta] }],
      [],
    ]) {
      const oob = makeTask(1, {
        code: "MAIL-1",
        origin: "external_human",
        isPending: true,
        oobCommit: makeOob({ files: [delta], activeTaskOverlaps: overlaps }),
      });
      const graph = buildRealityGraph({
        entities: [oob, makeTask(2, { paths: [delta] })],
        docs: [],
      });
      const collisions = [...graph.edgesById.values()].filter(
        (e) => e.kind === "concurrent_touch",
      );
      expect(collisions).toHaveLength(1);
      expect(collisions[0].reason).toBe(
        "параллельная правка: openspec/specs/mail/spec.md",
      );
    }
  });
});

describe("indented root YAML frontmatter ADR extraction", () => {
  it("extracts root adrs identically with leading root indentation while ignoring nested adrs keys", () => {
    const docs = [
      makeDoc("adr", "ADR-0001", {
        capabilities: ["mail"],
        status: "accepted",
      }),
      makeDoc("spec", "openspec/specs/mail/spec.md"),
    ];
    const delta = {
      path: "openspec/changes/x/specs/mail/spec.md",
      body: "## ADDED",
    };

    for (const indent of ["", "  ", "    "]) {
      const body = `---\n${indent}task: VRN-1\n${indent}adrs: [ADR-0001]\n---\n`;
      expect(extractProposalADRs(body)).toEqual(["ADR-0001"]);
      const graph = buildRealityGraph({
        entities: [
          makeTask(1, {
            openspecFiles: [
              delta,
              { path: "openspec/changes/x/proposal.md", body },
            ],
          }),
        ],
        docs,
      });
      expect(
        graph.edgesById.has("task:VRN-1--references_adr-->adr:ADR-0001"),
      ).toBe(true);
      expect(
        graph.adrMediation.findings.filter((f) => f.kind === "work_unmediated"),
      ).toEqual([]);
    }

    expect(
      extractProposalADRs("---\nmeta:\n  adrs: [ADR-0001]\n---\n"),
    ).toEqual([]);
  });
});

describe("five ADR-0014 context layers including signal", () => {
  it("lists all five context layers including signal and covers every NodeKind", () => {
    expect(ALL_CONTEXT_LAYERS).toEqual([
      "boundary",
      "intent",
      "work",
      "proof",
      "signal",
    ]);
    const layerSet = new Set<ContextLayer>(ALL_CONTEXT_LAYERS);
    for (const kind of ALL_NODE_KINDS) {
      expect(layerSet.has(nodeLayerForKind(kind))).toBe(true);
    }
    expect(nodeLayerForKind("claim")).toBe("signal");
    expect(nodeLayerForKind("signal")).toBe("signal");
  });
});

describe("diff node subtitle declension and unknown branch handling", () => {
  it("formats singular, few, and many Russian counts and omits fabricated main branch", () => {
    const checkSubtitle = (paths: string[], branch: string) =>
      buildRealityGraph({
        entities: [makeTask(1, { hasDiff: true, branch, paths })],
        docs: [],
      }).nodesById.get("diff:VRN-1")?.subtitle;

    expect(checkSubtitle(["src/a.ts"], "")).toBe("1 файл");
    expect(checkSubtitle(["src/a.ts"], "release")).toBe("1 файл · release");
    expect(checkSubtitle(["src/a.ts", "src/b.ts"], "feat/demo")).toBe(
      "2 файла · feat/demo",
    );
    expect(checkSubtitle(["src/"], "")).toBe("1 путь");
  });
});

describe("deterministic property invariants for reality-graph rules and nodes", () => {
  it("exact document id always beats substring code matches across random permutations", () => {
    const rng = createRng(20261223);
    for (let trial = 0; trial < 30; trial += 1) {
      const token = `cap${trial}`;
      const decoys = Array.from({ length: 5 }, (_, i) =>
        makeDoc("spec", `pre-${token}-suf-${i}`, { id: `decoy-${trial}-${i}` }),
      );
      const exact = makeDoc("spec", `other-code-${trial}`, { id: token });
      const graph = buildRealityGraph({
        entities: [],
        docs: shuffleWithRng([...decoys, exact], rng),
      });
      expect(queryDoc(graph, token)).toBe(`spec:other-code-${trial}`);
    }
  });

  it("whitespace-only queries always return null across randomized document collections", () => {
    const rng = createRng(771122);
    const spaces = [" ", "\t", "\n", "\r"];
    for (let trial = 0; trial < 30; trial += 1) {
      const docs = shuffleWithRng(
        [
          makeDoc("adr", `ADR-${String(trial + 1).padStart(4, "0")}`),
          makeDoc("adr", `ADR-${String(trial + 2).padStart(4, "0")}`),
          makeDoc("spec", `openspec/specs/spec-${trial}/spec.md`),
        ],
        rng,
      );
      const graph = buildRealityGraph({ entities: [], docs });
      const len = Math.floor(rng() * 6);
      const blank = Array.from(
        { length: len },
        () => spaces[Math.floor(rng() * spaces.length)],
      ).join("");
      expect(queryDoc(graph, blank)).toBeNull();
    }
  });

  it("all known dotfiles produce concurrent_touch collisions across random nested paths", () => {
    const rng = createRng(990011);
    const prefixes = ["", "web/", "services/api/", "./", "./nested/dir/"];
    const dotfiles = [...KNOWN_DOTFILES];
    for (let trial = 0; trial < 30; trial += 1) {
      const dotfile = dotfiles[Math.floor(rng() * dotfiles.length)];
      const raw = `${prefixes[Math.floor(rng() * prefixes.length)]}${dotfile}`;
      const normalized = normalizeCollisionPath(raw);
      expect(normalized).not.toBeNull();
      const graph = buildRealityGraph({
        entities: [
          makeTask(1, { paths: [raw] }),
          makeTask(2, { paths: [normalized ?? raw] }),
        ],
        docs: [],
      });
      expect(
        [...graph.edgesById.values()].filter(
          (e) => e.kind === "concurrent_touch",
        ),
      ).toHaveLength(1);
    }
  });

  it("reported OOB delta paths always deduplicate to one normalized base spec path", () => {
    const rng = createRng(334455);
    const slugs = [
      "mail",
      "work-review",
      "spec-governance",
      "desk-api",
      "audit-log",
    ];
    for (let trial = 0; trial < 30; trial += 1) {
      const cap = slugs[Math.floor(rng() * slugs.length)];
      const delta = `openspec/changes/chg-${trial}/specs/${cap}/spec.md`;
      const prefixed = rng() > 0.5 ? `./${delta}` : delta;
      const base = `openspec/specs/${cap}/spec.md`;

      expect(normalizeReportedOverlapPath(prefixed)).toBe(base);
      const graph = buildRealityGraph({
        entities: [
          makeTask(1, {
            code: "MAIL-1",
            origin: "external_human",
            isPending: true,
            oobCommit: makeOob({
              files: [delta],
              activeTaskOverlaps: [
                { taskKey: "VRN-2", overlappingPaths: [prefixed, base] },
              ],
            }),
          }),
          makeTask(2, { paths: [delta] }),
        ],
        docs: [],
      });
      const collisions = [...graph.edgesById.values()].filter(
        (e) => e.kind === "concurrent_touch",
      );
      expect(collisions).toHaveLength(1);
      expect(collisions[0].reason).toBe(`параллельная правка: ${base}`);
    }
  });

  it("all five context layers partition covered and missing layers symmetrically", () => {
    const rng = createRng(556677);
    for (let trial = 0; trial < 30; trial += 1) {
      const covered = new Set<ContextLayer>();
      for (const layer of ALL_CONTEXT_LAYERS) {
        if (rng() > 0.5) covered.add(layer);
      }
      const missing = ALL_CONTEXT_LAYERS.filter((l) => !covered.has(l));
      expect(covered.size + missing.length).toBe(5);
      for (const layer of ALL_CONTEXT_LAYERS) {
        expect(covered.has(layer) !== missing.includes(layer)).toBe(true);
      }
    }
  });

  it("claim target always resolves to an existing node across random permutations of valid and missing ids", () => {
    const rng = createRng(441122);
    const c4Doc = makeDoc("c4", "c4", {
      c4Nodes: [makeComp("alpha"), makeComp("beta")],
    });
    for (let trial = 0; trial < 25; trial += 1) {
      const ids = shuffleWithRng(
        ["missing-1", "missing-2", "alpha", "beta", "missing-3"],
        rng,
      );
      const graph = buildRealityGraph({
        entities: [],
        docs: [c4Doc],
        claims: [makeClaim({ c4_components: ids })],
      });
      const node = graph.nodesById.get("claim:C");
      expect(node?.sheetTarget?.kind).toBe("c4");
      const resolved = node?.sheetTarget
        ? sheetToGraphNodeId({ ...node.sheetTarget, id: node.sheetId }, graph)
        : null;
      expect(resolved === "c4:alpha" || resolved === "c4:beta").toBe(true);
    }
  });

  it("indented root YAML frontmatter always yields the same ADR set as zero indentation", () => {
    const rng = createRng(881199);
    for (let trial = 0; trial < 25; trial += 1) {
      const indent = " ".repeat(Math.floor(rng() * 7));
      const codes = [
        `ADR-${String(1 + (trial % 90)).padStart(4, "0")}`,
        `ADR-${String(100 + (trial % 90)).padStart(4, "0")}`,
      ];
      const flow = `---\n${indent}task: VRN-${trial + 1}\n${indent}adrs: [${codes.join(", ")}]\n---\n`;
      const block = `---\n${indent}task: VRN-${trial + 1}\n${indent}adrs:\n${indent}  - ${codes[0]}\n${indent}  - ${codes[1]}\n---\n`;
      expect(extractProposalADRs(flow)).toEqual(codes);
      expect(extractProposalADRs(block)).toEqual(codes);
    }
  });

  it("diff subtitle pluralization obeys Russian declension rules and never fabricates main", () => {
    const rng = createRng(112233);
    for (let trial = 0; trial < 30; trial += 1) {
      const count = 1 + Math.floor(rng() * 125);
      const paths = Array.from({ length: count }, (_, i) => `src/file-${i}.ts`);
      const mod100 = count % 100;
      const mod10 = mod100 % 10;
      const word =
        mod100 >= 11 && mod100 <= 14
          ? "файлов"
          : mod10 === 1
            ? "файл"
            : mod10 >= 2 && mod10 <= 4
              ? "файла"
              : "файлов";
      const graph = buildRealityGraph({
        entities: [makeTask(1, { hasDiff: true, branch: "", paths })],
        docs: [],
      });
      expect(graph.nodesById.get("diff:VRN-1")?.subtitle).toBe(
        `${count} ${word}`,
      );
    }
  });
});
