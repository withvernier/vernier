import * as React from "react";
import { FileCode2, Layers, PanelLeftClose, X } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Tooltip } from "@/components/ui/tooltip";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { StreamDiffPane, type DiffFocusTarget, type UnifiedRemark } from "@/features/stream/stream-diff-pane";
import { type StreamEntity } from "@/lib/stream-items";
import { RiskEvidenceChip } from "./sheet-labels";

export const DiffSheet = React.memo(function DiffSheet({
  entity,
  docs,
  isLive,
  remarks,
  focusTarget,
  onAddCodeRemark,
  onDeleteRemark,
  onOpenSpecSheet,
  onOpenC4Node,
  onFoldSheet,
  onCloseSheet,
}: {
  entity: StreamEntity;
  docs?: KnowledgeDoc[];
  isLive: boolean;
  remarks: UnifiedRemark[];
  focusTarget?: DiffFocusTarget;
  onAddCodeRemark: (filePath: string, lineKey: string, lineNum: number, note: string, commitSha?: string) => void;
  onDeleteRemark: (id: string) => void;
  onOpenSpecSheet: () => void;
  onOpenC4Node?: (nodeId: string) => void;
  onFoldSheet?: () => void;
  onCloseSheet: () => void;
}) {
  const persistedCount = entity.history.reduce((sum, h) => sum + (h.diffComments?.length ?? 0), 0);
  const codeRemarksCount = remarks.filter((r) => r.source === "code").length + persistedCount;

  return (
    <div className="flex h-full min-h-0 flex-col overflow-hidden">
      <header className="shrink-0 flex h-[48px] flex-nowrap items-center justify-between gap-2 border-b border-border-subtle px-3.5">
        <div className="flex min-w-0 items-center gap-1.5 overflow-hidden">
          <span className="inline-flex size-6 shrink-0 items-center justify-center rounded-md border border-l1-border bg-l1-bg text-l1-fg">
            <FileCode2 className="size-3.5" />
          </span>
          <span className="truncate font-mono text-[12.5px] font-semibold text-foreground">
            Дифф · {entity.code}
          </span>
          <div className="hidden sm:inline-flex shrink-0">
            <RiskEvidenceChip entity={entity} />
          </div>
          {entity.openspecChange && (
            <span className="hidden lg:inline truncate font-mono text-[11px] text-muted-foreground">
              {entity.openspecChange}
            </span>
          )}
          {codeRemarksCount > 0 && (
            <Badge variant="info" mono>
              {codeRemarksCount} комм.
            </Badge>
          )}
        </div>

        <div className="ml-auto flex items-center gap-1 shrink-0">
          {(entity.openspecFiles.length > 0 || entity.parts.length > 0) && (
            <Button variant="ghost" size="xs" aria-label="План" onClick={onOpenSpecSheet}>
              <Layers className="size-3 text-l2-fg" />
              <span className="hidden sm:inline">План</span>
            </Button>
          )}
          {onFoldSheet && (
            <Tooltip content="Свернуть в корешок">
              <Button
                variant="ghost"
                size="icon-sm"
                data-fold-trigger="true"
                aria-label="Свернуть лист в корешок"
                onMouseDown={(e) => e.stopPropagation()}
                onClick={(e) => {
                  e.stopPropagation();
                  onFoldSheet();
                }}
              >
                <PanelLeftClose className="size-3.5" />
              </Button>
            </Tooltip>
          )}
          <Tooltip content="Закрыть лист (W)">
            <Button
              variant="ghost"
              size="icon-sm"
              data-sheet-close="true"
              aria-label="Закрыть лист"
              onClick={onCloseSheet}
            >
              <X className="size-3.5" />
            </Button>
          </Tooltip>
        </div>
      </header>

      <StreamDiffPane
        entity={entity}
        docs={docs}
        isLive={isLive}
        remarks={remarks}
        focusTarget={focusTarget}
        onAddCodeRemark={onAddCodeRemark}
        onDeleteRemark={onDeleteRemark}
        onOpenC4Node={onOpenC4Node}
      />
    </div>
  );
});
