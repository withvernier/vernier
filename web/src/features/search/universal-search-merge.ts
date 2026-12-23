import type { UniversalSearchHit } from "@/api/generated/model";
import { t } from "@/lib/i18n";
import { parseRepositoryFileTarget } from "@/lib/nav-graph";
import type {
  CodeSearch,
  SearchFilter,
  SearchItemKind,
  UniversalSearchActionInput,
  UniversalSearchItem,
} from "./types";

const ADR_CODE_RE = /\b(ADR-\d{4})\b/i;
const SPEC_PATH_RE = /^openspec\/specs\/([a-z0-9-]+)\/spec\.md$/i;
const PREFIX_TO_FILTER: Record<string, Exclude<SearchFilter, "all">> = {
  "#": "tasks",
  "@": "docs",
  "/": "code",
  ">": "commands",
};

export interface ParsedSearchInput {
  raw: string;
  cleanQuery: string;
  prefixChar: string | null;
  prefixFilter: Exclude<SearchFilter, "all"> | null;
  effectiveFilter: SearchFilter;
}

export function parseSearchInput(
  raw: string,
  selectedFilter: SearchFilter,
): ParsedSearchInput {
  const trimmedStart = raw.trimStart();
  const first = trimmedStart.slice(0, 1);
  const mapped = PREFIX_TO_FILTER[first];
  if (mapped) {
    return {
      raw,
      cleanQuery: trimmedStart.slice(1).trim(),
      prefixChar: first,
      prefixFilter: mapped,
      effectiveFilter: mapped,
    };
  }
  return {
    raw,
    cleanQuery: raw.trim(),
    prefixChar: null,
    prefixFilter: null,
    effectiveFilter: selectedFilter,
  };
}

export function stripLeadingSearchPrefix(raw: string): string {
  const trimmedStart = raw.trimStart();
  if (trimmedStart.length > 0 && trimmedStart[0] in PREFIX_TO_FILTER) {
    return trimmedStart.slice(1).trimStart();
  }
  return raw;
}

function normalizeCodeCanonicalKey(rawPath: string): string {
  return `code:${rawPath.trim().replace(/^code:/i, "").replace(/^\/+/, "")}`;
}

function normalizeDocCanonicalKey(rawCodeOrPath: string, kind: SearchItemKind): string {
  const clean = rawCodeOrPath.trim();
  if (kind === "spec") {
    const specMatch = clean.match(SPEC_PATH_RE);
    const slug = specMatch
      ? specMatch[1]
      : clean.replace(/^spec:/i, "").replace(/^openspec\/specs\//i, "").replace(/\/spec\.md$/i, "");
    return `spec:${slug.toLowerCase()}`;
  }
  if (kind === "adr") {
    const adrMatch = clean.match(ADR_CODE_RE);
    return `adr:${(adrMatch ? adrMatch[1] : clean).toLowerCase()}`;
  }
  const specMatch = clean.match(SPEC_PATH_RE);
  if (specMatch) {
    return `spec:${specMatch[1].toLowerCase()}`;
  }
  if (/^adr-\d{4}$/i.test(clean)) {
    return `adr:${clean.toLowerCase()}`;
  }
  return `doc:${clean.replace(/^\/+/, "").toLowerCase()}`;
}

export function inferClientCategory(
  action: UniversalSearchActionInput,
): { category: Exclude<SearchFilter, "all">; kind: SearchItemKind } {
  if (action.category && action.kind) {
    return { category: action.category, kind: action.kind };
  }
  if (action.id.startsWith("ent-")) return { category: "tasks", kind: "task" };
  if (action.id.startsWith("c4-")) return { category: "docs", kind: "c4" };
  if (action.id.startsWith("doc-")) {
    const hintLower = (action.hint ?? "").toLowerCase();
    const labelLower = action.label.toLowerCase();
    if (
      SPEC_PATH_RE.test((action.path ?? "").trim()) ||
      hintLower.includes("openspec") ||
      labelLower.includes("openspec")
    ) {
      return { category: "docs", kind: "spec" };
    }
    if (ADR_CODE_RE.test(action.label) || ADR_CODE_RE.test(action.code ?? "")) {
      return { category: "docs", kind: "adr" };
    }
    if (hintLower === "c4") return { category: "docs", kind: "c4" };
    return { category: "docs", kind: "doc" };
  }
  return { category: action.category ?? "commands", kind: action.kind ?? "command" };
}

export function canonicalKeyForClientAction(
  action: UniversalSearchActionInput,
  kind: SearchItemKind,
): string {
  if (kind === "code") {
    const rel = action.path || action.canonicalKey || action.code || action.id;
    return normalizeCodeCanonicalKey(rel);
  }
  if (action.canonicalKey) return action.canonicalKey.toLowerCase();
  if (kind === "task") {
    const code = action.code || action.id.replace(/^ent-/, "");
    return `task:${code.trim().toLowerCase()}`;
  }
  if (kind === "c4") {
    const code = action.code || action.id.replace(/^c4-/, "");
    return `c4:${code.trim().toLowerCase()}`;
  }
  if (kind === "adr" || kind === "spec" || kind === "doc") {
    return normalizeDocCanonicalKey(action.path || action.code || action.label, kind);
  }
  return `cmd:${action.id.toLowerCase()}`;
}

export function normalizeClientAction(
  action: UniversalSearchActionInput,
): UniversalSearchItem {
  const { category, kind } = inferClientCategory(action);
  const canonicalKey = canonicalKeyForClientAction(action, kind);
  const title = action.title?.trim() || action.label;
  const searchText = [
    action.code,
    action.label,
    action.title,
    action.hint,
    action.path,
    action.snippet,
    action.group,
    action.searchText,
  ]
    .filter(Boolean)
    .join(" ")
    .toLowerCase();

  return {
    id: action.id,
    canonicalKey,
    category,
    kind,
    group: action.group,
    label: action.label,
    title,
    code: action.code,
    hint: action.hint,
    snippet: action.snippet,
    path: action.path,
    line: action.line,
    status: action.status,
    stale: action.stale,
    shortcut: action.shortcut,
    icon: action.icon,
    source: "client",
    score: 0,
    searchText,
    onSelect: action.onSelect,
  };
}

export function mapServerKind(rawKind: string, targetKind: string): {
  category: Exclude<SearchFilter, "all">;
  kind: SearchItemKind;
} {
  const k = (rawKind || "").toLowerCase();
  const tk = (targetKind || "").toLowerCase();
  if (k === "task" || tk === "task") return { category: "tasks", kind: "task" };
  if (k === "code" || tk === "code") return { category: "code", kind: "code" };
  if (k === "adr") return { category: "docs", kind: "adr" };
  if (k === "spec") return { category: "docs", kind: "spec" };
  if (k === "c4" || tk === "c4") return { category: "docs", kind: "c4" };
  if (k === "note" || tk === "zone") return { category: "docs", kind: "note" };
  return { category: "docs", kind: "doc" };
}

export function canonicalKeyForServerHit(
  hit: UniversalSearchHit,
  kind: SearchItemKind,
): string {
  if (kind === "task") {
    const code = hit.code || hit.target_id || hit.id.replace(/^task:/i, "");
    return `task:${code.trim().toLowerCase()}`;
  }
  if (kind === "c4") {
    const code = hit.target_id || hit.code || hit.id.replace(/^c4:/i, "");
    return `c4:${code.trim().toLowerCase()}`;
  }
  if (kind === "code") {
    const rel = hit.path || hit.target_id || hit.id.replace(/^code:/i, "");
    return normalizeCodeCanonicalKey(rel);
  }
  if (kind === "adr" || kind === "spec" || kind === "doc") {
    return normalizeDocCanonicalKey(hit.code || hit.path || hit.target_id || hit.id, kind);
  }
  return hit.id.trim().toLowerCase();
}

export function mapServerHitToItem(
  hit: UniversalSearchHit,
  onOpenHit: (hit: UniversalSearchHit) => void,
  groupLabel: string,
): UniversalSearchItem {
  const { category, kind } = mapServerKind(hit.kind, hit.target_kind);
  const canonicalKey = canonicalKeyForServerHit(hit, kind);
  const cleanTitle = (hit.title || hit.code || hit.path || hit.id).trim();
  const code = hit.code?.trim() || undefined;
  const label =
    code && code.toLowerCase() !== cleanTitle.toLowerCase() && kind !== "code"
      ? `${code} · ${cleanTitle}`
      : cleanTitle;
  const hint =
    kind === "code"
      ? hit.line && hit.line > 0
        ? `${hit.path ?? hit.target_id}:${hit.line}`
        : hit.path ?? hit.target_id
      : hit.path && hit.path !== cleanTitle
        ? hit.path
        : hit.status;

  return {
    id: `srv-${hit.id}`,
    canonicalKey,
    category,
    kind,
    group: groupLabel,
    label,
    title: cleanTitle,
    code,
    hint,
    snippet: hit.snippet?.trim() || undefined,
    path: hit.path?.trim() || undefined,
    line: hit.line && hit.line > 0 ? hit.line : undefined,
    status: hit.status?.trim() || undefined,
    stale: Boolean(hit.stale),
    isPrivate: Boolean(hit.private),
    source: "server",
    score: typeof hit.score === "number" ? hit.score : 10,
    searchText: [code, cleanTitle, hit.path, hit.snippet].filter(Boolean).join(" ").toLowerCase(),
    onSelect: () => onOpenHit(hit),
  };
}

export function scoreClientItem(
  item: UniversalSearchItem,
  query: string,
): number {
  const q = query.trim().toLowerCase();
  if (!q) return 1;
  const code = (item.code ?? "").toLowerCase();
  const title = item.title.toLowerCase();
  const label = item.label.toLowerCase();
  if (code && code === q) return 96;
  if (title === q || label === q) return 90;
  if ((code && code.startsWith(q)) || title.startsWith(q) || label.startsWith(q)) {
    return 68;
  }
  if (label.includes(q) || title.includes(q)) return 48;
  const tokens = q.split(/\s+/).filter(Boolean);
  if (tokens.length > 0 && tokens.every((tok) => item.searchText.includes(tok))) {
    const titleHits = tokens.filter((tok) => label.includes(tok) || code.includes(tok)).length;
    return 32 + Math.round((titleHits / tokens.length) * 16);
  }
  return 0;
}

const STARTER_LIMITS = { commands: 4, tasks: 4, docs: 3, code: 1 };

export function initialSearchOptions(actions: readonly UniversalSearchActionInput[]): UniversalSearchItem[] {
  const groups = new Map<string, UniversalSearchItem[]>();
  const seen = new Set<string>();
  for (const action of actions) {
    const { category } = inferClientCategory(action);
    const group = groups.get(category) ?? [];
    if (group.length >= STARTER_LIMITS[category] || !action.label.trim()) continue;
    const item = normalizeClientAction(action);
    if (seen.has(item.canonicalKey)) continue;
    seen.add(item.canonicalKey);
    group.push(item);
    groups.set(category, group);
  }
  return (["commands", "tasks", "docs", "code"] as const).flatMap(category => groups.get(category) ?? []);
}

function codeAction(code: CodeSearch, path?: string, line?: number) {
  const fileTarget = path && parseRepositoryFileTarget(path);
  if (!fileTarget || fileTarget.path !== path) return;
  if (line) fileTarget.line = line;
  return { fileTarget, onSelect: () => code.openFile(fileTarget) };
}

function localCodeItems(code: CodeSearch, query: string, verified?: readonly UniversalSearchHit[]) {
  const items = new Map<string, UniversalSearchItem>();
  for (const { path, group, detail } of code.suggestions) {
    if (verified && !verified.some(hit => hit.kind === "code" && !hit.private && hit.path === path)) continue;
    const key = normalizeCodeCanonicalKey(path);
    if (items.has(key) || !path.toLowerCase().includes(query.toLowerCase())) continue;
    const action = codeAction(code, path);
    if (!action) continue;
    const item = normalizeClientAction({
      id: key,
      canonicalKey: key,
      label: path.split("/").pop() || path,
      path,
      hint: detail ? path + " · " + detail : path,
      snippet: detail,
      group: t(group === "agent" ? "search.codeAgents" : "search.codeOpened"),
      kind: "code",
      category: "code",
      onSelect: action.onSelect,
    });
    items.set(key, { ...item, fileTarget: action.fileTarget });
  }
  return items;
}

function addClientSearchItems(
  merged: Map<string, UniversalSearchItem>,
  clientActions: readonly UniversalSearchActionInput[],
  cleanQuery: string,
  filter: SearchFilter,
): void {
  const hasQuery = cleanQuery.length > 0;
  for (const rawAction of clientActions) {
    const item = normalizeClientAction(rawAction);
    if (filter !== "all" && item.category !== filter) continue;
    const score = hasQuery ? scoreClientItem(item, cleanQuery) : 1;
    if (hasQuery && score <= 0) continue;
    if (!merged.has(item.canonicalKey)) {
      merged.set(item.canonicalKey, { ...item, score });
    }
  }
}

function resolveServerHitItem(
  hit: UniversalSearchHit,
  options: {
    cleanQuery: string;
    filter: SearchFilter;
    suggest: boolean;
    code?: CodeSearch;
    groupLabel: string;
    onOpenHit: (hit: UniversalSearchHit) => void;
  },
): UniversalSearchItem | null {
  const { cleanQuery, filter, suggest, code, groupLabel, onOpenHit } = options;
  const srv = mapServerHitToItem(hit, onOpenHit, groupLabel);
  if (filter !== "all" && srv.category !== filter) return null;
  if (suggest && !srv.path?.toLowerCase().includes(cleanQuery.toLowerCase())) return null;
  if (!code || srv.isPrivate) return srv;
  if (srv.status === "active") srv.status = undefined;
  const action = codeAction(code, srv.path, srv.line);
  if (!action) return null;
  return Object.assign(srv, action);
}

function mergeServerEntry(
  existing: UniversalSearchItem | undefined,
  srv: UniversalSearchItem,
): UniversalSearchItem {
  if (!existing) return srv;
  const useSrvLine = existing.line === undefined && srv.line !== undefined;
  return {
    ...existing,
    snippet: srv.snippet || existing.snippet,
    path: existing.path || srv.path,
    line: useSrvLine ? srv.line : existing.line,
    fileTarget: useSrvLine && srv.fileTarget ? srv.fileTarget : existing.fileTarget,
    onSelect: useSrvLine && srv.fileTarget ? srv.onSelect : existing.onSelect,
    status: srv.status || existing.status,
    stale: existing.stale || srv.stale,
    isPrivate: existing.isPrivate || srv.isPrivate,
    score: Math.max(existing.score, srv.score),
  };
}

function addServerSearchItems(
  merged: Map<string, UniversalSearchItem>,
  options: {
    serverHits: readonly UniversalSearchHit[];
    cleanQuery: string;
    filter: SearchFilter;
    suggest: boolean;
    code?: CodeSearch;
    serverGroupLabel: string;
    onOpenHit: (hit: UniversalSearchHit) => void;
  },
): void {
  const { serverHits, cleanQuery, filter, suggest, code, serverGroupLabel, onOpenHit } = options;
  const groupLabel = suggest ? t("search.codeChanged") : serverGroupLabel;
  for (const hit of serverHits) {
    const srv = resolveServerHitItem(hit, {
      cleanQuery,
      filter,
      suggest,
      code,
      groupLabel,
      onOpenHit,
    });
    if (!srv) continue;
    merged.set(srv.canonicalKey, mergeServerEntry(merged.get(srv.canonicalKey), srv));
  }
}

function compareSearchItems(a: UniversalSearchItem, b: UniversalSearchItem): number {
  if (Boolean(a.stale) !== Boolean(b.stale)) return a.stale ? 1 : -1;
  if (b.score !== a.score) return b.score - a.score;
  return a.label.localeCompare(b.label);
}

export function mergeUniversalResults(params: {
  code?: CodeSearch;
  verifiedOnly?: boolean;
  clientActions: readonly UniversalSearchActionInput[];
  serverHits: readonly UniversalSearchHit[];
  cleanQuery: string;
  filter: SearchFilter;
  onOpenHit: (hit: UniversalSearchHit) => void;
  serverGroupLabel: string;
}): UniversalSearchItem[] {
  const { clientActions, serverHits, cleanQuery, filter, onOpenHit, serverGroupLabel } = params;
  const hasQuery = cleanQuery.length > 0;
  const code = filter === "code" ? params.code : undefined;
  const suggest = filter === "code" && cleanQuery.length < 2;
  const merged = suggest && code
    ? localCodeItems(code, cleanQuery, params.verifiedOnly ? serverHits : undefined)
    : new Map<string, UniversalSearchItem>();

  addClientSearchItems(merged, clientActions, cleanQuery, filter);

  if ((hasQuery || suggest) && filter !== "commands") {
    addServerSearchItems(merged, {
      serverHits,
      cleanQuery,
      filter,
      suggest,
      code,
      serverGroupLabel,
      onOpenHit,
    });
  }

  const list = Array.from(merged.values());
  return !hasQuery || suggest ? list : list.sort(compareSearchItems);
}
