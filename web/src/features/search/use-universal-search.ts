import * as React from "react";
import { postSearchUniversal } from "@/api/generated/desk";
import type {
  UniversalSearchHit,
  UniversalSearchResponse,
} from "@/api/generated/model";
import type { CodeSearch, SearchFilter, UniversalSearchBridge } from "./types";

const DEFAULT_DEBOUNCE_MS = 160;
const DEFAULT_LIMIT = 24;

export interface UseUniversalSearchOptions {
  cleanQuery: string;
  filter: SearchFilter;
  isLive: boolean;
  workspace?: string;
  code?: CodeSearch;
  debounceMs?: number;
  fetchUniversal?: UniversalSearchBridge["fetchUniversal"];
}

export interface UseUniversalSearchResult {
  serverHits: UniversalSearchHit[];
  isLoading: boolean;
  resolvedQuery: string;
  failed: boolean;
}

const NO_HITS: UniversalSearchHit[] = [];

export function projectSearch(
  filter: SearchFilter,
  query: string,
  fetchUniversal?: UniversalSearchBridge["fetchUniversal"],
  limit = DEFAULT_LIMIT,
  paths?: string[],
): SearchRequest | null {
  if (filter === "commands" || (filter !== "code" && query.length < 2)) return null;
  const scope = filter === "code" ? "code" : undefined;
  // A single character narrows the suggestions without a repository-wide grep.
  const cleanQuery = query.length < 2 ? "" : query;
  const run = (text: string, signal?: AbortSignal): Promise<UniversalSearchResponse> =>
    fetchUniversal
      ? fetchUniversal(text, signal, scope)
      : postSearchUniversal({
          query: text, limit, scope,
          preferred_paths: scope && !text && paths?.length ? paths : undefined,
        }, { signal });
  return { cleanQuery, run };
}

interface SearchRequest {
  cleanQuery: string;
  run: NonNullable<UseUniversalSearchOptions["fetchUniversal"]>;
}

interface SearchResult {
  request: SearchRequest;
  hits: UniversalSearchHit[];
  failed: boolean;
}

export function currentSearchResult(request: SearchRequest | null, result?: SearchResult): UseUniversalSearchResult {
  const current = result?.request === request ? result : undefined;
  return {
    serverHits: current?.hits ?? NO_HITS,
    isLoading: Boolean(request && !current),
    resolvedQuery: current && !current.failed ? current.request.cleanQuery : "",
    failed: current?.failed ?? false,
  };
}

export function useUniversalSearch({
  cleanQuery,
  filter,
  isLive,
  workspace,
  code,
  debounceMs = DEFAULT_DEBOUNCE_MS,
  fetchUniversal,
}: UseUniversalSearchOptions): UseUniversalSearchResult {
  // SSE can rebuild the palette without changing any of the suggested paths.
  const paths = filter === "code" && cleanQuery.length < 2 && code
    ? JSON.stringify(code.suggestions.map(item => item.path)) : "";
  // Every transition has its own identity, even when going from A to B back to A.
  // Never expose the previous result while waiting for effect cleanup or debounce.
  const request = React.useMemo(
    () => isLive ? projectSearch(filter, cleanQuery, fetchUniversal, DEFAULT_LIMIT, paths ? JSON.parse(paths) : undefined) : null,
    [cleanQuery, filter, isLive, fetchUniversal, workspace, paths],
  );
  const [result, setResult] = React.useState<SearchResult>();

  React.useEffect(() => {
    if (!request) return;
    const controller = new AbortController();
    const { signal } = controller;
    const timer = globalThis.setTimeout(async () => {
      try {
        const response = await request.run(request.cleanQuery, signal);
        if (!signal.aborted) {
          setResult({ request, hits: Array.isArray(response.hits) ? response.hits : NO_HITS, failed: false });
        }
      } catch {
        if (!signal.aborted) setResult({ request, hits: NO_HITS, failed: true });
      }
    }, request.cleanQuery ? debounceMs : 0);
    return () => {
      globalThis.clearTimeout(timer);
      controller.abort();
    };
  }, [request, debounceMs]);

  return currentSearchResult(request, result);
}
