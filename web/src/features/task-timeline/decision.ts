import type { Integration } from "@/api/generated/model";
import type { StreamEntity } from "@/lib/stream-items";
import { needsQuarantine } from "./timeline";

// Match the integration pins checked by Desk without binding decisions to unrelated revisions.
export function integrationKey(m: Integration): string {
  return JSON.stringify([
    m.repo, m.target, m.targetHead ?? "", m.source ?? "", m.sha, m.syncHead ?? "",
    Boolean(m.updateCheckout), m.commits ?? [], m.tasks ?? [],
  ]);
}

export function decisionKey(entity: StreamEntity) {
  const ref = entity.liveRef;
  if (ref?.merge) return entity.code + "@merge-" + integrationKey(ref.merge);
  const version = (ref?.requestId && "review-" + ref.requestId)
    || (ref?.letterId && "mail-" + ref.letterId) || entity.sha || entity.inboxItem?.id;
  return version ? entity.code + "@" + version : entity.code;
}

export function canApprove(entity: StreamEntity) {
  const ref = entity.liveRef;
  return entity.isPending && !entity.closedStatus && !needsQuarantine(entity)
    && !ref?.options?.length && !ref?.critical && !ref?.merge?.mergeBlocked
    && ref?.merge?.canMerge !== false;
}
