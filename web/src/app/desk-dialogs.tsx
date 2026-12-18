import * as React from "react";
import type { useDeskData } from "@/api/use-desk-data";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input, Textarea } from "@/components/ui/input";
import { Kbd } from "@/components/ui/kbd";

interface NewTaskDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  displayProject: string;
  createTask: ReturnType<typeof useDeskData>["createTask"];
  isMutating: boolean;
}

export function NewTaskDialog({
  open, onOpenChange, displayProject, createTask, isMutating,
}: NewTaskDialogProps) {
  const [newTitle, setNewTitle] = React.useState("");
  const [newBody, setNewBody] = React.useState("");
  const handleCreateTask = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!newTitle.trim()) return;
    await createTask(newTitle.trim(), newBody.trim());
    setNewTitle("");
    setNewBody("");
    onOpenChange(false);
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Новая задача в {displayProject}</DialogTitle>
          <DialogDescription>
            Создаст новую задачу в текущем проекте
          </DialogDescription>
        </DialogHeader>
        <form onSubmit={handleCreateTask} className="space-y-4 px-5 pb-5">
          <div className="space-y-1.5">
            <label className="text-[12px] font-medium text-foreground">
              Заголовок задачи
            </label>
            <Input
              autoFocus
              value={newTitle}
              onChange={(e) => setNewTitle(e.target.value)}
              placeholder="Например: Новая фича…"
            />
          </div>
          <div className="space-y-1.5">
            <label className="text-[12px] font-medium text-foreground">
              Контекст (необязательно)
            </label>
            <Textarea
              value={newBody}
              onChange={(e) => setNewBody(e.target.value)}
              placeholder="Ограничения, ссылки на ADR или OpenSpec…"
            />
          </div>
          <div className="flex justify-end gap-2">
            <Button variant="ghost" size="sm" onClick={() => onOpenChange(false)}>
              Отмена
            </Button>
            <Button
              variant="primary"
              size="sm"
              type="submit"
              disabled={isMutating || !newTitle.trim()}
            >
              Создать задачу
            </Button>
          </div>
        </form>
      </DialogContent>
    </Dialog>
  );
}

export function ShortcutsDialog({
  open, onOpenChange,
}: { open: boolean; onOpenChange: (open: boolean) => void }) {
  const isMacApp =
    typeof document !== "undefined" &&
    document.documentElement.classList.contains("vrn-macos");

  const groups = [
    {
      title: "Панели и навигация",
      items: [
        { keys: ["O"], label: "Обзор открытых листов (1–6)" },
        { keys: ["S"], label: "Штаб" },
        { keys: ["M"], label: "Чат с агентом" },
        { keys: ["B"], label: "База «Знания» (OpenSpec, ADR, C4)" },
        { keys: ["G"], label: "Граф реальности (V — вид)" },
        { keys: ["⌘", "K"], label: "Поиск и палитра команд" },
        { keys: ["H"], label: "Вернуть лист «Поток»" },
        { keys: ["Esc"], label: "Закрыть панель или диалог" },
      ],
    },
    {
      title: "Стол и ревью кода",
      items: [
        { keys: ["1–6"], label: "Перейти к листу по номеру" },
        { keys: ["[", "]"], label: "Активный лист влево / вправо" },
        { keys: ["J", "K"], label: "Следующая / предыдущая задача" },
        { keys: ["D", "P"], label: "Открыть Дифф / План справа" },
        { keys: ["N", "P"], label: "Следующий / прошлый файл в диффе" },
        { keys: ["A", "R"], label: "Утвердить / На доработку" },
        { keys: ["E"], label: "Ответить в тред" },
      ],
    },
    {
      title: isMacApp ? "macOS-приложение" : "Действия и вид",
      items: isMacApp
        ? [
            { keys: ["⌘", "1–5"], label: "Поток / Сегодня / Знания / Граф / Обзор" },
            { keys: ["⌘", "N"], label: "Создать новую задачу" },
            { keys: ["⌘", ","], label: "Настройки подключения vrn-desk" },
            { keys: ["⇧", "⌘", "T"], label: "Светлая / тёмная тема" },
            { keys: ["⌘", "W"], label: "Свернуть окно в Dock" },
            { keys: ["Space"], label: "Quick Look задачи в «Потоке»" },
            { keys: ["/"], label: "Фильтр в «Потоке»" },
          ]
        : [
            { keys: ["Space"], label: "Quick Look задачи в «Потоке»" },
            { keys: ["/"], label: "Фильтр в «Потоке»" },
            { keys: ["W"], label: "Закрыть активный лист" },
            { keys: ["C"], label: "Создать новую задачу" },
            { keys: ["T"], label: "Переключить светлую / тёмную тему" },
            { keys: ["?"], label: "Открыть эту справку" },
          ],
    },
  ];

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-[760px]">
        <DialogHeader>
          <DialogTitle>Управление рабочим столом</DialogTitle>
          <DialogDescription>
            Все горячие клавиши навигации по листам, ревью диффа и разбору очереди.
          </DialogDescription>
        </DialogHeader>
        <div className="grid gap-5 px-5 pb-5 sm:grid-cols-3 text-[12px]">
          {groups.map((group) => (
            <div key={group.title} className="space-y-2.5">
              <div className="text-[10.5px] font-semibold uppercase tracking-[0.06em] text-muted-foreground/85">
                {group.title}
              </div>
              <div className="space-y-1.5">
                {group.items.map((it) => (
                  <div key={it.label} className="flex items-center justify-between gap-2">
                    <span className="text-foreground-secondary leading-snug">{it.label}</span>
                    <span className="inline-flex shrink-0 items-center gap-0.5">
                      {it.keys.map((k) => (
                        <Kbd key={k}>{k}</Kbd>
                      ))}
                    </span>
                  </div>
                ))}
              </div>
            </div>
          ))}
        </div>
      </DialogContent>
    </Dialog>
  );
}
