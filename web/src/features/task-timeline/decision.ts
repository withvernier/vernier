import type { StreamEntity } from "@/lib/stream-items";
import { needsQuarantine } from "./timeline";

export function decisionKey(entity: StreamEntity) {
  const ref = entity.liveRef;
  const version = ref?.merge?.sha || (ref?.requestId && "review-" + ref.requestId)
    || (ref?.letterId && "mail-" + ref.letterId) || entity.sha || entity.inboxItem?.id;
  return version ? entity.code + "@" + version : entity.code;
}

export function canApprove(entity: StreamEntity) {
  const ref = entity.liveRef;
  return entity.isPending && !entity.closedStatus && !needsQuarantine(entity)
    && !ref?.options?.length && !ref?.critical && !ref?.merge?.mergeBlocked
    && ref?.merge?.canMerge !== false;
}
