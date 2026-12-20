import { ArrowUpRight, ListChecks, PlayCircle } from "lucide-react";
import * as React from "react";
import type {
  OnboardingPrepareProjectResponse,
  OnboardingStatusResponse,
} from "@/api/generated/model";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { CopyChip } from "@/components/ui/copy-chip";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";

export interface OnboardingQuickstartSectionProps {
  status: OnboardingStatusResponse;
  preparePending: boolean;
  lastPrepareResult: OnboardingPrepareProjectResponse | null;
  onPrepareProject: () => Promise<unknown> | void;
  onOpenDemo: () => void;
  onOpenTask: (taskKey: string) => void;
  defaultOpen?: boolean;
}

function OnboardingDemoCard({ onOpenDemo }: { onOpenDemo: () => void }) {
  const t = useT();
  return (
    <section
      data-onboarding-demo-row="true"
      className="flex flex-col justify-between gap-4 rounded-xl border border-border/60 bg-surface-subtle/35 p-4"
    >
      <div className="space-y-2.5">
        <div className="flex items-start gap-2 text-[13px] font-semibold leading-snug text-foreground">
          <PlayCircle className="mt-0.5 size-4 shrink-0 text-info-fg" />
          <span>{t("onboarding.demoTitle")}</span>
        </div>
        <p className="text-[12px] leading-relaxed text-muted-foreground">
          {t("onboarding.demoDesc")}
        </p>
        <div className="pt-0.5">
          <CopyChip value="vrn demo --open" />
        </div>
      </div>

      <Button
        variant="outline"
        size="sm"
        className="w-full"
        data-onboarding-open-demo="true"
        onClick={onOpenDemo}
      >
        <PlayCircle className="size-3.5" />
        <span>{t("onboarding.demoOpenBtn")}</span>
      </Button>
    </section>
  );
}

function OnboardingPrepareProjectCard({
  taskExists,
  taskKey,
  taskStatus,
  parts,
  preparePending,
  onPrepareProject,
  onOpenTask,
}: {
  taskExists: boolean;
  taskKey: string;
  taskStatus: string;
  parts: NonNullable<OnboardingPrepareProjectResponse["parts"]>;
  preparePending: boolean;
  onPrepareProject: () => Promise<unknown> | void;
  onOpenTask: (taskKey: string) => void;
}) {
  const t = useT();
  return (
    <section
      data-onboarding-prepare-row="true"
      className="flex flex-col justify-between gap-4 rounded-xl border border-border/60 bg-surface-subtle/35 p-4"
    >
      <div className="space-y-2.5">
        <div className="flex items-start justify-between gap-2">
          <span className="inline-flex items-start gap-2 text-[13px] font-semibold leading-snug text-foreground">
            <ListChecks className="mt-0.5 size-4 shrink-0 text-success-fg" />
            <span>{t("onboarding.prepareTitle")}</span>
          </span>
          {taskExists && taskKey && (
            <Badge variant="success" mono className="shrink-0">
              {taskKey}
            </Badge>
          )}
        </div>

        <p className="text-[12px] leading-relaxed text-muted-foreground">
          {t("onboarding.prepareDesc")}
        </p>

        {taskExists && taskKey && (
          <p className="text-[11.5px] leading-snug text-foreground-secondary">
            {t("onboarding.prepareExistingNote", {
              key: taskKey,
              status: taskStatus,
            })}
          </p>
        )}

        {parts.length > 0 && (
          <div className="divide-y divide-border/45 border-t border-border/45 pt-1">
            {parts.map((part) => (
              <div
                key={part.key}
                className="flex items-start gap-2 py-1.5 text-[11.5px]"
              >
                <span className="shrink-0 font-mono font-semibold text-foreground">
                  {part.key}
                </span>
                <span className="text-foreground-secondary">{part.text}</span>
              </div>
            ))}
          </div>
        )}
      </div>

      {taskExists && taskKey ? (
        <Button
          variant="primary"
          size="sm"
          className="w-full"
          data-onboarding-open-task={taskKey}
          onClick={() => onOpenTask(taskKey)}
        >
          <span>{t("onboarding.prepareOpenTaskBtn", { key: taskKey })}</span>
          <ArrowUpRight className="size-3.5" />
        </Button>
      ) : (
        <Button
          variant="secondary"
          size="sm"
          className="w-full"
          disabled={preparePending}
          data-onboarding-prepare-project="true"
          onClick={() => void onPrepareProject()}
        >
          <ListChecks className="size-3.5" />
          <span>
            {preparePending
              ? t("onboarding.prepareCreating")
              : t("onboarding.prepareCreateBtn")}
          </span>
        </Button>
      )}
    </section>
  );
}

export function OnboardingQuickstartSection({
  status,
  preparePending,
  lastPrepareResult,
  onPrepareProject,
  onOpenDemo,
  onOpenTask,
}: OnboardingQuickstartSectionProps) {
  const taskExists = status.prepare_task.exists || Boolean(lastPrepareResult?.task_key);
  const taskKey = status.prepare_task.task_key || lastPrepareResult?.task_key || "";
  const taskStatus = status.prepare_task.status || lastPrepareResult?.status || "open";
  const parts = lastPrepareResult?.parts ?? [];

  return (
    <div
      data-testid="onboarding-quickstart-section"
      className={cn(
        "grid gap-3.5",
        parts.length > 0 ? "grid-cols-1" : "grid-cols-1 sm:grid-cols-2",
      )}
    >
      <OnboardingDemoCard onOpenDemo={onOpenDemo} />
      <OnboardingPrepareProjectCard
        taskExists={taskExists}
        taskKey={taskKey}
        taskStatus={taskStatus}
        parts={parts}
        preparePending={preparePending}
        onPrepareProject={onPrepareProject}
        onOpenTask={onOpenTask}
      />
    </div>
  );
}
