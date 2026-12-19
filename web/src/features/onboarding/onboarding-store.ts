import { create } from "zustand";
import type { OnboardingStatusResponse } from "@/api/generated/model";

export interface MacosCLIInstallBridgeStatus {
  ok: boolean;
  action: "status" | "install";
  installed: boolean;
  cli_path?: string;
  agent_path?: string;
  bin_dir?: string;
  can_install?: boolean;
  from_dmg?: boolean;
  message?: string;
  error?: string;
}

interface OnboardingUIState {
  manualOpen: boolean;
  autoClosedRepos: Record<string, boolean>;
  skillsChipDismissed: boolean;
  cliInstalling: boolean;
  cliBridgeStatus: MacosCLIInstallBridgeStatus | null;
  openModal: () => void;
  closeModal: (repoKey?: string) => void;
  toggleModal: () => void;
  dismissSkillsChip: () => void;
  resetSkillsChip: () => void;
  setCliInstalling: (installing: boolean) => void;
  setCliBridgeStatus: (status: MacosCLIInstallBridgeStatus | null) => void;
}

export const useOnboardingUIStore = create<OnboardingUIState>((set) => ({
  manualOpen: false,
  autoClosedRepos: {},
  skillsChipDismissed: false,
  cliInstalling: false,
  cliBridgeStatus: null,
  openModal: () => set({ manualOpen: true }),
  closeModal: (repoKey) =>
    set((state) => ({
      manualOpen: false,
      autoClosedRepos: repoKey
        ? { ...state.autoClosedRepos, [repoKey]: true }
        : state.autoClosedRepos,
    })),
  toggleModal: () => set((state) => ({ manualOpen: !state.manualOpen })),
  dismissSkillsChip: () => set({ skillsChipDismissed: true }),
  resetSkillsChip: () => set({ skillsChipDismissed: false }),
  setCliInstalling: (cliInstalling) => set({ cliInstalling }),
  setCliBridgeStatus: (cliBridgeStatus) =>
    set({ cliBridgeStatus, cliInstalling: false }),
}));

export function openOnboardingModal(): void {
  useOnboardingUIStore.getState().openModal();
}

export function closeOnboardingModal(repoKey?: string): void {
  useOnboardingUIStore.getState().closeModal(repoKey);
}

export function toggleOnboardingModal(): void {
  useOnboardingUIStore.getState().toggleModal();
}

export function onboardingRepoKey(status?: OnboardingStatusResponse | null): string {
  if (!status) return "";
  return status.repo.repo_path || status.repo.repo_name || (status.repo.is_demo ? "demo" : "default");
}

/**
 * Auto-show onboarding only when live mode detects a non-demo, non-dismissed
 * repository or environment that actually needs setup. Ready/initialized repos
 * like vernier itself are never interrupted.
 */
export function shouldAutoShowOnboarding(
  status: OnboardingStatusResponse | null | undefined,
  options: {
    dataMode: "live" | "demo";
    liveReady: boolean;
    autoClosedRepos?: Record<string, boolean>;
  },
): boolean {
  if (options.dataMode !== "live" || !options.liveReady || !status) {
    return false;
  }
  if (status.ready || status.repo.is_demo || status.repo.dismissed) {
    return false;
  }
  if (!status.needs_onboarding) {
    return false;
  }
  const key = onboardingRepoKey(status);
  if (key && options.autoClosedRepos?.[key]) {
    return false;
  }
  return true;
}

/**
 * Show the compact dismissible skills-drift chip only when onboarding itself
 * is not needed (repo is ready or dismissed), skills are installed, and drift
 * was detected.
 */
export function shouldShowSkillsDriftChip(
  status: OnboardingStatusResponse | null | undefined,
  dismissedInSession: boolean,
): boolean {
  if (!status || dismissedInSession) return false;
  if (status.needs_onboarding) return false;
  return Boolean(status.skills.skills_installed && status.skills.skills_drifted);
}

type WebkitCLIWindow = {
  webkit?: {
    messageHandlers?: {
      vernierInstallCLI?: {
        postMessage: (payload: "install" | "status" | { action: "install" | "status" }) => void;
      };
    };
  };
};

export function hasMacosCLIInstallBridge(): boolean {
  if (typeof window === "undefined") return false;
  const wk = (window as unknown as WebkitCLIWindow).webkit;
  return typeof wk?.messageHandlers?.vernierInstallCLI?.postMessage === "function";
}

export function requestMacosCLIInstall(): boolean {
  if (!hasMacosCLIInstallBridge()) return false;
  const wk = (window as unknown as WebkitCLIWindow).webkit;
  try {
    useOnboardingUIStore.getState().setCliInstalling(true);
    wk?.messageHandlers?.vernierInstallCLI?.postMessage("install");
    return true;
  } catch {
    useOnboardingUIStore.getState().setCliInstalling(false);
    return false;
  }
}

export function requestMacosCLIStatus(): boolean {
  if (!hasMacosCLIInstallBridge()) return false;
  const wk = (window as unknown as WebkitCLIWindow).webkit;
  try {
    wk?.messageHandlers?.vernierInstallCLI?.postMessage("status");
    return true;
  } catch {
    return false;
  }
}

export function parseMacosCLIInstallBridgeStatus(
  raw: unknown,
): MacosCLIInstallBridgeStatus | null {
  if (!raw || typeof raw !== "object") return null;
  const obj = raw as Record<string, unknown>;
  const detail =
    obj.detail && typeof obj.detail === "object"
      ? (obj.detail as Record<string, unknown>)
      : obj;
  if (typeof detail.ok !== "boolean" || typeof detail.installed !== "boolean") {
    return null;
  }
  const action = detail.action === "install" ? "install" : "status";
  return {
    ok: detail.ok,
    action,
    installed: detail.installed,
    cli_path: typeof detail.cli_path === "string" ? detail.cli_path : undefined,
    agent_path: typeof detail.agent_path === "string" ? detail.agent_path : undefined,
    bin_dir: typeof detail.bin_dir === "string" ? detail.bin_dir : undefined,
    can_install: typeof detail.can_install === "boolean" ? detail.can_install : undefined,
    from_dmg: typeof detail.from_dmg === "boolean" ? detail.from_dmg : undefined,
    message: typeof detail.message === "string" ? detail.message : undefined,
    error: typeof detail.error === "string" ? detail.error : undefined,
  };
}
