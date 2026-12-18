import * as React from "react";
import { QueryClient, QueryClientContext } from "@tanstack/react-query";
import { useGetKnowledgeDoc } from "@/api/generated/desk";
import type { KnowledgeDocResponse } from "@/api/generated/model";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import {
  isIndexedKnowledgeDocPath,
  normalizeKnowledgeDocQuery,
} from "@/features/desk/sliding/desk-sheets";

function extractIndexedDocLead(body: string, isMarkdown: boolean, maxLen = 220): string {
  if (!isMarkdown) return "";
  const withoutFrontmatter = body.replace(/^---\r?\n[\s\S]*?\r?\n---\r?\n*/, "");
  const lines = withoutFrontmatter
    .split("\n")
    .map((l) => l.trim())
    .filter((l) => l && !l.startsWith("#") && !l.startsWith("---") && !l.startsWith("<!--"));
  const joined = lines
    .slice(0, 3)
    .join(" ")
    .replace(/\[([^\]]+)\]\([^)]+\)/g, "$1")
    .replace(/[`*_~]/g, "")
    .replace(/\s+/g, " ")
    .trim();
  if (joined.length <= maxLen) return joined;
  return joined.slice(0, maxLen).replace(/\s+\S*$/, "") + "…";
}

function formatIndexedDocUpdated(resp: KnowledgeDocResponse): string {
  const rawAt = typeof resp.updated_at === "string" ? resp.updated_at.trim() : "";
  const rawSha = typeof resp.updated_sha === "string" ? resp.updated_sha.trim() : "";
  const formattedAt =
    rawAt && /^\d{4}-\d{2}-\d{2}T/.test(rawAt) ? rawAt.slice(0, 10) : rawAt;
  const shortSha = rawSha ? rawSha.slice(0, 7) : "";
  if (formattedAt && shortSha) return `${formattedAt} · ${shortSha}`;
  if (formattedAt) return formattedAt;
  if (shortSha) return shortSha;
  return resp.sha ? resp.sha.slice(0, 7) : "";
}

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
    updated: formatIndexedDocUpdated(resp),
    summary: extractIndexedDocLead(resp.body, isMarkdown),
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
