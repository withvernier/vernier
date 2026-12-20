import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { getGetOnboardingStatusQueryKey } from "@/api/generated/desk";
import type { OnboardingStatusResponse } from "@/api/generated/model";
import { useOnboardingUIStore } from "@/features/onboarding/onboarding-store";
import { useOnboarding } from "@/features/onboarding/use-onboarding";

const originalFetch = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = originalFetch;
  useOnboardingUIStore.setState({
    manualOpen: false,
    skillsChipDismissed: false,
    cliBridgeStatus: null,
  });
});

function makeOnboardingStatus(
  overrides: Partial<OnboardingStatusResponse> = {},
): OnboardingStatusResponse {
  return {
    needs_onboarding: true,
    ready: false,
    control_level: "a1",
    cli: { installed: true, in_path: true },
    runners: { configured: false, detected: ["codex"] },
    prepare_task: { exists: false },
    skills: {
      skills_drifted: true,
      installed_count: 1,
      expected_count: 3,
      missing_skills: ["vernier-work"],
      outdated_skills: [],
    },
    repo: {
      initialized: false,
      has_openspec: false,
      has_c4: false,
      has_agents_md: false,
      detected_stack: ["go", "typescript"],
    },
    ...overrides,
  } as unknown as OnboardingStatusResponse;
}

function renderUseOnboarding(
  queryClient: QueryClient,
  opts: { enabled: boolean; onRefreshDesk?: () => void },
) {
  let captured: ReturnType<typeof useOnboarding> | null = null;
  function Probe() {
    captured = useOnboarding(opts);
    return React.createElement("div", { "data-level": captured.currentControlLevel });
  }
  renderToStaticMarkup(
    React.createElement(QueryClientProvider, { client: queryClient }, React.createElement(Probe)),
  );
  if (!captured) throw new Error("useOnboarding did not capture");
  return captured as ReturnType<typeof useOnboarding>;
}

describe("useOnboarding state transitions and error handling", () => {
  it("normalizes control level from cached onboarding status across a0/a1/a2/a4 and fallback", () => {
    const cases: Array<[string | undefined, "a0" | "a1" | "a2" | "a3" | "a4"]> = [
      [undefined, "a0"],
      ["a0", "a0"],
      ["A1", "a1"],
      ["a2", "a2"],
      ["a3", "a3"],
      ["A3", "a3"],
      ["a4", "a4"],
      ["a5", "a0"],
      ["invalid", "a0"],
    ];
    for (const [raw, expected] of cases) {
      const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      if (raw !== undefined) {
        qc.setQueryData(getGetOnboardingStatusQueryKey(), makeOnboardingStatus({ control_level: raw }));
      }
      const ctl = renderUseOnboarding(qc, { enabled: false });
      expect(ctl.currentControlLevel).toBe(expected);
      expect(ctl.isError).toBe(false);
    }
  });

  it("runs setupSkills, previewInitRepo, applyInitRepo, prepareProject, and setDismissed mutations cleanly", async () => {
    const calls: Array<{ url: string; method: string; body?: string }> = [];
    const updatedStatus = makeOnboardingStatus({
      needs_onboarding: false,
      ready: true,
      control_level: "a2",
      skills: {
        ...makeOnboardingStatus().skills,
        skills_drifted: false,
      },
    });

    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      const body = typeof init?.body === "string" ? init.body : undefined;
      calls.push({ url, method, body });

      if (url.includes("/api/onboarding/setup-skills")) {
        return new Response(
          JSON.stringify({ written_count: 3, runners_action: "updated", status: updatedStatus }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.includes("/api/onboarding/init-repo")) {
        const parsed = body ? (JSON.parse(body) as { dry_run?: boolean }) : {};
        return new Response(
          JSON.stringify({
            dry_run: Boolean(parsed.dry_run),
            created_files: ["openspec/config.yaml"],
            updated_files: [],
            status: updatedStatus,
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.includes("/api/onboarding/prepare-project")) {
        return new Response(
          JSON.stringify({
            task_key: "VRN-999",
            parts: ["R1", "R2"],
            status_snapshot: updatedStatus,
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.includes("/api/onboarding/dismiss")) {
        return new Response(
          JSON.stringify({ status: { ...updatedStatus, needs_onboarding: false, ready: true } }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response(JSON.stringify(updatedStatus), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as typeof fetch;

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    qc.setQueryData(getGetOnboardingStatusQueryKey(), makeOnboardingStatus());
    useOnboardingUIStore.setState({ skillsChipDismissed: true });

    let refreshCount = 0;
    const ctl = renderUseOnboarding(qc, {
      enabled: false,
      onRefreshDesk: () => {
        refreshCount += 1;
      },
    });

    const skillsRes = await ctl.setupSkills({ runners: ["codex"] } as Parameters<typeof ctl.setupSkills>[0]);
    expect(skillsRes.written_count).toBe(3);
    expect(useOnboardingUIStore.getState().skillsChipDismissed).toBe(false);
    expect(
      qc.getQueryData<OnboardingStatusResponse>(getGetOnboardingStatusQueryKey())?.skills
        .skills_drifted,
    ).toBe(false);

    const previewRes = await ctl.previewInitRepo({} as Parameters<typeof ctl.previewInitRepo>[0], "sig-1");
    expect(previewRes.dry_run).toBe(true);
    expect(refreshCount).toBe(0);

    const applyRes = await ctl.applyInitRepo({} as Parameters<typeof ctl.applyInitRepo>[0]);
    expect(applyRes.dry_run).toBe(false);
    expect(refreshCount).toBe(1);

    const prepRes = await ctl.prepareProject("Initial setup");
    expect(prepRes.task_key).toBe("VRN-999");
    expect(refreshCount).toBe(2);

    const dismissRes = await ctl.setDismissed(true);
    expect(dismissRes.status.needs_onboarding).toBe(false);
    expect(
      qc.getQueryData<OnboardingStatusResponse>(getGetOnboardingStatusQueryKey())?.ready,
    ).toBe(true);

    expect(calls.map((c) => `${c.method} ${c.url}`)).toEqual([
      "POST /api/onboarding/setup-skills",
      "POST /api/onboarding/init-repo",
      "POST /api/onboarding/init-repo",
      "POST /api/onboarding/prepare-project",
      "POST /api/onboarding/dismiss",
    ]);
    expect(calls[1].body).toContain('"dry_run":true');
    expect(calls[2].body).toContain('"dry_run":false');
    expect(calls[3].body).toContain('"title":"Initial setup"');
  });

  it("propagates API errors without corrupting cached onboarding status", async () => {
    globalThis.fetch = (async () =>
      new Response(JSON.stringify({ detail: "runner config locked" }), {
        status: 409,
        statusText: "Conflict",
        headers: { "Content-Type": "application/json" },
      })) as typeof fetch;

    const initial = makeOnboardingStatus({ needs_onboarding: true, control_level: "a1" });
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    qc.setQueryData(getGetOnboardingStatusQueryKey(), initial);

    const ctl = renderUseOnboarding(qc, { enabled: false });
    let rejected = false;
    try {
      await ctl.setDismissed(true);
    } catch {
      rejected = true;
    }
    expect(rejected).toBe(true);

    const cached = qc.getQueryData<OnboardingStatusResponse>(getGetOnboardingStatusQueryKey());
    expect(cached?.needs_onboarding).toBe(true);
    expect(cached?.control_level).toBe("a1");
  });
});
