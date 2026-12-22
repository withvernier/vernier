import { afterEach, describe, expect, test } from "bun:test";
import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { t } from "@/lib/i18n";
import {
  applyBranchSwitchResult,
  buildCheckoutMismatchTooltip,
  executeBranchSwitch,
  fetchProjectBranchState,
  formatActiveRunTarget,
  formatCheckoutSkipNotice,
  type ProjectBranchGetResponse,
  type ProjectBranchSwitchResponse,
  resolveBranchMenuFlags,
  resolveBranchOptionMeta,
  resolveBranchSwitchNotice,
  resolveCheckoutMismatch,
  resolveEffectiveBranches,
  resolveEffectiveBranchState,
  switchProjectBranch,
} from "./workspace-branch-actions";
import {
  formatCheckoutSkipNotice as reexportedFormatCheckoutSkipNotice,
  switchProjectBranch as reexportedSwitchProjectBranch,
} from "./workspace-branch-control";

const APP_DIR = dirname(fileURLToPath(import.meta.url));
const originalFetch = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = originalFetch;
});

describe("workspace-branch-actions", () => {
  test("formatCheckoutSkipNotice handles empty, dirty, worktree, and generic skip reasons", () => {
    const base: ProjectBranchSwitchResponse = {
      base_branch: "dev",
      active_branch: "feat/vrn-989",
      created: false,
      checkout_synced: false,
    };

    expect(
      formatCheckoutSkipNotice({ ...base, checkout_synced: true }),
    ).toBeNull();
    expect(
      formatCheckoutSkipNotice({ ...base, checkout_skip_reason: "   " }),
    ).toBeNull();

    expect(
      formatCheckoutSkipNotice({
        ...base,
        checkout_skip_reason: "dirty_checkout",
        checkout_branch: "dev",
      }),
    ).toBe(
      t("branch.skipDirtyWithBranch", {
        activeBranch: "feat/vrn-989",
        dirBranch: "dev",
      }),
    );

    expect(
      formatCheckoutSkipNotice(
        {
          ...base,
          checkout_skip_reason: "dirty_checkout",
        },
        "release/1.0",
      ),
    ).toBe(
      t("branch.skipDirtyWithBranch", {
        activeBranch: "feat/vrn-989",
        dirBranch: "release/1.0",
      }),
    );

    expect(
      formatCheckoutSkipNotice({
        ...base,
        checkout_skip_reason: "dirty_checkout",
      }),
    ).toBe(
      t("branch.skipDirtyNoBranch", {
        activeBranch: "feat/vrn-989",
      }),
    );

    expect(
      formatCheckoutSkipNotice({
        ...base,
        checkout_skip_reason: "branch_in_worktree",
      }),
    ).toBe(
      t("branch.skipWorktree", {
        activeBranch: "feat/vrn-989",
      }),
    );

    expect(
      formatCheckoutSkipNotice({
        ...base,
        checkout_skip_reason: "custom_reason",
        checkout_branch: "dev",
      }),
    ).toBe(
      t("branch.skipGenericWithBranch", {
        activeBranch: "feat/vrn-989",
        dirBranch: "dev",
      }),
    );

    expect(
      formatCheckoutSkipNotice({
        ...base,
        checkout_skip_reason: "custom_reason",
      }),
    ).toBe(
      t("branch.skipGenericNoBranch", {
        activeBranch: "feat/vrn-989",
      }),
    );
  });

  test("buildCheckoutMismatchTooltip differentiates dirty and clean checkouts", () => {
    expect(buildCheckoutMismatchTooltip("dev", "feat/vrn-989", true)).toBe(
      t("branch.mismatchDirty", { checkoutBranch: "dev" }),
    );
    expect(buildCheckoutMismatchTooltip("dev", "feat/vrn-989", false)).toBe(
      t("branch.mismatchClean", {
        checkoutBranch: "dev",
        activeBranch: "feat/vrn-989",
      }),
    );
  });

  test("switchProjectBranch and fetchProjectBranchState send expected requests", async () => {
    const requests: { url: string; method: string; body?: string }[] = [];
    const mockState: ProjectBranchGetResponse = {
      base_branch: "dev",
      active_branch: "feat/vrn-989",
      checkout_branch: "dev",
      checkout_dirty: false,
      branches: [
        { name: "dev", is_base: true, is_active: false, task_count: 1 },
      ],
      active_runs_other_branches: [],
    };

    globalThis.fetch = (async (
      input: RequestInfo | URL,
      init?: RequestInit,
    ) => {
      const url = typeof input === "string" ? input : input.toString();
      const method = init?.method ?? "GET";
      const body = typeof init?.body === "string" ? init.body : undefined;
      requests.push({ url, method, body });
      if (method === "GET") {
        return new Response(JSON.stringify(mockState), { status: 200 });
      }
      const parsed = JSON.parse(body ?? "{}") as {
        branch: string;
        create_from_base: boolean;
        sync_checkout: boolean;
      };
      const resp: ProjectBranchSwitchResponse = {
        base_branch: "dev",
        active_branch: parsed.branch,
        created: parsed.create_from_base,
        checkout_synced: parsed.sync_checkout,
      };
      return new Response(JSON.stringify(resp), { status: 200 });
    }) as typeof fetch;

    const state = await fetchProjectBranchState();
    expect(state.active_branch).toBe("feat/vrn-989");

    const switched = await switchProjectBranch({ branch: "dev" });
    expect(switched.active_branch).toBe("dev");
    expect(switched.created).toBe(false);
    expect(switched.checkout_synced).toBe(false);

    const created = await switchProjectBranch({
      branch: "feat/new",
      create_from_base: true,
      sync_checkout: true,
    });
    expect(created.active_branch).toBe("feat/new");
    expect(created.created).toBe(true);
    expect(created.checkout_synced).toBe(true);

    expect(requests).toHaveLength(3);
    expect(requests[0]).toEqual({
      url: "/api/project/branch",
      method: "GET",
      body: undefined,
    });
    expect(JSON.parse(requests[1].body ?? "{}")).toEqual({
      branch: "dev",
      create_from_base: false,
      sync_checkout: false,
    });
    expect(JSON.parse(requests[2].body ?? "{}")).toEqual({
      branch: "feat/new",
      create_from_base: true,
      sync_checkout: true,
    });
  });

  test("pure state helpers derive branch state, notices, menu flags, and switch results", async () => {
    const effective = resolveEffectiveBranchState(
      { activeBranch: "", baseBranch: "", checkoutBranch: "" },
      {
        base_branch: "dev",
        active_branch: "feat/vrn-989",
        checkout_branch: "dev",
        checkout_dirty: true,
        branches: [],
        active_runs_other_branches: [],
      },
    );
    expect(effective).toEqual({
      activeBranch: "feat/vrn-989",
      baseBranch: "dev",
      checkoutBranch: "dev",
      checkoutDirty: true,
    });
    expect(resolveCheckoutMismatch(effective).hasMismatch).toBe(true);

    const fallbackBranches = resolveEffectiveBranches(
      null,
      "feat/vrn-989",
      "dev",
    );
    expect(fallbackBranches.map((item) => item.name)).toEqual([
      "dev",
      "feat/vrn-989",
    ]);
    expect(
      resolveBranchOptionMeta(fallbackBranches[0], "feat/vrn-989", "dev"),
    ).toEqual({ isActive: false, isBase: true, count: 0 });

    expect(
      resolveBranchMenuFlags({
        activeBranch: "feat/vrn-989",
        baseBranch: "dev",
        checkoutBranch: "dev",
        loadFailed: false,
        hasPRHandler: true,
      }),
    ).toEqual({ hasMismatch: true, canCreate: true, showPR: true });

    expect(
      formatActiveRunTarget({
        run_id: 1,
        task: "VRN-1",
        target_branch: "dev",
        run_branch: "feat/vrn-1",
      }),
    ).toBe("dev (feat/vrn-1)");

    expect(
      resolveBranchSwitchNotice({
        base_branch: "dev",
        active_branch: "feat/new",
        created: true,
        checkout_synced: true,
      }),
    ).toEqual({
      tone: "success",
      message: "Создана и выбрана ветка: feat/new",
    });

    const okOutcome = await executeBranchSwitch({
      request: { branch: "dev", create_from_base: false, sync_checkout: true },
      switchBranch: async () => ({
        base_branch: "dev",
        active_branch: "dev",
        created: false,
        checkout_synced: true,
        checkout_branch: "dev",
      }),
    });
    expect(okOutcome.ok).toBe(true);
    if (okOutcome.ok) {
      const next = applyBranchSwitchResult(null, okOutcome.response, "dev");
      expect(next.active_branch).toBe("dev");
      expect(next.checkout_dirty).toBe(false);
    }

    const errOutcome = await executeBranchSwitch({
      request: { branch: "bad", create_from_base: true, sync_checkout: true },
      switchBranch: async () => {
        throw new Error("branch exists");
      },
    });
    expect(errOutcome).toEqual({ ok: false, message: "branch exists" });
  });

  test("workspace-branch-control re-exports actions without breaking backwards compatibility", () => {
    expect(reexportedSwitchProjectBranch).toBe(switchProjectBranch);
    expect(reexportedFormatCheckoutSkipNotice).toBe(formatCheckoutSkipNotice);
  });

  test("static import check: no circular imports back to workspace-branch-control", () => {
    const dialogSource = readFileSync(
      resolve(APP_DIR, "branch-pr-dialog.tsx"),
      "utf8",
    );
    const actionsSource = readFileSync(
      resolve(APP_DIR, "workspace-branch-actions.ts"),
      "utf8",
    );

    expect(dialogSource).not.toMatch(
      /from\s+["'](?:\.\/|@\/app\/)workspace-branch-control["']/,
    );
    expect(dialogSource).toMatch(/from\s+["']\.\/workspace-branch-actions["']/);

    expect(actionsSource).not.toMatch(
      /from\s+["'](?:\.\/|@\/app\/)workspace-branch-control["']/,
    );
    expect(actionsSource).not.toMatch(
      /from\s+["'](?:\.\/|@\/app\/)branch-pr-dialog["']/,
    );
    expect(actionsSource).not.toMatch(/from\s+["']react["']/);
  });
});
