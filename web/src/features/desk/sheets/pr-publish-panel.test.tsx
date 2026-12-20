import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { StreamEntity } from "@/lib/stream-items";
import type { EntityCalibration } from "@/lib/vernier-insights";
import {
  PRPublishPanel, applyPublishResult, applyRemoteCreateResult, applySyncResult,
  copyPRDescription, createPRRemote, extractPRNumberFromUrl, fetchPRPreview,
  fetchPRRemoteStatus, formatCIStatus, formatProviderLabel, importPRRemoteComments,
  isSafeExternalPRUrl, openExternalPRUrl, publishPRDelivery, syncPRDelivery,
  type PRImportedComment, type PRPreviewResponse, type PRRemoteStatusResponse,
} from "./pr-publish-panel";
import { VernierCaliperBar } from "./vernier-caliper-bar";
import { CaliperMergeBar } from "./vernier-caliper-sections";

const originalFetch = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = originalFetch;
});

function makePreview(overrides: Partial<PRPreviewResponse> = {}): PRPreviewResponse {
  return {
    provider: "gitlab",
    remote_url: "git@gitlab.example.com:team/repo.git",
    source: "feat/vrn-441-pr-publish",
    target: "main",
    title: "feat(ui): add PR publish panel",
    description: "## Summary\n\n- Push branch via SSH\n- Render clean PR preview",
    create_pr_url: "https://gitlab.example.com/team/repo/-/merge_requests/new?merge_request%5Bsource_branch%5D=feat%2Fvrn-441-pr-publish",
    ahead: 3,
    behind: 1,
    commits: [
      { sha: "abcdef1234567890", subject: "feat(ui): add PR publish panel" },
    ],
    files: [
      "web/src/features/desk/sheets/pr-publish-panel.tsx",
      "web/src/features/desk/sheets/vernier-caliper-sections.tsx",
    ],
    checks: [
      { name: "bun test", passed: true },
      { name: "vite build", passed: true },
      { name: "lint", passed: false },
    ],
    delivery: null,
    ...overrides,
  };
}

function makeMergeEntity(source?: string): StreamEntity {
  return {
    id: "VRN-441",
    code: "VRN-441",
    number: 441,
    title: "PR publish panel",
    kind: "merge",
    level: "L4",
    risk: "medium",
    riskReason: "L4 delivery",
    origin: "internal",
    isPending: true,
    state: "merge_ready",
    unread: true,
    time: "14:00",
    author: "R2",
    summary: "L4 merge and PR delivery",
    branch: source ?? "feat/vrn-441-r2-pr-publish-ui",
    parentTaskId: null,
    paths: ["web/src/features/desk/sheets/pr-publish-panel.tsx"],
    unblocks: [],
    openspecFiles: [],
    parts: [],
    runs: [],
    inputChecks: [],
    history: [],
    letters: [],
    timeline: [],
    markdownBody: "",
    hasConversation: false,
    hasDiff: true,
    liveRef: {
      taskId: "task-441",
      merge: {
        repo: "vernier",
        target: "main",
        sha: "a".repeat(40),
        source,
        mergeMode: "fast_forward",
        commits: ["a".repeat(40)],
        tasks: ["VRN-441"],
        canMerge: true,
      },
    },
  };
}

const sampleCalibration: EntityCalibration = {
  status: "calibrated",
  vernierOffset: 0,
  driftCount: 0,
  pendingCount: 0,
  axes: [{ id: "scope", label: "Scope", intent: "4 files", reality: "4/4", status: "aligned" }],
  activeCollisions: [],
  plannedOverlaps: [],
};

describe("PRPublishPanel preview fetch and rendering", () => {
  it("fetches GET /api/pr/preview with query params and desk headers", async () => {
    const sample = makePreview();
    let seenUrl = "";
    let seenDeskHeader: string | null = null;
    let seenCredentials: RequestCredentials | undefined;

    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      seenUrl = String(input);
      seenDeskHeader = new Headers(init?.headers).get("X-VRN-Desk");
      seenCredentials = init?.credentials;
      return new Response(JSON.stringify(sample), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as typeof fetch;

    const result = await fetchPRPreview({
      task: "VRN-441",
      source: "feat/vrn-441-pr-publish",
      target: "main",
    });

    expect(seenUrl).toBe("/api/pr/preview?task=VRN-441&source=feat%2Fvrn-441-pr-publish&target=main");
    expect(seenDeskHeader).toBe("1");
    expect(seenCredentials).toBe("same-origin");
    expect(result.unavailable).toBe(false);
    expect(result.error).toBeUndefined();
    expect(result.preview?.title).toBe(sample.title);
    expect(result.preview?.ahead).toBe(3);
  });

  it("renders provider badge, branch direction, ahead/behind, editable title, description, files, and checks", () => {
    const preview = makePreview({ provider: "bitbucket" });
    const html = renderToStaticMarkup(
      React.createElement(PRPublishPanel, {
        task: "VRN-441",
        source: preview.source,
        target: preview.target,
        defaultExpanded: true,
        initialPreview: preview,
      }),
    );

    expect(html).toContain("Публикация в PR");
    expect(html).toContain('data-pr-provider="bitbucket"');
    expect(html).toContain("Bitbucket");
    expect(html).toContain("feat/vrn-441-pr-publish -&gt; main");
    expect(html).toContain('data-pr-ahead="3"');
    expect(html).toContain("+3");
    expect(html).toContain('data-pr-behind="1"');
    expect(html).toContain("-1");
    expect(html).toContain('data-pr-title="true"');
    expect(html).toContain("feat(ui): add PR publish panel");
    expect(html).toContain('data-pr-description-input="true"');
    expect(html).toContain("Push branch via SSH");
    expect(html).toContain('data-pr-files="true"');
    expect(html).toContain("pr-publish-panel.tsx");
    expect(html).toContain('data-pr-checks="true"');
    expect(html).toContain("bun test");
    expect(html).toContain("lint");
    expect(html).toContain("Копировать описание");
    expect(html).toContain("Отправить ветку и открыть PR");
    expect(html).toContain("Проверить статус PR");

    const markdownHtml = renderToStaticMarkup(
      React.createElement(PRPublishPanel, {
        task: "VRN-441",
        source: preview.source,
        target: preview.target,
        defaultExpanded: true,
        defaultShowPreview: true,
        initialPreview: preview,
      }),
    );
    expect(markdownHtml).toContain('data-pr-description-preview="true"');
    expect(markdownHtml).toContain("<h2>Summary</h2>");
    expect(markdownHtml).toContain("<li>Push branch via SSH</li>");

    expect(formatProviderLabel("gitlab")).toBe("GitLab");
    expect(formatProviderLabel("github")).toBe("GitHub");
    expect(formatProviderLabel("unknown")).toBe("Git");
  });
});

describe("PRPublishPanel copy, publish, and sync workflows", () => {
  it("copies PR description via clipboard API and handles missing clipboard safely", async () => {
    const written: string[] = [];
    const ok = await copyPRDescription("## Clean PR body", {
      writeText: async (text: string) => {
        written.push(text);
      },
    });
    expect(ok).toBe(true);
    expect(written).toEqual(["## Clean PR body"]);

    const noClipboard = await copyPRDescription("text", {} as Pick<Clipboard, "writeText">);
    expect(noClipboard).toBe(false);
  });

  it("posts L4 publish request with confirm_l4=true, opens safe create-PR URL, and renders published status", async () => {
    const preview = makePreview({ create_pr_url: undefined });
    let seenUrl = "";
    let seenMethod = "";
    let seenBody: Record<string, unknown> = {};
    let seenDeskHeader: string | null = null;
    let seenCredentials: RequestCredentials | undefined;

    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      seenUrl = String(input);
      seenMethod = init?.method ?? "";
      seenDeskHeader = new Headers(init?.headers).get("X-VRN-Desk");
      seenCredentials = init?.credentials;
      seenBody = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
      return new Response(
        JSON.stringify({
          published: true,
          provider: "gitlab",
          head_sha: "1122334455667788",
          create_pr_url: "https://gitlab.example.com/team/repo/-/merge_requests/new?source=feat",
          delivery: {
            id: 7,
            status: "published",
            provider: "gitlab",
            source: preview.source,
            target: preview.target,
            head_sha: "1122334455667788",
            create_pr_url: "https://gitlab.example.com/team/repo/-/merge_requests/new?source=feat",
          },
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }) as typeof fetch;

    const res = await publishPRDelivery({
      rev: 3232,
      task: "VRN-441",
      source: preview.source,
      target: preview.target,
      title: preview.title,
      description: preview.description,
      confirm_l4: true,
      mode: "task",
    });

    expect(seenUrl).toBe("/api/pr/publish");
    expect(seenMethod).toBe("POST");
    expect(seenDeskHeader).toBe("1");
    expect(seenCredentials).toBe("same-origin");
    expect(seenBody.confirm_l4).toBe(true);
    expect(seenBody.rev).toBe(3232);
    expect(seenBody.task).toBe("VRN-441");

    const opened: Array<{ url: string; target?: string; features?: string }> = [];
    expect(openExternalPRUrl(res.create_pr_url, (url, target, features) => {
      opened.push({ url, target, features });
    })).toBe(true);
    expect(opened).toEqual([{
      url: "https://gitlab.example.com/team/repo/-/merge_requests/new?source=feat",
      target: "_blank",
      features: "noopener,noreferrer",
    }]);
    expect(isSafeExternalPRUrl("javascript:alert(1)")).toBe(false);
    expect(openExternalPRUrl("javascript:alert(1)", () => {
      throw new Error("should not open unsafe url");
    })).toBe(false);

    const updated = applyPublishResult(preview, res, { source: preview.source, target: preview.target });
    expect(updated?.delivery?.status).toBe("published");

    const html = renderToStaticMarkup(
      React.createElement(PRPublishPanel, {
        task: "VRN-441",
        source: preview.source,
        target: preview.target,
        initialPreview: updated,
      }),
    );
    expect(html).toContain('data-pr-status="published"');
    expect(html).toContain('data-pr-create-link="true"');
    expect(html).toContain('rel="noopener noreferrer"');
  });

  it("posts POST /api/pr/sync and transitions status badge to merged", async () => {
    const publishedPreview = makePreview({
      delivery: {
        id: 7,
        status: "published",
        provider: "github",
        source: "feat/vrn-441-pr-publish",
        target: "main",
      },
    });
    let seenUrl = "";
    let seenBody: Record<string, unknown> = {};

    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      seenUrl = String(input);
      seenBody = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
      return new Response(
        JSON.stringify({
          status: "merged",
          merged: true,
          delivery: {
            id: 7,
            status: "merged",
            provider: "github",
            source: publishedPreview.source,
            target: publishedPreview.target,
            merged_at: "2026-12-17T12:00:00Z",
          },
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }) as typeof fetch;

    const res = await syncPRDelivery({
      task: "VRN-441",
      source: publishedPreview.source,
      target: publishedPreview.target,
    });

    expect(seenUrl).toBe("/api/pr/sync");
    expect(seenBody).toEqual({
      task: "VRN-441",
      source: publishedPreview.source,
      target: publishedPreview.target,
    });

    const synced = applySyncResult(publishedPreview, res, {
      source: publishedPreview.source,
      target: publishedPreview.target,
    });
    expect(synced?.delivery?.status).toBe("merged");

    const unchanged = applySyncResult(
      publishedPreview,
      { status: "not_found", merged: false, delivery: null },
      { source: publishedPreview.source, target: publishedPreview.target },
    );
    expect(unchanged?.delivery?.status).toBe("published");

    const html = renderToStaticMarkup(
      React.createElement(PRPublishPanel, {
        task: "VRN-441",
        source: publishedPreview.source,
        target: publishedPreview.target,
        initialPreview: synced,
      }),
    );
    expect(html).toContain('data-pr-status="merged"');
    expect(html).toContain("merged");
  });
});

describe("PRPublishPanel graceful degradation and caliper wiring", () => {
  it("hides cleanly on 404 and renders inline alert on network failure", async () => {
    globalThis.fetch = (async () =>
      new Response(JSON.stringify({ detail: "not found" }), {
        status: 404,
        headers: { "Content-Type": "application/json" },
      })) as typeof fetch;

    const notFound = await fetchPRPreview({ task: "VRN-441", source: "feat/x", target: "main" });
    expect(notFound).toEqual({ preview: null, unavailable: true });

    const hiddenHtml = renderToStaticMarkup(
      React.createElement(PRPublishPanel, {
        task: "VRN-441",
        source: "feat/x",
        target: "main",
        initialUnavailable: true,
      }),
    );
    expect(hiddenHtml).toBe("");

    globalThis.fetch = (async () => {
      throw new Error("SSH remote unreachable");
    }) as typeof fetch;

    const failed = await fetchPRPreview({ task: "VRN-441", source: "feat/x", target: "main" });
    expect(failed.unavailable).toBe(false);
    expect(failed.preview).toBeNull();
    expect(failed.error).toBe("SSH remote unreachable");

    const errHtml = renderToStaticMarkup(
      React.createElement(PRPublishPanel, {
        task: "VRN-441",
        source: "feat/x",
        target: "main",
        defaultExpanded: true,
        initialPreview: null,
        initialError: failed.error,
      }),
    );
    expect(errHtml).toContain('role="alert"');
    expect(errHtml).toContain('data-pr-error="true"');
    expect(errHtml).toContain("SSH remote unreachable");
  });

  it("mounts PRPublishPanel in VernierCaliperBar only when merge source and target exist", () => {
    // Per-task PR delivery moved to top-bar BranchPRControl; caliper stays hidden on clean L4 merges
    // and surfaces local merge controls only when drift/collisions/mergeError exist.
    const cleanMerge = renderToStaticMarkup(
      React.createElement(VernierCaliperBar, {
        entity: makeMergeEntity("feat/vrn-441-r2-pr-publish-ui"),
        calibration: sampleCalibration,
        blastRadius: { c4Nodes: [], boundaries: [] },
        hasSpecOrPlan: true,
        diffOpen: false,
        specOpen: false,
        onOpenDiffSheet: () => {},
        onOpenSpecSheet: () => {},
        onOpenRelatedTask: () => {},
      }),
    );
    expect(cleanMerge).toBe("");

    const withDrift = renderToStaticMarkup(
      React.createElement(VernierCaliperBar, {
        entity: makeMergeEntity("feat/vrn-441-r2-pr-publish-ui"),
        calibration: { ...sampleCalibration, status: "drift", driftCount: 1 },
        blastRadius: { c4Nodes: [], boundaries: [] },
        hasSpecOrPlan: true,
        diffOpen: false,
        specOpen: false,
        onOpenDiffSheet: () => {},
        onOpenSpecSheet: () => {},
        onOpenRelatedTask: () => {},
      }),
    );
    expect(withDrift).toContain('data-merge-cleanup-worktree="true"');
    expect(withDrift).toContain("fast_forward");
    expect(withDrift).not.toContain("data-pr-publish-panel");
    expect(withDrift).not.toContain("Публикация в PR");

    const mergeBar = renderToStaticMarkup(
      React.createElement(CaliperMergeBar, {
        taskCode: "VRN-441",
        source: "feat/vrn-441-r2-pr-publish-ui",
        target: "main",
        mergeMode: "fast_forward",
      }),
    );
    expect(mergeBar).toContain('data-merge-cleanup-worktree="true"');
    expect(mergeBar).not.toContain("data-pr-publish-panel");
  });
});

describe("PRPublishPanel Stage 2 remote API and IFC review sync", () => {
  it("fetches GET /api/pr/remote/status and renders CI, approvals, and direct PR link when token is configured", async () => {
    let seenUrl = "", seenDeskHeader: string | null = null;
    const remotePayload: PRRemoteStatusResponse = {
      provider: "gitlab", number: 42, state: "open", approvals: 2, ci_status: "success",
      web_url: "https://gitlab.example.com/team/repo/-/merge_requests/42", token_configured: true,
    };
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      seenUrl = String(input);
      seenDeskHeader = new Headers(init?.headers).get("X-VRN-Desk");
      return new Response(JSON.stringify(remotePayload), { status: 200, headers: { "Content-Type": "application/json" } });
    }) as typeof fetch;

    expect(extractPRNumberFromUrl(remotePayload.web_url)).toBe(42);
    expect(extractPRNumberFromUrl("https://github.com/org/repo/pull/17")).toBe(17);
    expect(extractPRNumberFromUrl("https://bitbucket.example.com/projects/P/repos/R/pull-requests/9")).toBe(9);
    expect(extractPRNumberFromUrl("https://gitlab.example.com/team/repo/-/merge_requests/new")).toBeUndefined();
    expect(formatCIStatus("running")?.label).toBe("CI: running");
    expect(formatCIStatus("failed")?.label).toBe("CI: failed");

    const res = await fetchPRRemoteStatus({ prNumber: 42, remoteUrl: "git@gitlab.example.com:team/repo.git", provider: "gitlab" });
    expect(seenUrl).toBe("/api/pr/remote/status?pr_number=42&remote_url=git%40gitlab.example.com%3Ateam%2Frepo.git&provider=gitlab");
    expect(seenDeskHeader).toBe("1");
    expect(res).toEqual({ status: remotePayload, unavailable: false });

    const preview = makePreview({ delivery: { id: 7, status: "published", provider: "gitlab", source: "feat/vrn-440", target: "main" } });
    const html = renderToStaticMarkup(React.createElement(PRPublishPanel, {
      task: "VRN-440", source: preview.source, target: preview.target, defaultExpanded: true,
      initialPreview: preview, initialRemoteStatus: remotePayload,
    }));
    expect(html).toContain('data-pr-remote-status="true"');
    expect(html).toContain('data-pr-ci-status="ok"');
    expect(html).toContain("CI: ok");
    expect(html).toContain('data-pr-approvals="2"');
    expect(html).toContain("Аппрувы: 2");
    expect(html).toContain('data-pr-remote-url="true"');
    expect(html).toContain('href="https://gitlab.example.com/team/repo/-/merge_requests/42"');
    expect(html).toContain('data-pr-import-comments="true"');
    expect(html).not.toContain('data-pr-remote-create="true"');
  });

  it("stays quiet without errors on token_configured=false or 404, and detects configured token on 400 pr_number", async () => {
    globalThis.fetch = (async () => new Response(JSON.stringify({ detail: "not found" }), { status: 404 })) as typeof fetch;
    expect(await fetchPRRemoteStatus({ prNumber: 5 })).toEqual({ status: null, unavailable: true });

    globalThis.fetch = (async () => new Response(JSON.stringify({ detail: "Query parameter pr_number must be a positive integer." }), { status: 400 })) as typeof fetch;
    const probed = await fetchPRRemoteStatus({ remoteUrl: "git@github.com:org/repo.git", provider: "github" });
    expect(probed.status?.token_configured).toBe(true);
    expect(probed.status?.number).toBe(0);

    const preview = makePreview();
    const quietHtml = renderToStaticMarkup(React.createElement(PRPublishPanel, {
      task: "VRN-440", source: preview.source, target: preview.target, defaultExpanded: true, initialPreview: preview,
      initialRemoteStatus: { provider: "gitlab", number: 0, state: "unknown", approvals: 0, ci_status: "unknown", web_url: "", token_configured: false },
    }));
    expect(quietHtml).not.toContain("data-pr-remote-status");
    expect(quietHtml).not.toContain("data-pr-remote-create");
    expect(quietHtml).not.toContain("data-pr-import-comments");
    expect(quietHtml).not.toContain('role="alert"');
  });

  it("offers API PR create when token is configured and posts confirm_l4=true to POST /api/pr/remote/create", async () => {
    const preview = makePreview();
    const readyStatus: PRRemoteStatusResponse = { provider: "gitlab", number: 0, state: "unknown", approvals: 0, ci_status: "unknown", web_url: "", token_configured: true };
    const beforeHtml = renderToStaticMarkup(React.createElement(PRPublishPanel, {
      task: "VRN-440", source: preview.source, target: preview.target, defaultExpanded: true, initialPreview: preview, initialRemoteStatus: readyStatus,
    }));
    expect(beforeHtml).toContain('data-pr-remote-create="true"');
    expect(beforeHtml).toContain("Создать PR через API");

    let seenUrl = "", seenBody: Record<string, unknown> = {};
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      seenUrl = String(input);
      seenBody = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
      return new Response(JSON.stringify({
        provider: "gitlab", id: "101", number: 55, state: "open", title: preview.title,
        web_url: "https://gitlab.example.com/team/repo/-/merge_requests/55",
      }), { status: 200, headers: { "Content-Type": "application/json" } });
    }) as typeof fetch;

    const created = await createPRRemote({
      confirm_l4: true, remote_url: preview.remote_url, provider: preview.provider,
      source_branch: preview.source, target_branch: preview.target, title: preview.title, description: preview.description,
    });
    expect(seenUrl).toBe("/api/pr/remote/create");
    expect(seenBody.confirm_l4).toBe(true);
    expect(seenBody.source_branch).toBe(preview.source);
    expect(seenBody.target_branch).toBe(preview.target);
    expect(seenBody.title).toBe(preview.title);

    const applied = applyRemoteCreateResult(preview, created, { source: preview.source, target: preview.target });
    expect(applied.preview?.delivery?.status).toBe("published");
    expect(applied.remoteStatus.number).toBe(55);
    expect(applied.remoteStatus.web_url).toBe("https://gitlab.example.com/team/repo/-/merge_requests/55");
  });

  it("imports reviewer comments via POST /api/pr/remote/import-comments, highlights IFC tainted badge, and copies return_remark", async () => {
    let seenUrl = "", seenBody: Record<string, unknown> = {};
    const comments: PRImportedComment[] = [
      {
        comment_id: "c-1", author: "alice", file_path: "internal/desk/pr_review_sync.go", line: 42,
        body: "Please add nil check here.", tainted: false, redacted: false, audit_findings: [],
        return_remark: "[PR #42 @alice internal/desk/pr_review_sync.go:42] Please add nil check here.",
      },
      {
        comment_id: "c-2", author: "ext-reviewer", file_path: "web/src/features/desk/sheets/pr-publish-panel.tsx", line: 88,
        body: "[NEUTRALIZED:prompt-injection] Check error banner.", tainted: true, redacted: false,
        audit_findings: [{ rule_id: "prompt-injection", severity: "high", line: 1, description: "Prompt injection pattern" }],
        return_remark: "[IFC-QUARANTINED PR #42 @ext-reviewer web/src/features/desk/sheets/pr-publish-panel.tsx:88] [NEUTRALIZED:prompt-injection] Check error banner.",
      },
    ];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      seenUrl = String(input);
      seenBody = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
      return new Response(JSON.stringify({ provider: "gitlab", pr_number: 42, total: 2, tainted_count: 1, comments }), { status: 200, headers: { "Content-Type": "application/json" } });
    }) as typeof fetch;

    const imported = await importPRRemoteComments({ pr_number: 42, remote_url: "git@gitlab.example.com:team/repo.git", provider: "gitlab", task_key: "VRN-440" });
    expect(seenUrl).toBe("/api/pr/remote/import-comments");
    expect(seenBody).toEqual({ pr_number: 42, remote_url: "git@gitlab.example.com:team/repo.git", provider: "gitlab", task_key: "VRN-440" });
    expect(imported.tainted_count).toBe(1);

    const preview = makePreview();
    const html = renderToStaticMarkup(React.createElement(PRPublishPanel, {
      task: "VRN-440", source: preview.source, target: preview.target, defaultExpanded: true, initialPreview: preview,
      initialRemoteStatus: { provider: "gitlab", number: 42, state: "open", approvals: 1, ci_status: "running", web_url: "https://gitlab.example.com/team/repo/-/merge_requests/42", token_configured: true },
      initialImportedComments: imported.comments,
    }));
    expect(html).toContain('data-pr-ci-status="running"');
    expect(html).toContain("CI: running");
    expect(html).toContain('data-pr-imported-comments="true"');
    expect(html).toContain("@alice");
    expect(html).toContain("internal/desk/pr_review_sync.go:42");
    expect(html).toContain("@ext-reviewer");
    expect(html).toContain('data-pr-comment-tainted="true"');
    expect(html).toContain('data-pr-ifc-tainted="true"');
    expect(html).toContain("IFC tainted");
    expect(html).toContain('data-pr-copy-remark="c-2"');
    expect(html).toContain("Копировать для возврата");

    const copied: string[] = [];
    expect(await copyPRDescription(comments[1].return_remark, { writeText: async (t) => { copied.push(t); } })).toBe(true);
    expect(copied).toEqual([comments[1].return_remark]);
  });
});
