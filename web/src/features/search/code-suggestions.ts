import { useMemo } from "react";
import { skipToken, useQuery, type QueryClient } from "@tanstack/react-query";
import { useGetState } from "@/api/generated/desk";
import type { StateSnapshot } from "@/api/generated/model";
import { parseRepositoryFileTarget } from "@/lib/nav-graph";
import type { StreamEntity } from "@/lib/stream-items";

export interface CodeSuggestion {
  path: string;
  group: "agent" | "opened";
  detail?: string;
}

const GROUP_LIMIT = 8;

// Match the code searcher's extensions and exclude directories, globs and generated output.
function exactCodePath(path: unknown): path is string {
  return typeof path === "string" && /\.(go|tsx?|jsx?|mjs|cjs|swift|py|java|kt|rs|sql|sh)$/i.test(path)
    && !/[\[\]*{}]/.test(path)
    && !/(^|\/)(node_modules|dist|build|\.worktrees|vendor)\/|^(web\/src\/api\/generated|internal\/desk\/dbgen)\/|\.min\.js$/i.test(path)
    && parseRepositoryFileTarget(path)?.path === path;
}

type HistoryScope = Pick<StateSnapshot, "project" | "projectId" | "repositoryId" | "active_branch" | "base_branch">;

export function codeHistoryKey(snapshot: HistoryScope): string {
  const id = snapshot.projectId || snapshot.project;
  if (!id) return "";
  const parts = [id, snapshot.repositoryId || snapshot.project, snapshot.active_branch || snapshot.base_branch];
  return "vrn:opened-code:" + JSON.stringify(parts);
}

export function useCodeHistoryKey(enabled: boolean): string {
  // Observe the existing snapshot only. Display names can coincide across local repositories.
  const { data } = useGetState(undefined, { query: { enabled: false, select: codeHistoryKey } });
  return enabled && data ? data : "";
}

function readHistory(key: string): string[] {
  if (!key) return [];
  try {
    const paths: unknown = JSON.parse(globalThis.localStorage.getItem(key) ?? "[]");
    return Array.isArray(paths) ? paths.filter(exactCodePath).slice(0, GROUP_LIMIT) : [];
  } catch {
    return [];
  }
}

export function recordOpenedCode(client: QueryClient, key: string, path: string) {
  if (!key || !exactCodePath(path)) return;
  const previous = client.getQueryData<string[]>([key]) ?? readHistory(key);
  if (previous[0] === path) return;
  const paths = [path, ...previous.filter(p => p !== path)].slice(0, GROUP_LIMIT);
  client.setQueryData([key], paths);
  try {
    globalThis.localStorage.setItem(key, JSON.stringify(paths));
  } catch {
    // The query cache still remembers recent files if persistent storage is disabled.
  }
}

type CodeTask = Pick<StreamEntity, "kind" | "code" | "closedStatus" | "state" | "runs" | "parts">;

export function collectCodeSuggestions(entities: readonly CodeTask[], opened: readonly string[]): CodeSuggestion[] {
  const suggestions = new Map<string, CodeSuggestion>();
  // The snapshot includes only unfinished runs. Entity.paths also includes inactive parts.
  agents: for (const entity of entities) {
    if (!entity.runs.length || entity.kind === "group" || entity.closedStatus || entity.state === "evidence_complete") continue;
    for (const run of entity.runs) {
      const part = entity.parts.find(p => p.key === run.part);
      for (const path of part?.paths ?? []) {
        if (!exactCodePath(path) || suggestions.has(path)) continue;
        suggestions.set(path, { path, group: "agent", detail: entity.code });
        if (suggestions.size === GROUP_LIMIT) break agents;
      }
    }
  }
  for (const path of opened.slice(0, GROUP_LIMIT)) {
    if (exactCodePath(path) && !suggestions.has(path)) suggestions.set(path, { path, group: "opened" });
  }
  return [...suggestions.values()];
}

export function useCodeSuggestions(live: boolean, entities: readonly StreamEntity[]) {
  const key = useCodeHistoryKey(live);
  const { data: opened } = useQuery({ queryKey: [key], queryFn: skipToken, initialData: () => readHistory(key) });
  const suggestions = useMemo(() => live ? collectCodeSuggestions(entities, opened ?? []) : [], [live, entities, opened]);
  return { key, suggestions };
}
