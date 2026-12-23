import { Badge } from "@/components/ui/badge";
import { MarkdownProse } from "@/components/ui/markdown";
import { PlanRowItems } from "@/components/ui/plan-row-items";
import { cn } from "@/lib/cn";
import type { ParsedPlanRow } from "@/lib/plan-rows";

export function PlanRowsView({
  rows,
  title = "Части плана",
  badge,
  badgeVariant = "info",
  hideHeader = false,
  className,
}: {
  rows: ParsedPlanRow[];
  title?: string;
  badge?: string;
  badgeVariant?: "info" | "success" | "warning" | "outline";
  hideHeader?: boolean;
  className?: string;
}) {
  return (
    <div data-slot="plan-rows" className={cn("min-w-0 space-y-3", className)}>
      {!hideHeader && (
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-2 min-w-0">
            <span className="text-[11px] font-semibold uppercase tracking-[0.06em] text-muted-foreground">
              {title}
            </span>
            {badge && (
              <Badge
                variant={badgeVariant}
                className="h-auto max-w-full whitespace-normal px-1.5 py-0.5 text-left text-[10.5px] leading-4 [overflow-wrap:anywhere]"
              >
                {badge}
              </Badge>
            )}
          </div>
          <Badge variant="outline" mono className="px-1.5 py-0 text-[10.5px]">
            {rows.length}
          </Badge>
        </div>
      )}

      <PlanRowItems
        rows={rows}
        renderText={(text) => (
          <MarkdownProse
            content={text}
            stripFrontmatter={false}
            className="text-[13px] leading-[1.6]"
          />
        )}
      />
    </div>
  );
}
