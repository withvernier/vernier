import { describe, expect, test } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { resolveProjectBranchState } from "@/api/use-desk-data";
import {
  buildCheckoutMismatchTooltip,
  fetchProjectBranchState,
  formatCheckoutSkipNotice,
  switchProjectBranch,
  WorkspaceBranchControl,
  WorkspaceBranchMenuBody,
  type ProjectBranchGetResponse,
  type ProjectBranchSwitchResponse,
} from "@/app/workspace-branch-control";
import { WorkspaceRail } from "@/app/workspace-rail";
import { Menu } from "@/components/ui/menu";
import type { PRPreviewResponse } from "@/features/desk/sheets/pr-publish-api";

const SAMPLE_BRANCH_STATE: ProjectBranchGetResponse = {
  base_branch: "dev",
  active_branch: "feat/checkout-flow",
  checkout_branch: "dev",
  checkout_dirty: true,
  branches: [
    { name: "dev", is_base: true, is_active: false, task_count: 2 },
    { name: "feat/checkout-flow", is_base: false, is_active: true, task_count: 3 },
  ],
  active_runs_other_branches: [
    {
      run_id: 42,
      task: "VRN-120",
      target_branch: "dev",
      run_branch: "feat/vrn-120",
    },
  ],
};

describe("WorkspaceBranchControl", () => {
  test("renders active branch chip without mismatch icon when checkout matches", () => {
    const html = renderToStaticMarkup(
      <WorkspaceBranchControl
        dataMode="live"
        activeBranch="feat/checkout-flow"
        baseBranch="dev"
        checkoutBranch="feat/checkout-flow"
        checkoutDirty={false}
      />,
    );

    expect(html).toContain('data-branch-control="live"');
    expect(html).toContain("feat/checkout-flow");
    expect(html).toContain('title="feat/checkout-flow"');
    expect(html).not.toContain('data-branch-checkout-mismatch="true"');
  });

  test("renders warning indicator and exact tooltip when checkout mismatches (dirty vs clean)", () => {
    const dirtyHtml = renderToStaticMarkup(
      <WorkspaceBranchControl
        dataMode="live"
        activeBranch="feat/checkout-flow"
        baseBranch="dev"
        checkoutBranch="dev"
        checkoutDirty={true}
      />,
    );
    const dirtyTip = buildCheckoutMismatchTooltip("dev", "feat/checkout-flow", true);
    expect(dirtyTip).toBe(
      "Папка репозитория осталась на dev (есть незакоммиченные правки)",
    );
    expect(dirtyHtml).toContain('data-branch-checkout-mismatch="true"');
    expect(dirtyHtml).toContain('data-checkout-dirty="true"');
    expect(dirtyHtml).toContain(dirtyTip);

    const cleanHtml = renderToStaticMarkup(
      <WorkspaceBranchControl
        dataMode="live"
        activeBranch="feat/checkout-flow"
        baseBranch="dev"
        checkoutBranch="dev"
        checkoutDirty={false}
      />,
    );
    const cleanTip = buildCheckoutMismatchTooltip("dev", "feat/checkout-flow", false);
    expect(cleanTip).toBe(
      "Папка репозитория на dev (ветка Vernier: feat/checkout-flow)",
    );
    expect(cleanHtml).toContain('data-branch-checkout-mismatch="true"');
    expect(cleanHtml).toContain('data-checkout-dirty="false"');
    expect(cleanHtml).toContain(cleanTip);
  });

  test("renders branch list with base badge, task counts, retry sync banner, other runs notice, and create form", () => {
    const html = renderToStaticMarkup(
      <Menu open>
        <WorkspaceBranchMenuBody
          activeBranch={SAMPLE_BRANCH_STATE.active_branch}
          baseBranch={SAMPLE_BRANCH_STATE.base_branch}
          checkoutBranch={SAMPLE_BRANCH_STATE.checkout_branch ?? ""}
          checkoutDirty={Boolean(SAMPLE_BRANCH_STATE.checkout_dirty)}
          branches={SAMPLE_BRANCH_STATE.branches}
          otherRuns={SAMPLE_BRANCH_STATE.active_runs_other_branches ?? []}
          loading={false}
          loadFailed={false}
          busy={false}
          createOpen={false}
          createError={null}
          onSelectBranch={() => {}}
          onRetrySync={() => {}}
          onOpenCreate={() => {}}
          onCancelCreate={() => {}}
          onCreateBranch={() => {}}
        />
      </Menu>,
    );

    expect(html).toContain('data-branch-mismatch-panel="true"');
    expect(html).toContain("Переключить папку на feat/checkout-flow");
    expect(html).toContain("основная");
    expect(html).toContain("Открытых задач: 2");
    expect(html).toContain("Открытых задач: 3");
    expect(html).toContain('data-branch-other-runs="true"');
    expect(html).toContain("VRN-120");
    expect(html).toContain("feat/vrn-120");
    expect(html).toContain("Создать ветку от dev");
    expect(html).toContain("hover:bg-surface-hover");
    expect(html).not.toContain("dark:hover:bg-white/[0.08]");

    const createFormHtml = renderToStaticMarkup(
      <Menu open>
        <WorkspaceBranchMenuBody
          activeBranch="dev"
          baseBranch="dev"
          checkoutBranch="dev"
          checkoutDirty={false}
          branches={SAMPLE_BRANCH_STATE.branches}
          otherRuns={[]}
          loading={false}
          loadFailed={false}
          busy={false}
          createOpen={true}
          createError="Локальная ветка уже существует."
          onSelectBranch={() => {}}
          onRetrySync={() => {}}
          onOpenCreate={() => {}}
          onCancelCreate={() => {}}
          onCreateBranch={() => {}}
        />
      </Menu>,
    );
    expect(createFormHtml).toContain('data-branch-create-form="true"');
    expect(createFormHtml).toContain("Новая ветка от");
    expect(createFormHtml).toContain("Локальная ветка уже существует.");
  });

  test("calls GET and POST /api/project/branch with exact sync_checkout and create_from_base payloads", async () => {
    const calls: { url: string; method: string; headers: Headers; body?: string }[] = [];
    const origFetch = globalThis.fetch;
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input.toString();
      const method = init?.method ?? "GET";
      const headers = new Headers(init?.headers);
      calls.push({ url, method, headers, body: typeof init?.body === "string" ? init.body : undefined });
      if (method === "GET") {
        return new Response(JSON.stringify(SAMPLE_BRANCH_STATE), { status: 200 });
      }
      const parsed = JSON.parse(String(init?.body ?? "{}")) as {
        branch: string;
        create_from_base: boolean;
        sync_checkout: boolean;
      };
      const resp: ProjectBranchSwitchResponse = {
        base_branch: "dev",
        active_branch: parsed.branch,
        created: parsed.create_from_base,
        checkout_synced: false,
        checkout_skip_reason: "dirty_checkout",
        checkout_branch: "dev",
      };
      return new Response(JSON.stringify(resp), { status: 200 });
    }) as typeof fetch;

    try {
      const state = await fetchProjectBranchState();
      expect(state.active_branch).toBe("feat/checkout-flow");

      const switchRes = await switchProjectBranch({
        branch: "dev",
        sync_checkout: true,
      });
      expect(switchRes.active_branch).toBe("dev");
      expect(switchRes.checkout_skip_reason).toBe("dirty_checkout");

      const createRes = await switchProjectBranch({
        branch: "feat/vrn-514",
        create_from_base: true,
        sync_checkout: true,
      });
      expect(createRes.created).toBe(true);
      expect(createRes.active_branch).toBe("feat/vrn-514");

      expect(calls).toHaveLength(3);
      expect(calls[0].url).toBe("/api/project/branch");
      expect(calls[0].headers.get("X-VRN-Desk")).toBe("1");
      expect(JSON.parse(calls[1].body!)).toEqual({
        branch: "dev",
        create_from_base: false,
        sync_checkout: true,
      });
      expect(JSON.parse(calls[2].body!)).toEqual({
        branch: "feat/vrn-514",
        create_from_base: true,
        sync_checkout: true,
      });
    } finally {
      globalThis.fetch = origFetch;
    }
  });

  test("formats checkout_skip_reason notices cleanly and derives branch state without hardcoding main", () => {
    expect(
      formatCheckoutSkipNotice({
        base_branch: "dev",
        active_branch: "feat/market",
        created: false,
        checkout_synced: false,
        checkout_skip_reason: "dirty_checkout",
        checkout_branch: "dev",
      }),
    ).toBe(
      "Ветка Vernier: feat/market. Папка осталась на dev (есть незакоммиченные правки).",
    );

    expect(
      formatCheckoutSkipNotice({
        base_branch: "dev",
        active_branch: "feat/market",
        created: false,
        checkout_synced: false,
        checkout_skip_reason: "branch_in_worktree",
      }),
    ).toBe(
      "Ветка Vernier: feat/market. Папка не переключена: ветка открыта в другом worktree.",
    );

    expect(
      formatCheckoutSkipNotice({
        base_branch: "dev",
        active_branch: "feat/market",
        created: false,
        checkout_synced: true,
      }),
    ).toBeNull();

    const baseSnap = {
      project: "app",
      scope: "project",
      data: {},
      merges: [],
      unblocks: {},
    };
    expect(
      resolveProjectBranchState({
        ...baseSnap,
        repos: { app: { Key: "app", Branch: "dev", Path: "/tmp/app" } },
        active_branch: "feat/market",
        base_branch: "dev",
        checkout_branch: "dev",
        checkout_dirty: true,
      }),
    ).toEqual({
      activeBranch: "feat/market",
      baseBranch: "dev",
      checkoutBranch: "dev",
      checkoutDirty: true,
    });

    expect(
      resolveProjectBranchState({
        ...baseSnap,
        repos: { app: { Key: "app", Branch: "develop", Path: "/tmp/app" } },
      }),
    ).toEqual({
      activeBranch: "develop",
      baseBranch: "develop",
      checkoutBranch: "",
      checkoutDirty: false,
    });

    expect(resolveProjectBranchState({ ...baseSnap, repos: {} })).toEqual({
      activeBranch: "",
      baseBranch: "",
      checkoutBranch: "",
      checkoutDirty: false,
    });
  });

  test("WorkspaceRail keeps PR inside branch menu and does not render standalone top-bar PR button", () => {
    const project = { id: "app", name: "app", branch: "dev" };
    const queryClient = new QueryClient();
    const html = renderToStaticMarkup(
      <QueryClientProvider client={queryClient}>
        <WorkspaceRail
          availableProjects={[project]}
          project={project}
          setProject={() => {}}
          displayProject="app"
          activeBranch="feat/checkout-flow"
          baseBranch="dev"
          checkoutBranch="feat/checkout-flow"
          checkoutDirty={false}
          statusDotClass="bg-success-fg"
          dataMode="live"
          liveReady={true}
          setDataMode={() => {}}
          kitOpen={false}
          setKitOpen={() => {}}
          rev={42}
          pendingCount={0}
          setLinkedSheetId={() => {}}
          setActiveOverlay={() => {}}
          navigation={{
            sheets: [],
            sheetsRef: { current: [] },
            focusedSheetId: "",
            evictedMidSheets: [],
            openStreamSheet: () => {},
            focusAndUnfold: () => {},
            closeSheet: () => {},
            reorderSheet: () => {},
            restoreEvictedSheet: () => {},
            keepOnlyFocused: () => {},
          }}
        />
      </QueryClientProvider>,
    );

    expect(html).toContain('data-branch-control="live"');
    expect(html).toContain("feat/checkout-flow");
    expect(html).not.toContain('data-branch-pr-trigger="true"');
  });

  test("WorkspaceBranchMenuBody renders PR menu action with ahead/status on feature branch and hides it on base branch", () => {
    const basePreview: PRPreviewResponse = {
      provider: "github",
      source: "feat/checkout-flow",
      target: "dev",
      title: "feat/checkout-flow into dev",
      description: "",
      ahead: 4,
      behind: 0,
      delivery: null,
    };
    const commonProps = {
      checkoutBranch: "feat/checkout-flow",
      checkoutDirty: false,
      branches: SAMPLE_BRANCH_STATE.branches,
      otherRuns: [],
      loading: false,
      loadFailed: false,
      busy: false,
      createOpen: false,
      createError: null,
      onSelectBranch: () => {},
      onRetrySync: () => {},
      onOpenCreate: () => {},
      onCancelCreate: () => {},
      onCreateBranch: () => {},
      onOpenPRDialog: () => {},
    };

    const aheadHtml = renderToStaticMarkup(
      <Menu open>
        <WorkspaceBranchMenuBody
          {...commonProps}
          activeBranch="feat/checkout-flow"
          baseBranch="dev"
          prVisible={true}
          prPreview={basePreview}
        />
      </Menu>,
    );
    expect(aheadHtml).toContain('data-branch-pr-menu-action="true"');
    expect(aheadHtml).toContain('data-branch-pr-status="none"');
    expect(aheadHtml).toContain("Отправить PR в dev");
    expect(aheadHtml).toContain('data-branch-pr-ahead="4"');
    expect(aheadHtml).toContain("+4");

    const publishedHtml = renderToStaticMarkup(
      <Menu open>
        <WorkspaceBranchMenuBody
          {...commonProps}
          activeBranch="feat/checkout-flow"
          baseBranch="dev"
          prVisible={true}
          prPreview={{
            ...basePreview,
            delivery: {
              id: 12,
              status: "published",
              provider: "github",
              source: "feat/checkout-flow",
              target: "dev",
              create_pr_url: "https://github.com/org/vernier/pull/88",
            },
          }}
        />
      </Menu>,
    );
    expect(publishedHtml).toContain('data-branch-pr-menu-action="true"');
    expect(publishedHtml).toContain('data-branch-pr-status="published"');
    expect(publishedHtml).toContain("PR #88 -&gt; dev");
    expect(publishedHtml).toContain('data-branch-pr-pill="published"');
    expect(publishedHtml).toContain("PR #88");

    const mergedHtml = renderToStaticMarkup(
      <Menu open>
        <WorkspaceBranchMenuBody
          {...commonProps}
          activeBranch="feat/checkout-flow"
          baseBranch="dev"
          prVisible={true}
          prPreview={{
            ...basePreview,
            delivery: {
              id: 12,
              status: "merged",
              provider: "github",
              source: "feat/checkout-flow",
              target: "dev",
              create_pr_url: "https://github.com/org/vernier/pull/88",
            },
          }}
        />
      </Menu>,
    );
    expect(mergedHtml).toContain('data-branch-pr-menu-action="true"');
    expect(mergedHtml).toContain('data-branch-pr-status="merged"');
    expect(mergedHtml).toContain("PR #88 влит");
    expect(mergedHtml).toContain('data-branch-pr-pill="merged"');
    expect(mergedHtml).toContain("Влит");

    const onBaseHtml = renderToStaticMarkup(
      <Menu open>
        <WorkspaceBranchMenuBody
          {...commonProps}
          activeBranch="dev"
          baseBranch="dev"
          checkoutBranch="dev"
          prVisible={true}
          prPreview={basePreview}
        />
      </Menu>,
    );
    expect(onBaseHtml).not.toContain('data-branch-pr-menu-action="true"');
  });
});
