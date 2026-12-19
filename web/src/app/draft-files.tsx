import * as React from "react";
import { Paperclip, X } from "lucide-react";
import { loadTaskFile, MAX_FILES, MAX_FILE_BYTES, validTaskFiles } from "@/api/desk/task-files";
import { Button } from "@/components/ui/button";
import { FilePreviewButton, fileSize, useQuickLookTrigger } from "@/components/ui/file-preview";
import { useLocale, useT } from "@/lib/i18n";
import { useDeskNav } from "@/lib/nav-graph";

export function TaskFileLink({ id, children }: { id: string; children?: React.ReactNode }) {
  const load = React.useCallback((signal: AbortSignal) => loadTaskFile(id, signal), [id]);
  const openFile = useDeskNav()?.openFile;
  const open = () => openFile?.({ kind: "attachment", id, label: typeof children === "string" ? children : undefined });
  const trigger = useQuickLookTrigger(open);
  if (!openFile) return <FilePreviewButton source={load}>{children}</FilePreviewButton>;
  return <button type="button" {...trigger} data-task-attachment="true"
    className="inline-flex max-w-full items-center gap-1.5 rounded-md bg-surface-subtle px-2 py-1 text-xs font-medium hover:bg-surface-hover focus-visible:ring-2 focus-visible:ring-ring"
    onClick={event => { event.stopPropagation(); open(); }}>
    <Paperclip aria-hidden className="size-3.5 shrink-0" />
    <span className="truncate">{children}</span>
  </button>;
}

export interface TaskDraft {
  title: string;
  body: string;
  files: File[];
  taskId?: string;
}

const empty: TaskDraft = { title: "", body: "", files: [] };

export function acceptCompose(event: Event, current: TaskDraft, accept: (draft: TaskDraft) => void) {
  if (!event.cancelable || event.defaultPrevented || current.taskId || !(event instanceof CustomEvent)) return;
  const detail = event.detail;
  if (!detail || typeof detail.title !== "string" || typeof detail.body !== "string" ||
      !Array.isArray(detail.files) || !validTaskFiles(detail.files)) return;
  const files = [...current.files, ...detail.files];
  if (!validTaskFiles(files) || !(detail.title.trim() || detail.body.trim() || detail.files.length)) return;
  // Preserve typed text even for a second Share event before React renders.
  accept({
    title: current.title || detail.title,
    body: [current.body, current.title && detail.title, detail.body].filter(Boolean).join("\n\n"),
    files,
  });
  event.preventDefault();
}

export function useTaskDraft(onOpenChange: (open: boolean) => void) {
  const [draft, setDraft] = React.useState(empty);
  const current = React.useRef(draft);
  const [invalid, setInvalid] = React.useState(false);
  const [saving, setSaving] = React.useState(false);
  const busy = React.useRef(false);
  const update = React.useCallback((patch: Partial<TaskDraft>) => {
    current.current = { ...current.current, ...patch };
    setDraft(current.current);
    if (patch.files) setInvalid(false);
  }, []);
  const add = React.useCallback((incoming: File[]) => {
    if (busy.current || !incoming.length) return;
    const files = [...current.current.files, ...incoming];
    if (validTaskFiles(files)) update({ files });
    else setInvalid(true);
    onOpenChange(true);
  }, [update, onOpenChange]);

  React.useEffect(() => {
    function compose(event: Event) {
      if (busy.current) return;
      acceptCompose(event, current.current, draft => {
        update(draft);
        onOpenChange(true);
      });
    }
    function drag(event: DragEvent) {
      if (event.dataTransfer?.types.includes("Files")) event.preventDefault();
    }
    function drop(event: DragEvent) {
      if (!event.dataTransfer?.files.length) return;
      event.preventDefault();
      add(Array.from(event.dataTransfer.files));
    }
    window.addEventListener("vernier:compose", compose);
    window.addEventListener("dragover", drag);
    window.addEventListener("drop", drop);
    return () => {
      window.removeEventListener("vernier:compose", compose);
      window.removeEventListener("dragover", drag);
      window.removeEventListener("drop", drop);
    };
  }, [update, add, onOpenChange]);

  async function submit(save: (draft: TaskDraft) => Promise<boolean>) {
    if (busy.current) return;
    busy.current = true;
    setSaving(true);
    try {
      if (await save(current.current)) {
        update({ ...empty, taskId: undefined });
        onOpenChange(false);
      }
    } finally {
      busy.current = false;
      setSaving(false);
    }
  }

  return { draft, update, invalid, add, saving, submit };
}

export function DraftFiles({ files, disabled, invalid, add, remove }: {
  files: File[]; disabled: boolean; invalid: boolean;
  add: (files: File[]) => void; remove: (index: number) => void;
}) {
  const input = React.useRef<HTMLInputElement>(null);
  const t = useT();
  const [locale] = useLocale();
  const ru = locale === "ru";
  return (
    <div className="space-y-2">
      <input hidden ref={input} type="file" multiple disabled={disabled}
        onChange={event => {
          add(Array.from(event.target.files ?? []));
          event.target.value = "";
        }} />
      <button type="button" className="flex w-full flex-wrap items-center justify-center gap-2 rounded-lg border border-dashed border-border-strong px-2 py-3 text-xs hover:bg-surface-subtle"
        disabled={disabled} onClick={() => input.current?.click()}>
        <Paperclip className="size-3.5" />
        {ru ? "Выберите или перетащите файлы" : "Choose or drop files"}
        <span className="text-muted-foreground">{files.length}/{MAX_FILES} · {fileSize(files.reduce((n, file) => n + file.size, 0))} / {fileSize(MAX_FILE_BYTES)}</span>
      </button>
      {invalid && <p role="alert" className="text-xs text-danger-fg">
        {ru ? "Не удалось добавить файлы. Проверьте имена, количество и общий размер." :
          "Could not add files. Check names, file count and total size."}
      </p>}
      {files.map((file, i) => (
        <div className="flex items-center gap-2" key={i + "-" + file.name}>
          <FilePreviewButton disabled={disabled} source={file}>{file.name}</FilePreviewButton>
          <span className="ml-auto shrink-0 text-[11px] tabular-nums text-muted-foreground">{fileSize(file.size)}</span>
          <Button size="icon-sm" variant="ghost" disabled={disabled} aria-label={t("rag.deleteSourceAria", { key: file.name })}
            onClick={() => remove(i)}><X className="size-3.5" /></Button>
        </div>
      ))}
    </div>
  );
}
