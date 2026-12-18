import type { KnowledgeDoc } from "@/data/mock-desk-types";
import type { UnifiedRemark } from "@/features/stream/stream-diff-pane";
import type { DeskNavigator } from "@/lib/nav-graph";
import type { StreamEntity, computeEntityProgress } from "@/lib/stream-items";
import type { DeskSheet } from "./desk-sheets";

export interface DeskPaneProps {
  sheet: DeskSheet;
  idx: number;
  isFocused: boolean;
  matchedDoc: KnowledgeDoc | undefined;
  sheetEntity: StreamEntity | undefined;
  sheetNav: DeskNavigator;
}

export interface DeskPaneActionProps {
  sheetRemarks: UnifiedRemark[];
  showComposer: boolean;
  diffAlreadyOpen: boolean;
  specAlreadyOpen: boolean;
  hasSpecContent: boolean;
  groupProg: ReturnType<typeof computeEntityProgress>;
}
