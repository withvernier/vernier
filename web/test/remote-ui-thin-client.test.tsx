import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { resetAuthSessionStateForTests } from "@/api/desk/auth-session";
import {
  normalizeCapabilities,
  resetCapabilitiesAndUserForTests,
  setServerCapabilitiesSnapshot,
} from "@/api/desk/capabilities";
import type { OnboardingStatusResponse, WorkspaceResponse } from "@/api/generated/model";
import { AuthLoginScreen, buildProviderLoginUrl } from "@/app/auth-login-screen";
import { BinaryStaleToastCard, DOGFOOD_COMMAND } from "@/app/binary-stale-banner";
import { LiveConnectionFallback } from "@/app/live-connection-fallback";
import { UserAccountBadge } from "@/app/user-account-badge";
import { buildLiveProjectItems, buildProjectSwitcherHref } from "@/app/workspace-rail";
import { TooltipProvider } from "@/components/ui/tooltip";
import { CoordinatorLogViewerView } from "@/features/coordinator/coordinator-log-viewer";
import { SettingsBackupSection } from "@/features/coordinator/settings-backup-section";
import type { Dispatch } from "@/features/coordinator/types";
import { KnowledgeRAGSection } from "@/features/desk/knowledge-rag-section";
import { previewLink, WorkspacePanelView } from "@/features/desk/sheets/agent-workspace";
import { OnboardingEnvironmentSection } from "@/features/onboarding/onboarding-environment-section";
import { getLocale, setLocale } from "@/lib/i18n";

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  resetAuthSessionStateForTests();
  resetCapabilitiesAndUserForTests();
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

describe("Remote thin-client UI adaptation by server capabilities", () => {
  it("renders AuthLoginScreen with OAuth providers and token login, plus UserAccountBadge in remote mode", () => {
    const caps = normalizeCapabilities({
      mode: "remote",
      auth_required: true,
      token_login_enabled: true,
      auth_providers: [
        "github",
        { id: "gitlab", name: "GitLab", login_url: "/p/core/api/auth/login/gitlab" },
        "gitea",
      ],
    });
    const loginHtml = renderToStaticMarkup(
      React.createElement(AuthLoginScreen, {
        capabilities: caps,
        detail: { status: 401, detail: "session expired", at: 1 },
        onAuthenticated: () => {},
        onOpenDemo: () => {},
      }),
    );
    expect(loginHtml).toContain('data-auth-login-screen="true"');
    expect(loginHtml).toContain('data-auth-provider="github"');
    expect(loginHtml).toContain('data-auth-provider="gitlab"');
    expect(loginHtml).toContain('data-auth-provider="gitea"');
    expect(loginHtml).toContain("Войти через GitHub");
    expect(loginHtml).toContain('data-auth-token-form="true"');
    expect(loginHtml).toContain("session expired");
    expect(buildProviderLoginUrl({ id: "github", name: "GitHub" }, "/p/core/")).toBe(
      "/api/auth/login/github?redirect=%2Fp%2Fcore%2F",
    );
    expect(
      buildProviderLoginUrl(
        { id: "gitlab", name: "GitLab", login_url: "/p/core/api/auth/login/gitlab" },
        "/p/core/tasks",
      ),
    ).toBe("/p/core/api/auth/login/gitlab?redirect=%2Fp%2Fcore%2Ftasks");

    const badgeHtml = renderToStaticMarkup(
      React.createElement(UserAccountBadge, {
        isRemote: true,
        user: {
          authenticated: true,
          actor_id: "usr:1",
          display_name: "Елена Смирнова",
          login: "esmirnova",
          git_email: "elena@example.com",
          provider: "github",
          role: "maintainer",
        },
      }),
    );
    expect(badgeHtml).toContain('data-user-account-badge="true"');
    expect(badgeHtml).toContain("Елена Смирнова");

    const localBadgeHtml = renderToStaticMarkup(
      React.createElement(UserAccountBadge, {
        isRemote: false,
        user: { authenticated: true, actor_id: "local", display_name: "local" },
      }),
    );
    expect(localBadgeHtml).toBe("");
  });

  it("hides IDE/Mac/previewLink in remote AgentWorkspace and offers git fetch && git checkout", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    expect(previewLink(3030, "127.0.0.1", false)).toBeUndefined();
    expect(previewLink(3030, "vernier.corp.example", true)).toBeUndefined();

    const data: WorkspaceResponse = {
      preview: true,
      configError: true,
      editors: [{ id: "cursor", name: "Cursor" }],
      macTools: [
        { id: "finder", name: "Finder" },
        { id: "copy-path", name: "Copy path" },
      ],
      rows: [
        {
          run: 12,
          part: "R1",
          branch: "feat/vrn-939-r1",
          head: "abcdef123456",
          target: "main",
          targetHead: "000111222",
          blocked: false,
          state: { status: "ready", port: 3030, head: "abcdef123456" },
          comparison: { status: "stopped" },
        },
      ],
    };

    const html = renderToStaticMarkup(
      React.createElement(WorkspacePanelView, {
        data,
        editor: data.editors[0],
        editors: data.editors,
        busy: false,
        error: "",
        localToolsEnabled: false,
        perform: async () => {},
        select: () => {},
      }),
    );
    expect(html).toContain('data-remote-git-checkout="12"');
    expect(html).toContain("git fetch &amp;&amp; git checkout feat/vrn-939-r1");
    expect(html).not.toContain("data-editor-split");
    expect(html).not.toContain("data-mac-actions");
    expect(html).not.toContain("data-copy-path");
    expect(html).not.toContain("http://127.0.0.1:3030");
    expect(html).not.toContain("workspace.yaml");
  });

  it("hides make dogfood in BinaryStaleToastCard and local CLI install in OnboardingEnvironmentSection when remote", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const staleHtml = renderToStaticMarkup(
      React.createElement(BinaryStaleToastCard, {
        reason: "Сервер обновлён",
        defaultExpanded: true,
        isRemote: true,
        onDismiss: () => {},
      }),
    );
    expect(staleHtml).not.toContain(DOGFOOD_COMMAND);
    expect(staleHtml).not.toContain("data-macos-rebuild-trigger");
    expect(staleHtml).toContain("data-binary-stale-refresh");

    const status: OnboardingStatusResponse = {
      ready: false,
      cli: { cli_in_path: false, cli_path: "/usr/local/bin/vrn", install_hint: "run vrn setup" },
      skills: { status: "fresh", skills_installed: true, skills_drifted: false, tools: [] },
      runners: {
        detected_count: 1,
        config_exists: true,
        config_path: "/home/server/.vernier/runners.yaml",
        default_profile: "claude",
        recommended_profile: "claude",
        runners: [{ id: "claude", label: "Claude", binary: "claude", available: true, default: true }],
      },
      repo: { repo_initialized: true, is_demo: false, dismissed: false, repo_root: "/srv/repo", repo_name: "repo" },
      prepare_task: { exists: false },
    } as unknown as OnboardingStatusResponse;

    const envHtml = renderToStaticMarkup(
      React.createElement(OnboardingEnvironmentSection, {
        status,
        hasMacosCLIBridge: true,
        cliInstalling: false,
        cliBridgeStatus: null,
        onInstallMacosCLI: () => {},
        onSetupSkills: () => {},
        setupSkillsPending: false,
        lastSkillsResult: null,
        isRemote: true,
      }),
    );
    expect(envHtml).toContain('data-onboarding-remote-env="true"');
    expect(envHtml).not.toContain("data-onboarding-cli-row");
    expect(envHtml).not.toContain("vrn setup --install-bin");
    expect(envHtml).not.toContain("/home/server/.vernier/runners.yaml");
  });

  it("gates admin-only RAG and Backup controls and marks CoordinatorLogViewer paths read-only in remote mode", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    setServerCapabilitiesSnapshot(
      normalizeCapabilities({
        mode: "remote",
        local_workspace_tools: false,
        can_admin: false,
        can_backup: false,
        can_manage_rag: false,
      }),
    );

    const ragHtml = renderToStaticMarkup(
      React.createElement(KnowledgeRAGSection, {
        isLive: true,
        initialState: {
          available: true,
          addFormOpen: true,
          sources: [
            {
              source_key: "specs",
              title: "Specs",
              root_path: "/srv/internal/specs",
              authority: 1,
              trust: "trusted",
              doc_count: 4,
              chunk_count: 10,
              embedded_count: 10,
            },
          ],
        },
      }),
    );
    expect(ragHtml).toContain("Specs");
    expect(ragHtml).toContain("Поиск по базе знаний");
    expect(ragHtml).not.toContain("data-rag-add-form");
    expect(ragHtml).not.toContain("/srv/internal/specs");

    const qc = new QueryClient();
    const backupHtml = renderToStaticMarkup(
      React.createElement(
        QueryClientProvider,
        { client: qc },
        React.createElement(SettingsBackupSection, { enabled: true }),
      ),
    );
    expect(backupHtml).toContain('data-backup-admin-only="true"');
    expect(backupHtml).not.toContain('data-backup-export="true"');
    expect(backupHtml).not.toContain('data-backup-upload="true"');

    const dispatch: Dispatch = {
      id: 7,
      task_id: "task-939",
      task_key: "VRN-939",
      task_title: "Remote UI thin client",
      part_key: "R1",
      plan_version: 1,
      priority: 1,
      profile_id: "claude",
      status: "running",
      created_at: "2026-12-22T10:00:00Z",
      updated_at: "2026-12-22T10:01:00Z",
      paths: ["web/"],
      branch: "feat/vrn-939-r1",
      worktree_path: "/srv/repo/.worktrees/vrn-939-r1",
      log_path: "/srv/logs/dispatch-7.log",
    };
    const logHtml = renderToStaticMarkup(
      React.createElement(
        TooltipProvider,
        null,
        React.createElement(CoordinatorLogViewerView, {
          dispatch,
          logData: {
            dispatch_id: 7,
            status: "running",
            lines: "hello",
            log_path: "/srv/logs/dispatch-7.log",
          },
          loading: false,
          error: null,
          onReload: () => {},
        }),
      ),
    );
    expect(logHtml).toContain('data-server-path-readonly="worktree"');
    expect(logHtml).toContain('data-server-path-readonly="log"');
    expect(logHtml).not.toContain("/srv/repo/.worktrees/vrn-939-r1");
    expect(logHtml).not.toContain("/srv/logs/dispatch-7.log");
  });

  it("builds /p/:slug switcher URLs and renders browser reauth/server-switch actions in LiveConnectionFallback", () => {
    expect(
      buildProjectSwitcherHref({ id: "core-api", name: "Core API", port: 8792 }, { isRemote: true }),
    ).toBe("/p/core-api/");
    expect(
      buildProjectSwitcherHref({ id: "core-api", name: "Core API", port: 8792 }, { isRemote: false }),
    ).toBe("http://127.0.0.1:8792/");

    const items = buildLiveProjectItems({
      projects: [
        { id: "vernier", name: "Vernier", port: 8791 },
        { id: "billing", name: "Billing", port: 8792 },
      ],
      currentProjectId: "vernier",
      currentProjectName: "Vernier",
      liveBranch: "main",
      isRemote: true,
    });
    expect(items).toHaveLength(2);
    expect(items[0]?.href).toBe("/p/vernier/");
    expect(items[1]?.href).toBe("/p/billing/");

    const fallbackHtml = renderToStaticMarkup(
      React.createElement(LiveConnectionFallback, {
        isRemote: true,
        onRetry: () => {},
        onOpenDemo: () => {},
      }),
    );
    expect(fallbackHtml).toContain('data-fallback-reauth="true"');
    expect(fallbackHtml).toContain("Войти снова");
    expect(fallbackHtml).toContain('data-fallback-change-server="true"');
    expect(fallbackHtml).toContain("Сменить сервер");
  });
});
