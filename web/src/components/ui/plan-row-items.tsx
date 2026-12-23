import * as React from "react";
import {
  AlertTriangle,
  CornerDownRight,
  FolderGit2,
  Link2,
  ShieldCheck,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { CopyChip } from "@/components/ui/copy-chip";
import { cn } from "@/lib/cn";
import { useDeskNav } from "@/lib/nav-graph";
import type { ParsedPlanRow } from "@/lib/plan-rows";
import { isTaskKey } from "@/lib/task-prefix";

type PlanRowTextRenderer = (text: string) => React.ReactNode;

export function PlanRowItems({
  rows,
  renderText,
  muted = false,
}: {
  rows: ParsedPlanRow[];
  renderText?: (text: string) => React.ReactNode;
  muted?: boolean;
}) {
  const nav = useDeskNav();

  return (
    <div className="space-y-2.5">
      {rows.map((row, index) => (
        <PlanRow
          key={index}
          row={row}
          index={index}
          muted={muted}
          renderText={renderText}
          nav={nav}
        />
      ))}
    </div>
  );
}

function PlanRow({
  row,
  index,
  renderText,
  muted,
  nav,
}: {
  row: ParsedPlanRow;
  index: number;
  renderText?: PlanRowTextRenderer;
  muted: boolean;
  nav: ReturnType<typeof useDeskNav>;
}) {
  const hasPaths = Boolean(row.Paths && row.Paths.length > 0);
  const hasDepends = Boolean(row.Depends && row.Depends.length > 0);
  const hasInputs = Boolean(row.Inputs && row.Inputs.length > 0);
  const hasChecks = Boolean(
    row.required_checks && row.required_checks.length > 0,
  );
  const hasMetadata = hasPaths || hasDepends || hasInputs || hasChecks;
  const sourceValue =
    typeof row.Source === "number"
      ? row.Source !== 0
        ? String(row.Source)
        : ""
      : typeof row.Source === "string"
        ? row.Source.trim()
        : "";
  const hasSource = sourceValue !== "" && sourceValue !== "0";

  return (
    <div
      data-slot="plan-row"
      className={cn(
        "min-w-0 rounded-xl border p-3 sm:p-3.5 transition-colors space-y-2.5",
        muted
          ? "border-border-subtle bg-surface-subtle/25"
          : "border-border-subtle bg-surface-subtle/35 hover:border-border",
      )}
    >
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="flex min-w-[170px] flex-1 items-start gap-2.5">
          <span
            className={cn(
              "mt-0.5 inline-flex shrink-0 items-center justify-center rounded-md border px-1.5 py-0.5 font-mono text-[11px] font-semibold leading-4 tabular-nums",
              muted
                ? "border-border-subtle bg-surface-subtle text-muted-foreground"
                : "border-l2-border bg-l2-bg text-l2-fg",
            )}
          >
            R{index + 1}
          </span>
          <div className="min-w-0 flex-1 [overflow-wrap:anywhere]">
            {row.Text ? (
              renderText ? (
                renderText(row.Text)
              ) : (
                <p className="min-w-0 whitespace-pre-wrap text-[13px] leading-[1.6] text-foreground">
                  {row.Text}
                </p>
              )
            ) : (
              <p className="text-[12.5px] italic text-muted-foreground">
                Без описания критерия
              </p>
            )}
          </div>
        </div>

        {(row.Impact || hasSource) && (
          <div className="flex shrink-0 flex-wrap items-center gap-1.5">
            {row.Impact && (
              <Badge variant="warning" className="px-1.5 py-0 text-[10.5px]">
                <AlertTriangle className="size-3" />
                Impact
              </Badge>
            )}
            {hasSource && (
              <Badge
                variant="outline"
                mono
                data-slot="plan-row-source"
                title={`Источник #${sourceValue}`}
                className="px-1.5 py-0 text-[10.5px]"
              >
                Источник #{sourceValue}
              </Badge>
            )}
          </div>
        )}
      </div>

      {hasMetadata && <PlanRowMetadata row={row} nav={nav} />}
    </div>
  );
}

function PlanRowMetadata({
  row,
  nav,
}: {
  row: ParsedPlanRow;
  nav: ReturnType<typeof useDeskNav>;
}) {
  return (
    <div className="flex min-w-0 flex-wrap items-start gap-1.5 border-t border-border-subtle/75 pt-2 @[420px]:pl-8">
      {row.Paths?.map((path, pathIdx) => (
        <CopyChip
          key={`${path}-${pathIdx}`}
          kind="path"
          value={path}
          wrap
          icon={<FolderGit2 className="size-3" />}
        />
      ))}

      {row.Depends?.map((dep, depIdx) => (
        <Badge
          key={`${dep}-${depIdx}`}
          variant="outline"
          mono
          data-slot="plan-row-depend"
          className="h-auto max-w-full whitespace-normal rounded-md px-1.5 py-0.5 text-[11px] leading-4 [overflow-wrap:anywhere]"
        >
          <CornerDownRight className="size-3 shrink-0 text-muted-foreground" />
          <span>Зависит: {dep}</span>
        </Badge>
      ))}

      {row.Inputs?.map((inp, j) => {
        const taskCode = (inp.task ?? "").trim();
        const part = (inp.part ?? "").trim();
        const label = [taskCode, part].filter(Boolean).join(" · ") || "—";
        const isTaskRef = isTaskKey(taskCode);

        if (nav && isTaskRef) {
          const normalizedTaskCode = taskCode.toUpperCase();
          return (
            <button
              key={`${inp.task}-${inp.part}-${j}`}
              type="button"
              data-slot="plan-row-input"
              onClick={(e) => {
                e.stopPropagation();
                nav.openTask(normalizedTaskCode);
              }}
              className="inline-flex max-w-full items-center gap-1 rounded-md border border-info-border bg-info-bg px-1.5 py-0.5 font-mono text-[11px] leading-4 text-info-fg [overflow-wrap:anywhere] transition-colors hover:brightness-95 dark:hover:brightness-110 cursor-pointer"
            >
              <Link2 className="size-3 shrink-0" />
              <span>Вход: {label}</span>
            </button>
          );
        }

        return (
          <span
            key={`${inp.task}-${inp.part}-${j}`}
            data-slot="plan-row-input"
            className="inline-flex max-w-full items-center gap-1 rounded-md border border-info-border bg-info-bg px-1.5 py-0.5 font-mono text-[11px] leading-4 text-info-fg [overflow-wrap:anywhere]"
          >
            <Link2 className="size-3 shrink-0" />
            <span>Вход: {label}</span>
          </span>
        );
      })}

      {row.required_checks?.map((chk, chkIdx) => (
        <Badge
          key={`${chk}-${chkIdx}`}
          variant="success"
          className="h-auto max-w-full whitespace-normal rounded-md px-1.5 py-0.5 text-[11px] leading-4 [overflow-wrap:anywhere]"
        >
          <ShieldCheck className="size-3 shrink-0" />
          <span>{chk}</span>
        </Badge>
      ))}
    </div>
  );
}
