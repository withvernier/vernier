import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { QueryClient } from "@tanstack/react-query";
import { getGetStateQueryKey } from "@/api/generated/desk";
import { mapSnapshotToLiveItems } from "@/api/use-desk-data";
import { MarkdownProse } from "@/components/ui/markdown";
import { EntitySheet } from "@/features/desk/sheets/entity-sheet";
import {
  buildQuarantineActionPayload,
  useDeskQuarantine,
  type DeskQuarantineState,
} from "@/features/desk/sliding/use-desk-quarantine";
import { ThreadStream } from "@/features/inbox/thread-stream";
import { buildStreamEntities, type StreamEntity } from "@/lib/stream-items";

const originalFetch = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = originalFetch;
});

const PLAN_JSON = JSON.stringify([
  {
    Text: "Изолировать внешний черновик плана до явного L2-согласования",
    Paths: ["internal/desk/work.go"],
    required_checks: ["Внешнее письмо не создаёт утверждённый план автоматически"],
  },
]);

const PLAN_MD_BACKTICKS = `Внешнее сообщение с встроенным планом.\n\n\`\`\`vrn-plan\n${PLAN_JSON}\n\`\`\``;
const PLAN_MD_TILDES = `Альтернативный блок с планом.\n\n~~~vrn-plan\n${PLAN_JSON}\n~~~`;

function projectEntity(data: unknown): StreamEntity {
  const snapshot = mapSnapshotToLiveItems({
    data,
    merges: [],
    project: "local-repo",
    repos: { "local-repo": { Key: "local-repo", Path: "/tmp/repo", Branch: "main" } },
    scope: "project",
    unblocks: {},
  });
  return buildStreamEntities(snapshot.tasks, snapshot.items, snapshot.reviews)[0];
}

const noopNav = {
  openTask: () => {},
  openTaskThread: () => {},
  openReview: () => {},
  openKnowledge: () => {},
};

describe("VRN-307 R2 · quarantine take payload and one-click plan draft promise", () => {
  it("buildQuarantineActionPayload always sets approve_plan=false on take and omits it on dismiss", () => {
    const takePayload = buildQuarantineActionPayload({
      action: "take",
      letterId: 77,
      title: "Внешний тикет из Jira",
      defaultRepo: "local-repo",
      rev: 42,
      commandId: "ui-quarantine-test-1",
    });

    expect(takePayload).toEqual({
      Action: "take",
      ID: 77,
      Task: "",
      Title: "Внешний тикет из Jira",
      Repo: "local-repo",
      approve_plan: false,
      Rev: 42,
      command_id: "ui-quarantine-test-1",
    });

    const dismissPayload = buildQuarantineActionPayload({
      action: "dismiss",
      letterId: 77,
      title: "Внешний тикет из Jira",
      defaultRepo: "local-repo",
      rev: 42,
      commandId: "ui-quarantine-test-2",
    });

    expect(dismissPayload.Action).toBe("dismiss");
    expect("approve_plan" in dismissPayload).toBe(false);
  });

  it("useDeskQuarantine sends approve_plan=false to POST /api/action when taking a quarantined letter", async () => {
    const quarantinedEntity = projectEntity({
      letters: [
        {
          id: 901,
          title: "Внешний запрос с vrn-plan",
          sender: "External Jira",
          status: "new",
          created_at: "2026-12-15T10:00:00Z",
          body: PLAN_MD_BACKTICKS,
          imported: true,
          provenance: {
            channel: "jira",
            sender_kind: "external_ai",
            integrity: "untrusted",
            confidentiality: "shared",
            status: "quarantined",
          },
        },
      ],
    });

    const queryClient = new QueryClient();
    queryClient.setQueryData(getGetStateQueryKey(), {
      project: "local-repo",
      repos: { "local-repo": { Key: "local-repo", Path: "/tmp/repo", Branch: "main" } },
      data: { rev: 512 },
    });

    const calls: Array<{ url: string; method?: string; body?: string }> = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      calls.push({
        url: String(input),
        method: init?.method,
        body: typeof init?.body === "string" ? init.body : undefined,
      });
      return new Response(JSON.stringify({ ok: true, rev: 513 }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as typeof fetch;

    let hookState: DeskQuarantineState | undefined;
    let refreshed = false;

    function Harness() {
      hookState = useDeskQuarantine({
        entities: [quarantinedEntity],
        isLive: true,
        onRefresh: () => {
          refreshed = true;
        },
        queryClient,
      });
      return null;
    }

    renderToStaticMarkup(React.createElement(Harness));
    expect(hookState).toBeDefined();

    await hookState!.handleQuarantineAction(quarantinedEntity, "take");

    expect(refreshed).toBe(true);
    expect(calls).toHaveLength(1);
    expect(calls[0].url).toBe("/api/action");
    expect(calls[0].method).toBe("POST");
    const sent = JSON.parse(calls[0].body ?? "{}") as Record<string, unknown>;
    expect(sent.Action).toBe("take");
    expect(sent.ID).toBe(901);
    expect(sent.Title).toBe("Внешний запрос с vrn-plan");
    expect(sent.Repo).toBe("local-repo");
    expect(sent.Rev).toBe(512);
    expect(sent.approve_plan).toBe(false);
  });

  it("MarkdownProse hides the 1-click auto-approval promise by default and shows it only on opt-in", () => {
    const defaultHtml = renderToStaticMarkup(
      React.createElement(MarkdownProse, { content: PLAN_MD_BACKTICKS }),
    );
    expect(defaultHtml).toContain('data-slot="vrn-plan-draft"');
    expect(defaultHtml).toContain("Черновик плана");
    expect(defaultHtml).not.toContain("утвердится в 1 клик");

    const optInHtml = renderToStaticMarkup(
      React.createElement(MarkdownProse, {
        content: PLAN_MD_BACKTICKS,
        allowOneClickPlanDraft: true,
      }),
    );
    expect(optInHtml).toContain("Черновик плана (утвердится в 1 клик)");
  });

  it("never shows 1-click auto-approval promise on quarantined, private, or already accepted letters", () => {
    const quarantinedEntity = projectEntity({
      letters: [
        {
          id: 902,
          title: "Карантинное письмо",
          sender: "External Bot",
          status: "new",
          created_at: "2026-12-15T10:00:00Z",
          body: PLAN_MD_TILDES,
          imported: true,
          provenance: {
            channel: "messenger",
            sender_kind: "external_ai",
            integrity: "untrusted",
            status: "quarantined",
          },
        },
      ],
    });

    const quarantinedWithoutLetters: StreamEntity = {
      ...quarantinedEntity,
      letters: [],
      markdownBody: PLAN_MD_BACKTICKS,
    };

    const sheetProps = {
      allEntities: [quarantinedEntity],
      remarks: [],
      replyTargetId: null,
      diffOpen: false,
      specOpen: false,
      nav: noopNav,
      canClose: false,
      onOpenDiffSheet: () => {},
      onOpenSpecSheet: () => {},
      onCloseSheet: () => {},
      onOpenRelatedTask: () => {},
      onSelectReplyTarget: () => {},
      onQuoteToReply: () => {},
      onAddTextRemark: () => {},
      onUpdateRemark: () => {},
      onDeleteRemark: () => {},
      onAnswerQuestion: () => {},
      onDecideCritical: () => {},
      onOpenReturnDialog: () => {},
      onOpenCloseDialog: () => {},
    };

    const quarantinedSheetHtml = renderToStaticMarkup(
      React.createElement(EntitySheet, { ...sheetProps, entity: quarantinedEntity }),
    );
    expect(quarantinedSheetHtml).toContain('data-quarantine-banner="true"');
    expect(quarantinedSheetHtml).toContain("Создать задачу");
    expect(quarantinedSheetHtml).not.toContain("утвердится в 1 клик");

    const quarantinedFallbackHtml = renderToStaticMarkup(
      React.createElement(EntitySheet, { ...sheetProps, entity: quarantinedWithoutLetters }),
    );
    expect(quarantinedFallbackHtml).toContain('data-slot="vrn-plan-draft"');
    expect(quarantinedFallbackHtml).not.toContain("утвердится в 1 клик");

    const threadHtml = renderToStaticMarkup(
      React.createElement(ThreadStream, {
        taskCode: "VRN-307",
        letters: [
          {
            id: 903,
            parent: null,
            sender: "Коллега",
            title: "Личное письмо",
            body: PLAN_MD_TILDES,
            createdAt: "2026-12-15T10:05:00Z",
            timeLabel: "10:05",
            status: "new",
            private: true,
          },
          {
            id: 904,
            parent: null,
            sender: "Агент",
            title: "Уже принятое письмо",
            body: PLAN_MD_TILDES,
            createdAt: "2026-12-15T10:10:00Z",
            timeLabel: "10:10",
            status: "accepted",
          },
        ],
        replyTargetId: null,
        onSelectReplyTarget: () => {},
        onQuoteLetter: () => {},
      }),
    );
    expect(threadHtml).toContain("Черновик плана");
    expect(threadHtml).not.toContain("утвердится в 1 клик");
  });
});
