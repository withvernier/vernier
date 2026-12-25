import type { Locale } from "@/lib/i18n";
import { isGeneratedDiffPath } from "@/lib/vernier-insights/paths";
import {
  DIFF_FLOW_LABELS,
  type DiffFlowLabels,
  getDiffFlowLabels as readDiffFlowLabels,
} from "./diff-flow-labels";

export type DiffLayer = "contracts" | "domain" | "adapters" | "tests" | "other";
export type DiffOrderMode = "flow" | "alpha";
export type DiffFileLike = { filePath: string } | { path: string };

export interface OrderedDiffFile<T extends DiffFileLike = DiffFileLike> {
  file: T;
  path: string;
  layer: DiffLayer;
  group: string;
  isGenerated: boolean;
}

export interface DiffLayerSection<T extends DiffFileLike = DiffFileLike> {
  layer: DiffLayer;
  groups: { group: string; items: OrderedDiffFile<T>[] }[];
  totalFiles: number;
}

export interface IntentDriftReport {
  hasPlan: boolean;
  inPlan: string[];
  outOfPlan: string[];
  missingFromDiff: string[];
  highRiskOutOfPlan: string[];
  generatedNoiseCount: number;
}

export const DIFF_LAYER_ORDER: readonly DiffLayer[] = [
  "contracts",
  "domain",
  "adapters",
  "tests",
  "other",
] as const;

const LAYER_RANK: Record<DiffLayer, number> = {
  contracts: 0,
  domain: 1,
  adapters: 2,
  tests: 3,
  other: 4,
};

const TEST_FILE_RE =
  /(_test\.(go|py|rs)$|(^|\/)test_[^/]+\.py$|\.(test|spec)\.[^/]+$|(^|\/)(tests|__tests__|e2e|web\/test|src\/test)\/)/i;
const TEST_SUFFIX_CASE_RE = /(Tests?\.(java|kt)|Tests\.swift)$/;
const CONTRACT_FILE_RE =
  /((^|\/)openspec\/|(^|\/)docs\/adr\/|(^|\/)openapi\.(json|ya?ml)$|\.(sql|proto|graphql|gql|avsc)$|(^|\/)schema\.prisma$|(^|\/)(api\/generated\/model|api\/v\d[^/]*|schemas|contracts|types|dto|model)\/)/i;
const DOMAIN_FILE_RE =
  /((^|\/)internal\/desk\/(orchestration|transaction|runtime)\/|(^|\/)internal\/(eval|spec|arch|gitcheck)\/|(^|\/)(domain|core|services?|usecases?|pkg)\/|(^|\/)src\/lib\/)/gi;
const ADAPTER_FILE_RE =
  /((^|\/)(cmd|handlers?|controllers?|adapters?|repositor(?:y|ies)|infra|cli|routes|components|pages|views|ui|macos|skills)\/|(^|\/)internal\/agentcli\/|(^|\/)internal\/desk\/api([/_.-]|$)|(^|\/)web\/src\/(features|styles)\/)/gi;
const SUBSYSTEM_CONTAINER_ROOTS = new Set([
  "src", "packages", "services", "apps", "crates", "cmd", "pkg", "libs", "modules",
]);
const HIGH_RISK_PREFIX_RE =
  /(^|\/)(openspec|docs\/adr|sql|migrations|\.github\/workflows)(\/|$)/i;
const HIGH_RISK_SEGMENT_RE =
  /(security|testguard|test_guard|test-guard|transaction)/i;
const HIGH_RISK_WORD_RE = /(^|[/_.-])(auth|eval)([/_.-]|$)/i;

export function normalizeDiffPath(raw: string): string {
  return raw
    .replace(/^(\.\/)+/, "")
    .replace(/^\/+/, "");
}

export function getDiffFilePath(file: DiffFileLike): string {
  return "filePath" in file ? file.filePath : file.path;
}

export function isGeneratedNoise(filePath: string): boolean {
  return isGeneratedDiffPath(normalizeDiffPath(filePath));
}

export function isHighRiskPath(filePath: string): boolean {
  const normalized = normalizeDiffPath(filePath);
  return (
    HIGH_RISK_PREFIX_RE.test(normalized) ||
    HIGH_RISK_SEGMENT_RE.test(normalized) ||
    HIGH_RISK_WORD_RE.test(normalized)
  );
}

function lastMatchIndex(re: RegExp, value: string): number {
  let last = -1;
  for (const match of value.matchAll(re)) {
    if (match.index !== undefined) last = match.index;
  }
  return last;
}

export function classifyDiffLayer(filePath: string): DiffLayer {
  const path = normalizeDiffPath(filePath);
  if (TEST_FILE_RE.test(path) || TEST_SUFFIX_CASE_RE.test(path)) return "tests";
  if (CONTRACT_FILE_RE.test(path)) return "contracts";
  if (isGeneratedDiffPath(path)) return "other";
  const domainIdx = lastMatchIndex(DOMAIN_FILE_RE, path);
  const adapterIdx = lastMatchIndex(ADAPTER_FILE_RE, path);
  if (domainIdx >= 0 || adapterIdx >= 0) {
    return adapterIdx > domainIdx ? "adapters" : "domain";
  }
  return "other";
}

function detectInternalGroup(parts: readonly string[]): string {
  const [, second, third] = parts;
  if (second === "desk") {
    if (third?.startsWith("api")) return "desk/api";
    return parts.length >= 4 && third ? `desk/${third}` : "desk";
  }
  return parts.length >= 3 && second ? second : "internal";
}

function detectWebGroup(parts: readonly string[]): string {
  const [, second, third, fourth] = parts;
  if (second === "src" && third === "features" && fourth) return `web/${fourth}`;
  if (second === "src" && third) return `web/${third}`;
  return second === "test" ? "web/test" : "web";
}

export function detectSubsystemGroup(filePath: string): string {
  const path = normalizeDiffPath(filePath);
  if (!path) return "root";
  const parts = path.split("/");
  if (parts.length === 1) return "root";

  const [first, second] = parts;
  if (first === "docs") return second === "adr" ? "docs/adr" : "docs";
  if (first === "internal") return detectInternalGroup(parts);
  if (first === "web") return detectWebGroup(parts);
  if (SUBSYSTEM_CONTAINER_ROOTS.has(first) && parts.length >= 3 && second) {
    return `${first}/${second}`;
  }
  return first;
}

function compareLex(a: string, b: string): number {
  if (a < b) return -1;
  if (a > b) return 1;
  return 0;
}

export function orderDiffFiles<T extends DiffFileLike>(
  files: readonly T[],
  mode: DiffOrderMode = "flow",
): OrderedDiffFile<T>[] {
  const mapped: OrderedDiffFile<T>[] = files.map((file) => {
    const path = normalizeDiffPath(getDiffFilePath(file));
    return {
      file,
      path,
      layer: classifyDiffLayer(path),
      group: detectSubsystemGroup(path),
      isGenerated: isGeneratedNoise(path),
    };
  });

  if (mode === "alpha") {
    return mapped.sort((a, b) => compareLex(a.path, b.path));
  }

  return mapped.sort((a, b) => {
    const layerDiff = LAYER_RANK[a.layer] - LAYER_RANK[b.layer];
    if (layerDiff !== 0) return layerDiff;
    const groupDiff = compareLex(a.group, b.group);
    if (groupDiff !== 0) return groupDiff;
    return compareLex(a.path, b.path);
  });
}

export function groupOrderedDiffFiles<T extends DiffFileLike>(
  items: readonly OrderedDiffFile<T>[],
): DiffLayerSection<T>[] {
  const byLayer = new Map<DiffLayer, Map<string, OrderedDiffFile<T>[]>>();

  for (const item of items) {
    let groups = byLayer.get(item.layer);
    if (!groups) {
      groups = new Map();
      byLayer.set(item.layer, groups);
    }
    let list = groups.get(item.group);
    if (!list) {
      list = [];
      groups.set(item.group, list);
    }
    list.push(item);
  }

  const sections: DiffLayerSection<T>[] = [];
  for (const layer of DIFF_LAYER_ORDER) {
    const groups = byLayer.get(layer);
    if (!groups || groups.size === 0) continue;
    const groupList = [...groups.entries()].map(([group, groupItems]) => ({
      group,
      items: groupItems,
    }));
    const totalFiles = groupList.reduce((sum, g) => sum + g.items.length, 0);
    sections.push({ layer, groups: groupList, totalFiles });
  }
  return sections;
}

function globToRegExp(pattern: string): RegExp {
  let regex = "";
  for (let i = 0; i < pattern.length; i++) {
    const ch = pattern[i];
    if (ch === "*") {
      if (pattern[i + 1] === "*") {
        if (pattern[i + 2] === "/") {
          regex += "(?:.*/)?";
          i += 2;
        } else {
          regex += ".*";
          i += 1;
        }
      } else {
        regex += "[^/]*";
      }
    } else if (ch === "?") {
      regex += "[^/]";
    } else {
      regex += ch.replace(/[.+^${}()|[\]\\]/g, "\\$&");
    }
  }
  return new RegExp(`^${regex}$`);
}

function isGitSegment(segment: string): boolean {
  return segment.replace(/[ .]+$/, "").toLowerCase() === ".git";
}

function hasControlChars(value: string): boolean {
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i);
    if (code <= 0x1f || code === 0x7f) return true;
  }
  return false;
}

function isValidPlannedRule(pattern: string): boolean {
  if (!pattern || pattern === "." || hasControlChars(pattern)) return false;
  const trimmed = pattern.endsWith("/") ? pattern.slice(0, -1) : pattern;
  if (!trimmed) return false;
  const segments = trimmed.split("/");
  return segments.every(
    (seg) => seg.trim() !== "" && seg !== "." && seg !== ".." && !isGitSegment(seg),
  );
}

export function matchesPlannedPath(filePath: string, rule: string): boolean {
  const fp = normalizeDiffPath(filePath);
  const pattern = normalizeDiffPath(rule);
  if (!fp || !pattern || !isValidPlannedRule(pattern)) return false;
  if (hasControlChars(fp) || fp.split("/").some((seg) => seg === "..")) return false;
  if (pattern.includes("*") || pattern.includes("?")) return globToRegExp(pattern).test(fp);
  if (pattern.endsWith("/")) return fp.startsWith(pattern);
  return fp === pattern;
}

function dedupeNormalized(paths: readonly string[]): string[] {
  const seen = new Set<string>();
  const result: string[] = [];
  for (const raw of paths) {
    const clean = normalizeDiffPath(raw);
    if (!clean || seen.has(clean)) continue;
    seen.add(clean);
    result.push(clean);
  }
  return result;
}

export function analyzeIntentDrift(
  diffPaths: readonly string[],
  plannedPaths: readonly string[],
  serverOutside?: readonly string[],
): IntentDriftReport {
  const normalizedDiff = dedupeNormalized(diffPaths);
  const normalizedPlan = dedupeNormalized(plannedPaths);
  const generatedNoiseCount = normalizedDiff.filter(isGeneratedNoise).length;

  if (serverOutside !== undefined) {
    const outOfPlan = dedupeNormalized(serverOutside);
    const outOfPlanSet = new Set(outOfPlan);
    const inPlan = normalizedDiff.filter((fp) => !outOfPlanSet.has(fp));
    const missingFromDiff = normalizedPlan.filter(
      (pattern) => !normalizedDiff.some((fp) => matchesPlannedPath(fp, pattern)),
    );
    const highRiskOutOfPlan = outOfPlan.filter(isHighRiskPath);
    return {
      hasPlan: true,
      inPlan,
      outOfPlan,
      missingFromDiff,
      highRiskOutOfPlan,
      generatedNoiseCount,
    };
  }

  if (normalizedPlan.length === 0) {
    return {
      hasPlan: false,
      inPlan: [],
      outOfPlan: [],
      missingFromDiff: [],
      highRiskOutOfPlan: [],
      generatedNoiseCount,
    };
  }

  const inPlan: string[] = [];
  const outOfPlan: string[] = [];
  for (const fp of normalizedDiff) {
    if (normalizedPlan.some((pattern) => matchesPlannedPath(fp, pattern))) {
      inPlan.push(fp);
    } else {
      outOfPlan.push(fp);
    }
  }

  const missingFromDiff = normalizedPlan.filter(
    (pattern) => !normalizedDiff.some((fp) => matchesPlannedPath(fp, pattern)),
  );
  const highRiskOutOfPlan = outOfPlan.filter(isHighRiskPath);

  return {
    hasPlan: true,
    inPlan,
    outOfPlan,
    missingFromDiff,
    highRiskOutOfPlan,
    generatedNoiseCount,
  };
}

export { DIFF_FLOW_LABELS, type DiffFlowLabels };

export function getDiffFlowLabels(locale: Locale): DiffFlowLabels {
  return readDiffFlowLabels(locale);
}
