import { AlertTriangle, FileCode2, Layers, MessageSquare, PanelLeftClose, RefreshCw, X } from "lucide-react";
import { Status } from "@/components/dice/status";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/cn";

export function MissingEntitySheet({
  kind,
  code,
  isLoading,
  onFoldSheet,
  onCloseSheet,
  onRefresh,
}: {
  kind: "entity" | "diff" | "spec";
  code: string;
  isLoading: boolean;
  onFoldSheet: () => void;
  onCloseSheet: () => void;
  onRefresh: () => void;
}) {
  const Icon =
    kind === "diff" ? FileCode2 : kind === "spec" ? Layers : MessageSquare;
  const kindLabel =
    kind === "diff" ? `Дифф · ${code}` : kind === "spec" ? `План · ${code}` : code;
  const accentClass =
    kind === "diff"
      ? "text-l1-fg"
      : kind === "spec"
        ? "text-l2-fg"
        : "text-muted-foreground";

  return (
    <div className="flex h-full min-h-0 flex-col overflow-hidden">
      <header className="shrink-0 flex h-[48px] items-center justify-between gap-2 border-b border-border-subtle px-4">
        <div className="flex items-center gap-2 min-w-0">
          <Icon className={cn("size-3.5 shrink-0", accentClass)} />
          <span className="truncate rounded-md border border-border bg-surface-subtle/80 px-2 py-0.5 font-mono text-[11px] font-semibold text-foreground">
            {kindLabel}
          </span>
          <Status variant={isLoading ? "neutral" : "warning"}>
            {isLoading ? "Загрузка" : "Не найдена"}
          </Status>
        </div>
        <div className="flex items-center gap-1 shrink-0">
          <Button
            variant="ghost"
            size="icon-sm"
            data-fold-trigger="true"
            title="Свернуть в корешок"
            aria-label="Свернуть лист в корешок"
            onMouseDown={(e) => e.stopPropagation()}
            onClick={(e) => {
              e.stopPropagation();
              onFoldSheet();
            }}
          >
            <PanelLeftClose className="size-3.5" />
          </Button>
          <Button
            variant="ghost"
            size="icon-sm"
            data-sheet-close="true"
            title="Закрыть лист (W)"
            aria-label="Закрыть лист"
            onMouseDown={(e) => e.stopPropagation()}
            onClick={(e) => {
              e.stopPropagation();
              onCloseSheet();
            }}
          >
            <X className="size-3.5" />
          </Button>
        </div>
      </header>

      <div className="flex flex-1 flex-col items-center justify-center gap-3.5 p-8 text-center">
        <div className="inline-flex size-11 items-center justify-center rounded-2xl border border-border-subtle bg-surface-subtle/75 text-muted-foreground">
          {isLoading ? (
            <RefreshCw className="size-4 animate-spin" />
          ) : (
            <AlertTriangle className="size-4 text-warning-fg" />
          )}
        </div>
        <div className="space-y-1">
          <div className="text-[14px] font-semibold text-foreground">
            {isLoading ? `Загрузка ${code}…` : "Задача не найдена"}
          </div>
          <p className="max-w-[340px] text-[12.5px] leading-relaxed text-muted-foreground">
            {isLoading ? (
              "Получаем актуальные данные рабочего стола из потока."
            ) : (
              <>
                Элемент <span className="font-mono text-foreground">{code}</span> отсутствует в
                текущем потоке задач или был перенесён.
              </>
            )}
          </p>
        </div>
        {!isLoading && (
          <div className="flex items-center gap-2 pt-1">
            <Button variant="outline" size="xs" onClick={onRefresh}>
              <RefreshCw className="size-3" />
              Обновить
            </Button>
            <Button variant="outline" size="xs" onClick={onCloseSheet}>
              <X className="size-3" />
              Закрыть лист
            </Button>
          </div>
        )}
      </div>
    </div>
  );
}
