import { type QueryKey, useQueryClient } from "@tanstack/react-query";
import * as React from "react";
import { toast } from "sonner";
import {
  getGetOnboardingStatusQueryKey,
  useGetOnboardingStatus,
  usePostOnboardingDismiss,
  usePostOnboardingInitRepo,
  usePostOnboardingPrepareProject,
  usePostOnboardingSetupSkills,
} from "@/api/generated/desk";
import type {
  OnboardingInitRepoRequest,
  OnboardingInitRepoResponse,
  OnboardingPrepareProjectResponse,
  OnboardingSetupSkillsRequest,
  OnboardingSetupSkillsResponse,
  OnboardingStatusResponse,
} from "@/api/generated/model";
import { DeskApiError } from "@/api/mutator";
import {
  type ControlLevel,
  resolveEffectiveControlLevel,
  useCoordinatorAutonomy,
} from "@/features/coordinator/autonomy-api";
import { t } from "@/lib/i18n";
import {
  hasMacosCLIInstallBridge,
  parseMacosCLIInstallBridgeStatus,
  requestMacosCLIStatus,
  useOnboardingUIStore,
} from "./onboarding-store";

export type OnboardingControlLevel = "a0" | "a1" | "a2" | "a3" | "a4";

function normalizeOnboardingControlLevel(raw?: string | null): OnboardingControlLevel {
  const val = (raw ?? "").trim().toLowerCase();
  if (val === "a1") return "a1";
  if (val === "a2") return "a2";
  if (val === "a3") return "a3";
  if (val === "a4") return "a4";
  return "a0";
}

function errorMessage(err: unknown): string {
  if (err instanceof DeskApiError) return err.detail || err.message;
  if (err instanceof Error) return err.message;
  return t("onboarding.loadError");
}

function useMacosCLIStatusBridge(enabled: boolean, statusQueryKey: QueryKey) {
  const queryClient = useQueryClient();
  const setCliBridgeStatus = useOnboardingUIStore((s) => s.setCliBridgeStatus);

  React.useEffect(() => {
    if (!enabled || !hasMacosCLIInstallBridge()) return;
    const handleNativeCLIStatus = (raw: unknown) => {
      const parsed = parseMacosCLIInstallBridgeStatus(raw);
      if (!parsed) return;
      setCliBridgeStatus(parsed);
      if (parsed.action !== "install") return;
      if (parsed.ok) {
        toast.success(
          parsed.message ||
            t("onboarding.cliInstallSuccess", { path: parsed.bin_dir || "~/.local/bin" }),
        );
        void queryClient.invalidateQueries({ queryKey: statusQueryKey });
      } else if (parsed.error) {
        toast.error(parsed.error);
      }
    };
    const onCustomEvent = (event: Event) => handleNativeCLIStatus(event);
    window.__vernierNativeCLIStatus = handleNativeCLIStatus;
    window.addEventListener("vernierCLIStatus", onCustomEvent);
    requestMacosCLIStatus();
    return () => {
      delete window.__vernierNativeCLIStatus;
      window.removeEventListener("vernierCLIStatus", onCustomEvent);
    };
  }, [enabled, queryClient, setCliBridgeStatus, statusQueryKey]);
}

function useOnboardingMutations(
  syncStatusCache: (next: OnboardingStatusResponse | undefined) => void,
  onRefreshDesk?: () => void,
) {
  const [lastSkillsResult, setLastSkillsResult] =
    React.useState<OnboardingSetupSkillsResponse | null>(null);
  const [dryRunPreview, setDryRunPreview] =
    React.useState<OnboardingInitRepoResponse | null>(null);
  const [dryRunSignature, setDryRunSignature] = React.useState("");
  const [lastInitApplied, setLastInitApplied] =
    React.useState<OnboardingInitRepoResponse | null>(null);
  const [lastPrepareResult, setLastPrepareResult] =
    React.useState<OnboardingPrepareProjectResponse | null>(null);

  const setupSkillsMutation = usePostOnboardingSetupSkills({
    mutation: {
      onSuccess: (res) => {
        setLastSkillsResult(res);
        syncStatusCache(res.status);
        toast.success(
          t("onboarding.setupSkillsDone", {
            written: res.written_count,
            action: res.runners_action,
          }),
        );
      },
      onError: (err) => toast.error(errorMessage(err)),
    },
  });

  const initRepoMutation = usePostOnboardingInitRepo({
    mutation: {
      onSuccess: (res) => {
        if (res.dry_run) {
          setDryRunPreview(res);
          return;
        }
        setLastInitApplied(res);
        setDryRunPreview(null);
        setDryRunSignature("");
        syncStatusCache(res.status);
        onRefreshDesk?.();
        toast.success(
          t("onboarding.repoAppliedSummary", {
            created: (res.created_files ?? []).length,
            updated: (res.updated_files ?? []).length,
          }),
        );
      },
      onError: (err) => toast.error(errorMessage(err)),
    },
  });

  const prepareMutation = usePostOnboardingPrepareProject({
    mutation: {
      onSuccess: (res) => {
        setLastPrepareResult(res);
        syncStatusCache(res.status_snapshot);
        onRefreshDesk?.();
        toast.success(
          t("onboarding.prepareCreatedNote", {
            key: res.task_key,
            count: (res.parts ?? []).length,
          }),
        );
      },
      onError: (err) => toast.error(errorMessage(err)),
    },
  });

  const dismissMutation = usePostOnboardingDismiss({
    mutation: {
      onSuccess: (res) => syncStatusCache(res.status),
      onError: (err) => toast.error(errorMessage(err)),
    },
  });

  return {
    setupSkillsMutation,
    initRepoMutation,
    prepareMutation,
    dismissMutation,
    lastSkillsResult,
    dryRunPreview,
    dryRunSignature,
    setDryRunSignature,
    setDryRunPreview,
    lastInitApplied,
    lastPrepareResult,
  };
}

export function useOnboarding(options: {
  enabled: boolean;
  onRefreshDesk?: () => void;
}) {
  const { enabled, onRefreshDesk } = options;
  const queryClient = useQueryClient();
  const statusQueryKey = React.useMemo(() => getGetOnboardingStatusQueryKey(), []);
  const resetSkillsChip = useOnboardingUIStore((s) => s.resetSkillsChip);

  const statusQuery = useGetOnboardingStatus({
    query: {
      enabled,
      staleTime: 15_000,
      refetchOnWindowFocus: false,
      retry: false,
    },
  });

  const autonomyCtl = useCoordinatorAutonomy(enabled);

  const syncStatusCache = React.useCallback(
    (next: OnboardingStatusResponse | undefined) => {
      if (!next) return;
      queryClient.setQueryData(statusQueryKey, next);
      if (!next.skills.skills_drifted) resetSkillsChip();
    },
    [queryClient, resetSkillsChip, statusQueryKey],
  );

  useMacosCLIStatusBridge(enabled, statusQueryKey);
  const m = useOnboardingMutations(syncStatusCache, onRefreshDesk);

  const currentControlLevel: OnboardingControlLevel = React.useMemo(() => {
    if (autonomyCtl.autonomy) {
      return normalizeOnboardingControlLevel(
        resolveEffectiveControlLevel(autonomyCtl.autonomy),
      );
    }
    return normalizeOnboardingControlLevel(statusQuery.data?.control_level);
  }, [autonomyCtl.autonomy, statusQuery.data?.control_level]);

  const setControlLevel = React.useCallback(
    async (level: OnboardingControlLevel) => {
      const ok = await autonomyCtl.setControlLevel(level as ControlLevel);
      if (ok) void queryClient.invalidateQueries({ queryKey: statusQueryKey });
      return ok;
    },
    [autonomyCtl, queryClient, statusQueryKey],
  );

  return {
    status: statusQuery.data ?? null,
    isLoading: statusQuery.isLoading,
    isFetching: statusQuery.isFetching,
    isError: statusQuery.isError,
    refresh: () => statusQuery.refetch(),
    currentControlLevel,
    controlLevelBusy: Boolean(autonomyCtl.busyAction),
    setControlLevel,
    setupSkills: (req: OnboardingSetupSkillsRequest) =>
      m.setupSkillsMutation.mutateAsync({ data: req }),
    setupSkillsPending: m.setupSkillsMutation.isPending,
    lastSkillsResult: m.lastSkillsResult,
    previewInitRepo: async (
      req: Omit<OnboardingInitRepoRequest, "dry_run">,
      signature: string,
    ) => {
      const res = await m.initRepoMutation.mutateAsync({
        data: { ...req, dry_run: true },
      });
      m.setDryRunSignature(signature);
      return res;
    },
    applyInitRepo: (req: Omit<OnboardingInitRepoRequest, "dry_run">) =>
      m.initRepoMutation.mutateAsync({ data: { ...req, dry_run: false } }),
    invalidateDryRun: () => {
      m.setDryRunPreview(null);
      m.setDryRunSignature("");
    },
    initRepoPending: m.initRepoMutation.isPending,
    dryRunPreview: m.dryRunPreview,
    dryRunSignature: m.dryRunSignature,
    lastInitApplied: m.lastInitApplied,
    prepareProject: (title?: string) =>
      m.prepareMutation.mutateAsync({ data: title ? { title } : {} }),
    preparePending: m.prepareMutation.isPending,
    lastPrepareResult: m.lastPrepareResult,
    setDismissed: (dismissed: boolean) =>
      m.dismissMutation.mutateAsync({ data: { dismissed } }),
    dismissPending: m.dismissMutation.isPending,
  };
}
