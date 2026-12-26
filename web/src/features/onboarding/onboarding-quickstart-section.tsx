import { ArrowRight, ArrowUpRight, ListChecks, PlayCircle, Sparkles } from "lucide-react";
import * as React from "react";
import type {
  OnboardingPrepareProjectResponse,
  OnboardingStatusResponse,
} from "@/api/generated/model";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { CopyChip } from "@/components/ui/copy-chip";
import { cn } from "@/lib/cn";
import { getLocale, type Locale, useT } from "@/lib/i18n";

export interface OnboardingQuickstartActionsContextValue {
  onStartPairMode?: () => void;
}

export const OnboardingQuickstartActionsContext =
  React.createContext<OnboardingQuickstartActionsContextValue>({});

export interface OnboardingQuickstartSectionProps {
  status: OnboardingStatusResponse;
  preparePending: boolean;
  lastPrepareResult: OnboardingPrepareProjectResponse | null;
  onPrepareProject: () => Promise<unknown> | void;
  onOpenDemo: () => void;
  onOpenTask: (taskKey: string) => void;
  onStartPairMode?: () => void;
  defaultOpen?: boolean;
}

interface Day1QuickstartCopy {
  badge: string;
  title: string;
  description: string;
  startBtn: string;
  startRepoBtn: (repoName: string) => string;
  growthNote: string;
  optionalHeading: string;
}

const DAY1_QUICKSTART_COPY: Partial<Record<Locale, Day1QuickstartCopy>> = {
  ru: {
    badge: "Быстрый старт · День 1",
    title: "Открыть проект и начать первую задачу в парном режиме",
    description:
      "Без обязательной настройки схем на старте: откройте проект, поставьте первую задачу и работайте с агентом шаг за шагом. C4, ADR, OpenSpec и параллельные волны подключатся спокойно позже — по мере роста проекта.",
    startBtn: "Открыть проект в парном режиме",
    startRepoBtn: (repo) => `Открыть ${repo} в парном режиме`,
    growthNote:
      "По мере роста проекта: парный режим -> параллельные волны -> спецификации и команда",
    optionalHeading: "Дополнительно · когда будете готовы",
  },
  en: {
    badge: "Fast path · Day 1",
    title: "Open project and start your first task in pair mode",
    description:
      "No upfront spec ceremony required: open your project, start your first task, and pair with an agent step by step. C4 maps, ADRs, OpenSpec, and parallel waves unlock calmly later as your project grows.",
    startBtn: "Open project in pair mode",
    startRepoBtn: (repo) => `Open ${repo} in pair mode`,
    growthNote:
      "Organic growth path: pair mode -> parallel waves -> specs & team",
    optionalHeading: "Optional · whenever you are ready",
  },
};

function getDay1QuickstartCopy(): Day1QuickstartCopy {
  const locale = getLocale();
  return DAY1_QUICKSTART_COPY[locale] ?? DAY1_QUICKSTART_COPY.en!;
}

function OnboardingDay1PairCard({
  repoName,
  isDemo,
  taskExists,
  taskKey,
  onStartPairMode,
  onOpenTask,
}: {
  repoName: string;
  isDemo: boolean;
  taskExists: boolean;
  taskKey: string;
  onStartPairMode?: () => void;
  onOpenTask: (taskKey: string) => void;
}) {
  const t = useT();
  const copy = getDay1QuickstartCopy();
  const actionLabel =
    taskExists && taskKey
      ? t("onboarding.prepareOpenTaskBtn", { key: taskKey })
      : !isDemo && repoName
        ? copy.startRepoBtn(repoName)
        : copy.startBtn;

  return (
    <section
      data-onboarding-day1-pair-card="true"
      className="flex flex-col justify-between gap-3.5 rounded-xl border border-foreground/20 bg-surface p-4 shadow-2xs"
    >
      <div className="space-y-2">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="inline-flex items-start gap-2 text-[13.5px] font-semibold leading-snug text-foreground">
            <Sparkles className="mt-0.5 size-4 shrink-0 text-success-fg" />
            <span>{copy.title}</span>
          </span>
          <Badge variant="success" className="shrink-0">
            {copy.badge}
          </Badge>
        </div>

        <p className="text-[12px] leading-relaxed text-foreground-secondary">
          {copy.description}
        </p>

        <p
          data-onboarding-growth-note="true"
          className="text-[11px] leading-snug text-muted-foreground"
        >
          {copy.growthNote}
        </p>
      </div>

      <div className="flex flex-wrap items-center justify-end gap-2 pt-0.5">
        <Button
          variant="primary"
          size="sm"
          data-onboarding-start-first-task="true"
          onClick={() => {
            if (taskExists && taskKey) {
              onOpenTask(taskKey);
            } else {
              onStartPairMode?.();
            }
          }}
        >
          <span>{actionLabel}</span>
          <ArrowRight className="size-3.5" />
        </Button>
      </div>
    </section>
  );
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
  onStartPairMode,
}: OnboardingQuickstartSectionProps) {
  useT();
  const ctxActions = React.useContext(OnboardingQuickstartActionsContext);
  const copy = getDay1QuickstartCopy();
  const taskExists = status.prepare_task.exists || Boolean(lastPrepareResult?.task_key);
  const taskKey = status.prepare_task.task_key || lastPrepareResult?.task_key || "";
  const taskStatus = status.prepare_task.status || lastPrepareResult?.status || "open";
  const parts = lastPrepareResult?.parts ?? [];
  const handleStartPairMode = onStartPairMode ?? ctxActions.onStartPairMode;

  return (
    <div data-testid="onboarding-quickstart-section" className="space-y-4">
      <OnboardingDay1PairCard
        repoName={status.repo.repo_name}
        isDemo={status.repo.is_demo}
        taskExists={taskExists}
        taskKey={taskKey}
        onStartPairMode={handleStartPairMode}
        onOpenTask={onOpenTask}
      />

      <div className="space-y-2">
        <div className="text-[11px] font-medium uppercase tracking-[0.05em] text-muted-foreground">
          {copy.optionalHeading}
        </div>
        <div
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
      </div>
    </div>
  );
}
