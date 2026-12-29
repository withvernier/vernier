import {
  listSignalRevisions as listSignalRevisionsApi,
  listSignals as listSignalsApi,
} from "@/api/generated/desk";
import type { DeskSignalRevision, SignalV1, SignalV1Author } from "@/api/generated/model";

export type SignalAuthorKind = "human" | "external_ai" | "unknown";
export type SignalDeliveredBy = "bound_connection" | "assistant_relay";
export type SignalOp = "observe" | "withdraw";

export type SignalRevision = Omit<DeskSignalRevision, "envelope" | "delivered_by"> & {
  envelope: Omit<SignalV1, "schema" | "op" | "author"> & {
    schema: "signal.v1";
    op: SignalOp;
    author?: Omit<SignalV1Author, "kind"> & {
      kind?: SignalAuthorKind;
    };
  };
  delivered_by: SignalDeliveredBy;
};

function normalizeSignalRevision(raw: DeskSignalRevision): SignalRevision {
  if (
    !raw ||
    typeof raw !== "object" ||
    typeof raw.connection_id !== "string" ||
    !raw.envelope ||
    typeof raw.envelope !== "object" ||
    typeof raw.envelope.item !== "string" ||
    typeof raw.envelope.revision !== "string"
  ) {
    throw new Error("Invalid signal revision payload");
  }
  const op: SignalOp = raw.envelope.op === "withdraw" ? "withdraw" : "observe";
  const deliveredBy: SignalDeliveredBy =
    raw.delivered_by === "assistant_relay" ? "assistant_relay" : "bound_connection";
  const rawKind = raw.envelope.author?.kind;
  const authorKind: SignalAuthorKind | undefined =
    rawKind === "human" || rawKind === "external_ai" || rawKind === "unknown"
      ? rawKind
      : undefined;
  return {
    ...raw,
    delivered_by: deliveredBy,
    envelope: {
      ...raw.envelope,
      schema: "signal.v1",
      op,
      author: raw.envelope.author
        ? { ...raw.envelope.author, kind: authorKind }
        : undefined,
    },
  };
}

export async function listSignals(signal?: AbortSignal): Promise<SignalRevision[]> {
  const response = await listSignalsApi(undefined, {
    cache: "no-store",
    credentials: "same-origin",
    signal,
  });
  return Array.isArray(response?.signals)
    ? response.signals.map(normalizeSignalRevision)
    : [];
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
  const response = await listSignalRevisionsApi(
    encodeURIComponent(item),
    { connection_id: connectionId },
    { cache: "no-store", credentials: "same-origin", signal },
  );
  return Array.isArray(response?.revisions)
    ? response.revisions.map(normalizeSignalRevision)
    : [];
}
