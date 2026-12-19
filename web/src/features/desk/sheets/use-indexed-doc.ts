import * as React from "react";
import { QueryClient, QueryClientContext } from "@tanstack/react-query";
import { extractCleanMarkdownLead, formatKnowledgeUpdated } from "@/api/desk/knowledge";
import { useGetKnowledgeDoc } from "@/api/generated/desk";
import type { KnowledgeDocResponse } from "@/api/generated/model";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import {
  isIndexedKnowledgeDocPath,
  normalizeKnowledgeDocQuery,
} from "@/features/desk/sliding/desk-sheets";

function formatIndexedDocBody(path: string, body: string): { content: string; isMarkdown: boolean } {
  const lower = path.toLowerCase();
  if (lower.endsWith(".md") || lower.endsWith(".markdown")) {
    return { content: body, isMarkdown: true };
  }
  const lang = lower.endsWith(".yaml") || lower.endsWith(".yml") ? "yaml" : "";
  return { content: "```" + lang + "\n" + body.trimEnd() + "\n```", isMarkdown: false };
}

export function mapIndexedDocResponse(resp: KnowledgeDocResponse): KnowledgeDoc {
  const category: KnowledgeDoc["category"] =
    resp.category === "adr" ? "adr" : resp.category === "c4" ? "c4" : "spec";
  const { content, isMarkdown } = formatIndexedDocBody(resp.path, resp.body);
  return {
    id: `indexed-doc-${resp.path}`,
    category,
    code: resp.path,
    title: resp.title || resp.path,
    status: resp.branch ? `Live · ${resp.branch}` : "Live",
    updated: formatKnowledgeUpdated(resp, resp.sha ?? ""),
    summary: isMarkdown ? extractCleanMarkdownLead(resp.body) : "",
    filePath: resp.path,
    sections: [{ heading: resp.title || resp.path, body: content }],
  };
}

function extractDocErrorMessage(err: unknown): string | null {
  if (!err) return null;
  if (typeof err === "object" && err !== null) {
    const rec = err as Record<string, unknown>;
    if (typeof rec.detail === "string" && rec.detail.trim()) return rec.detail.trim();
    if (typeof rec.message === "string" && rec.message.trim()) return rec.message.trim();
  }
  if (err instanceof Error && err.message.trim()) return err.message.trim();
  return null;
}

export function useIndexedDoc({
  doc,
  query,
  isLive,
}: {
  doc: KnowledgeDoc | undefined;
  query?: string;
  isLive?: boolean;
}) {
  const contextClient = React.useContext(QueryClientContext);
  const fallbackClientRef = React.useRef<QueryClient | null>(null);
  if (!contextClient && !fallbackClientRef.current) {
    fallbackClientRef.current = new QueryClient();
  }
  const activeClient = contextClient ?? fallbackClientRef.current!;

  const normalizedQuery = normalizeKnowledgeDocQuery(query ?? "");
  const displayQuery = normalizedQuery || (query ?? "").trim();
  const canFetch = Boolean(
    contextClient && !doc && isLive && normalizedQuery && isIndexedKnowledgeDocPath(normalizedQuery),
  );

  const remote = useGetKnowledgeDoc(
    canFetch ? { path: normalizedQuery } : undefined,
    {
      query: {
        enabled: canFetch,
        retry: false,
        staleTime: 30_000,
      },
    },
    activeClient,
  );

  const fetchedDoc = React.useMemo(
    () => (remote.data ? mapIndexedDocResponse(remote.data) : undefined),
    [remote.data],
  );

  return {
    resolvedDoc: doc ?? fetchedDoc,
    isIndexedFallback: !doc && Boolean(fetchedDoc),
    displayQuery,
    isLoading: canFetch && remote.isPending,
    errorMessage: canFetch && remote.isError ? extractDocErrorMessage(remote.error) : null,
  };
}
