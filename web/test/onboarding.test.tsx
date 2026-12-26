import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type {
  OnboardingInitRepoResponse,
  OnboardingPrepareProjectResponse,
  OnboardingSetupSkillsResponse,
  OnboardingStatusResponse,
} from "@/api/generated/model";
import { THEME_PRESET_BY_ID, THEME_PRESETS } from "@/app/theme";
import { dispatchNativeCommand } from "@/app/use-macos-bridge";
import { Dialog } from "@/components/ui/dialog";
import { TooltipProvider } from "@/components/ui/tooltip";
import {
  OnboardingView,
  type OnboardingViewProps,
} from "@/features/onboarding/onboarding-dialog";
import { buildInitSignature } from "@/features/onboarding/onboarding-repo-section";
import {
  hasMacosCLIInstallBridge,
  parseMacosCLIInstallBridgeStatus,
  requestMacosCLIInstall,
  requestMacosCLIStatus,
  shouldAutoShowOnboarding,
  shouldShowSkillsDriftChip,
  useOnboardingUIStore,
} from "@/features/onboarding/onboarding-store";
import { BUNDLED_LOCALES, getLocale, setLocale } from "@/lib/i18n";
import { withWindow } from "./with-window";

const INITIAL_LOCALE = getLocale();

function makeBareStatus(
  overrides?: Partial<OnboardingStatusResponse>,
): OnboardingStatusResponse {
  return {
    ready: false,
    needs_onboarding: true,
    control_level: "a0",
    cli: {
      cli_in_path: false,
      agent_in_path: false,
      install_hint: "Run `vrn setup --install-bin` and add ~/.local/bin to your PATH.",
      platform: "darwin",
    },
    skills: {
      status: "missing",
      skills_installed: false,
      skills_drifted: false,
      tools: [
        {
          tool: "codex",
          status: "missing",
          installed: false,
          drifted: false,
          tool_detected: true,
          path: "/Users/dev/.codex/skills/vernier",
          files_total: 12,
          files_fresh: 0,
          files_drifted: 0,
          files_missing: 12,
        },
        {
          tool: "claude",
          status: "missing",
          installed: false,
          drifted: false,
          tool_detected: true,
          path: "/Users/dev/.claude/skills/vernier",
          files_total: 12,
          files_fresh: 0,
          files_drifted: 0,
          files_missing: 12,
        },
      ],
    },
    runners: {
      config_path: "/Users/dev/.vernier/runners.yaml",
      config_exists: false,
      configured: false,
      detected_count: 2,
      recommended_profile: "codex",
      runners: [
        {
          id: "codex",
          label: "Codex CLI",
          binary: "codex",
          available: true,
          resolved_path: "/usr/local/bin/codex",
          version: "codex 0.14.0",
          configured: false,
          default: false,
          hook_supported: true,
          hook_status: "ready",
        },
        {
          id: "claude",
          label: "Claude Code",
          binary: "claude",
          available: true,
          resolved_path: "/usr/local/bin/claude",
          version: "claude 1.2.3",
          configured: false,
          default: false,
          hook_supported: true,
          hook_status: "ready",
        },
        {
          id: "agy",
          label: "Antigravity CLI",
          binary: "agy",
          available: false,
          configured: false,
          default: false,
          hook_supported: false,
          hook_status: "unsupported",
        },
      ],
    },
    repo: {
      repo_initialized: false,
      is_git_repo: true,
      repo_name: "acme-service",
      repo_path: "/Users/dev/src/acme-service",
      is_demo: false,
      has_vernier_dir: false,
      has_c4_architecture: false,
      has_adrs: false,
      has_openspec: false,
      has_hooks: false,
      detected_languages: ["go", "typescript"],
      detected_components: 4,
      recommended_mode: "local_only",
      needs_onboarding: true,
      dismissed: false,
      shadow_mode: false,
      shadow_knowledge_ready: false,
    },
    prepare_task: {
      exists: false,
      status: "none",
    },
    ...overrides,
  };
}

function makeReadyStatus(): OnboardingStatusResponse {
  const base = makeBareStatus();
  return {
    ...base,
    ready: true,
    needs_onboarding: false,
    cli: {
      cli_in_path: true,
      cli_path: "/Users/dev/.local/bin/vrn",
      agent_in_path: true,
      agent_path: "/Users/dev/.local/bin/vrn-agent",
      platform: "darwin",
    },
    skills: {
      ...base.skills,
      status: "fresh",
      skills_installed: true,
      skills_drifted: false,
    },
    repo: {
      ...base.repo,
      repo_name: "vernier",
      repo_path: "/Users/dev/Projects/vernier",
      repo_initialized: true,
      has_vernier_dir: true,
      has_c4_architecture: true,
      has_adrs: true,
      has_openspec: true,
      has_hooks: true,
      needs_onboarding: false,
    },
  };
}

function makeViewProps(
  overrides?: Partial<OnboardingViewProps>,
): OnboardingViewProps {
  return {
    status: makeBareStatus(),
    isLoading: false,
    isFetching: false,
    isError: false,
    themePreference: "system",
    activeThemePreset: THEME_PRESET_BY_ID.alabaster,
    setThemePreference: () => {},
    controlLevel: "a1",
    controlLevelDisabled: false,
    onSelectControlLevel: () => {},
    hasMacosCLIBridge: false,
    cliInstalling: false,
    cliBridgeStatus: null,
    onInstallMacosCLI: () => {},
    onSetupSkills: () => {},
    setupSkillsPending: false,
    lastSkillsResult: null,
    dryRunPreview: null,
    dryRunSignature: "",
    lastInitApplied: null,
    initRepoPending: false,
    onPreviewInit: () => {},
    onApplyInit: () => {},
    onInvalidateDryRun: () => {},
    preparePending: false,
    lastPrepareResult: null,
    onPrepareProject: () => {},
    dismissPending: false,
    onToggleDismissRepo: () => {},
    onRefresh: () => {},
    onOpenDemo: () => {},
    onOpenTask: () => {},
    onClose: () => {},
    ...overrides,
  };
}

function renderOnboarding(overrides?: Partial<OnboardingViewProps>): string {
  return renderToStaticMarkup(
    React.createElement(
      TooltipProvider,
      null,
      React.createElement(
        Dialog,
        { open: true },
        React.createElement(OnboardingView, makeViewProps(overrides)),
      ),
    ),
  );
}

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
  useOnboardingUIStore.setState({
    manualOpen: false,
    autoClosedRepos: {},
    skillsChipDismissed: false,
    cliInstalling: false,
    cliBridgeStatus: null,
  });
  delete (globalThis as Record<string, unknown>).window;
});

describe("Onboarding visibility gating and non-intrusive dismissal", () => {
  it("never auto-shows on ready initialized repos, demo mode, or dismissed repos", () => {
    const ready = makeReadyStatus();
    expect(
      shouldAutoShowOnboarding(ready, { dataMode: "live", liveReady: true }),
    ).toBe(false);

    const bare = makeBareStatus();
    expect(
      shouldAutoShowOnboarding(bare, { dataMode: "demo", liveReady: true }),
    ).toBe(false);
    expect(
      shouldAutoShowOnboarding(bare, { dataMode: "live", liveReady: false }),
    ).toBe(false);
    expect(
      shouldAutoShowOnboarding(
        makeBareStatus({ repo: { ...bare.repo, is_demo: true } }),
        { dataMode: "live", liveReady: true },
      ),
    ).toBe(false);
    expect(
      shouldAutoShowOnboarding(
        makeBareStatus({ repo: { ...bare.repo, dismissed: true } }),
        { dataMode: "live", liveReady: true },
      ),
    ).toBe(false);
    expect(
      shouldAutoShowOnboarding(bare, {
        dataMode: "live",
        liveReady: true,
        autoClosedRepos: { "/Users/dev/src/acme-service": true },
      }),
    ).toBe(false);

    expect(
      shouldAutoShowOnboarding(bare, { dataMode: "live", liveReady: true }),
    ).toBe(true);
  });

  it("shows compact skills-drift chip only when repo is ready/dismissed and skills drifted", () => {
    const ready = makeReadyStatus();
    expect(shouldShowSkillsDriftChip(ready, false)).toBe(false);

    const driftedReady: OnboardingStatusResponse = {
      ...ready,
      ready: false,
      needs_onboarding: false,
      skills: {
        ...ready.skills,
        status: "drifted",
        skills_installed: true,
        skills_drifted: true,
      },
    };
    expect(shouldShowSkillsDriftChip(driftedReady, false)).toBe(true);
    expect(shouldShowSkillsDriftChip(driftedReady, true)).toBe(false);

    const bareDrifted: OnboardingStatusResponse = {
      ...makeBareStatus(),
      skills: {
        ...makeBareStatus().skills,
        status: "drifted",
        skills_installed: true,
        skills_drifted: true,
      },
    };
    expect(shouldShowSkillsDriftChip(bareDrifted, false)).toBe(false);
  });
});

describe("OnboardingView preferences, ADR-0029 control level, and environment", () => {
  it("renders all 9 locales, all 12 themes, A0/A1/A2 selector, locked A3 invariant, and zero L0-L4 gate terms", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const html = renderOnboarding({ controlLevel: "a2" });

    expect(html).toContain('data-onboarding-view="true"');
    for (const loc of BUNDLED_LOCALES) {
      expect(html).toContain(`data-onboarding-locale="${loc.code}"`);
    }
    expect(html).toContain('data-onboarding-theme="system"');
    for (const preset of THEME_PRESETS) {
      expect(html).toContain(`data-onboarding-theme="${preset.id}"`);
    }
    expect(html).toContain('data-onboarding-preset="manual"');
    expect(html).toContain('data-onboarding-preset="at_desk"');
    expect(html).toContain('data-onboarding-preset-default="true"');
    expect(html).toContain('data-onboarding-preset="night_shift"');
    expect(html).toContain('data-onboarding-auto-stage="manual"');
    expect(html).toContain('data-onboarding-auto-stage="triage"');
    expect(html).toContain('data-onboarding-auto-stage="review"');
    expect(html).toContain('data-onboarding-auto-stage="merge"');
    expect(html).toContain('data-onboarding-max-risk="low"');
    expect(html).toContain('data-onboarding-max-risk="standard"');
    expect(html).toContain('data-onboarding-max-risk="elevated"');
    expect(html).toContain('data-onboarding-max-risk="all"');
    expect(html).toContain('data-onboarding-a0-mandatory="true"');
    expect(html).toContain("A0 machine checks always stay enforced");
    expect(html).not.toMatch(/\bL[0-4]\b/);
  });

  it("renders macOS CLI installer button only when bridge exists and shows runners and skills feedback", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const skillsResult: OnboardingSetupSkillsResponse = {
      ok: true,
      files: [],
      written_count: 14,
      drifted_count: 0,
      runners_path: "/Users/dev/.vernier/runners.yaml",
      runners_action: "seeded",
      seeded_profiles: ["codex", "claude"],
      status: makeReadyStatus(),
    };

    const htmlNoBridge = renderOnboarding({ initialStep: "environment", hasMacosCLIBridge: false });
    expect(htmlNoBridge).not.toContain('data-onboarding-install-cli="true"');
    expect(htmlNoBridge).toContain("vrn setup --install-bin");
    expect(htmlNoBridge).toContain('data-onboarding-runner="codex"');
    expect(htmlNoBridge).toContain('data-onboarding-runner="claude"');
    expect(htmlNoBridge).toContain('data-onboarding-runner="agy"');

    const htmlWithBridge = renderOnboarding({
      initialStep: "environment",
      hasMacosCLIBridge: true,
      cliBridgeStatus: {
        ok: true,
        action: "install",
        installed: false,
        message: "Installed vrn, vrn-agent to ~/.local/bin",
      },
      lastSkillsResult: skillsResult,
    });
    expect(htmlWithBridge).toContain('data-onboarding-install-cli="true"');
    expect(htmlWithBridge).toContain('data-onboarding-cli-feedback="ok"');
    expect(htmlWithBridge).toContain('data-onboarding-skills-result="true"');
    expect(htmlWithBridge).toContain("Synced 14 files");
  });
});

describe("OnboardingView repository dry-run gate, quick start, and craft grammar", () => {
  it("disables Apply until a matching dry-run preview exists, then displays planned local_only actions", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const htmlBefore = renderOnboarding({ initialStep: "repo" });
    expect(htmlBefore).toContain('data-onboarding-dry-run="true"');
    expect(htmlBefore).toMatch(/disabled=""[^>]*data-onboarding-apply-init="true"|data-onboarding-apply-init="true"[^>]*disabled=""/);
    expect(htmlBefore).not.toContain('data-onboarding-dry-run-preview="true"');

    const preview: OnboardingInitRepoResponse = {
      ok: true,
      mode: "local_only",
      dry_run: true,
      repo_path: "/Users/dev/src/acme-service",
      gitignore_impact: "Zero tracked diffs; local excludes written to .git/info/exclude.",
      excluded_paths: ["openspec/", ".vernier/"],
      detected_languages: ["go", "typescript"],
      components: [],
      actions: [
        { path: ".git/info/exclude", action: "merge", tracked: false },
        { path: "openspec/architecture.yaml", action: "create", tracked: false },
      ],
      created_files: [],
      updated_files: [],
      status: makeBareStatus(),
    };
    const sig = buildInitSignature("local_only", true, false);
    const htmlAfter = renderOnboarding({
      initialStep: "repo",
      dryRunPreview: preview,
      dryRunSignature: sig,
    });
    expect(htmlAfter).toContain('data-onboarding-dry-run-preview="true"');
    expect(htmlAfter).toContain('data-onboarding-preview-action=".git/info/exclude"');
    expect(htmlAfter).toContain('data-onboarding-preview-action="openspec/architecture.yaml"');
    expect(htmlAfter).not.toMatch(/disabled=""[^>]*data-onboarding-apply-init="true"|data-onboarding-apply-init="true"[^>]*disabled=""/);
  });

  it("renders demo sandbox and prepare-project 3-part task creation + deep-link", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const htmlNoTask = renderOnboarding({ initialStep: "quickstart" });
    expect(htmlNoTask).toContain("vrn demo --open");
    expect(htmlNoTask).toContain('data-onboarding-open-demo="true"');
    expect(htmlNoTask).toContain('data-onboarding-prepare-project="true"');

    const prepRes: OnboardingPrepareProjectResponse = {
      created: true,
      task_id: "task-700",
      task_key: "VRN-700",
      title: "Prepare project for Vernier",
      status: "open",
      parts: [
        { key: "R1", text: "Verify generated C4 map", paths: ["openspec/architecture.yaml"] },
        { key: "R2", text: "Draft initial ADRs", paths: ["docs/adr/"] },
        { key: "R3", text: "Capture initial OpenSpec specs", paths: ["openspec/specs/"] },
      ],
      status_snapshot: makeReadyStatus(),
    };
    const htmlWithTask = renderOnboarding({
      initialStep: "quickstart",
      status: makeBareStatus({
        prepare_task: {
          exists: true,
          status: "open",
          task_id: "task-700",
          task_key: "VRN-700",
          title: "Prepare project for Vernier",
        },
      }),
      lastPrepareResult: prepRes,
    });
    expect(htmlWithTask).toContain('data-onboarding-open-task="VRN-700"');
    expect(htmlWithTask).toContain("Verify generated C4 map");
    expect(htmlWithTask).toContain("Draft initial ADRs");
    expect(htmlWithTask).toContain("Capture initial OpenSpec specs");
  });

  it("keeps 4 flat DisclosureSection blocks without nested DisclosureSections", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const steps = ["appearance", "environment", "repo", "quickstart"] as const;
    for (const step of steps) {
      const html = renderOnboarding({ initialStep: step });
      const tabMatches = html.match(/data-onboarding-tab="/g) ?? [];
      expect(tabMatches.length).toBe(4);
      expect(html).toContain('role="tablist"');
      expect(html).toContain(`data-onboarding-step="${step}"`);
      expect(html).toContain(`data-onboarding-tab="${step}"`);
      expect(html).not.toContain('data-disclosure-section="true"');
      expect(html).not.toMatch(/[\u{1F300}-\u{1FAFF}]/u);
    }
  });
});

describe("macOS CLI install bridge helpers and native onboarding command", () => {
  it("parses bridge status payloads and dispatches install/status actions cleanly", () => {
    const posted: unknown[] = [];
    withWindow(
      {
        webkit: {
          messageHandlers: {
            vernierInstallCLI: {
              postMessage: (msg: unknown) => posted.push(msg),
            },
          },
        },
      },
      () => {
        expect(hasMacosCLIInstallBridge()).toBe(true);
        expect(requestMacosCLIStatus()).toBe(true);
        expect(requestMacosCLIInstall()).toBe(true);
        expect(posted).toEqual(["status", "install"]);
        expect(useOnboardingUIStore.getState().cliInstalling).toBe(true);
      },
    );

    const parsed = parseMacosCLIInstallBridgeStatus({
      detail: {
        ok: true,
        action: "install",
        installed: true,
        cli_path: "/Users/dev/.local/bin/vrn",
        bin_dir: "/Users/dev/.local/bin",
        message: "Installed vrn",
      },
    });
    expect(parsed).toEqual({
      ok: true,
      action: "install",
      installed: true,
      cli_path: "/Users/dev/.local/bin/vrn",
      agent_path: undefined,
      bin_dir: "/Users/dev/.local/bin",
      can_install: undefined,
      from_dmg: undefined,
      message: "Installed vrn",
      error: undefined,
    });
    expect(parseMacosCLIInstallBridgeStatus({ invalid: true })).toBeNull();
  });

  it("opens onboarding modal via dispatchNativeCommand('onboarding')", () => {
    expect(useOnboardingUIStore.getState().manualOpen).toBe(false);
    const handled = dispatchNativeCommand("onboarding", {
      setKitOpen: () => {},
      setActiveOverlay: () => {},
      toggleOverlay: () => {},
      openPrimaryEntity: () => {},
      openStreamSheet: () => {},
      setNewTaskOpen: () => {},
      refresh: () => {},
    });
    expect(handled).toBe(true);
    expect(useOnboardingUIStore.getState().manualOpen).toBe(true);
  });
});

describe("Calm Day-1 onboarding pair mode fast path (VRN-1234 R1)", () => {
  it("highlights Day-1 pair mode in first step and Quickstart without forcing C4/ADR/OpenSpec up front", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const ruFirstHtml = renderOnboarding({ initialStep: "appearance" });
    expect(ruFirstHtml).toContain('data-onboarding-day1-banner="true"');
    expect(ruFirstHtml).toContain('data-onboarding-start-pair="true"');
    expect(ruFirstHtml).toContain("Открыть проект и начать первую задачу в парном режиме");

    const ruQuickHtml = renderOnboarding({ initialStep: "quickstart" });
    expect(ruQuickHtml).toContain('data-onboarding-day1-pair-card="true"');
    expect(ruQuickHtml).toContain('data-onboarding-start-first-task="true"');
    expect(ruQuickHtml).toContain('data-onboarding-growth-note="true"');
    expect(ruQuickHtml).toContain("Открыть проект и начать первую задачу в парном режиме");
    expect(ruQuickHtml).toContain("Открыть acme-service в парном режиме");
    expect(ruQuickHtml).toContain('data-onboarding-open-demo="true"');
    expect(ruQuickHtml).toContain('data-onboarding-prepare-project="true"');

    setLocale("en", { persist: false, notifyBridge: false });
    const enFirstHtml = renderOnboarding({ initialStep: "appearance" });
    expect(enFirstHtml).toContain('data-onboarding-day1-banner="true"');
    expect(enFirstHtml).toContain("Open project and start your first task in pair mode");
    expect(enFirstHtml).toContain("Start first task");

    const enQuickHtml = renderOnboarding({ initialStep: "quickstart" });
    expect(enQuickHtml).toContain('data-onboarding-day1-pair-card="true"');
    expect(enQuickHtml).toContain("Open project and start your first task in pair mode");
    expect(enQuickHtml).toContain("Open acme-service in pair mode");
    const day1CardMatch = enQuickHtml.match(/<section[^>]*data-onboarding-day1-pair-card="true"[\s\S]*?<\/section>/);
    expect(day1CardMatch).not.toBeNull();
    expect(day1CardMatch![0]).not.toMatch(/[А-Яа-яЁё]/);
  });
});
