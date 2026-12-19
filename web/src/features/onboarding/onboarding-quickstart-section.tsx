import { ArrowUpRight, Compass, ListChecks, PlayCircle } from "lucide-react";
import * as React from "react";
import type {
  OnboardingPrepareProjectResponse,
  OnboardingStatusResponse,
} from "@/api/generated/model";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { CopyChip } from "@/components/ui/copy-chip";
import { DISCLOSURE_ROW_CLASS, DisclosureSection } from "@/components/ui/disclosure-section";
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

export function OnboardingQuickstartSection({
  status,
  preparePending,
  lastPrepareResult,
  onPrepareProject,
  onOpenDemo,
  onOpenTask,
  defaultOpen = true,
}: OnboardingQuickstartSectionProps) {
  const t = useT();
  const taskExists = status.prepare_task.exists || Boolean(lastPrepareResult?.task_key);
  const taskKey = status.prepare_task.task_key || lastPrepareResult?.task_key || "";
  const taskStatus = status.prepare_task.status || lastPrepareResult?.status || "open";
  const parts = lastPrepareResult?.parts ?? [];

  return (
    <DisclosureSection
      title={t("onboarding.stepQuickstartTitle")}
      icon={<Compass className="size-3.5" />}
      defaultOpen={defaultOpen}
      testId="onboarding-quickstart-section"
    >
      <div className={cn(DISCLOSURE_ROW_CLASS, "space-y-2")} data-onboarding-demo-row="true">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="inline-flex items-center gap-1.5 text-[12px] font-medium text-foreground">
            <PlayCircle className="size-3.5 text-info-fg" />
            {t("onboarding.demoTitle")}
          </span>
          <CopyChip value="vrn demo --open" />
        </div>
        <p className="text-[11.5px] leading-relaxed text-muted-foreground">
          {t("onboarding.demoDesc")}
        </p>
        <div>
          <Button
            variant="outline"
            size="xs"
            data-onboarding-open-demo="true"
            onClick={onOpenDemo}
          >
            <PlayCircle className="size-3" />
            {t("onboarding.demoOpenBtn")}
          </Button>
        </div>
      </div>

      <div className={cn(DISCLOSURE_ROW_CLASS, "space-y-2")} data-onboarding-prepare-row="true">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="inline-flex items-center gap-1.5 text-[12px] font-medium text-foreground">
            <ListChecks className="size-3.5 text-success-fg" />
            {t("onboarding.prepareTitle")}
          </span>
          {taskExists && taskKey && (
            <Badge variant="success" mono>
              {taskKey}
            </Badge>
          )}
        </div>

        <p className="text-[11.5px] leading-relaxed text-muted-foreground">
          {t("onboarding.prepareDesc")}
        </p>

        {taskExists && taskKey ? (
          <div className="space-y-2">
            <p className="text-[11.5px] text-foreground-secondary">
              {t("onboarding.prepareExistingNote", {
                key: taskKey,
                status: taskStatus,
              })}
            </p>
            {parts.length > 0 && (
              <div className="divide-y divide-border-subtle/60 rounded-lg bg-surface-subtle/30">
                {parts.map((part) => (
                  <div
                    key={part.key}
                    className="flex items-start gap-2 px-2.5 py-1.5 text-[11px]"
                  >
                    <span className="font-mono font-semibold text-foreground shrink-0">
                      {part.key}
                    </span>
                    <span className="text-foreground-secondary">{part.text}</span>
                  </div>
                ))}
              </div>
            )}
            <Button
              variant="primary"
              size="xs"
              data-onboarding-open-task={taskKey}
              onClick={() => onOpenTask(taskKey)}
            >
              <span>{t("onboarding.prepareOpenTaskBtn", { key: taskKey })}</span>
              <ArrowUpRight className="size-3" />
            </Button>
          </div>
        ) : (
          <div>
            <Button
              variant="secondary"
              size="xs"
              disabled={preparePending}
              data-onboarding-prepare-project="true"
              onClick={() => void onPrepareProject()}
            >
              <ListChecks className="size-3" />
              {preparePending
                ? t("onboarding.prepareCreating")
                : t("onboarding.prepareCreateBtn")}
            </Button>
          </div>
        )}
      </div>
    </DisclosureSection>
  );
}
