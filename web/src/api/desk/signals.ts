import { z } from "zod";
import { deskFetch } from "./http-helpers";

const signalRevisionSchema = z.object({
  connection_id: z.string(),
  envelope: z.object({
    schema: z.literal("signal.v1"),
    op: z.enum(["observe", "withdraw"]),
    item: z.string(),
    revision: z.string(),
    replaces: z.string(),
    thread: z.string().optional(),
    title: z.string().optional(),
    text: z.string().optional(),
    author: z.object({
      label: z.string(),
      kind: z.enum(["human", "external_ai", "unknown"]).optional(),
    }).optional(),
    path: z.string().optional(),
  }),
  delivered_by: z.enum(["bound_connection", "assistant_relay"]),
  integrity: z.string(),
  confidentiality: z.string(),
  content_sha256: z.string(),
  valid_from: z.string(),
  recorded_at: z.string(),
  valid_to: z.string().optional(),
  superseded_at: z.string().optional(),
  invalidated_at: z.string().optional(),
  stale_input: z.boolean(),
});

const signalsResponseSchema = z.object({ signals: z.array(signalRevisionSchema) });
const revisionsResponseSchema = z.object({ revisions: z.array(signalRevisionSchema) });

export type SignalRevision = z.infer<typeof signalRevisionSchema>;

export async function listSignals(signal?: AbortSignal): Promise<SignalRevision[]> {
  const response = await deskFetch<unknown>("/api/signals", { cache: "no-store", signal });
  return signalsResponseSchema.parse(response).signals;
}

export async function listSignalRevisions(
  connectionId: string,
  item: string,
  signal?: AbortSignal,
): Promise<SignalRevision[]> {
  // Browsers resolve dot segments before sending the request, even percent-encoded.
  if (item === "." || item === "..") {
    throw new Error("Signal item cannot be represented in the revision history URL");
  }
  const response = await deskFetch<unknown>(`/api/signals/${encodeURIComponent(item)}/revisions`, {
    cache: "no-store",
    query: { connection_id: connectionId },
    signal,
  });
  return revisionsResponseSchema.parse(response).revisions;
}
