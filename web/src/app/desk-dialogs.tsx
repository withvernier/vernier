import * as React from "react";
import type { useDeskData } from "@/api/use-desk-data";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input, Textarea } from "@/components/ui/input";
import { Kbd } from "@/components/ui/kbd";
import { useT } from "@/lib/i18n";

interface NewTaskDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  displayProject: string;
  createTask: ReturnType<typeof useDeskData>["createTask"];
  isMutating: boolean;
  canCreate: boolean;
}

export function NewTaskDialog({
  open, onOpenChange, displayProject, createTask, isMutating, canCreate,
}: NewTaskDialogProps) {
  const t = useT();
  const [newTitle, setNewTitle] = React.useState("");
  const [newBody, setNewBody] = React.useState("");
  const handleCreateTask = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!canCreate || isMutating || !newTitle.trim()) return;
    if (!(await createTask(newTitle.trim(), newBody.trim()))) return;
    setNewTitle("");
    setNewBody("");
    onOpenChange(false);
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("dialog.newTaskTitle", { project: displayProject })}</DialogTitle>
          <DialogDescription>
            {t("dialog.newTaskDesc")}
          </DialogDescription>
        </DialogHeader>
        <form onSubmit={handleCreateTask} className="space-y-4 px-5 pb-5">
          <div className="space-y-1.5">
            <label className="text-[12px] font-medium text-foreground">
              {t("dialog.taskTitleLabel")}
            </label>
            <Input
              autoFocus
              disabled={isMutating}
              value={newTitle}
              onChange={(e) => setNewTitle(e.target.value)}
              placeholder={t("dialog.taskTitlePlaceholder")}
            />
          </div>
          <div className="space-y-1.5">
            <label className="text-[12px] font-medium text-foreground">
              {t("dialog.taskContextLabel")}
            </label>
            <Textarea
              disabled={isMutating}
              value={newBody}
              onChange={(e) => setNewBody(e.target.value)}
              placeholder={t("dialog.taskContextPlaceholder")}
            />
          </div>
          <div className="flex justify-end gap-2">
            <Button variant="ghost" size="sm" onClick={() => onOpenChange(false)}>
              {t("common.cancel")}
            </Button>
            <Button
              variant="primary"
              size="sm"
              type="submit"
              disabled={!canCreate || isMutating || !newTitle.trim()}
            >
              {t("dialog.createTask")}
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
  const t = useT();
  const isMacApp =
    typeof document !== "undefined" &&
    document.documentElement.classList.contains("vrn-macos");

  const groups = [
    {
      title: t("dialog.groupNav"),
      items: [
        { keys: ["O"], label: t("dialog.shortcut.expose") },
        { keys: ["S"], label: t("dialog.shortcut.hq") },
        { keys: ["M"], label: t("dialog.shortcut.chat") },
        { keys: ["B"], label: t("dialog.shortcut.knowledge") },
        { keys: ["G"], label: t("dialog.shortcut.graph") },
        { keys: ["⌘", "K"], label: t("dialog.shortcut.search") },
        { keys: ["H"], label: t("dialog.shortcut.restoreStream") },
        { keys: ["Esc"], label: t("dialog.shortcut.escape") },
      ],
    },
    {
      title: t("dialog.groupDesk"),
      items: [
        { keys: ["1–6"], label: t("dialog.shortcut.jumpSheet") },
        { keys: ["[", "]"], label: t("dialog.shortcut.moveSheet") },
        { keys: ["J", "K"], label: t("dialog.shortcut.moveTask") },
        { keys: ["D", "P"], label: t("dialog.shortcut.openDiffPlan") },
        { keys: ["N", "P"], label: t("dialog.shortcut.diffFile") },
        { keys: ["A", "R"], label: t("dialog.shortcut.decide") },
        { keys: ["E"], label: t("dialog.shortcut.reply") },
      ],
    },
    {
      title: isMacApp ? t("dialog.groupMacApp") : t("dialog.groupActions"),
      items: isMacApp
        ? [
            { keys: ["⌘", "1–5"], label: t("dialog.shortcut.macNav") },
            { keys: ["⌘", "N"], label: t("dialog.shortcut.macNewTask") },
            { keys: ["⌘", ","], label: t("dialog.shortcut.macSettings") },
            { keys: ["⇧", "⌘", "T"], label: t("dialog.shortcut.macTheme") },
            { keys: ["⌘", "W"], label: t("dialog.shortcut.macMinimize") },
            { keys: ["Space"], label: t("dialog.shortcut.quickLook") },
            { keys: ["/"], label: t("dialog.shortcut.filterStream") },
          ]
        : [
            { keys: ["Space"], label: t("dialog.shortcut.quickLook") },
            { keys: ["/"], label: t("dialog.shortcut.filterStream") },
            { keys: ["W"], label: t("dialog.shortcut.closeSheet") },
            { keys: ["C"], label: t("dialog.shortcut.newTask") },
            { keys: ["T"], label: t("dialog.shortcut.toggleTheme") },
            { keys: ["?"], label: t("dialog.shortcut.help") },
          ],
    },
  ];

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-[760px]">
        <DialogHeader>
          <DialogTitle>{t("dialog.shortcutsTitle")}</DialogTitle>
          <DialogDescription>
            {t("dialog.shortcutsDesc")}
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
