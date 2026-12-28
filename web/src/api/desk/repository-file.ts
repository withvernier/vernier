import { getGitFilePreview } from "@/api/generated/desk";

import type { RepositoryFileTarget } from "@/lib/nav-graph";

export async function loadRepositoryFile(source: RepositoryFileTarget, signal?: AbortSignal) {
  const response = await getGitFilePreview(
    {
      path: source.path,
      ...(source.repo ? { repo: source.repo } : {}),
      ...(source.head ? { head: source.head } : {}),
    },
    { signal },
  );
  if (response.path !== source.path || typeof response.text !== "string" ||
      !/^[0-9a-f]{40}(?:[0-9a-f]{24})?$/.test(response.head) || (source.head && source.head !== response.head)) {
    throw new Error("Unexpected repository file");
  }
  return response;
}
