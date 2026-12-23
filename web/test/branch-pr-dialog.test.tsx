import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToReadableStream, renderToStaticMarkup } from "react-dom/server";
import {
  BranchPRDialogBody,
  BranchPRMenuAction,
  deriveBranchPRChipState,
  switchBackToBaseBranch,
  useBranchPRController,
  type BranchPRController,
  type UseBranchPRControllerOptions,
} from "@/app/branch-pr-dialog";
import {
  applyPublishResult,
  applySyncResult,
  fetchPRPreview,
  publishPRDelivery,
  syncPRDelivery,
  type PRImportedComment,
  type PRPreviewResponse,
} from "@/features/desk/sheets/pr-publish-api";
import { overrideGlobals } from "./with-window";

const originalFetch = globalThis.fetch;

async function renderDialogBody(element: React.ReactElement) {
  const stream = await renderToReadableStream(element);
  await stream.allReady;
  return new Response(stream).text();
}

afterEach(() => {
  globalThis.fetch = originalFetch;
});

function makeBranchPreview(overrides: Partial<PRPreviewResponse> = {}): PRPreviewResponse {
  return {
    provider: "github",
    remote_url: "git@github.com:org/vernier.git",
    source: "feat/checkout-flow",
    target: "dev",
    title: "feat/checkout-flow: 2 tasks into dev",
    description: "## Included tasks\n\n- VRN-101: Add catalog API\n- VRN-102: Add catalog UI",
    create_pr_url: "https://github.com/org/vernier/compare/dev...feat/checkout-flow?expand=1",
    ahead: 4,
    behind: 0,
    commits: [
      { sha: "1111111abcdef", subject: "feat(api): catalog endpoints (VRN-101)" },
      { sha: "2222222abcdef", subject: "feat(ui): catalog view (VRN-102)" },
    ],
    files: ["internal/catalog/api.go", "web/src/catalog/view.tsx"],
    checks: [
      { name: "go test ./...", passed: true },
      { name: "bun test", passed: true },
    ],
    tasks: [
      { task_key: "VRN-101", title: "Add catalog API", source_branch: "feat/vrn-101" },
      { task_key: "VRN-102", title: "Add catalog UI", source_branch: "feat/vrn-102" },
    ],
    delivery: null,
    ...overrides,
  };
}

function createMinimalDom() {
  const attrs = new WeakMap<object, Map<string, string>>();
  const doc: Record<string, unknown> = { nodeType: 9, nodeName: "#document", activeElement: null, defaultView: null };
  const noop = () => {};
  const makeNode = (nodeType: number, nodeName: string) => {
    const children: Array<Record<string, unknown>> = [];
    const node: Record<string, unknown> = {
      nodeType, nodeName, tagName: nodeName, ownerDocument: doc, parentNode: null,
      childNodes: children, style: {}, value: "", defaultValue: "", checked: false,
      disabled: false, namespaceURI: "http://www.w3.org/1999/xhtml",
      get firstChild() { return children[0] ?? null; },
      get lastChild() { return children[children.length - 1] ?? null; },
      get nextSibling() {
        const siblings = (node.parentNode as { childNodes?: unknown[] } | null)?.childNodes;
        const idx = siblings ? siblings.indexOf(node) : -1;
        return idx >= 0 ? (siblings?.[idx + 1] ?? null) : null;
      },
      get textContent(): string {
        return nodeType === 3 ? String(node.nodeValue ?? "") : children.map((c) => String(c.textContent ?? "")).join("");
      },
      set textContent(val: string) {
        children.length = 0;
        if (val) children.push(Object.assign(makeNode(3, "#text"), { nodeValue: val, parentNode: node }));
      },
      appendChild(child: Record<string, unknown>) { child.parentNode = node; children.push(child); return child; },
      insertBefore(child: Record<string, unknown>, before: Record<string, unknown> | null) {
        child.parentNode = node;
        const idx = before ? children.indexOf(before) : -1;
        if (idx >= 0) children.splice(idx, 0, child);
        else children.push(child);
        return child;
      },
      removeChild(child: Record<string, unknown>) {
        const idx = children.indexOf(child);
        if (idx >= 0) children.splice(idx, 1);
        child.parentNode = null;
        return child;
      },
      setAttribute(name: string, val: string) {
        let map = attrs.get(node);
        if (!map) { map = new Map(); attrs.set(node, map); }
        map.set(name, String(val));
      },
      removeAttribute(name: string) { attrs.get(node)?.delete(name); },
      getAttribute(name: string) { return attrs.get(node)?.get(name) ?? null; },
      addEventListener: noop, removeEventListener: noop, dispatchEvent: () => true,
    };
    return node;
  };
  const win = {
    document: doc, navigator: { userAgent: "bun-test" }, HTMLElement: Object,
    HTMLIFrameElement: class HTMLIFrameElement {}, SVGElement: class SVGElement {},
    Element: Object, Node: Object, Event, addEventListener: noop, removeEventListener: noop,
    setTimeout: globalThis.setTimeout.bind(globalThis), clearTimeout: globalThis.clearTimeout.bind(globalThis),
  };
  Object.assign(doc, {
    defaultView: win, documentElement: makeNode(1, "HTML"), body: makeNode(1, "BODY"),
    createElement: (tag: string) => makeNode(1, tag.toUpperCase()),
    createElementNS: (_ns: string, tag: string) => makeNode(1, tag.toUpperCase()),
    createTextNode: (text: string) => Object.assign(makeNode(3, "#text"), { nodeValue: text }),
    createComment: (text: string) => Object.assign(makeNode(8, "#comment"), { nodeValue: text }),
    addEventListener: noop, removeEventListener: noop,
  });
  const cleanup = overrideGlobals({ window: win, document: doc, IS_REACT_ACT_ENVIRONMENT: true });
  return { container: makeNode(1, "DIV") as unknown as Element, cleanup };
}

function makeDelivery(
  status: "published" | "merged" | "closed",
  extra: Record<string, unknown> = {},
) {
  return {
    id: 12,
    status: status as never,
    provider: "github" as const,
    source: "feat/checkout-flow",
    target: "dev",
    create_pr_url: "https://github.com/org/vernier/pull/88",
    ...extra,
  };
}

describe("BranchPRControl visibility and top-bar chip", () => {
  const probeController = (opts: UseBranchPRControllerOptions): BranchPRController => {
    let captured: BranchPRController | null = null;
    function Harness() {
      captured = useBranchPRController(opts);
      return null;
    }
    renderToStaticMarkup(<Harness />);
    if (!captured) throw new Error("controller not captured");
    return captured;
  };

  it("does not render when activeBranch equals baseBranch, baseBranch is empty, or liveReady is false", () => {
    expect(probeController({ liveReady: true, activeBranch: "dev", baseBranch: "dev" }).visible).toBe(false);
    expect(probeController({ liveReady: false, activeBranch: "feat/checkout-flow", baseBranch: "dev" }).visible).toBe(false);
    expect(probeController({ liveReady: true, activeBranch: "feat/checkout-flow", baseBranch: "" }).visible).toBe(false);
  });

  it("renders PR -> dev chip with ahead badge, published pill, and merged pill", () => {
    const aheadCtrl = probeController({
      liveReady: true,
      activeBranch: "feat/checkout-flow",
      baseBranch: "dev",
      initialPreview: makeBranchPreview({ ahead: 4, delivery: null }),
    });
    expect(aheadCtrl.visible).toBe(true);
    expect(aheadCtrl.source).toBe("feat/checkout-flow");
    expect(aheadCtrl.target).toBe("dev");
    expect(aheadCtrl.chipState.status).toBeNull();
    expect(aheadCtrl.chipState.aheadCount).toBe(4);

    const publishedChip = deriveBranchPRChipState(
      makeBranchPreview({ delivery: makeDelivery("published", { head_sha: "2222222abcdef" }) }),
    );
    expect(publishedChip.status).toBe("published");
    expect(publishedChip.statusLabel).toBe("PR открыт");
    expect(publishedChip.statusTone).toBe("info");
    expect(publishedChip.aheadCount).toBe(4);

    const mergedChip = deriveBranchPRChipState(
      makeBranchPreview({ delivery: makeDelivery("merged", { merged_at: "2026-12-18T11:30:00Z" }) }),
    );
    expect(mergedChip.status).toBe("merged");
    expect(mergedChip.statusLabel).toBe("Влит");
    expect(mergedChip.statusTone).toBe("success");

    expect(deriveBranchPRChipState(null)).toEqual({
      status: null, statusLabel: null, statusTone: null, aheadCount: 0,
    });
  });

  it("loads /api/pr/preview lazily only when active or open, reuses cached preview in BranchPRDialogBody, and resets on branch change", async () => {
    const env = createMinimalDom();
    let root: ReturnType<typeof createRoot> | null = null;
    const previewCalls: Array<{ source: string; target: string; mode: "branch" }> = [];
    const globalPreviewFetchUrls: string[] = [];
    const sample = makeBranchPreview({ ahead: 4 });

    try {
      root = createRoot(env.container);
      globalThis.fetch = (async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.startsWith("/api/pr/preview")) {
          globalPreviewFetchUrls.push(url);
        }
        return new Response(JSON.stringify(sample), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }) as typeof fetch;

      const mockFetchPreview = async (params: { source: string; target: string; mode: "branch" }) => {
        previewCalls.push(params);
        return { preview: sample, unavailable: false };
      };

      const ctrlRef: { current: BranchPRController | null } = { current: null };
      function Harness(props: { active: boolean; rev: number; activeBranch: string; showDialogBody?: boolean }) {
        const ctrl = useBranchPRController({
          liveReady: true,
          activeBranch: props.activeBranch,
          baseBranch: "dev",
          rev: props.rev,
          active: props.active,
          defaultOpen: false,
          fetchPreview: mockFetchPreview,
        });
        ctrlRef.current = ctrl;
        if (props.showDialogBody) {
          return (
            <BranchPRDialogBody
              source={ctrl.source}
              target={ctrl.target}
              rev={props.rev}
              initialPreview={ctrl.preview ?? undefined}
              initialRemoteStatus={null}
              onPreviewChange={ctrl.setPreview}
            />
          );
        }
        return null;
      }

      await React.act(async () => {
        root?.render(<Harness active={false} rev={1} activeBranch="feat/checkout-flow" />);
      });
      await React.act(async () => {
        root?.render(<Harness active={false} rev={2} activeBranch="feat/checkout-flow" />);
      });
      expect(previewCalls).toHaveLength(0);
      expect(ctrlRef.current?.preview).toBeNull();

      await React.act(async () => {
        root?.render(<Harness active={true} rev={2} activeBranch="feat/checkout-flow" />);
      });
      expect(previewCalls).toEqual([{ source: "feat/checkout-flow", target: "dev", mode: "branch" }]);
      expect(ctrlRef.current?.preview?.title).toBe(sample.title);

      await React.act(async () => {
        ctrlRef.current?.setOpen(true);
        root?.render(<Harness active={false} rev={2} activeBranch="feat/checkout-flow" showDialogBody={true} />);
      });
      await React.act(async () => { await import("@/features/desk/sheets/pr-publish-panel"); });
      expect(previewCalls).toHaveLength(1);
      expect(globalPreviewFetchUrls).toHaveLength(0);
      const text = env.container.textContent;
      expect(text).toContain("PR: feat/checkout-flow -> dev");
      expect(text).toContain("Add catalog API");

      await React.act(async () => {
        ctrlRef.current?.setOpen(false);
        root?.render(<Harness active={false} rev={3} activeBranch="feat/other-branch" />);
      });
      expect(ctrlRef.current?.preview).toBeNull();
      expect(previewCalls).toHaveLength(1);

      await React.act(async () => {
        root?.render(<Harness active={true} rev={3} activeBranch="feat/other-branch" />);
      });
      expect(previewCalls).toEqual([
        { source: "feat/checkout-flow", target: "dev", mode: "branch" },
        { source: "feat/other-branch", target: "dev", mode: "branch" },
      ]);
    } finally {
      try {
        if (root) {
          await React.act(async () => {
            root?.unmount();
          });
        }
      } finally {
        env.cleanup();
      }
    }
  });

  it("renders BranchPRMenuAction for unpublished, published, merged, and closed states", () => {
    const aheadHtml = renderToStaticMarkup(
      <BranchPRMenuAction
        source="feat/checkout-flow"
        target="dev"
        preview={makeBranchPreview({ ahead: 3, delivery: null })}
        onOpenDialog={() => {}}
      />,
    );
    expect(aheadHtml).toContain('data-branch-pr-menu-action="true"');
    expect(aheadHtml).toContain('data-branch-pr-status="none"');
    expect(aheadHtml).toContain("Отправить PR в dev");
    expect(aheadHtml).toContain('data-branch-pr-ahead="3"');
    expect(aheadHtml).toContain("+3");
    expect(aheadHtml).toContain("hover:bg-surface-hover");
    expect(aheadHtml).not.toContain("dark:hover:bg-white/[0.08]");

    const publishedWithNumHtml = renderToStaticMarkup(
      <BranchPRMenuAction
        source="feat/checkout-flow"
        target="dev"
        preview={makeBranchPreview({ delivery: makeDelivery("published") })}
        onOpenDialog={() => {}}
      />,
    );
    expect(publishedWithNumHtml).toContain('data-branch-pr-status="published"');
    expect(publishedWithNumHtml).toContain("PR #88 -&gt; dev");
    expect(publishedWithNumHtml).toContain('data-branch-pr-pill="published"');
    expect(publishedWithNumHtml).toContain("PR #88");

    const mergedWithNumHtml = renderToStaticMarkup(
      <BranchPRMenuAction
        source="feat/checkout-flow"
        target="dev"
        preview={makeBranchPreview({ delivery: makeDelivery("merged") })}
        onOpenDialog={() => {}}
      />,
    );
    expect(mergedWithNumHtml).toContain('data-branch-pr-status="merged"');
    expect(mergedWithNumHtml).toContain("PR #88 влит");
    expect(mergedWithNumHtml).toContain('data-branch-pr-pill="merged"');
    expect(mergedWithNumHtml).toContain("Влит");

    const closedHtml = renderToStaticMarkup(
      <BranchPRMenuAction
        source="feat/checkout-flow"
        target="dev"
        preview={makeBranchPreview({ delivery: makeDelivery("closed") })}
        onOpenDialog={() => {}}
      />,
    );
    expect(closedHtml).toContain('data-branch-pr-status="closed"');
    expect(closedHtml).toContain('data-branch-pr-pill="closed"');
    expect(closedHtml).toContain("Закрыт");
  });
});

describe("BranchPRDialogBody multi-task preview, publish, sync, and switch-back", () => {
  it("fetches GET /api/pr/preview in branch mode and renders multi-task list, checks, and IFC review comments", async () => {
    const sample = makeBranchPreview();
    let seenUrl = "";
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      seenUrl = String(input);
      return new Response(JSON.stringify(sample), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as typeof fetch;

    const previewRes = await fetchPRPreview({
      source: "feat/checkout-flow",
      target: "dev",
      mode: "branch",
    });
    expect(seenUrl).toBe("/api/pr/preview?source=feat%2Fcheckout-flow&target=dev&mode=branch");
    expect(previewRes.unavailable).toBe(false);
    expect(previewRes.preview?.tasks?.map((t) => t.task_key)).toEqual(["VRN-101", "VRN-102"]);

    const comments: PRImportedComment[] = [
      {
        comment_id: "rc-1",
        author: "reviewer",
        file_path: "internal/catalog/api.go",
        line: 19,
        body: "[NEUTRALIZED:prompt-injection] Check pagination limit.",
        tainted: true,
        redacted: false,
        audit_findings: [
          { rule_id: "prompt-injection", severity: "high", line: 1, description: "Injected text" },
        ],
        return_remark: "[IFC-QUARANTINED PR #88 @reviewer internal/catalog/api.go:19] Check pagination limit.",
      },
    ];

    const html = await renderDialogBody(
      <BranchPRDialogBody
        source="feat/checkout-flow"
        target="dev"
        initialPreview={sample}
        initialRemoteStatus={{
          provider: "github",
          number: 88,
          state: "open",
          approvals: 1,
          ci_status: "success",
          web_url: "https://github.com/org/vernier/pull/88",
          token_configured: true,
        }}
        initialImportedComments={comments}
      />,
    );

    expect(html).toContain('data-branch-pr-dialog-title="true"');
    expect(html.replaceAll("<!-- -->", "")).toContain("PR: feat/checkout-flow -&gt; dev");
    expect(html).toContain('data-pr-mode="branch"');
    expect(html).toContain('data-pr-tasks="true"');
    expect(html).toContain('data-pr-task-key="VRN-101"');
    expect(html).toContain("Add catalog API");
    expect(html).toContain('data-pr-task-key="VRN-102"');
    expect(html).toContain("Add catalog UI");
    expect(html).toContain('data-pr-checks="true"');
    expect(html).toContain("go test ./...");
    expect(html).toContain("bun test");
    expect(html).toContain('data-pr-ifc-tainted="true"');
    expect(html).toContain("IFC tainted");
  });

  it("publishes in branch mode with mode=branch and confirm_l4=true without requiring single task", async () => {
    const preview = makeBranchPreview();
    let seenUrl = "";
    let seenBody: Record<string, unknown> = {};
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      seenUrl = String(input);
      seenBody = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
      return new Response(
        JSON.stringify({
          published: true,
          provider: "github",
          head_sha: "2222222abcdef",
          create_pr_url: "https://github.com/org/vernier/pull/88",
          delivery: {
            id: 12,
            status: "published",
            provider: "github",
            source: preview.source,
            target: preview.target,
            head_sha: "2222222abcdef",
            create_pr_url: "https://github.com/org/vernier/pull/88",
            tasks: preview.tasks,
          },
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }) as typeof fetch;

    const pubRes = await publishPRDelivery({
      source: preview.source,
      target: preview.target,
      title: preview.title,
      description: preview.description,
      mode: "branch",
      confirm_l4: true,
    });
    expect(seenUrl).toBe("/api/pr/publish");
    expect(seenBody.mode).toBe("branch");
    expect(seenBody.confirm_l4).toBe(true);
    expect(seenBody.task).toBeUndefined();
    expect(seenBody.source).toBe("feat/checkout-flow");
    expect(seenBody.target).toBe("dev");

    const updated = applyPublishResult(preview, pubRes, {
      source: preview.source,
      target: preview.target,
    });
    expect(updated?.delivery?.status).toBe("published");
    expect(updated?.delivery?.tasks?.map((t) => t.task_key)).toEqual(["VRN-101", "VRN-102"]);
  });

  it("handles syncPRDelivery squash fallback, merged transition, and switching back to baseBranch", async () => {
    const published = makeBranchPreview({
      delivery: {
        id: 12,
        status: "published",
        provider: "github",
        source: "feat/checkout-flow",
        target: "dev",
        head_sha: "2222222abcdef",
        create_pr_url: "https://github.com/org/vernier/pull/88",
        tasks: [
          { task_key: "VRN-101", title: "Add catalog API" },
          { task_key: "VRN-102", title: "Add catalog UI" },
        ],
      },
    });

    const squashOfferHtml = await renderDialogBody(
      <BranchPRDialogBody
        source="feat/checkout-flow"
        target="dev"
        initialPreview={published}
        initialSyncCheckedUnmerged={true}
      />,
    );
    expect(squashOfferHtml).toContain('data-pr-confirm-squash="true"');
    expect(squashOfferHtml).toContain("Подтвердить слияние (Squash &amp; Merge)");

    const calls: Array<{ url: string; body: Record<string, unknown> }> = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const body = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
      calls.push({ url, body });
      if (url === "/api/pr/sync") {
        return new Response(
          JSON.stringify({
            status: "merged",
            merged: true,
            method: "manual_squash",
            task_keys: ["VRN-101", "VRN-102"],
            delivery: {
              ...published.delivery,
              status: "merged",
              merged_at: "2026-12-18T11:35:00Z",
            },
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response(
        JSON.stringify({
          base_branch: "dev",
          active_branch: "dev",
          created: false,
          checkout_synced: true,
          checkout_branch: "dev",
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }) as typeof fetch;

    const syncRes = await syncPRDelivery({
      source: "feat/checkout-flow",
      target: "dev",
      confirm_squash_merged: true,
    });
    expect(syncRes.status).toBe("merged");
    expect(syncRes.merged).toBe(true);
    expect(syncRes.method).toBe("manual_squash");
    expect(syncRes.task_keys).toEqual(["VRN-101", "VRN-102"]);
    expect(calls[0]).toEqual({
      url: "/api/pr/sync",
      body: {
        source: "feat/checkout-flow",
        target: "dev",
        confirm_squash_merged: true,
      },
    });

    const merged = applySyncResult(published, syncRes, {
      source: "feat/checkout-flow",
      target: "dev",
    });
    expect(merged?.delivery?.status).toBe("merged");

    const mergedDialogHtml = await renderDialogBody(
      <BranchPRDialogBody
        source="feat/checkout-flow"
        target="dev"
        initialPreview={merged}
        onSwitchToBaseBranch={() => {}}
      />,
    );
    expect(mergedDialogHtml).toContain('data-pr-status="merged"');
    expect(mergedDialogHtml).toContain('data-pr-switch-base="true"');
    expect(mergedDialogHtml).toContain("Переключиться на dev");

    let branchChangedCount = 0;
    const switchRes = await switchBackToBaseBranch({
      baseBranch: "dev",
      onBranchChanged: () => {
        branchChangedCount += 1;
      },
    });
    expect(switchRes.active_branch).toBe("dev");
    expect(branchChangedCount).toBe(1);
    expect(calls[1]).toEqual({
      url: "/api/project/branch",
      body: {
        branch: "dev",
        create_from_base: false,
        sync_checkout: true,
      },
    });
  });
});
