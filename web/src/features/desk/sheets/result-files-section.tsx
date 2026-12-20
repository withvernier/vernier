import { ArrowRight, FileCode2 } from "lucide-react";
import type * as React from "react";
import { DisclosureSection } from "@/components/ui/disclosure-section";
import type { MockDiffFile } from "@/data/mock-desk-types";
import type { DiffFocusTarget } from "@/features/stream/stream-diff-pane";
import { useT } from "@/lib/i18n";
import { formatHonestScopeCount, splitFilePath } from "./result-summary-helpers";

const MAX_INLINE_PREVIEW_FILES = 8;

function ResultPreviewFileRow({
  file,
  onSelect,
}: {
  file: MockDiffFile;
  onSelect: (filePath: string) => void;
}) {
  const { name, dir } = splitFilePath(file.filePath);
  return (
    <button
      type="button"
      data-result-preview-file={file.filePath}
      onClick={() => onSelect(file.filePath)}
      className="group flex w-full items-center justify-between gap-3 px-3.5 py-2 text-left transition-colors hover:bg-surface-hover/45 cursor-pointer"
    >
      <div className="flex min-w-0 flex-1 items-baseline gap-2">
        <FileCode2 className="size-3.5 shrink-0 self-center text-muted-foreground transition-colors group-hover:text-foreground" />
        <span className="shrink-0 font-mono text-[12px] font-medium text-foreground">
          {name}
        </span>
        {dir && (
          <span className="min-w-0 truncate font-mono text-[11px] text-muted-foreground">
            {dir}
          </span>
        )}
      </div>
      <div className="flex shrink-0 items-center gap-2 font-mono text-[11px] tabular-nums">
        {file.additions > 0 && (
          <span className="text-success-fg">+{file.additions}</span>
        )}
        {file.deletions > 0 && (
          <span className="text-danger-fg">−{file.deletions}</span>
        )}
        <ArrowRight className="size-3 text-muted-foreground opacity-0 transition-opacity group-hover:opacity-100" />
      </div>
    </button>
  );
}

function ResultFilesSubtitle({
  additions,
  deletions,
  scopeCountLabel,
}: {
  additions: number;
  deletions: number;
  scopeCountLabel: string | null;
}) {
  if (additions > 0 || deletions > 0) {
    return (
      <span className="inline-flex items-center gap-1 font-mono text-[11.5px] font-medium tabular-nums">
        <span className="text-success-fg">+{additions}</span>
        <span className="text-danger-fg">−{deletions}</span>
      </span>
    );
  }
  if (!scopeCountLabel) return null;
  return (
    <span
      data-work-result-scope-count="true"
      className="font-mono text-[11.5px] tabular-nums"
    >
      {scopeCountLabel}
    </span>
  );
}

export function ResultFilesCard({
  entityCode,
  files,
  additions,
  deletions,
  rawPaths,
  onOpenDiffSheet,
  onHoverLinkSheet,
}: {
  entityCode: string;
  files: MockDiffFile[];
  additions: number;
  deletions: number;
  rawPaths: readonly string[];
  onOpenDiffSheet: (focusTarget?: DiffFocusTarget) => void;
  onHoverLinkSheet?: (sheetId: string | null) => void;
}) {
  const tr = useT();
  const diffFilesCount = files.length;
  const scopeCountLabel = formatHonestScopeCount(diffFilesCount, rawPaths, tr);
  if (diffFilesCount === 0 && !scopeCountLabel) return null;

  const previewFiles = files.slice(0, MAX_INLINE_PREVIEW_FILES);
  const hasSubtitle = additions > 0 || deletions > 0 || Boolean(scopeCountLabel);
  const openDiffAction = (e: React.MouseEvent, target?: DiffFocusTarget) => {
    e.stopPropagation();
    onOpenDiffSheet(target ?? { section: "diff" });
  };

  return (
    <DisclosureSection
      data-result-files-preview="true"
      variant="hairline"
      defaultOpen={false}
      divided={false}
      icon={<FileCode2 className="size-3.5" />}
      title={tr("sheet.resultChangedFiles")}
      count={diffFilesCount > 0 ? diffFilesCount : undefined}
      subtitle={
        hasSubtitle ? (
          <ResultFilesSubtitle
            additions={additions}
            deletions={deletions}
            scopeCountLabel={scopeCountLabel}
          />
        ) : undefined
      }
      headerActions={
        <button
          type="button"
          onClick={(e) => openDiffAction(e)}
          onMouseEnter={() => onHoverLinkSheet?.(`diff:${entityCode}`)}
          onMouseLeave={() => onHoverLinkSheet?.(null)}
          className="inline-flex items-center gap-1 text-[11.5px] font-medium text-muted-foreground transition-colors hover:text-foreground cursor-pointer"
        >
          <span>{tr("nav.diff")}</span>
          <ArrowRight className="size-3 shrink-0" />
        </button>
      }
      bodyClassName="p-0"
    >
      {previewFiles.length > 0 ? (
        <div className="divide-y divide-border/50">
          {previewFiles.map((file) => (
            <ResultPreviewFileRow
              key={file.filePath}
              file={file}
              onSelect={(filePath) =>
                onOpenDiffSheet({ filePath, section: "diff" })
              }
            />
          ))}
          {diffFilesCount > MAX_INLINE_PREVIEW_FILES && (
            <button
              type="button"
              onClick={() => onOpenDiffSheet({ section: "diff" })}
              className="flex w-full items-center justify-center gap-1.5 px-3.5 py-2 text-xs font-medium text-muted-foreground transition-colors hover:bg-surface-hover/45 hover:text-foreground cursor-pointer"
            >
              <span>
                {tr("sheet.resultAllFilesInDiff", {
                  count: scopeCountLabel ?? String(diffFilesCount),
                })}
              </span>
              <ArrowRight className="size-3 shrink-0" />
            </button>
          )}
        </div>
      ) : (
        <div className="flex items-center justify-between gap-2 px-3.5 py-2.5 text-xs text-muted-foreground">
          <span className="truncate font-mono">
            {rawPaths.slice(0, 4).join(", ")}
          </span>
          <button
            type="button"
            onClick={() => onOpenDiffSheet({ section: "diff" })}
            className="inline-flex shrink-0 items-center gap-1 font-medium text-foreground-secondary hover:text-foreground cursor-pointer"
          >
            <span>{tr("nav.diff")}</span>
            <ArrowRight className="size-3" />
          </button>
        </div>
      )}
    </DisclosureSection>
  );
}
