import { Box, CheckCircle2 } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { MarkdownProse } from "@/components/ui/markdown";
import { cn } from "@/lib/cn";
import { ScrollFade } from "@/lib/use-scroll-fade";
import type { classifyAndSortDiffFiles } from "@/lib/vernier-insights";

type AnnotatedDiffFile = ReturnType<typeof classifyAndSortDiffFiles>[number];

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
