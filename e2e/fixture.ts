import { test as base, expect, type Page } from "@playwright/test";
import { join } from "node:path";

const origin = "https://desk.test";
const now = "2026-03-15T09:00:00Z";
const repo = "fixture";
export const taskTitle = "Экспорт отчётов";
export const externalTitle = "Внешний запрос на выгрузку";
const taskId = "reports";
const baseSha = "a".repeat(40);
const parts = [
  { key: "R1", text: "Подготовить CSV", path: "reports/csv.txt", sha: "b".repeat(40), request: 11 },
  { key: "R2", text: "Подготовить Excel", path: "reports/excel.txt", sha: "c".repeat(40), request: 12 },
];
const review = { plan: 1, at: now, when: now, reason: "" };
const state = {
  project: repo,
  scope: "local",
  repos: { [repo]: { Branch: "main", Key: repo, Path: "" } },
  merges: [],
  data: {
    rev: 12,
    sources: [],
    tasks: [
      {
        id: taskId,
        number: 280,
        title: taskTitle,
        kind: "work",
        repo,
        branch: "main",
        request: 10,
        plan: 1,
        state: "results_due",
        verdict: "approve",
        history: [
          {
            ...review,
            id: 10,
            key: null,
            decision: "approve",
            body: JSON.stringify(parts.map(({ text, path }) => ({ Text: text, Paths: [path] }))),
          },
          ...parts.map(({ key, text, sha, request }) => ({
            ...review,
            key,
            id: request,
            body: `Проверка результата. ${text}.`,
            checkout: { branch: "feat/reports", base: baseSha, run: request },
            commits: { [repo]: sha },
            ref: sha,
            decision: key === "R1" ? "approve" : "",
          })),
        ],
        parts: parts.map(({ key, text, path, sha, request }) => ({
          key,
          text,
          body: `Проверка результата. ${text}.`,
          request,
          version: 1,
          state: key === "R1" ? "accepted" : "review",
          paths: [path],
          commits: { [repo]: sha },
          due: [],
        })),
        runs: [],
      },
      {
        id: "archive",
        number: 281,
        title: "Архив отчётов",
        kind: "work",
        repo,
        branch: "main",
        state: "needs_plan",
        parts: [],
        history: [],
        runs: [],
      },
    ],
    letters: [
      {
        id: 1,
        task: taskId,
        thread: "linked",
        title: "Проверка формата",
        body: "Формат `Excel` проверен.",
        created_at: now,
        sender: "Коллега",
        status: "pending",
        provenance: {
          channel: "local",
          integrity: "untrusted",
          status: "pending",
        },
      },
      {
        id: 3,
        task: null,
        thread: "external",
        title: externalTitle,
        body: "Добавить выгрузку",
        created_at: now,
        sender: "Коллега",
        status: "pending",
        provenance: {
          channel: "eml",
          sender_kind: "human",
          integrity: "untrusted",
          status: "quarantined",
        },
      },
    ],
  },
};

export function cloneFixtureState() {
  return structuredClone(state);
}

export type FixtureState = ReturnType<typeof cloneFixtureState>;

export function resolveStateDetail(fixtureState: FixtureState, path: string): unknown {
  const taskMatch = path.match(/^\/api\/tasks\/([^/]+)$/);
  if (taskMatch) {
    const id = decodeURIComponent(taskMatch[1]).trim();
    const upper = id.toUpperCase();
    const task = fixtureState.data.tasks.find(
      (item) =>
        item.id === id ||
        String(item.number) === id ||
        `VRN-${item.number}` === upper,
    );
    return task ? { rev: fixtureState.data.rev, task } : undefined;
  }
  const reviewMatch = path.match(/^\/api\/reviews\/(\d+)$/);
  if (reviewMatch) {
    const reviewId = Number(reviewMatch[1]);
    for (const task of fixtureState.data.tasks) {
      const reviewEntry = task.history.find((entry) => entry.id === reviewId);
      if (reviewEntry) {
        return {
          rev: fixtureState.data.rev,
          task_id: task.id,
          task: `VRN-${task.number}`,
          review: reviewEntry,
        };
      }
    }
    return undefined;
  }
  const letterMatch = path.match(/^\/api\/letters\/(\d+)$/);
  if (letterMatch) {
    const letterId = Number(letterMatch[1]);
    const letter = fixtureState.data.letters.find((item) => item.id === letterId);
    return letter ? { rev: fixtureState.data.rev, letter } : undefined;
  }
  return undefined;
}

export async function routeFixtureState(
  page: Page,
  fixtureState: FixtureState,
  onStateRead?: (rev: number) => void,
) {
  await page.route(
    (url) =>
      url.origin === origin &&
      (url.pathname === "/api/state" ||
        /^\/api\/(?:tasks|reviews|letters)\/[^/]+$/.test(url.pathname)),
    (route) => {
      const request = route.request();
      if (request.method() !== "GET") return route.fallback();
      const path = new URL(request.url()).pathname;
      if (path === "/api/state") {
        onStateRead?.(fixtureState.data.rev);
        return route.fulfill({ json: fixtureState });
      }
      const detail = resolveStateDetail(fixtureState, path);
      if (detail !== undefined) return route.fulfill({ json: detail });
      return route.fallback();
    },
  );
}

const knowledge = {
  branch: "main",
  sha: baseSha,
  specs: [{
    name: "mail",
    path: "openspec/specs/mail/spec.md",
    body: "# Почта и переписка\n\n## Requirements\n\n### Requirement: Формат письма\n\nСообщения сохраняют тему письма.",
    requirements: [{ name: "Формат письма", scenarios: [] }],
  }],
  adrs: [],
  architecture: {
    system: { id: "fixture", name: "Desk" },
    components: [],
    containers: [],
    relations: [],
    people: [],
    external: [],
    traces: [],
  },
  components: [],
  map: { components: [] },
};

const nowSec = Math.floor(Date.parse(now) / 1000);
const activityTimeline = {
  window: "12h",
  from: nowSec - 12 * 3600,
  to: nowSec,
  now: nowSec,
  runs: [
    {
      id: "run-11",
      task: "VRN-280",
      part: "R1",
      holder: "agy-1",
      status: "submitted",
      start_ts: nowSec - 3600,
      end_ts: nowSec - 1800,
    },
  ],
  commits: [
    {
      sha: parts[0].sha,
      short_sha: parts[0].sha.slice(0, 7),
      ts: nowSec - 1700,
      is_merge: false,
      subject: "feat(reports): prepare CSV export",
      task: "VRN-280",
    },
  ],
  friction: {
    returns: 0,
    failed_runs: 0,
    test_guard_fails: 0,
    pending_reviews: 1,
    waivers: 0,
    total_events: 1,
    items: [
      {
        kind: "pending_review",
        task: "VRN-280",
        part: "R2",
        summary: "pending_review",
        ts: nowSec - 600,
      },
    ],
  },
};

const jsonFixtures: Record<string, unknown> = {
  "/api/capabilities": {
    mode: "local",
    local_workspace_tools: true,
    can_manage_runners: true,
    can_backup: true,
    can_admin: true,
    can_manage_rag: true,
    sync_checkout_enabled: true,
    auth_required: false,
    token_login_enabled: false,
    auth_providers: [],
  },
  "/api/auth/me": {
    authenticated: false,
    actor_id: "",
    display_name: "",
    avatar_url: "",
    git_name: "",
    git_email: "",
    role: "",
    mode: "local",
  },
  "/api/state": state,
  "/api/knowledge": knowledge,
  "/api/revision": state.data.rev,
  "/api/reports/activity-timeline": activityTimeline,
  "/api/activity/timeline": activityTimeline,
  "/api/metrics/optimization": {
    window: "24h",
    from: new Date(Date.parse(now) - 24 * 3600 * 1000).toISOString(),
    to: now,
    generated_at: now,
    current_skill_sha: baseSha,
    first_pass_yield: {
      total_parts_decided: 1,
      first_pass_approved: 1,
      returned_first_pass: 0,
      first_pass_yield_pct: 100,
      dispatches_total: 1,
      dispatches_completed: 1,
      dispatches_failed: 0,
      dispatches_active: 0,
      dispatch_success_pct: 100,
    },
    cycle_time: {
      queue: { samples: 0, avg_ms: 0, p50_ms: 0, p95_ms: 0 },
      agent: { samples: 0, avg_ms: 0, p50_ms: 0, p95_ms: 0 },
      eval: { samples: 0, avg_ms: 0, p50_ms: 0, p95_ms: 0 },
      human: { samples: 0, avg_ms: 0, p50_ms: 0, p95_ms: 0 },
      total_avg_ms: 0,
    },
    stage_latencies: {
      created_to_approved: { samples: 0, p50_ms: 0, p90_ms: 0 },
      approved_to_submitted: { samples: 0, p50_ms: 0, p90_ms: 0 },
      submitted_to_decided: { samples: 0, p50_ms: 0, p90_ms: 0 },
      decided_to_merged: { samples: 0, p50_ms: 0, p90_ms: 0 },
    },
    return_codes: {
      total: 0,
      review_return: 0,
      l4_check_failed: 0,
      l4_dirty_eval: 0,
      l4_missing_cmd: 0,
    },
    friction_summary: {
      total_events: 0,
      first_error_events: 0,
      context_bytes_total: 0,
    },
    top_friction: [],
    top_path_contention: [],
    runner_economics: [],
    skill_versions: [],
  },
  "/api/day": {
    rev: state.data.rev,
    date: now.slice(0, 10),
    active_runs: [],
    priorities: [],
    merges: {
      completed_count: 1,
      recent: [{ task: "VRN-281", branch: "feat/archive", sha: baseSha, recorded_at: now }],
    },
  },
  "/api/claims": { claims: [] },
  "/api/runners": { presets: [], runners: [] },
  "/api/onboarding/status": {
    ready: true,
    needs_onboarding: false,
    control_level: "a0",
    cli: {
      cli_in_path: true,
      agent_in_path: true,
      platform: "darwin",
    },
    skills: {
      status: "fresh",
      skills_installed: true,
      skills_drifted: false,
      tools: [],
    },
    runners: {
      config_path: "~/.vernier/runners.yaml",
      config_exists: true,
      configured: true,
      default_profile: "agy",
      detected_count: 1,
      recommended_profile: "agy",
      runners: [],
    },
    repo: {
      repo_initialized: true,
      is_git_repo: true,
      repo_name: repo,
      repo_path: "",
      is_demo: false,
      has_vernier_dir: true,
      has_c4_architecture: true,
      has_adrs: true,
      has_openspec: true,
      has_hooks: true,
      detected_languages: ["go", "typescript"],
      detected_components: 1,
      recommended_mode: "tracked",
      needs_onboarding: false,
      dismissed: false,
    },
    prepare_task: {
      exists: false,
      status: "none",
    },
  },
  "/api/coordinator/status": {
    mode: "off",
    max_parallel: 2,
    wave_budget: 6,
    wave_used: 0,
    default_profile: "agy",
    paused_by_breaker: false,
    rev: state.data.rev,
    active_count: 0,
    total_active_runs: 0,
    ready_count: 0,
    stalled_count: 0,
    dispatches: [],
    manual_runs: [],
    waiting: [],
    runners: [],
  },
  "/api/coordinator/chief/status": {
    rev: state.data.rev, state_digest: baseSha, pending_cards: 0, card_counts: {},
    settings: { chief_enabled: false, coalesce_window_ms: 1000, intervention_budget_pct: 10, max_turns_per_session: 20, updated_at: now },
    coalescer: { batches_flushed: 0, budget: { budget_pct: 10, cards_created: 0, deferred_count: 0, escalation_pct: 0, exceeded: false, processed_events: 0 }, dropped_self_trigger: 0, events_collapsed: 0,
      events_ingested: 0, pending_events: 0, pending_unique: 0, suppressed_cooldown: 0, suppressed_quiet: 0 },
  },
  "/api/coordinator/cards": { rev: state.data.rev, state_digest: baseSha, cards: [] },
  "/api/coordinator/intake": { jobs: [] },
  "/api/coordinator/chief/sessions": { active_session_id: 0, sessions: [] },
  "/api/coordinator/chief/turns": { rev: state.data.rev, state_digest: baseSha, cards: [], turns: [] },
  "/api/coordinator/autonomy": {
    rev: state.data.rev, control_level: "a0", autonomy_mode: "strict", audit_sample_pct: 10, merge_veto_seconds: 30,
    pending_merges: [], recent_merges: [], audit_log: [],
  },
  "/api/coordinator/runners": { default_profile: "agy", runners: [] },
  "/api/plan-diff/10": { files: [] },
  "/api/plan-diff/11": { files: [] },
  "/api/plan-diff/12": { files: [] },
};

function knowledgeDoc(url: URL) {
  const path = url.searchParams.get("path");
  const spec = knowledge.specs.find((s) => s.path === path);
  if (!spec) return undefined;
  return {
    path: spec.path,
    title: "Почта и переписка",
    category: "spec",
    branch: knowledge.branch,
    sha: knowledge.sha,
    body: spec.body,
  };
}

function gitDiff(url: URL) {
  const part = parts.find(({ sha }) => sha === url.searchParams.get("head"));
  if (!part || url.searchParams.get("base") !== baseSha) return undefined;
  return {
    repo,
    base: baseSha,
    head: part.sha,
    files: [{
      path: part.path,
      status: "modified",
      patch: `@@ -1 +1 @@\n-Черновик\n+${part.text}\n`,
    }],
  };
}

export const test = base.extend<{ openDesk: (entry: string) => Promise<void> }>({
  openDesk: async ({ page, context }, use) => {
    await page.clock.setFixedTime(new Date(now));
    await page.addInitScript(() => {
      Object.defineProperty(window, "EventSource", {
        value: class {
          addEventListener() {}
          removeEventListener() {}
          close() {}
        },
      });
    });

    const unexpected: string[] = [];
    await context.route("**/*", (route) => {
      const request = route.request();
      const url = new URL(request.url());
      const path = url.pathname;
      if (url.origin === origin && request.method() === "GET") {
        if (["/", "/app.js", "/style.css", "/mark.svg", "/boot-init.js"].includes(path) ||
            /^\/assets\/[\w.-]+\.(?:js|css)$/.test(path)) {
          const uiDist = process.env.VRN_UI_DIST_DIR || join(__dirname, "../internal/desk/ui/dist");
          return route.fulfill({
            path: join(uiDist, path === "/" ? "index.html" : path),
          });
        }
        if (path === "/api/review-artifacts") {
          return route.fulfill({ json: { artifacts: [] } });
        }
        const json = path === "/api/git/diff"
          ? gitDiff(url)
          : path === "/api/knowledge/doc"
            ? knowledgeDoc(url)
            : resolveStateDetail(state, path) ?? jsonFixtures[path];
        if (json !== undefined) return route.fulfill({ json });
      }
      if (url.origin === origin && request.method() === "POST" && path === "/api/waves/plan") {
        return route.fulfill({
          json: {
            convention_block: "",
            overlaps: [],
            package_coupling: 0,
            recommend_sequential: false,
            suggested_layers: [],
            workers: [],
          },
        });
      }
      unexpected.push(`${request.method()} ${url.href}`);
      return route.abort();
    });

    const errors: string[] = [];
    page.on("pageerror", (error) => errors.push(error.message));
    page.on("console", (message) => {
      if (message.type() === "error") errors.push(message.text());
    });
    await use(async (entry) => {
      await page.goto(origin + "/" + entry);
      await page.locator("#vrn-boot-splash").waitFor({ state: "detached" });
    });
    expect.soft(unexpected, "requests outside the fixture").toEqual([]);
    expect.soft(errors, "browser errors").toEqual([]);
  },
});
