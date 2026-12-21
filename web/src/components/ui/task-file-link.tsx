import * as React from "react";
import { Paperclip } from "lucide-react";
import { useDeskNav } from "@/lib/nav-graph";
import { FilePreviewButton, useQuickLookTrigger } from "./file-preview";

export interface TaskFileLinkProps {
  id: string;
  children?: React.ReactNode;
  loadFile?: (id: string, signal: AbortSignal) => Promise<File>;
}

export function TaskFileLink({ id, children, loadFile }: TaskFileLinkProps) {
  const nav = useDeskNav();
  const openFile = nav?.openFile;
  const loader = loadFile ?? nav?.loadTaskFile;
  const load = React.useCallback(
    (signal: AbortSignal) => loader!(id, signal),
    [id, loader],
  );
  const open = React.useCallback(
    () => openFile?.({ kind: "attachment", id, label: typeof children === "string" ? children : undefined }),
    [openFile, id, children],
  );
  const trigger = useQuickLookTrigger(open);

  if (openFile) {
    return (
      <button
        type="button"
        {...trigger}
        data-task-attachment="true"
        className="inline-flex max-w-full items-center gap-1.5 rounded-md bg-surface-subtle px-2 py-1 text-xs font-medium hover:bg-surface-hover focus-visible:ring-2 focus-visible:ring-ring"
        onClick={event => { event.stopPropagation(); open(); }}
      >
        <Paperclip aria-hidden className="size-3.5 shrink-0" />
        <span className="truncate">{children}</span>
      </button>
    );
  }
  if (loader) {
    return <FilePreviewButton source={load}>{children}</FilePreviewButton>;
  }
  return (
    <button
      type="button"
      {...trigger}
      disabled
      data-task-attachment="true"
      className="inline-flex max-w-full items-center gap-1.5 rounded-md bg-surface-subtle px-2 py-1 text-xs font-medium opacity-75"
    >
      <Paperclip aria-hidden className="size-3.5 shrink-0" />
      <span className="truncate">{children}</span>
    </button>
  );
}
