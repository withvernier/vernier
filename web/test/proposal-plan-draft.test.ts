import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { mapSnapshotToLiveItems } from "@/api/use-desk-data";
import { MarkdownProse } from "@/components/ui/markdown";
import { PlanRowsView } from "@/components/ui/plan-rows-view";
import { EntitySheet } from "@/features/desk/sheets/entity-sheet";
import { ThreadStream } from "@/features/inbox/thread-stream";
import { ProposalBody, TaskTimeline } from "@/features/task-timeline/task-timeline";
import {
  EMPTY_PLAN_DRAFT_ERROR,
  INVALID_PLAN_DRAFT_ERROR,
  evaluateTakePlanDraftContext,
  extractProposalPlanDraft,
  isTrustedPlanDraftProvenance,
} from "@/lib/proposal-plan-draft";
import { buildStreamEntities, type StreamEntity } from "@/lib/stream-items";

const TRUSTED_LOCAL_PROV = {
  channel: "local",
  sender_kind: "agent",
  integrity: "trusted",
  confidentiality: "public",
};

const noopNav = {
  openTask: () => {},
  openTaskThread: () => {},
  openReview: () => {},
  openKnowledge: () => {},
};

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

function makeSheetProps(entity: StreamEntity) {
  return {
    entity,
    allEntities: [entity],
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
}

describe("VRN-303 R1 · Go/React parity for extractProposalPlanDraft & all 6 fields", () => {
  it("parses array format in both key cases with all 6 fields and ignores unknown RequiredChecks", () => {
    const arrayLowercase =
      "Описание.\n\n```vrn-plan\n" +
      `[
  {
    "text": "Согласовать парсер черновика плана",
    "paths": ["web/src/lib/proposal-plan-draft.ts", "internal/desk/proposal_plan_test.go"],
    "required_checks": ["Проверены оба регистра ключей", "Показан исходный JSON при ошибке"],
    "source": 371,
    "depends": [],
    "inputs": [{"task": "VRN-280", "part": "R1"}]
  },
  {
    "text": "Проверить отображение зависимостей и длинных путей",
    "paths": ["web/src/components/ui/plan-row-items.tsx"],
    "required_checks": ["Читаемость при 390, 1024 и 1440 px"],
    "source": 372,
    "depends": ["R1"],
    "inputs": [{"task": "VRN-299", "part": "R2"}]
  }
]` +
      "\n```";

    const resLower = extractProposalPlanDraft(arrayLowercase);
    expect(resLower.found).toBe(true);
    expect(resLower.error).toBeNull();
    expect(resLower.rows).toEqual([
      {
        Text: "Согласовать парсер черновика плана",
        Paths: ["web/src/lib/proposal-plan-draft.ts", "internal/desk/proposal_plan_test.go"],
        required_checks: ["Проверены оба регистра ключей", "Показан исходный JSON при ошибке"],
        Source: 371,
        Depends: [],
        Impact: undefined,
        Inputs: [{ task: "VRN-280", part: "R1" }],
      },
      {
        Text: "Проверить отображение зависимостей и длинных путей",
        Paths: ["web/src/components/ui/plan-row-items.tsx"],
        required_checks: ["Читаемость при 390, 1024 и 1440 px"],
        Source: 372,
        Depends: ["R1"],
        Impact: undefined,
        Inputs: [{ task: "VRN-299", part: "R2" }],
      },
    ]);

    const arrayUppercase =
      "```vrn-plan\n" +
      `[
  {
    "Text": "Утвердить формат с заглавными ключами",
    "Paths": ["web/src/components/ui/plan-draft-block.tsx"],
    "REQUIRED_CHECKS": ["Проверены заглавные ключи"],
    "RequiredChecks": ["Неизвестное поле без подчёркивания"],
    "Source": 401,
    "Depends": ["R1"],
    "Inputs": [{"Task": "VRN-300", "Part": "R1"}]
  }
]` +
      "\n```";

    const resUpper = extractProposalPlanDraft(arrayUppercase);
    expect(resUpper.found).toBe(true);
    expect(resUpper.error).toBeNull();
    expect(resUpper.rows).toEqual([
      {
        Text: "Утвердить формат с заглавными ключами",
        Paths: ["web/src/components/ui/plan-draft-block.tsx"],
        required_checks: ["Проверены заглавные ключи"],
        Source: 401,
        Depends: ["R1"],
        Impact: undefined,
        Inputs: [{ task: "VRN-300", part: "R1" }],
      },
    ]);

    const upperHtml = renderToStaticMarkup(
      React.createElement(MarkdownProse, { content: arrayUppercase }),
    );
    expect(upperHtml).not.toContain("Неизвестное поле без подчёркивания");
  });

  it("renders array and {rows}/{Rows} formats in both key cases with all 6 fields visible", () => {
    const wrappedLower =
      "```vrn-plan\n" +
      `{"rows":[{"text":"Разобрать обёртку rows","paths":["web/src/lib/plan-rows.ts"],"required_checks":["Обёртка rows не остаётся сырым JSON"],"source":501,"depends":["R1"],"inputs":[{"task":"VRN-301","part":"R1"}]}]}` +
      "\n```";

    const wrappedUpper =
      "```vrn-plan\n" +
      `{"Rows":[{"Text":"Разобрать обёртку Rows с заглавными ключами","Paths":["web/src/features/task-timeline/timeline.ts"],"Required_Checks":["Оба регистра обёртки Rows совпадают с сервером"],"Source":502,"Depends":["R1","R2"],"Inputs":[{"Task":"VRN-302","Part":"R2"}]}]}` +
      "\n```";

    const arrayBoth =
      "```vrn-plan\n" +
      `[{"text":"Согласовать парсер","paths":["web/src/lib/proposal-plan-draft.ts"],"required_checks":["Проверены оба регистра ключей"],"source":371,"depends":["R1"],"inputs":[{"task":"VRN-280","part":"R1"}]}]` +
      "\n```";

    for (const [md, checks] of [
      [
        arrayBoth,
        [
          "Согласовать парсер",
          "web/src/lib/proposal-plan-draft.ts",
          "Проверены оба регистра ключей",
          "Источник #371",
          "Зависит: R1",
          "Вход: VRN-280 · R1",
        ],
      ],
      [
        wrappedLower,
        [
          "Разобрать обёртку rows",
          "web/src/lib/plan-rows.ts",
          "Обёртка rows не остаётся сырым JSON",
          "Источник #501",
          "Зависит: R1",
          "Вход: VRN-301 · R1",
        ],
      ],
      [
        wrappedUpper,
        [
          "Разобрать обёртку Rows с заглавными ключами",
          "web/src/features/task-timeline/timeline.ts",
          "Оба регистра обёртки Rows совпадают с сервером",
          "Источник #502",
          "Зависит: R1",
          "Зависит: R2",
          "Вход: VRN-302 · R2",
        ],
      ],
    ] as const) {
      const mdHtml = renderToStaticMarkup(React.createElement(MarkdownProse, { content: md }));
      expect(mdHtml).toContain('data-slot="vrn-plan-draft"');
      for (const expected of checks) {
        expect(mdHtml).toContain(expected);
      }

      const propHtml = renderToStaticMarkup(React.createElement(ProposalBody, { body: md }));
      for (const expected of checks) {
        expect(propHtml).toContain(expected);
      }
    }
  });

  it("shows error notice and preserves exact raw JSON on malformed vrn-plan", () => {
    const cases: Array<[string, string, string]> = [
      ["```vrn-plan\n{not-json}\n```", INVALID_PLAN_DRAFT_ERROR, "{not-json}"],
      ["```vrn-plan\n   \n```", EMPTY_PLAN_DRAFT_ERROR, ""],
      ["```vrn-plan\n[]\n```", INVALID_PLAN_DRAFT_ERROR, "[]"],
      ["```vrn-plan\n{\"rows\":[]}\n```", INVALID_PLAN_DRAFT_ERROR, "{&quot;rows&quot;:[]}"],
      [
        "```vrn-plan\n[{\"text\":\"Bad source\",\"source\":\"abc\"}]\n```",
        INVALID_PLAN_DRAFT_ERROR,
        "&quot;source&quot;:&quot;abc&quot;",
      ],
      [
        "```vrn-plan\n[{\"text\":\"Bad paths\",\"paths\":\"web/src/\"}]\n```",
        INVALID_PLAN_DRAFT_ERROR,
        "&quot;paths&quot;:&quot;web/src/&quot;",
      ],
      [
        "```vrn-plan\n[{\"text\":\"Bad depends\",\"depends\":42}]\n```",
        INVALID_PLAN_DRAFT_ERROR,
        "&quot;depends&quot;:42",
      ],
      [
        "```vrn-plan\n[{\"text\":\"Bad inputs\",\"inputs\":[\"VRN-1\"]}]\n```",
        INVALID_PLAN_DRAFT_ERROR,
        "&quot;inputs&quot;:[&quot;VRN-1&quot;]",
      ],
    ];

    for (const [body, expectedErr, expectedRaw] of cases) {
      const ext = extractProposalPlanDraft(body);
      expect(ext.found).toBe(true);
      expect(ext.rows).toBeNull();
      expect(ext.error).toBe(expectedErr);

      const html = renderToStaticMarkup(
        React.createElement(MarkdownProse, { content: body, allowOneClickPlanDraft: true }),
      );
      expect(html).toContain('data-slot="vrn-plan-draft-error"');
      expect(html).toContain(expectedErr);
      if (expectedRaw) {
        expect(html).toContain(expectedRaw);
      }
      expect(html).not.toContain("утвердится в 1 клик");
    }
  });
});

describe("VRN-303 R1 · Examples, quotes, multi-block priority, and action context", () => {
  it("never promises approval on vrn-plan-example or blockquote in docs, and skips quote before real block", () => {
    const exampleDoc =
      "Пример формата:\n\n```vrn-plan-example\n[{\"text\":\"Пример в документации\"}]\n```";
    expect(extractProposalPlanDraft(exampleDoc).found).toBe(false);
    const exampleHtml = renderToStaticMarkup(
      React.createElement(MarkdownProse, { content: exampleDoc, allowOneClickPlanDraft: true }),
    );
    expect(exampleHtml).not.toContain('data-slot="vrn-plan-draft"');
    expect(exampleHtml).not.toContain("утвердится");
    expect(exampleHtml).toContain("Пример в документации");

    const quotedDoc =
      "Цитата:\n\n> ```vrn-plan\n> [{\"text\":\"Цитата из документации\"}]\n> ```";
    expect(extractProposalPlanDraft(quotedDoc).found).toBe(false);
    const quotedHtml = renderToStaticMarkup(
      React.createElement(MarkdownProse, { content: quotedDoc, allowOneClickPlanDraft: true }),
    );
    expect(quotedHtml).not.toContain('data-slot="vrn-plan-draft"');
    expect(quotedHtml).not.toContain("утвердится");
    expect(quotedHtml).toContain("Цитата из документации");

    const quotedThenReal =
      "> ```vrn-plan\n> [{\"text\":\"Цитата\"}]\n> ```\n\n```vrn-plan\n[{\"text\":\"Реальный план\"}]\n```";
    const extracted = extractProposalPlanDraft(quotedThenReal);
    expect(extracted.found).toBe(true);
    expect(extracted.blocks).toHaveLength(1);
    expect(extracted.rows?.[0].Text).toBe("Реальный план");

    const combinedHtml = renderToStaticMarkup(
      React.createElement(MarkdownProse, { content: quotedThenReal, allowOneClickPlanDraft: true }),
    );
    expect(combinedHtml).toContain('data-plan-block-role="server-selected"');
    expect(combinedHtml).toContain("Реальный план");
    expect(combinedHtml).toContain("утвердится в 1 клик");
  });

  it("clearly marks which block the server accepts when multiple vrn-plan blocks exist", () => {
    const multi =
      "```vrn-plan\n[{\"text\":\"Первый блок\"}]\n```\n\n```vrn-plan\n[{\"text\":\"Второй блок\"}]\n```";
    const ext = extractProposalPlanDraft(multi);
    expect(ext.blocks).toHaveLength(2);
    expect(ext.rows?.[0].Text).toBe("Первый блок");

    const mdHtml = renderToStaticMarkup(
      React.createElement(MarkdownProse, { content: multi, allowOneClickPlanDraft: true }),
    );
    expect(mdHtml).toContain('data-plan-block-role="server-selected"');
    expect(mdHtml).toContain('data-plan-block-role="server-ignored"');
    expect(mdHtml).toContain("Примет сервер · блок 1 из 2");
    expect(mdHtml).toContain("Игнорируется сервером · блок 2 из 2");

    const propHtml = renderToStaticMarkup(
      React.createElement(ProposalBody, { body: multi, allowOneClickPlanDraft: true }),
    );
    expect(propHtml).toContain("Примет и утвердит сервер · блок 1 из 2");
    expect(propHtml).toContain("Игнорируется сервером · блок 2 из 2");

    const badFirst =
      "```vrn-plan\n{not-json}\n```\n\n```vrn-plan\n[{\"text\":\"Второй блок\"}]\n```";
    const badExt = extractProposalPlanDraft(badFirst);
    expect(badExt.found).toBe(true);
    expect(badExt.rows).toBeNull();
    expect(badExt.error).toBe(INVALID_PLAN_DRAFT_ERROR);
    const badHtml = renderToStaticMarkup(
      React.createElement(MarkdownProse, { content: badFirst, allowOneClickPlanDraft: true }),
    );
    expect(badHtml).toContain('data-slot="vrn-plan-draft-error"');
    expect(badHtml).toContain("{not-json}");
    expect(badHtml).toContain("Игнорируется сервером · блок 2 из 2");
    expect(badHtml).not.toContain("утвердится в 1 клик");
  });

  it("matches server applyTakePlanDraft context: no false promise for private letter, group, or untrusted", () => {
    expect(isTrustedPlanDraftProvenance(false, false, TRUSTED_LOCAL_PROV)).toBe(true);
    expect(isTrustedPlanDraftProvenance(false, false, null)).toBe(false);
    expect(isTrustedPlanDraftProvenance(false, true, TRUSTED_LOCAL_PROV)).toBe(false);
    expect(isTrustedPlanDraftProvenance(true, false, TRUSTED_LOCAL_PROV)).toBe(false);
    expect(
      isTrustedPlanDraftProvenance(false, false, {
        ...TRUSTED_LOCAL_PROV,
        confidentiality: "private",
      }),
    ).toBe(false);
    expect(
      isTrustedPlanDraftProvenance(false, false, { ...TRUSTED_LOCAL_PROV, channel: "jira" }),
    ).toBe(false);
    expect(
      isTrustedPlanDraftProvenance(false, false, {
        ...TRUSTED_LOCAL_PROV,
        sender_kind: "external_ai",
      }),
    ).toBe(false);

    expect(
      evaluateTakePlanDraftContext({
        isPendingTake: true,
        approvePlan: true,
        provenance: TRUSTED_LOCAL_PROV,
      }).willAutoApprove,
    ).toBe(true);
    expect(
      evaluateTakePlanDraftContext({
        isPendingTake: true,
        group: true,
        provenance: TRUSTED_LOCAL_PROV,
      }),
    ).toEqual({ willAutoApprove: false, reason: "group" });
    expect(
      evaluateTakePlanDraftContext({
        isPendingTake: true,
        private: true,
        provenance: TRUSTED_LOCAL_PROV,
      }),
    ).toEqual({ willAutoApprove: false, reason: "private" });
    expect(
      evaluateTakePlanDraftContext({
        isPendingTake: true,
        approvePlan: false,
        provenance: TRUSTED_LOCAL_PROV,
      }),
    ).toEqual({ willAutoApprove: false, reason: "approve_plan_disabled" });

    const planBody =
      "Предложение с планом.\n\n```vrn-plan\n" +
      `[{"text":"Шаг плана","paths":["web/src/lib/proposal-plan-draft.ts"]}]` +
      "\n```";

    // A trusted draft still needs a separate decision by default.
    const trustedEntity = projectEntity({
      letters: [
        {
          id: 701,
          title: "Доверенное предложение",
          sender: "Агент",
          status: "pending",
          created_at: "2026-12-15T10:00:00Z",
          body: planBody,
          provenance: TRUSTED_LOCAL_PROV,
        },
      ],
    });
    const trustedHtml = renderToStaticMarkup(
      React.createElement(TaskTimeline, { entity: trustedEntity }),
    );
    expect(trustedHtml).toContain("На отдельное утверждение");
    expect(trustedHtml).not.toContain("Утвердится сервером при принятии");

    // Private pending letter -> NO approval promise anywhere in timeline or thread!
    const privateEntity = projectEntity({
      letters: [
        {
          id: 702,
          title: "Личное предложение",
          sender: "Вы",
          status: "pending",
          private: true,
          created_at: "2026-12-15T10:00:00Z",
          body: planBody,
          provenance: { ...TRUSTED_LOCAL_PROV, confidentiality: "private" },
        },
      ],
    });
    const privateSheetHtml = renderToStaticMarkup(
      React.createElement(EntitySheet, makeSheetProps(privateEntity)),
    );
    expect(privateSheetHtml).not.toContain("утвердится");
    expect(privateSheetHtml).not.toContain("Утвердится");

    // Group entity -> NO approval promise!
    const groupEntity: StreamEntity = {
      ...projectEntity({
        tasks: [
          {
            id: "grp-1",
            number: 800,
            title: "Группа задач",
            kind: "group",
            state: "open",
          },
        ],
      }),
      isPending: true,
      letters: [],
      markdownBody: planBody,
    };
    const groupSheetHtml = renderToStaticMarkup(
      React.createElement(EntitySheet, makeSheetProps(groupEntity)),
    );
    expect(groupSheetHtml).not.toContain("утвердится");
    expect(groupSheetHtml).not.toContain("Утвердится");

    // ThreadStream with vrn-plan-example does not collapse it as a server proposal plan.
    const threadExampleHtml = renderToStaticMarkup(
      React.createElement(ThreadStream, {
        taskCode: "VRN-303",
        letters: [
          {
            id: 703,
            parent: null,
            sender: "Агент",
            title: "Пример",
            body: "```vrn-plan-example\n[{\"text\":\"Пример\"}]\n```",
            createdAt: "2026-12-15T10:00:00Z",
            timeLabel: "10:00",
            status: "accepted",
          },
        ],
        replyTargetId: null,
        onSelectReplyTarget: () => {},
        onQuoteLetter: () => {},
      }),
    );
    expect(threadExampleHtml).not.toContain("План из письма");
    expect(threadExampleHtml).not.toContain("утвердится");
  });

  it("renders long paths with wrapping instead of truncation for mobile/tablet/desktop readability", () => {
    const longPath =
      "internal/desk/services/verification/proposal_plan_draft_validator_very_long_filename_test.go";
    const html = renderToStaticMarkup(
      React.createElement(PlanRowsView, {
        rows: [
          {
            Text: "Проверить перенос длинного пути",
            Paths: [longPath],
            Depends: ["R1"],
            Inputs: [{ task: "VRN-303", part: "R1" }],
            Source: 371,
            required_checks: ["Читаемость на 390px"],
          },
        ],
      }),
    );
    expect(html).toContain(longPath);
    expect(html).toContain("break-all");
    expect(html).not.toContain('class="min-w-0 truncate"');
  });
});
