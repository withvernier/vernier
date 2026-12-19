import { FolderGit2 } from "lucide-react";
import { parseRepositoryFileTarget } from "@/lib/nav-graph";
import { CopyChip } from "@/components/ui/copy-chip";
import { useDeskNav } from "@/lib/nav-graph";

export function TaskPathLink({ path, wrap, onOpen }: { path: string; wrap?: boolean; onOpen?: () => void }) {
  const openFile = useDeskNav()?.openFile;
  const source = parseRepositoryFileTarget(path);
  const icon = wrap ? <FolderGit2 className="size-3 shrink-0" /> : undefined;
  if (!openFile || !source) return <CopyChip kind="path" value={path} wrap={wrap} icon={icon} />;
  return (
    <button type="button" data-task-file-path={path} title={path}
      className="inline-flex max-w-full items-center gap-1 rounded bg-surface-subtle px-1.5 py-0.5 text-left font-mono text-[11px] text-l2-fg hover:underline"
      onClick={event => {
        event.stopPropagation();
        openFile(source);
        onOpen?.();
      }}>
      {icon}
      <span className={wrap ? "break-all" : "truncate"}>{path}</span>
    </button>
  );
}
