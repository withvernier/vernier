import * as React from "react";
import { Download, FileText, Paperclip } from "lucide-react";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "./dialog";
import { useScrollFadeCallback } from "@/lib/use-scroll-fade";
import { useLocale, useT } from "@/lib/i18n";

export function isPreviewSpace(event: KeyboardEvent) {
  const target = event.target as HTMLElement | null;
  return (event.code === "Space" || event.key === " ") &&
    !event.defaultPrevented && !event.isComposing && !event.metaKey && !event.ctrlKey &&
    !event.altKey && !event.shiftKey && !target?.isContentEditable &&
    !target?.closest('input, textarea, select, [contenteditable], [role="textbox"], [role="combobox"]');
}

function consumeSpace(event: KeyboardEvent, action: () => void) {
  event.preventDefault();
  event.stopPropagation();
  if (!event.repeat) action();
}

// Focus wins over hover. Only a hovered surface needs a document listener.
export function useQuickLookTrigger(open: () => void) {
  const [hovered, setHovered] = React.useState<HTMLElement | null>(null);
  React.useEffect(() => {
    if (!hovered) return;
    const onKey = (event: KeyboardEvent) => {
      if (!isPreviewSpace(event) || !hovered.isConnected) return;
      const target = event.target as HTMLElement;
      if (target.closest('button, a, [role="button"], [role="menu"], [data-popup-open]')) return;
      const dialog = document.querySelectorAll('[data-slot="dialog-content"]');
      if (dialog.length && !dialog[dialog.length - 1].contains(hovered)) return;
      consumeSpace(event, open);
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [hovered, open]);
  return {
    onMouseEnter: (e: React.MouseEvent<HTMLElement>) => setHovered(e.currentTarget),
    onMouseLeave: () => setHovered(null),
    onKeyDown: (e: React.KeyboardEvent<HTMLElement>) => {
      if (e.currentTarget !== e.target || !isPreviewSpace(e.nativeEvent)) return;
      e.stopPropagation();
      consumeSpace(e.nativeEvent, open);
    },
    "aria-keyshortcuts": "Space",
  };
}

export function QuickLookDialog({ title, children, onClose }: {
  title: string; children: React.ReactNode; onClose: () => void;
}) {
  const popup = React.useRef<HTMLDivElement>(null);
  const popupScrollRef = useScrollFadeCallback<HTMLDivElement>("y", { fadeSize: 20 }, popup);
  return (
    <Dialog open onOpenChange={open => { if (!open) onClose(); }}>
      <DialogContent initialFocus={popup} data-file-preview=""
        className="flex max-h-[90dvh] w-[min(94vw,72rem)] flex-col overflow-hidden"
        onClick={e => e.stopPropagation()}
        onKeyDown={e => {
          if (!isPreviewSpace(e.nativeEvent)) return;
          if ((e.target as HTMLElement).closest("a,button,[role=button]")) return;
          e.stopPropagation();
          consumeSpace(e.nativeEvent, onClose);
        }}>
        <DialogHeader className="min-w-0 shrink-0 border-b border-border-subtle">
          <DialogTitle className="truncate" title={title}>{title}</DialogTitle>
        </DialogHeader>
        <div ref={popupScrollRef} tabIndex={-1} className="min-h-0 outline-none overflow-auto overscroll-contain bg-surface-subtle/40 p-3 sm:p-5">
          {children}
        </div>
      </DialogContent>
    </Dialog>
  );
}

export function fileSize(bytes: number) {
  if (bytes < 1024) return `${bytes} B`;
  return bytes < 1024 ** 2 ? `${Math.ceil(bytes / 1024)} KiB` : `${(bytes / 1024 ** 2).toFixed(1)} MiB`;
}

export function previewKind(file: File) {
  if (/^image\/(png|jpeg|gif|webp|avif|bmp)$/i.test(file.type)) return "image";
  if (/^(text\/|application\/(json|xml|javascript|yaml)\b)/i.test(file.type) ||
      /\.(txt|md|log|json|jsonl|csv|diff|patch|ts|tsx|js|jsx|go|rs|py|sh|css|html|xml|ya?ml|toml|sql|svg)$/i.test(file.name)) {
    return "text";
  }
  return "binary";
}

export function FileContents({ file, renderText }: { file: File; renderText?: (text: string) => React.ReactNode }) {
  const [locale] = useLocale();
  const t = useT();
  const [url, setUrl] = React.useState("");
  const [text, setText] = React.useState<string>();
  const kind = previewKind(file);
  React.useEffect(() => {
    const blob = kind === "image" ? file : file.slice(0, file.size, "application/octet-stream");
    const src = URL.createObjectURL(blob);
    setUrl(src);
    let active = true;
    if (kind === "text") {
      const limit = 256 * 1024;
      file.slice(0, limit).text().then(value => {
        if (active) setText(value + (file.size > limit ? "\n…" : ""));
      }, () => { if (active) setText(t("state.error")); });
    }
    return () => { active = false; URL.revokeObjectURL(src); };
  }, [file, kind, t]);
  return (
    <div className="space-y-3">
      {kind === "image" && url && <img className="mx-auto max-h-[68dvh] object-contain" src={url} alt={file.name} />}
      {kind === "text" && (text !== undefined && renderText ? renderText(text) : <pre className="whitespace-pre-wrap break-words font-mono text-xs leading-relaxed">{text ?? t("common.loading")}</pre>)}
      {kind === "binary" && <FileText className="mx-auto my-8 size-14 text-muted-foreground" />}
      <div className="flex items-center justify-between gap-3 text-xs">
        <span className="truncate text-muted-foreground">{fileSize(file.size)} · {file.type || "application/octet-stream"}</span>
        {url && <a className="inline-flex items-center gap-1 font-medium hover:underline" href={url} download={file.name}>
          <Download className="size-4" />{locale === "ru" ? "Скачать" : "Download"}
        </a>}
      </div>
    </div>
  );
}

type Source = File | ((signal: AbortSignal) => Promise<File>);

function FileQuickLook({ source, onClose }: { source: Source; onClose: () => void }) {
  const t = useT();
  const [file, setFile] = React.useState<File | null>(source instanceof File ? source : null);
  const [error, setError] = React.useState(false);
  React.useEffect(() => {
    if (typeof source !== "function") return;
    const controller = new AbortController();
    source(controller.signal).then(setFile, () => {
      if (!controller.signal.aborted) setError(true);
    });
    return () => controller.abort();
  }, [source]);
  return (
    <QuickLookDialog title={file?.name ?? t("sheet.caliperFile")} onClose={onClose}>
      {file ? <FileContents file={file} /> :
        <p role="status" className="text-sm">{t(error ? "state.error" : "common.loading")}</p>}
    </QuickLookDialog>
  );
}

export function FilePreviewButton({ source, children, disabled }: {
  source: Source; children: React.ReactNode; disabled?: boolean;
}) {
  const [open, setOpen] = React.useState(false);
  const trigger = useQuickLookTrigger(() => { if (!disabled) setOpen(true); });
  return (
    <>
      <button type="button" {...trigger} disabled={disabled} title="Quick Look · Space"
        className="inline-flex min-w-0 max-w-full items-center gap-1.5 rounded-md bg-surface-subtle px-2 py-1 text-[12px] font-medium hover:bg-surface-hover focus-visible:ring-2 focus-visible:ring-ring"
        onClick={e => { e.stopPropagation(); setOpen(true); }}>
        <Paperclip className="size-3.5 shrink-0" />
        <span className="truncate">{children}</span>
      </button>
      {open && <FileQuickLook source={source} onClose={() => setOpen(false)} />}
    </>
  );
}
