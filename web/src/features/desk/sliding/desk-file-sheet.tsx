import { FileText, PanelLeftClose, X } from "lucide-react";
import { useEffect, useRef } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { recordOpenedCode, useCodeHistoryKey } from "@/features/search/code-suggestions";
import { loadTaskFile } from "@/api/desk/task-files";
import { loadRepositoryFile } from "@/api/desk/repository-file";
import { deskFileKey, deskFileLabel, type DeskFileTarget } from "@/lib/nav-graph";
import { Button } from "@/components/ui/button";
import { FileContents } from "@/components/ui/file-preview";
import { useT } from "@/lib/i18n";
import { ScrollFade } from "@/lib/use-scroll-fade";
import { FileDocument } from "./file-markdown";

async function loadFile(source: DeskFileTarget, signal: AbortSignal) {
  if (source.kind === "attachment") return { file: await loadTaskFile(source.id, signal) } as const;
  return await loadRepositoryFile(source, signal);
}

export function DeskFileSheet({ project, source, onFold, onClose }: {
  project: string; source: DeskFileTarget; onFold: () => void; onClose: () => void;
}) {
  const tr = useT();
  const client = useQueryClient();
  const historyKey = useCodeHistoryKey(Boolean(project));
  const fileKey = deskFileKey(source);
  const result = useQuery({
    queryKey: ["desk-file", historyKey || project, fileKey],
    queryFn: ({ signal }) => loadFile(source, signal),
    retry: false,
    staleTime: source.kind === "repository" && !source.head ? 0 : Infinity,
  });
  const content = result.data;
  const opened = useRef<string | null>(null);
  const path = result.isSuccess && !result.isFetching && content && "path" in content ? content.path : undefined;
  useEffect(() => {
    const id = historyKey + fileKey;
    if (!path || opened.current === id) return;
    opened.current = id;
    recordOpenedCode(client, historyKey, path);
  }, [client, fileKey, historyKey, path]);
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
      <ScrollFade fadeSize={24} data-file-scroll="" className="min-h-0 flex-1 overflow-auto overscroll-contain">
        {result.isError
          ? <p role="alert" className="p-4 text-sm">{result.error.message || tr("state.error")}</p>
          : content && "file" in content
            ? <div className="p-4"><FileContents file={content.file} renderText={text => <FileDocument name={content.file.name} text={text} />} /></div>
            : content && source.kind === "repository"
              ? <FileDocument name={source.path} text={content.text} source={{ ...source, head: content.head }} />
              : <p role="status" className="p-4 text-sm">{tr("common.loading")}</p>}
      </ScrollFade>
    </section>
  );
}
