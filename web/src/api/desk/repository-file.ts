import { deskFetch } from "@/api/mutator";

import type { RepositoryFileTarget } from "@/lib/nav-graph";

export async function loadRepositoryFile(source: RepositoryFileTarget, signal?: AbortSignal) {
  const query = new URLSearchParams({ path: source.path });
  if (source.repo) query.set("repo", source.repo);
  if (source.head) query.set("head", source.head);
  const response = await deskFetch<{ head: string; path: string; text: string }>(`/api/git/file?${query}`, { signal });
  if (response.path !== source.path || typeof response.text !== "string" ||
      !/^[0-9a-f]{40}(?:[0-9a-f]{24})?$/.test(response.head) || (source.head && source.head !== response.head)) {
    throw new Error("Unexpected repository file");
  }
  return response;
}
