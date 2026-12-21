import * as React from "react";
import { MAX_TASK_TITLE, taskTitleTooLong } from "@/api/desk/task-files";
import type { useDeskData } from "@/api/use-desk-data";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input, Textarea } from "@/components/ui/input";
import { Kbd } from "@/components/ui/kbd";
import { DraftFiles, useTaskDraft } from "./draft-files";
import { type Locale, useLocale, useT } from "@/lib/i18n";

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
  const [locale] = useLocale();
  const { draft, update, invalid, add, saving, submit } = useTaskDraft(onOpenChange);
  const disabled = isMutating || saving;
  const tooLong = taskTitleTooLong(draft.title);
  const canSubmit = canCreate && !disabled && !tooLong && !!draft.title.trim();
  const handleCreateTask = (e: React.FormEvent) => {
    e.preventDefault();
    if (!canSubmit) return;
    void submit(({ title, body, files, taskId }) =>
      createTask(title.trim(), body.trim(), undefined, {
        files, taskId, onCreated: id => update({ taskId: id }),
      }),
    );
  };

  return (
    <Dialog open={open} onOpenChange={next => { if (!saving) onOpenChange(next); }}>
      <DialogContent className="max-h-[92dvh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>{t("dialog.newTaskTitle", { project: displayProject })}</DialogTitle>
          <DialogDescription>
            {t("dialog.newTaskDesc")}
          </DialogDescription>
        </DialogHeader>
        <form onSubmit={handleCreateTask} onPaste={e => {
          if (!e.clipboardData.files.length) return;
          e.preventDefault();
          add(Array.from(e.clipboardData.files));
        }} className="space-y-4 px-5 pb-5">
          <div className="space-y-1.5">
            <label className="text-[12px] font-medium text-foreground">
              {t("dialog.taskTitleLabel")}
            </label>
            <Input
              autoFocus
              disabled={disabled || !!draft.taskId}
              aria-invalid={tooLong || undefined}
              value={draft.title}
              onChange={(e) => update({ title: e.target.value })}
              placeholder={t("dialog.taskTitlePlaceholder")}
            />
            {tooLong && <p role="alert" className="text-xs text-danger-fg">
              {locale === "ru" ? `Сократите заголовок до ${MAX_TASK_TITLE} символов.` :
                `Shorten the title to ${MAX_TASK_TITLE} characters.`}
            </p>}
          </div>
          <div className="space-y-1.5">
            <label className="text-[12px] font-medium text-foreground">
              {t("dialog.taskContextLabel")}
            </label>
            <Textarea
              disabled={disabled}
              value={draft.body}
              onChange={(e) => update({ body: e.target.value })}
              placeholder={t("dialog.taskContextPlaceholder")}
            />
          </div>
          <DraftFiles files={draft.files} add={add} disabled={disabled} invalid={invalid}
            remove={index => update({ files: draft.files.filter((_, i) => i !== index) })} />
          {draft.taskId && !saving && <p role="alert" className="text-xs text-danger-fg">
            {locale === "ru" ? "Задача создана. Повторите сохранение контекста и файлов." :
              "Task created. Retry saving the context and files."}
          </p>}
          <div className="flex justify-end gap-2">
            <Button variant="ghost" size="sm" disabled={saving} onClick={() => onOpenChange(false)}>
              {t("common.cancel")}
            </Button>
            <Button
              variant="primary"
              size="sm"
              type="submit"
              disabled={!canSubmit}
            >
              {t(saving ? "common.loading" : draft.taskId ? "common.retry" : "dialog.createTask")}
            </Button>
          </div>
        </form>
      </DialogContent>
    </Dialog>
  );
}

const P_SHORTCUT_CONTEXT: Record<Locale, { card: string; diff: string }> = {
  ru: {
    card: "в карточке: P — план/спецификация",
    diff: "в диффе: P — предыдущий файл",
  },
  en: {
    card: "in card: P — plan/spec",
    diff: "in diff: P — previous file",
  },
  de: {
    card: "in Karte: P — Plan/Spezifikation",
    diff: "im Diff: P — vorherige Datei",
  },
  es: {
    card: "en tarjeta: P — plan/especificación",
    diff: "en diff: P — archivo anterior",
  },
  fr: {
    card: "dans la fiche : P — plan/spécification",
    diff: "dans le diff : P — fichier précédent",
  },
  ja: {
    card: "カード内: P — 計画/仕様",
    diff: "Diff内: P — 前のファイル",
  },
  ko: {
    card: "카드에서: P — 계획/명세",
    diff: "Diff에서: P — 이전 파일",
  },
  "pt-BR": {
    card: "no cartão: P — plano/especificação",
    diff: "no diff: P — arquivo anterior",
  },
  "zh-CN": {
    card: "卡片中：P — 计划/规范",
    diff: "差异中：P — 上一个文件",
  },
};

export function ShortcutsDialog({
  open, onOpenChange,
}: { open: boolean; onOpenChange: (open: boolean) => void }) {
  const t = useT();
  const [locale] = useLocale();
  const pContext = P_SHORTCUT_CONTEXT[locale] ?? P_SHORTCUT_CONTEXT.en;
  const isMacApp =
    typeof document !== "undefined" &&
    document.documentElement.classList.contains("vrn-macos");

  const groups = [
    {
      title: t("dialog.groupNav"),
      items: [
        { keys: ["O"], label: t("dialog.shortcut.expose") },
        { keys: ["M"], label: t("dialog.shortcut.chat") },
        { keys: ["S"], label: t("dialog.shortcut.today") },
        { keys: ["B"], label: t("dialog.shortcut.knowledge") },
        { keys: ["G"], label: t("dialog.shortcut.graph") },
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
        { keys: ["D", "P"], label: `${t("dialog.shortcut.openDiffPlan")} (${pContext.card})` },
        { keys: ["N", "P"], label: `${t("dialog.shortcut.diffFile")} (${pContext.diff})` },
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
