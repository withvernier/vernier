import * as React from "react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input, Textarea } from "@/components/ui/input";

export function KnowledgeAddZoneDialog({
  open,
  onOpenChange,
  zoneLabel,
  zoneHint,
  title,
  body,
  source,
  isPending,
  onTitleChange,
  onBodyChange,
  onSourceChange,
  onSubmit,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  zoneLabel: string;
  zoneHint: string;
  title: string;
  body: string;
  source: string;
  isPending: boolean;
  onTitleChange: (value: string) => void;
  onBodyChange: (value: string) => void;
  onSourceChange: (value: string) => void;
  onSubmit: (e: React.FormEvent) => void;
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Новая запись · {zoneLabel}</DialogTitle>
          <DialogDescription>{zoneHint}</DialogDescription>
        </DialogHeader>
        <form onSubmit={onSubmit} className="space-y-3.5 px-5 pb-5">
          <Input
            autoFocus
            value={title}
            onChange={(e) => onTitleChange(e.target.value)}
            placeholder="Заголовок…"
          />
          <Textarea
            value={body}
            onChange={(e) => onBodyChange(e.target.value)}
            placeholder="Содержание записи…"
          />
          <Input
            value={source}
            onChange={(e) => onSourceChange(e.target.value)}
            placeholder="Источник / ссылка (VRN-N, ADR, URL) — необязательно"
          />
          <div className="flex justify-end gap-2">
            <Button variant="ghost" size="sm" onClick={() => onOpenChange(false)}>
              Отмена
            </Button>
            <Button
              variant="primary"
              size="sm"
              type="submit"
              disabled={isPending || !title.trim() || !body.trim()}
            >
              Сохранить
            </Button>
          </div>
        </form>
      </DialogContent>
    </Dialog>
  );
}
