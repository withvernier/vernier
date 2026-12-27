import { describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { type DeskMergeRequest, executeDecideItemsBatch } from "@/api/desk/commands";
import type { Integration } from "@/api/generated/model";
import type { DeskInboxItem } from "@/api/use-desk-data";
import type { StreamEntity } from "@/lib/stream-items";
import { overrideGlobals } from "../../../../test/with-window";
import { CaliperMergeBar } from "../sheets/vernier-caliper-sections";
import { type DeskDraftsState, useDeskDrafts } from "./use-desk-drafts";

const HEAD_SHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";
const SHA_V1 = "1111111111111111111111111111111111111111";
const SHA_V2 = "2222222222222222222222222222222222222222";

function makeMergeInboxItem(code: string, sha: string): DeskInboxItem {
  const merge: Integration = {
    repo: "vernier",
    source: `work/${code.toLowerCase()}`,
    target: "main",
    targetHead: HEAD_SHA,
    sha,
    commits: [sha],
    tasks: [code],
    canMerge: true,
    updateCheckout: false,
  };
  return {
    id: `merge:${code}:${sha.slice(0, 7)}`,
    task: code,
    kind: "merge",
    level: "L4",
    status: "pending",
    risk: "low",
    riskReason: "clean",
    title: `Task ${code}`,
    summary: `Merge ${merge.source ?? ""}`,
    author: "Vernier",
    time: "12:00",
    unread: false,
    branch: merge.source ?? "main",
    commitSha: sha,
    paths: [],
    unblocks: [],
    body: [],
    messages: [],
    timeline: [],
    liveRef: {
      taskId: `task-${code.toLowerCase()}`,
      merge,
    },
  };
}

function makeMergeEntity(code: string, sha: string): StreamEntity {
  const inboxItem = makeMergeInboxItem(code, sha);
  return {
    id: `entity-${code.toLowerCase()}`,
    code,
    number: Number(code.replace(/\D+/g, "")) || 1,
    title: `Task ${code}`,
    kind: "merge",
    level: "L4",
    risk: "low",
    riskReason: "clean",
    origin: "internal",
    isPending: true,
    state: "merge_due",
    unread: false,
    time: "12:00",
    author: "Vernier",
    summary: `Merge ${code}`,
    branch: inboxItem.branch ?? "main",
    sha,
    parentTaskId: null,
    paths: [],
    unblocks: [],
    openspecFiles: [],
    parts: [],
    runs: [],
    inputChecks: [],
    history: [],
    letters: [],
    timeline: [],
    markdownBody: "",
    liveRef: inboxItem.liveRef,
    inboxItem,
    hasConversation: true,
    hasDiff: true,
  };
}

function createDraftsDomEnv() {
  const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", {
    url: "http://127.0.0.1:8791/",
  });
  const restore = overrideGlobals({
    window: dom.window,
    document: dom.window.document,
    navigator: dom.window.navigator,
    localStorage: dom.window.localStorage,
    sessionStorage: dom.window.sessionStorage,
    HTMLElement: dom.window.HTMLElement,
    Node: dom.window.Node,
    Element: dom.window.Element,
    IS_REACT_ACT_ENVIRONMENT: true,
  });
  return {
    container: dom.window.document.getElementById("root")!,
    cleanup() {
      restore();
      dom.window.close();
    },
  };
}

describe("useDeskDrafts cleanupWorktree opt-out state", () => {
  it("defaults isCleanupWorktree to true, remembers explicit opt-out for current version, and resets to true on version change", async () => {
    const env = createDraftsDomEnv();
    const qc = new QueryClient();
    const root = createRoot(env.container);
    let latest: DeskDraftsState | null = null;

    function Harness({ entities }: { entities: StreamEntity[] }) {
      latest = useDeskDrafts({ projectKey: "vernier", entities });
      return null;
    }

    const renderWith = async (entities: StreamEntity[]) => {
      await React.act(async () => {
        root.render(
          React.createElement(
            QueryClientProvider,
            { client: qc },
            React.createElement(Harness, { entities }),
          ),
        );
      });
    };

    try {
      const entityV1 = makeMergeEntity("VRN-1356", SHA_V1);
      const otherEntity = makeMergeEntity("VRN-1357", SHA_V1);
      await renderWith([entityV1, otherEntity]);

      // Default is true for merge entities.
      expect(latest!.isCleanupWorktree("VRN-1356")).toBe(true);
      expect(latest!.isCleanupWorktree("VRN-1357")).toBe(true);

      // Operator explicitly unchecks cleanup for VRN-1356.
      await React.act(async () => {
        latest!.setCleanupWorktreeByCode("VRN-1356", false);
      });
      expect(latest!.isCleanupWorktree("VRN-1356")).toBe(false);
      expect(latest!.isCleanupWorktree("VRN-1357")).toBe(true);

      // Single-merge command receives explicit cleanup_worktree: false when unchecked.
      const sentRequests: DeskMergeRequest[] = [];
      await executeDecideItemsBatch({
        targets: [entityV1.inboxItem!],
        verdict: "approved",
        initialRev: 10,
        cleanupWorktree: latest!.isCleanupWorktree("VRN-1356"),
        postAction: async () => ({ rev: 11 }),
        postMerge: async (req) => {
          sentRequests.push(req);
          return { rev: 11, merged: true, verified: true };
        },
      });
      expect(sentRequests).toHaveLength(1);
      expect(sentRequests[0]!.cleanup_worktree).toBe(false);

      // Programmatic default in commands.ts stays false when cleanupWorktree is omitted.
      await executeDecideItemsBatch({
        targets: [entityV1.inboxItem!],
        verdict: "approved",
        initialRev: 11,
        postAction: async () => ({ rev: 12 }),
        postMerge: async (req) => {
          sentRequests.push(req);
          return { rev: 12, merged: true, verified: true };
        },
      });
      expect(sentRequests).toHaveLength(2);
      expect(sentRequests[1]!.cleanup_worktree).toBe(false);

      // Re-checking restores true for the same version.
      await React.act(async () => {
        latest!.setCleanupWorktreeByCode("VRN-1356", true);
      });
      expect(latest!.isCleanupWorktree("VRN-1356")).toBe(true);

      // Uncheck again, then advance entity decisionKey (new commit SHA) -> resets to true.
      await React.act(async () => {
        latest!.setCleanupWorktreeByCode("VRN-1356", false);
      });
      expect(latest!.isCleanupWorktree("VRN-1356")).toBe(false);

      await renderWith([makeMergeEntity("VRN-1356", SHA_V2), otherEntity]);
      expect(latest!.isCleanupWorktree("VRN-1356")).toBe(true);
    } finally {
      await React.act(async () => {
        root.unmount();
      });
      env.cleanup();
    }
  });
});

describe("CaliperMergeBar cleanupWorktree fallback", () => {
  it("checks the cleanup checkbox by default when cleanupWorktree prop is omitted and unchecks when false", () => {
    const defaultHtml = renderToStaticMarkup(
      React.createElement(CaliperMergeBar, { mergeMode: "fast_forward" }),
    );
    expect(defaultHtml).toContain('data-merge-cleanup-worktree="true"');
    expect(defaultHtml).toContain('checked=""');

    const uncheckedHtml = renderToStaticMarkup(
      React.createElement(CaliperMergeBar, {
        mergeMode: "fast_forward",
        cleanupWorktree: false,
      }),
    );
    expect(uncheckedHtml).toContain('data-merge-cleanup-worktree="true"');
    expect(uncheckedHtml).not.toContain('checked=""');
  });
});
