import { PanelLeftClose, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Tooltip } from "@/components/ui/tooltip";
import type { useT } from "@/lib/i18n";

export function SheetActions({
  onFoldSheet,
  onCloseSheet,
  stopClosePropagation,
  t,
}: {
  onFoldSheet?: () => void;
  onCloseSheet: () => void;
  stopClosePropagation?: boolean;
  t?: ReturnType<typeof useT>;
}) {
  return (
    <>
      {onFoldSheet && (
        <Tooltip content={t?.("common.foldSheetTooltip") ?? "Свернуть в корешок"}>
          <Button
            variant="ghost"
            size="icon-sm"
            data-fold-trigger="true"
            aria-label={t?.("common.foldSheetAria") ?? "Свернуть лист в корешок"}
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
      <Tooltip content={t?.("common.closeSheetTooltip") ?? "Закрыть лист (W)"}>
        <Button
          variant="ghost"
          size="icon-sm"
          data-sheet-close="true"
          aria-label={t?.("nav.closeSheet") ?? "Закрыть лист"}
          onMouseDown={stopClosePropagation ? (e) => e.stopPropagation() : undefined}
          onClick={stopClosePropagation ? (e) => {
            e.stopPropagation();
            onCloseSheet();
          } : onCloseSheet}
        >
          <X className="size-3.5" />
        </Button>
      </Tooltip>
    </>
  );
}
