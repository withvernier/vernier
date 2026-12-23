import { useQueryClient } from "@tanstack/react-query";
import { Sparkles, X } from "lucide-react";
import * as React from "react";
import { toast } from "sonner";
import {
  getGetOnboardingStatusQueryKey,
  useGetOnboardingStatus,
  usePostOnboardingSetupSkills,
} from "@/api/generated/desk";
import { useT } from "@/lib/i18n";
import { shouldShowSkillsDriftChip, useOnboardingUIStore } from "./onboarding-store";

export function OnboardingSkillsDriftChip({ enabled }: { enabled: boolean }) {
  const t = useT();
  const queryClient = useQueryClient();
  const statusQueryKey = React.useMemo(() => getGetOnboardingStatusQueryKey(), []);
  const dismissed = useOnboardingUIStore((s) => s.skillsChipDismissed);
  const dismissChip = useOnboardingUIStore((s) => s.dismissSkillsChip);
  const resetChip = useOnboardingUIStore((s) => s.resetSkillsChip);

  const statusQuery = useGetOnboardingStatus({
    query: {
      enabled,
      staleTime: 15_000,
      refetchOnWindowFocus: false,
      retry: false,
    },
  });

  const syncMutation = usePostOnboardingSetupSkills({
    mutation: {
      onSuccess: (res) => {
        queryClient.setQueryData(statusQueryKey, res.status);
        if (!res.status.skills.skills_drifted) {
          resetChip();
        }
        toast.success(
          t("onboarding.setupSkillsDone", {
            written: res.written_count,
            action: res.runners_action,
          }),
        );
      },
      onError: () => {
        toast.error(t("onboarding.loadError"));
      },
    },
  });

  if (!enabled || !shouldShowSkillsDriftChip(statusQuery.data, dismissed)) {
    return null;
  }

  return (
    <div
      data-onboarding-skills-drift-chip="true"
      className="desk-glass-island pointer-events-auto inline-flex h-[32px] shrink-0 items-center gap-1.5 rounded-xl border border-warning-border/80 bg-warning-bg/75 px-2 text-[11px] text-warning-fg"
    >
      <Sparkles className="size-3 shrink-0" />
      <span className="hidden lg:inline font-medium">{t("onboarding.skillsDriftChip")}</span>
      <button
        type="button"
        disabled={syncMutation.isPending}
        data-onboarding-skills-drift-sync="true"
        onClick={() =>
          syncMutation.mutate({ data: { force: true, seed_runners: false } })
        }
        className="rounded-md bg-surface/85 px-1.5 py-0.5 text-[10.5px] font-semibold text-foreground hover:bg-surface transition-colors cursor-pointer disabled:opacity-60"
      >
        {syncMutation.isPending
          ? t("onboarding.skillsDriftSyncing")
          : t("onboarding.skillsDriftAction")}
      </button>
      <button
        type="button"
        aria-label={t("onboarding.skillsDriftDismissAria")}
        data-onboarding-skills-drift-dismiss="true"
        onClick={dismissChip}
        className="rounded p-0.5 text-warning-fg/80 hover:text-warning-fg transition-colors cursor-pointer"
      >
        <X className="size-3" />
      </button>
    </div>
  );
}
