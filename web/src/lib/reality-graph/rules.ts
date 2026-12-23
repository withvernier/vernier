import type { C4Node } from "@/data/mock-desk-types";
import { normalizeSpecSlug } from "@/lib/nav-graph";
import { type StreamEntity } from "@/lib/stream-items";
import {
  type ContextLayer,
  type EpistemicTier,
  type ExtendedReflexionEdge,
  type GraphEdge,
  type GraphLens,
  type GraphNode,
  type NodeKind,
  type RealityGraph,
} from "./types";

export const TIER_RANK: Record<EpistemicTier, number> = {
  inferred: 0,
  declared: 1,
  verified: 2,
  conflict: 3,
};

export const TIER_WEIGHT: Record<EpistemicTier, number> = {
  conflict: 1.6,
  verified: 1.2,
  declared: 1.0,
  inferred: 0.42,
};

export function nodeLayerForKind(kind: NodeKind): ContextLayer {
  switch (kind) {
    case "c4_component":
      return "boundary";
    case "adr":
    case "openspec":
      return "intent";
    case "task":
    case "plan":
      return "work";
    case "diff":
      return "proof";
    case "signal":
    case "claim":
      return "signal";
  }
}

export function defaultLensForNode(node?: GraphNode | null): GraphLens {
  if (!node) return "work";
  if (
    node.kind === "c4_component" ||
    node.kind === "adr" ||
    node.kind === "openspec"
  ) {
    return "architecture";
  }
  return "work";
}

const RESOLVED_OOB_STATUSES = new Set([
  "acknowledged",
  "dismissed",
  "resolved",
]);

export function isOobSignalResolved(e: StreamEntity): boolean {
  if (!e.oobCommit) return false;
  const oobStatus = (e.oobCommit.status ?? "").trim().toLowerCase();
  if (RESOLVED_OOB_STATUSES.has(oobStatus)) return true;
  if (!e.taskItem && !e.isPending) {
    const entityState = (e.state ?? "").trim().toLowerCase();
    if (RESOLVED_OOB_STATUSES.has(entityState)) return true;
  }
  return false;
}

export function isEntityArchived(e: StreamEntity): boolean {
  if (e.closedStatus) return true;
  if (!e.taskItem && isOobSignalResolved(e)) return true;
  if (e.isPending) return false;
  const state = (e.state ?? "").trim().toLowerCase();
  return (
    state === "evidence_complete" ||
    state === "done" ||
    state === "completed" ||
    state === "closed" ||
    state === "cancelled" ||
    state === "canceled" ||
    state === "superseded" ||
    state === "merged" ||
    state === "dismissed"
  );
}

export const GENERIC_ROOT_DIRS = new Set([
  ".",
  "..",
  "src",
  "web",
  "web/src",
  "internal",
  "cmd",
  "pkg",
  "docs",
  "openspec",
  "test",
  "tests",
  "scripts",
  "config",
]);

export const KNOWN_EXTENSIONLESS_FILES = new Set([
  "makefile",
  "dockerfile",
  "justfile",
  "procfile",
  "gemfile",
  "rakefile",
  "vagrantfile",
  "brewfile",
]);

export const KNOWN_DOTFILES = new Set([
  ".gitignore",
  ".gitattributes",
  ".gitmodules",
  ".editorconfig",
  ".env",
  ".dockerignore",
  ".npmrc",
  ".nvmrc",
  ".yarnrc",
  ".pnpmrc",
  ".node-version",
  ".python-version",
  ".tool-versions",
  ".eslintrc",
  ".eslintignore",
  ".prettierrc",
  ".prettierignore",
  ".babelrc",
  ".browserslistrc",
  ".stylelintrc",
  ".commitlintrc",
  ".lintstagedrc",
  ".swcrc",
  ".mailmap",
  ".htaccess",
  ".clang-format",
  ".clang-tidy",
  ".flake8",
  ".coveragerc",
]);

export function normalizeCollisionPath(rawPath: string): string | null {
  const trimmed = rawPath.trim();
  if (!trimmed) return null;
  if (trimmed.endsWith("/") || trimmed.includes("*") || trimmed.includes("?")) {
    return null;
  }
  const norm = trimmed.replace(/^\.?\//, "").replace(/\/+/g, "/");
  if (!norm || GENERIC_ROOT_DIRS.has(norm.toLowerCase())) {
    return null;
  }
  const deltaSpecMatch = norm.match(
    /^openspec\/changes\/[^/]+\/specs\/([a-z0-9-]+)\/spec\.md$/i,
  );
  if (deltaSpecMatch) {
    return `openspec/specs/${deltaSpecMatch[1].toLowerCase()}/spec.md`;
  }
  const base = norm.slice(norm.lastIndexOf("/") + 1);
  if (!base || base === "." || base === "..") return null;
  const hasFileExt = /^[^/]+\.[a-z0-9]{1,12}$/i.test(base);
  const lowerBase = base.toLowerCase();
  if (
    !hasFileExt &&
    !KNOWN_EXTENSIONLESS_FILES.has(lowerBase) &&
    !KNOWN_DOTFILES.has(lowerBase)
  ) {
    return null;
  }
  return norm;
}

export function normalizeReportedOverlapPath(rawPath: string): string | null {
  const normalized = normalizeCollisionPath(rawPath);
  if (normalized) return normalized;
  const trimmed = rawPath
    .trim()
    .replace(/^\.?\//, "")
    .replace(/\/+/g, "/");
  return trimmed || null;
}

export function isStaleClaimState(status?: string): boolean {
  return (
    status === "stale_input" ||
    status === "stale_conflict" ||
    status === "resolved_by_change"
  );
}

export function isStaleConflict(node: GraphNode, edge?: GraphEdge): boolean {
  if (isStaleClaimState(node.status)) return true;
  return Boolean(edge?.provenance?.stale);
}

/**
 * ADR-0016 Stage 1 conflict heat ranking:
 * 2 = live active conflict (contradicted / c4_divergence / concurrent_touch / active test failure)
 * 1 = cooled/stale conflict edge (provenance.stale === true)
 * 0 = non-conflict or cooled stale_input / resolved_by_change claim
 */
export function conflictHeatRank(node: GraphNode, edge?: GraphEdge): number {
  if (isStaleClaimState(node.status)) return 0;
  if (edge?.tier === "conflict") {
    return edge.provenance.stale ? 1 : 2;
  }
  if (node.kind === "claim" && node.status === "contradicted") {
    return 2;
  }
  return 0;
}

export function isBetterGraphEdge(
  candidate: Omit<GraphEdge, "id">,
  current: GraphEdge,
): boolean {
  if (TIER_RANK[candidate.tier] !== TIER_RANK[current.tier]) {
    return TIER_RANK[candidate.tier] > TIER_RANK[current.tier];
  }
  const candStale = Boolean(candidate.provenance.stale);
  const curStale = Boolean(current.provenance.stale);
  if (candStale !== curStale) {
    return !candStale;
  }
  return candidate.weight > current.weight;
}

export function recencyDecay(
  isoDate?: string,
  halfLifeDays = 14,
  nowMs = Date.now(),
): number {
  if (!isoDate) return 0.35;
  const ts = Date.parse(isoDate);
  if (!Number.isFinite(ts)) return 0.35;
  const ageDays = Math.max(0, (nowMs - ts) / 86_400_000);
  return 0.2 + 0.8 * Math.exp(-ageDays / halfLifeDays);
}

export function isRecentArchive(
  isoDate?: string,
  windowDays = 14,
  nowMs = Date.now(),
): boolean {
  if (!isoDate) return false;
  const ts = Date.parse(isoDate);
  if (!Number.isFinite(ts)) return false;
  return (nowMs - ts) / 86_400_000 <= windowDays;
}

export function matchPathToC4Component(
  filePath: string,
  c4Nodes: C4Node[],
): C4Node | null {
  const norm = filePath.replace(/^\.?\//, "");
  let best: C4Node | null = null;
  let bestLen = 0;
  for (const node of c4Nodes) {
    for (const prefix of node.codePaths ?? []) {
      const p = prefix.replace(/^\.?\//, "").replace(/\/$/, "");
      if (!p) continue;
      if (norm === p || norm.startsWith(`${p}/`)) {
        if (p.length > bestLen) {
          bestLen = p.length;
          best = node;
        }
      }
    }
  }
  return best;
}

function normalizeAdrToken(raw: string): string | null {
  const token = raw
    .replace(/#.*$/, "")
    .trim()
    .replace(/^["']|["']$/g, "")
    .trim()
    .toUpperCase();
  return /^ADR-\d{3,4}$/.test(token) ? token : null;
}

export function extractProposalADRs(body: string | null | undefined): string[] {
  if (typeof body !== "string" || body.length === 0) return [];
  const fm = body.match(/^---\r?\n([\s\S]*?)\r?\n---/);
  if (!fm) return [];
  const lines = fm[1].split(/\r?\n/);
  const found = new Set<string>();
  const addToken = (raw: string) => {
    const code = normalizeAdrToken(raw);
    if (code) found.add(code);
  };

  let rootIndent = Number.POSITIVE_INFINITY;
  for (const line of lines) {
    if (/^\s*(?:#.*)?$/.test(line)) continue;
    const indent = line.match(/^[ \t]*/)?.[0].length ?? 0;
    if (indent < rootIndent) rootIndent = indent;
  }
  if (!Number.isFinite(rootIndent)) return [];

  for (let i = 0; i < lines.length; i += 1) {
    const header = lines[i].match(
      /^([ \t]*)(?:adrs|"adrs"|'adrs')[ \t]*:(.*)$/,
    );
    if (!header || header[1].length !== rootIndent) continue;
    const baseIndent = header[1].length;
    const rest = header[2].replace(/#.*$/, "").trim();

    if (rest.startsWith("[")) {
      let flow = rest;
      while (!flow.includes("]") && i + 1 < lines.length) {
        i += 1;
        flow += `,${lines[i].replace(/#.*$/, "")}`;
      }
      const closeIdx = flow.indexOf("]");
      const inner = closeIdx >= 0 ? flow.slice(1, closeIdx) : flow.slice(1);
      for (const part of inner.split(",")) addToken(part);
      break;
    }

    if (rest.length > 0) {
      addToken(rest);
      break;
    }

    for (let j = i + 1; j < lines.length; j += 1) {
      const line = lines[j];
      if (/^\s*(?:#.*)?$/.test(line)) continue;
      const item = line.match(/^([ \t]*)-\s+(.*)$/);
      if (item && item[1].length >= baseIndent) {
        addToken(item[2]);
        continue;
      }
      break;
    }
    break;
  }

  return Array.from(found);
}

export function extractReflexionSignals(
  edge?: ExtendedReflexionEdge | null,
): string[] | undefined {
  if (!edge) return undefined;
  const out: string[] = [];
  if (Array.isArray(edge.signals)) {
    for (const s of edge.signals) {
      if (typeof s === "string" && s.trim() && !out.includes(s.trim())) {
        out.push(s.trim());
      }
    }
  }
  if (
    typeof edge.via === "string" &&
    edge.via.trim() &&
    !out.includes(edge.via.trim())
  ) {
    out.push(edge.via.trim());
  }
  return out.length > 0 ? out : undefined;
}

export function isStorageOrSqlC4(
  node: C4Node | undefined,
  label: string | undefined,
): boolean {
  if (node?.layer === "storage") return true;
  const container = (node?.container ?? "").toLowerCase();
  if (
    container.includes("postgres") ||
    container.includes("storage") ||
    container === "db" ||
    container.endsWith("-db")
  ) {
    return true;
  }
  const paths = node?.codePaths ?? [];
  if (paths.length > 0 && paths.every((p) => /\.sql$/i.test(p.trim()))) {
    return true;
  }
  if (
    paths.some((p) =>
      /(?:^|\/)(?:tables|schema|extensions)\.sql$/i.test(p.trim()),
    )
  ) {
    return true;
  }
  if (
    label &&
    /(?<![\p{L}\p{N}_])(?:sql|postgres|postgresql|unix-сокет)(?![\p{L}\p{N}_])/iu.test(
      label,
    )
  ) {
    return true;
  }
  return false;
}

export function detectC4RuntimeLanguage(
  node: C4Node | undefined,
): "ts" | "go" | "other" {
  if (!node) return "other";
  const paths = (node.codePaths ?? []).map((p) => p.trim().toLowerCase());
  const tech = (node.tech ?? "").toLowerCase();
  const explicitTs =
    paths.some((p) => /\.(?:[cm]?[tj]sx?)$/.test(p)) ||
    /\b(react|typescript|browser|vite|orval)\b/.test(tech);
  const explicitGo = paths.some((p) => /\.go$/.test(p)) || /\bgo\b/.test(tech);
  if (explicitTs && !explicitGo) return "ts";
  if (explicitGo && !explicitTs) return "go";
  if (explicitTs && explicitGo) return "other";

  const corpus = [...paths, tech].join(" ");
  const hasTs =
    paths.some((p) => p.startsWith("web/")) ||
    /\bweb\//.test(corpus) ||
    (node.container ?? "").toLowerCase() === "mailbox";
  const hasGo = paths.some(
    (p) =>
      (p.startsWith("internal/") ||
        p.startsWith("cmd/") ||
        p.startsWith("pkg/")) &&
      !/\.sql$/.test(p),
  );
  if (hasTs && !hasGo) return "ts";
  if (hasGo && !hasTs) return "go";
  return "other";
}

export function classifyUnobservedC4Relation(
  from: C4Node | undefined,
  to: C4Node | undefined,
  label: string | undefined,
  containerRelPairs: Set<string>,
): "runtime" | "missing" {
  // 1. Explicit cross-container relation declared in architecture.yaml (e.g. mailbox->server, cli->server, server->postgres)
  if (
    from?.container &&
    to?.container &&
    from.container !== to.container &&
    containerRelPairs.has(`${from.container}->${to.container}`)
  ) {
    return "runtime";
  }

  // 2. Storage / SQL boundary (e.g. desk -> model / postgres)
  if (isStorageOrSqlC4(from, label) || isStorageOrSqlC4(to, label)) {
    return "runtime";
  }

  // 3. Cross-language TS/Web <-> Go boundary (e.g. ui-desk -> desk)
  const fromLang = detectC4RuntimeLanguage(from);
  const toLang = detectC4RuntimeLanguage(to);
  if (
    (fromLang === "ts" && toLang === "go") ||
    (fromLang === "go" && toLang === "ts")
  ) {
    return "runtime";
  }

  // 4. Same-runtime missing static import
  return "missing";
}

export function findBestEdgeBetween(
  graph: RealityGraph,
  a: string,
  b: string,
): GraphEdge | undefined {
  let best: GraphEdge | undefined;
  for (const e of graph.adjByNodeId.get(a) ?? []) {
    if (!((e.from === a && e.to === b) || (e.from === b && e.to === a)))
      continue;
    if (!best || isBetterGraphEdge(e, best)) {
      best = e;
    }
  }
  return best;
}

export function sheetToGraphNodeId(
  sheet:
    | { id: string; kind: "stream" | "file" }
    | { id: string; kind: "entity"; code: string }
    | { id: string; kind: "diff"; code: string }
    | { id: string; kind: "spec"; code: string }
    | { id: string; kind: "doc"; docQuery: string }
    | { id: string; kind: "c4"; nodeId: string }
    | { id: string; kind: "knowledge"; mode?: string }
    | undefined,
  graph: RealityGraph,
): string | null {
  if (!sheet) return null;
  if (sheet.kind === "c4") {
    const id = `c4:${sheet.nodeId}`;
    return graph.nodesById.has(id) ? id : null;
  }
  if (sheet.kind === "entity") {
    const id = `task:${sheet.code.toUpperCase()}`;
    return graph.nodesById.has(id) ? id : null;
  }
  if (sheet.kind === "diff") {
    const id = `diff:${sheet.code.toUpperCase()}`;
    if (graph.nodesById.has(id)) return id;
    const taskId = `task:${sheet.code.toUpperCase()}`;
    return graph.nodesById.has(taskId) ? taskId : null;
  }
  if (sheet.kind === "spec") {
    const id = `plan:${sheet.code.toUpperCase()}`;
    if (graph.nodesById.has(id)) return id;
    const taskId = `task:${sheet.code.toUpperCase()}`;
    return graph.nodesById.has(taskId) ? taskId : null;
  }
  if (sheet.kind === "doc") {
    const q = sheet.docQuery.trim();
    if (!q) return null;
    const lower = q.toLowerCase();
    // Do NOT arbitrarily anchor the full C4 Architecture Map doc onto a single C4 component
    if (
      lower === "c4" ||
      lower === "architecture" ||
      lower === "live-c4" ||
      lower.startsWith("c4 ") ||
      lower.startsWith("c4 ·")
    ) {
      return null;
    }
    const upper = q.toUpperCase();
    if (/^ADR-\d{3,4}$/.test(upper)) {
      const id = `adr:${upper}`;
      if (graph.nodesById.has(id)) return id;
    }
    const slug = normalizeSpecSlug(q);
    if (graph.nodesById.has(`spec:${slug}`)) {
      return `spec:${slug}`;
    }
    let exactIdMatch: string | null = null;
    let substringMatch: string | null = null;
    for (const node of graph.nodesById.values()) {
      if (node.kind !== "adr" && node.kind !== "openspec") continue;
      const doc = node.meta?.doc;
      if (!doc) continue;
      const docCode = doc.code.toLowerCase();
      if (docCode === lower) return node.id;
      if (!exactIdMatch && doc.id.toLowerCase() === lower) {
        exactIdMatch = node.id;
      } else if (!substringMatch && docCode.includes(lower)) {
        substringMatch = node.id;
      }
    }
    return exactIdMatch ?? substringMatch;
  }
  return null;
}
