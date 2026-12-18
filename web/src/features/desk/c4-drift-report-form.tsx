import * as React from "react";
import { ShieldAlert, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input, Textarea } from "@/components/ui/input";

export function C4DriftReportForm({
  nodeId,
  driftStatement,
  driftReason,
  submittingDrift,
  onStatementChange,
  onReasonChange,
  onClose,
  onSubmit,
}: {
  nodeId: string;
  driftStatement: string;
  driftReason: string;
  submittingDrift: boolean;
  onStatementChange: (value: string) => void;
  onReasonChange: (value: string) => void;
  onClose: () => void;
  onSubmit: (e: React.FormEvent) => void;
}) {
  return (
    <form
      onSubmit={onSubmit}
      className="rounded-2xl border border-warning-border bg-warning-bg/25 p-3.5 space-y-2.5"
    >
      <div className="flex items-center justify-between gap-2">
        <span className="inline-flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wider text-warning-fg">
          <ShieldAlert className="size-3.5" />
          Сообщить о дрейфе · C4 {nodeId}
        </span>
        <button
          type="button"
          onClick={onClose}
          aria-label="Закрыть форму дрейфа"
          className="rounded p-0.5 text-muted-foreground hover:text-foreground cursor-pointer"
        >
          <X className="size-3.5" />
        </button>
      </div>
      <Input
        autoFocus
        value={driftStatement}
        onChange={(e) => onStatementChange(e.target.value)}
        placeholder={`Что разошлось с описанием компонента ${nodeId}…`}
        className="h-8.5 bg-surface text-[12.5px]"
      />
      <Textarea
        rows={2}
        value={driftReason}
        onChange={(e) => onReasonChange(e.target.value)}
        placeholder="Основание или ссылка на файл / контракт (необязательно)…"
        className="min-h-[56px] bg-surface text-[12px]"
      />
      <div className="flex justify-end gap-1.5">
        <Button variant="ghost" size="xs" type="button" onClick={onClose}>
          Отмена
        </Button>
        <Button
          variant="primary"
          size="xs"
          type="submit"
          disabled={submittingDrift || !driftStatement.trim()}
        >
          Зафиксировать дрейф
        </Button>
      </div>
    </form>
  );
}
