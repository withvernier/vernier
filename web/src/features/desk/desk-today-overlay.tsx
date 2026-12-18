import type { DaySummaryResponse } from "@/api/generated/model";
import { CoordinatorOverlay } from "@/features/coordinator/coordinator-overlay";
import type { StreamEntity } from "@/lib/stream-items";

export function DeskTodayOverlay({
  daySummary,
  entities,
  isInboxZero,
  isLive,
  onRefresh,
  onClose,
  onOpenEntity,
  onSwitchToThreads,
  onOpenZones,
}: {
  daySummary?: DaySummaryResponse;
  entities: StreamEntity[];
  isInboxZero: boolean;
  isLive: boolean;
  onRefresh: () => void;
  onClose: () => void;
  onOpenEntity: (code: string) => void;
  onSwitchToThreads: () => void;
  onOpenZones: () => void;
}) {
  return (
    <CoordinatorOverlay
      isLive={isLive}
      daySummary={daySummary}
      entities={entities}
      isInboxZero={isInboxZero}
      onRefreshSummary={onRefresh}
      onSwitchToThreads={onSwitchToThreads}
      onOpenZones={onOpenZones}
      onClose={onClose}
      onOpenEntity={onOpenEntity}
    />
  );
}
