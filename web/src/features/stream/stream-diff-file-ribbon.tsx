import { Box, Check, CheckCircle2 } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import type { InlineComment } from "@/components/ui/code-diff";
import { MarkdownProse } from "@/components/ui/markdown";
import { Tooltip } from "@/components/ui/tooltip";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import { ScrollFade } from "@/lib/use-scroll-fade";
import type { classifyAndSortDiffFiles } from "@/lib/vernier-insights";

type AnnotatedDiffFile = ReturnType<typeof classifyAndSortDiffFiles>[number];

function fileNameOnly(path: string): string {
  const idx = path.lastIndexOf("/");
  return idx === -1 ? path : path.slice(idx + 1);
}

export function StreamDiffFileRibbon({
  annotatedFiles,
  viewedFiles,
  viewedCount,
  showAllFileChips,
  codeCommentsByFile,
  onToggleShowAll,
  onScrollToFile,
}: {
  annotatedFiles: AnnotatedDiffFile[];
  viewedFiles: Set<string>;
  viewedCount: number;
  showAllFileChips: boolean;
  codeCommentsByFile: Record<string, InlineComment[]>;
  onToggleShowAll: () => void;
  onScrollToFile: (path: string) => void;
}) {
  const tr = useT();
  if (annotatedFiles.length <= 1) return null;
  return (
    <div className="rounded-xl border border-border-subtle bg-surface/95 px-2.5 py-2 space-y-2">
      <div className="flex items-center justify-between gap-2 text-[11px]">
        <div className="flex items-center gap-2 min-w-0">
          <span className="font-medium text-foreground">Файлы ({annotatedFiles.length})</span>
          <div className="h-1.5 w-14 sm:w-20 overflow-hidden rounded-full bg-surface-subtle">
            <div
              className="h-full rounded-full bg-success-fg transition-[width]"
              style={{ width: `${Math.round((viewedCount / annotatedFiles.length) * 100)}%` }}
            />
          </div>
          <span className="font-mono text-[10px] tabular-nums text-muted-foreground">
            {tr("sheet.diffViewedCount", {
              viewed: viewedCount,
              total: annotatedFiles.length,
            })}
          </span>
          <Tooltip content="Клавиши n / p внутри диффа — переход к следующему или предыдущему файлу">
            <span className="hidden sm:inline-flex items-center gap-0.5 font-mono text-[9.5px] text-muted-foreground/65">
              n / p
            </span>
          </Tooltip>
        </div>
        {annotatedFiles.length > 4 && (
          <button
            type="button"
            onClick={onToggleShowAll}
            className="shrink-0 font-mono text-[10.5px] font-medium text-muted-foreground hover:text-foreground transition-colors cursor-pointer"
          >
            {showAllFileChips ? "В 1 строку ▴" : `Списком (${annotatedFiles.length}) ▾`}
          </button>
        )}
      </div>

      <ScrollFade
        axis="x"
        fadeSize={24}
        disabled={showAllFileChips}
        className={cn(
          "flex gap-1.5",
          showAllFileChips
            ? "flex-wrap"
            : "flex-nowrap overflow-x-auto no-scrollbar pb-0.5",
        )}
      >
        {annotatedFiles.map(({ file: f, bucket, isOutsidePlan, isGenerated }) => {
          const isViewed = viewedFiles.has(f.filePath);
          const cCount = codeCommentsByFile[f.filePath]?.length ?? 0;
          return (
            <button
              key={f.filePath}
              type="button"
              onClick={() => onScrollToFile(f.filePath)}
              title={f.filePath}
              className={cn(
                "inline-flex shrink-0 items-center gap-1.5 rounded-lg border px-2 py-0.5 font-mono text-[11px] transition-colors cursor-pointer",
                isOutsidePlan
                  ? "border-danger-border/80 bg-danger-bg/45 text-danger-fg"
                  : isViewed
                    ? "border-success-border/70 bg-success-bg/40 text-success-fg"
                    : bucket === 1
                      ? "border-warning-border/65 bg-surface-subtle/60 text-foreground hover:border-warning-border"
                      : isGenerated
                        ? "border-border-subtle/70 bg-surface-subtle/30 text-muted-foreground hover:text-foreground"
                        : "border-border-subtle bg-surface-subtle/50 text-foreground hover:border-border hover:bg-surface-subtle",
              )}
            >
              {isOutsidePlan && <span className="font-bold">≠</span>}
              {!isOutsidePlan && isViewed && <Check className="size-3 shrink-0" />}
              <span className="max-w-[160px] sm:max-w-[180px] truncate">
                {fileNameOnly(f.filePath)}
              </span>
              <span className="text-[10px] text-success-fg">+{f.additions}</span>
              {f.deletions > 0 && (
                <span className="text-[10px] text-danger-fg">-{f.deletions}</span>
              )}
              {cCount > 0 && (
                <span className="rounded-full bg-info-bg px-1 text-[9.5px] text-info-fg">
                  {cCount}
                </span>
              )}
            </button>
          );
        })}
      </ScrollFade>
    </div>
  );
}

export function DiffFileCardBadge({
  item,
  onOpenC4Node,
}: {
  item: AnnotatedDiffFile;
  onOpenC4Node?: (nodeId: string) => void;
}) {
  const { file, bucket, bucketLabel, isOutsidePlan, isGenerated, c4Node } = item;
  return (
    <span className="inline-flex items-center gap-1 shrink-0">
      {isOutsidePlan ? (
        <span className="inline-flex items-center rounded-md border border-danger-border/80 bg-danger-bg/65 px-1.5 py-0 font-mono text-[10px] font-semibold text-danger-fg">
          ≠ Вне плана
        </span>
      ) : bucket === 1 || isGenerated ? (
        <span
          className={cn(
            "hidden @[460px]/diffcard:inline-flex items-center rounded-md border px-1.5 py-0 font-mono text-[10px] font-medium",
            bucket === 1
              ? "border-warning-border/70 bg-warning-bg/45 text-warning-fg"
              : "border-border-subtle bg-surface-subtle/60 text-muted-foreground",
          )}
        >
          {bucketLabel}
        </span>
      ) : (
        <Badge variant="outline" mono className="hidden @[460px]/diffcard:inline-flex">
          {file.tag}
        </Badge>
      )}
      {c4Node && (
        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation();
            onOpenC4Node?.(c4Node.id);
          }}
          title={`Открыть C4-лист компонента ${c4Node.id} (${c4Node.label})`}
          className="hidden @[480px]/diffcard:inline-flex items-center gap-1 rounded-md border border-c4-border/70 bg-c4-bg/45 px-1.5 py-0 font-mono text-[10px] font-medium text-c4-fg hover:bg-c4-bg transition-colors cursor-pointer"
        >
          <Box className="size-2.5 shrink-0" />
          {c4Node.id}
        </button>
      )}
    </span>
  );
}

export function DiffScenariosTab({
  scenarios,
}: {
  scenarios: { name: string; requirement?: string; passed: boolean; testRef?: string }[];
}) {
  return (
    <ScrollFade className="min-h-0 flex-1 overflow-y-auto px-5 py-4 pb-28">
      <div className="mx-auto max-w-[740px] space-y-2.5">
        {scenarios.map((s, idx) => (
          <div
            key={`${s.name}-${idx}`}
            className="flex items-start justify-between gap-3 rounded-xl border border-border bg-surface p-3.5 shadow-[0_1px_2px_oklch(0_0_0/3%)]"
          >
            <div className="flex items-start gap-2.5 min-w-0">
              <CheckCircle2
                className={cn(
                  "mt-0.5 size-4 shrink-0",
                  s.passed ? "text-success-fg" : "text-danger-fg",
                )}
              />
              <div className="min-w-0 space-y-0.5">
                <div className="text-[13px] font-medium text-foreground">{s.name}</div>
                <div className="text-[12px] text-muted-foreground">{s.requirement}</div>
                {s.testRef && (
                  <div className="font-mono text-[11px] text-muted-foreground">{s.testRef}</div>
                )}
              </div>
            </div>
            <Badge variant={s.passed ? "success" : "danger"}>
              {s.passed ? "PASS" : "FAIL"}
            </Badge>
          </div>
        ))}
      </div>
    </ScrollFade>
  );
}

export function DiffOpenSpecTab({
  openspecFiles,
}: {
  openspecFiles: { path: string; body: string }[];
}) {
  return (
    <ScrollFade className="min-h-0 flex-1 overflow-y-auto px-5 py-4 pb-28">
      <div className="mx-auto max-w-[740px] space-y-4">
        {openspecFiles.map((f) => (
          <article
            key={f.path}
            className="rounded-2xl border border-border bg-surface p-5 coss-panel space-y-3"
          >
            <div className="flex items-center justify-between border-b border-border-subtle pb-2.5">
              <span className="font-mono text-[12px] font-medium text-foreground">{f.path}</span>
              <Badge variant="outline" mono>
                OpenSpec
              </Badge>
            </div>
            <MarkdownProse content={f.body} />
          </article>
        ))}
      </div>
    </ScrollFade>
  );
}
