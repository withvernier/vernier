import * as React from "react";
import { FileText, PanelLeftClose, X } from "lucide-react";
import { useQuery } from "@tanstack/react-query";
import { loadTaskFile } from "@/api/desk/task-files";
import { loadRepositoryFile } from "@/api/desk/repository-file";
import { deskFileKey, deskFileLabel, type DeskFileTarget } from "@/lib/nav-graph";
import { Button } from "@/components/ui/button";
import { FileContents } from "@/components/ui/file-preview";
import { useT } from "@/lib/i18n";

async function loadFile(source: DeskFileTarget, signal: AbortSignal) {
  if (source.kind === "attachment") return { file: await loadTaskFile(source.id, signal) } as const;
  return await loadRepositoryFile(source, signal);
}

function FileTextContents({ text, line }: { text: string; line?: number }) {
  const anchor = React.useRef<HTMLSpanElement>(null);
  const lines = line ? text.split("\n") : [];
  const index = (line ?? 1) - 1;
  React.useEffect(() => {
    const frame = requestAnimationFrame(() => anchor.current?.scrollIntoView?.({ block: "center" }));
    return () => cancelAnimationFrame(frame);
  }, [text, line]);

  return (
    <pre className="m-0 whitespace-pre-wrap break-words p-4 font-mono text-xs leading-relaxed">
      {line && index < lines.length ? <>
        {lines.slice(0, index).join("\n")}{index > 0 && "\n"}
        <span ref={anchor} data-file-line={line} className="block rounded bg-surface-hover">{lines[index] || "\u00a0"}</span>
        {lines.slice(index + 1).join("\n")}
      </> : text}
    </pre>
  );
}

export function DeskFileSheet({ project, source, onFold, onClose }: {
  project: string; source: DeskFileTarget; onFold: () => void; onClose: () => void;
}) {
  const tr = useT();
  const result = useQuery({
    queryKey: ["desk-file", project, deskFileKey(source)],
    queryFn: ({ signal }) => loadFile(source, signal),
    retry: false,
    staleTime: source.kind === "repository" && !source.head ? 0 : Infinity,
  });
  const content = result.data;
  const title = content && "file" in content ? content.file.name : deskFileLabel(source);
  const head = content && "head" in content && content.head;
  return (
    <section data-desk-file-sheet="true" className="flex h-full min-h-0 min-w-0 flex-col overflow-hidden">
      <header className="flex min-w-0 shrink-0 items-center gap-2 border-b border-border-subtle px-3 py-2">
        <FileText aria-hidden className="size-4 shrink-0 text-muted-foreground" />
        <h2 className="flex-1 truncate font-mono text-xs font-medium" title={title}>{title}</h2>
        {head && <span className="font-mono text-xs text-muted-foreground" title={head}>{head.slice(0, 7)}</span>}
        {source.kind === "repository" && source.line && <span className="font-mono text-xs">L{source.line}</span>}
        <Button type="button" variant="ghost" size="icon-sm" aria-label={tr("common.foldSheetAria")}
          onClick={onFold}><PanelLeftClose className="size-3.5" /></Button>
        <Button type="button" variant="ghost" size="icon-sm" aria-label={tr("common.close")}
          data-sheet-close="true" onClick={onClose}><X className="size-3.5" /></Button>
      </header>
      <div className="min-h-0 flex-1 overflow-auto overscroll-contain">
        {result.isError
          ? <p role="alert" className="p-4 text-sm">{result.error.message || tr("state.error")}</p>
          : content && "file" in content
            ? <div className="p-4"><FileContents file={content.file} /></div>
            : content && source.kind === "repository"
              ? <FileTextContents text={content.text} line={source.line} />
              : <p role="status" className="p-4 text-sm">{tr("common.loading")}</p>}
      </div>
    </section>
  );
}
