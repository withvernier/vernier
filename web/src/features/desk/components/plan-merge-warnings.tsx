import { AlertTriangle } from "lucide-react";
import type { PlanPreflightWarning } from "@/api/generated/model";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";

export interface PlanMergeWarningsProps {
  warnings?: PlanPreflightWarning[];
  className?: string;
}

function extractScenarioName(message: string): string | null {
  const guillemet = /«([^»]+)»/.exec(message);
  if (guillemet?.[1]?.trim()) return guillemet[1].trim();
  const backtick = /`([^`]+)`/.exec(message);
  if (backtick?.[1]?.trim()) return backtick[1].trim();
  return null;
}

export function PlanMergeWarnings({
  warnings,
  className,
}: PlanMergeWarningsProps) {
  const t = useT();
  if (!warnings?.length) return null;

  return (
    <section
      aria-label={t("sheet.planMergeWarningsAria")}
      data-plan-merge-warnings="true"
      className={cn(
        "space-y-2 rounded-xl border border-warning-border bg-warning-bg/65 px-3.5 py-2.5 text-[12px] text-warning-fg",
        className,
      )}
    >
      <div className="flex items-center gap-1.5 font-semibold text-warning-fg">
        <AlertTriangle className="size-3.5 shrink-0" aria-hidden="true" />
        <h3>{t("sheet.planMergeWarningsTitle")}</h3>
      </div>
      <ul className="space-y-2">
        {warnings.map(({ part, path, message, suggestion, candidates }) => {
          const scenarioName = extractScenarioName(message);
          const candidateList = (candidates ?? []).filter((c) => c.trim());
          return (
            <li
              key={JSON.stringify([part, path, message, suggestion])}
              className="min-w-0 space-y-1"
            >
              {(part || scenarioName) && (
                <div className="flex flex-wrap items-center gap-1.5">
                  {part ? (
                    <span className="inline-flex rounded border border-warning-border/80 bg-surface/85 px-1.5 py-0.5 font-mono text-[10.5px] font-semibold text-warning-fg">
                      {part}
                    </span>
                  ) : null}
                  {scenarioName ? (
                    <code className="inline-flex rounded border border-warning-border/60 bg-surface/85 px-1.5 py-0.5 font-mono text-[11px] text-foreground">
                      {scenarioName}
                    </code>
                  ) : null}
                </div>
              )}
              <p className="leading-snug text-warning-fg [overflow-wrap:anywhere]">
                {message}
              </p>
              {suggestion ? (
                <p className="text-[11.5px] leading-snug text-foreground-secondary [overflow-wrap:anywhere]">
                  {suggestion}
                </p>
              ) : null}
              {candidateList.length > 0 ? (
                <div className="flex flex-wrap items-center gap-1 pt-0.5">
                  {candidateList.map((cand) => (
                    <code
                      key={cand}
                      className="rounded border border-warning-border/60 bg-surface/85 px-1.5 py-0.5 font-mono text-[11px] text-foreground"
                    >
                      {cand}
                    </code>
                  ))}
                </div>
              ) : null}
              {path ? (
                <code className="inline-block max-w-full break-all rounded border border-warning-border/60 bg-surface/85 px-1.5 py-0.5 font-mono text-[11px] text-foreground">
                  {path}
                </code>
              ) : null}
            </li>
          );
        })}
      </ul>
    </section>
  );
}
