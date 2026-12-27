import { z } from "zod";
import { getCoordinatorDispatchLiveDiff } from "@/api/generated/desk";

const liveDiffFile = z.object({
  path: z.string(),
  status: z.enum(["added", "deleted", "modified", "untracked"]),
  added: z.int().nonnegative(),
  deleted: z.int().nonnegative(),
  binary: z.boolean().optional(),
});

const metadata = z.object({
  dispatch_id: z.int().positive(),
  diff_sha: z.string().regex(/^[0-9a-f]{64}$/),
  updated_at: z.iso.datetime({ offset: true }),
  running: z.boolean(),
  truncated: z.boolean(),
});

const fullSnapshot = metadata.extend({
  unchanged: z.literal(false),
  files: z.array(liveDiffFile),
  patch: z.string(),
});

const liveDiffResponse = z.discriminatedUnion("unchanged", [
  fullSnapshot,
  metadata.extend({ unchanged: z.literal(true) }),
]);

export type LiveDiffSnapshot = z.infer<typeof fullSnapshot>;

export async function getLiveDiff(
  dispatchId: number,
  { previous, signal }: { previous?: LiveDiffSnapshot; signal?: AbortSignal } = {},
): Promise<LiveDiffSnapshot> {
  const cached = previous?.dispatch_id === dispatchId ? previous : undefined;
  const response = liveDiffResponse.parse(
    await getCoordinatorDispatchLiveDiff(
      dispatchId,
      cached ? { since_sha: cached.diff_sha } : undefined,
      { signal, cache: "no-store" },
    ),
  );
  if (response.dispatch_id !== dispatchId) {
    throw new Error("Live diff response belongs to a different dispatch.");
  }
  if (!response.unchanged) return response;
  if (!cached || cached.diff_sha !== response.diff_sha) {
    throw new Error("Unchanged live diff response has no matching snapshot.");
  }
  return { ...cached, ...response, unchanged: false };
}
