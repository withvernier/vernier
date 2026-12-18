import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import type { ClaimView } from "@/api/generated/model";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { DocSheet } from "@/features/desk/sheets/doc-sheet";
import { EntityClaims } from "@/features/desk/sheets/entity-claims";
import { EntityConversation } from "@/features/desk/sheets/entity-conversation";
import { EntityQuarantine } from "@/features/desk/sheets/entity-quarantine";
import {
  canCloseEntityFromProperties,
  EntityPropertiesContent,
  EntitySheetHeader,
} from "@/features/desk/sheets/entity-sheet-header";
import { SpecSheet } from "@/features/desk/sheets/plan-sheet";
import { LEVEL_COLOR } from "@/lib/color-coding";
import { dedupeUnblocks } from "@/lib/stream-entities";
import { entityStateMeta, type StreamEntity } from "@/lib/stream-items";

const noop = () => {};

function task(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "VRN-42",
    code: "VRN-42",
    number: 42,
    title: "Check sheet contracts",
    kind: "review",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    isPending: true,
    state: "review",
    unread: false,
    time: "12:00",
    author: "Agent",
    summary: "",
    branch: "feat/review",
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
    hasConversation: true,
    hasDiff: true,
    ...overrides,
  };
}

describe("Desk sheet sections", () => {
  it("keeps document metadata, requirements and related links in reading order", () => {
    const doc: KnowledgeDoc = {
      id: "ui-sheet",
      category: "spec",
      code: "sheet-contract",
      title: "Document reader",
      status: "accepted",
      updated: "2026-12-17",
      summary: "Preview the existing document.",
      affectsC4: ["desk"],
      requirements: [
        { id: "REQ-1", title: "Show requirements", scenarios: ["Read body"] },
      ],
      sections: [{ heading: "Body", body: "The **reader body**." }],
    };
    const html = renderToStaticMarkup(
      <DocSheet
        doc={doc}
        onCloseSheet={noop}
        onFoldSheet={noop}
        onReportDrift={noop}
      />,
    );
    expect(html).toContain('data-doc-passport="true"');
    expect(html).toContain("<strong>reader body</strong>");
    expect(html).toContain('data-flow-link="c4:desk"');
    expect(html).toContain('aria-label="Сообщить о дрейфе"');
    expect(html).toContain('data-fold-trigger="true"');
    expect(html.indexOf("Document reader")).toBeLessThan(
      html.indexOf("reader body"),
    );
    expect(html.indexOf("Оглавление")).toBeLessThan(
      html.indexOf("reader body"),
    );
    expect(html.indexOf("reader body")).toBeLessThan(
      html.indexOf('data-flow-link="c4:desk"'),
    );
    const readOnly = renderToStaticMarkup(
      <DocSheet doc={doc} onCloseSheet={noop} />,
    );
    expect(readOnly).not.toContain('aria-label="Сообщить о дрейфе"');
  });

  it("preserves plan criterion status and only exposes a diff action when available", () => {
    const entity = task({
      parts: [
        {
          key: "R1",
          text: "Review documentation",
          state: "accepted",
          paths: ["docs/guide.md"],
          requiredChecks: ["Unit test"],
          testGuardPassed: false,
        },
      ],
      openspecFiles: [{ path: "proposal.md", body: "**Reason for the plan**" }],
      history: [
        {
          id: 8,
          key: "R1",
          at: "12:00",
          decision: "approve",
          reason: "Accepted",
          commitSha: "a".repeat(40),
        },
      ],
    });
    const markup = (e: StreamEntity) =>
      renderToStaticMarkup(
        <SpecSheet
          entity={e}
          allEntities={[e]}
          onAddTextRemark={noop}
          onQuoteToReply={noop}
          onOpenDiffSheet={noop}
          onCloseSheet={noop}
        />,
      );
    const html = markup(entity);
    expect(html).toContain("test-guard ✕");
    expect(html).toContain('data-history-diff-btn="R1"');
    expect(html).toContain("<strong>Reason for the plan</strong>");
    expect(html.indexOf("Критерии приёмки")).toBeLessThan(
      html.indexOf("История решений"),
    );
    expect(markup({ ...entity, hasDiff: false, history: [] })).not.toContain(
      "Дифф",
    );
  });

  it("keeps draft remarks visible and offers return only for pending open discussions", () => {
    const render = (entity: StreamEntity) =>
      renderToStaticMarkup(
        <EntityConversation
          entity={entity}
          remarks={[
            {
              id: "r1",
              source: "text",
              anchor: "Selected quote",
              note: "Keep this draft",
            },
          ]}
          replyTargetId={null}
          onOpenRelatedTask={noop}
          onSelectReplyTarget={noop}
          onQuoteToReply={noop}
          onUpdateRemark={noop}
          onDeleteRemark={noop}
          onPromoteRemarkToSpec={noop}
          onAnswerQuestion={noop}
          onDecideCritical={noop}
          onOpenReturnDialog={noop}
          progress={null}
          handleVerifyMessage={noop}
          handleUseMessageInPlan={noop}
          handleDisputeMessage={noop}
          parentEntity={undefined}
          childEntities={[]}
        />,
      );
    const pending = render(task({ unblocks: ["VRN-99"] }));
    expect(pending).toContain("Keep this draft");
    expect(pending).toContain("Отправить с возвратом");
    expect(pending).toContain("В критерий OpenSpec");
    expect(pending).toContain("VRN-99");
    const closed = render(task({ closedStatus: "cancelled" }));
    expect(closed).toContain("Keep this draft");
    expect(closed).not.toContain("Отправить с возвратом");
  });

  it("keeps contradicted claim dismissal unavailable and recovery visible for hidden claims", () => {
    const claim: ClaimView = {
      id: "cl-1",
      statement: "The checked scope has changed.",
      claim_state: "contradicted",
      confidentiality: "public",
      created_at: "",
      evidence: [],
      integrity: "trusted",
      scope: null,
      source_locator: null,
    };
    const render = (visible: ClaimView[]) =>
      renderToStaticMarkup(
        <EntityClaims
          onAttestClaim={noop}
          attestingClaimId={null}
          taskClaims={[claim]}
          visibleClaims={visible}
          hiddenClaimsCount={1 - visible.length}
          handleClaimAttest={async () => {}}
          restoreHiddenClaims={noop}
        />,
      );
    expect(render([claim])).toContain('data-claim-state="contradicted"');
    expect(render([claim])).not.toContain("data-claim-dismiss");
    expect(render([])).toContain('data-epistemic-strip-hidden="true"');
  });

  it("preserves quarantine selection and disables linking while an action is pending", () => {
    const html = renderToStaticMarkup(
      <EntityQuarantine
        entity={task({ origin: "external_ai" })}
        onOpenRelatedTask={noop}
        quarantinePending="link"
        selectedLinkTask="VRN-42"
        setSelectedLinkTask={noop}
        supersededTarget={null}
        isQuarantined
        suggestedTaskTarget={null}
        activeOpenTasks={[task()]}
        handleLinkSelectedTask={async () => {}}
        auditFindings={["Review the external message"]}
        handleQuarantineClick={async () => {}}
      />,
    );
    expect(html).toContain("Review the external message");
    expect(html).toMatch(/<option value="VRN-42" selected=""/);
    expect(html).toMatch(/data-quarantine-task-picker="true" disabled=""/);
    expect(html).toContain("Привязать к VRN-42");
  });

  it("omits Закрыть задачу in EntitySheetHeader properties for MAIL items without task backing", () => {
    const mailProposal = task({
      id: "MAIL-42",
      code: "MAIL-42",
      kind: "review",
      level: "L1",
      state: "needs_plan",
      isPending: true,
      origin: "internal",
      taskItem: undefined,
      liveRef: { letterId: 42 },
    });
    const realTask = task({
      id: "VRN-42",
      code: "VRN-42",
      liveRef: { taskId: "task-42-uuid" },
    });

    expect(canCloseEntityFromProperties(mailProposal)).toBe(false);
    expect(canCloseEntityFromProperties(realTask)).toBe(true);

    const mailPropsHtml = renderToStaticMarkup(
      <EntityPropertiesContent
        entity={mailProposal}
        onOpenSpecSheet={noop}
        onOpenCloseDialog={noop}
      />,
    );
    expect(mailPropsHtml).toContain("Свойства MAIL-42");
    expect(mailPropsHtml).not.toContain("Закрыть задачу");

    const taskPropsHtml = renderToStaticMarkup(
      <EntityPropertiesContent
        entity={realTask}
        onOpenSpecSheet={noop}
        onOpenCloseDialog={noop}
      />,
    );
    expect(taskPropsHtml).toContain("Закрыть задачу VRN-42");

    const headerHtml = renderToStaticMarkup(
      <EntitySheetHeader
        entity={mailProposal}
        allEntities={[mailProposal]}
        diffOpen={false}
        specOpen={false}
        canClose
        onOpenDiffSheet={noop}
        onOpenSpecSheet={noop}
        onOpenRelatedTask={noop}
        onCloseSheet={noop}
        onOpenCloseDialog={noop}
        lc={LEVEL_COLOR[mailProposal.level]}
        meta={entityStateMeta(mailProposal)}
        hasSpecOrPlan={false}
      />,
    );
    expect(headerHtml).toContain("MAIL-42");
    expect(headerHtml).toContain("Предложение");
    expect(headerHtml).not.toContain("Закрыть задачу");
  });

  it("deduplicates unblock entries by task code and renders single-line chips", () => {
    expect(
      dedupeUnblocks([
        "VRN-532 · P1: Синхронизировать 12 тем...",
        "VRN-532",
        "VRN-531",
        "VRN-531 · Huma",
      ]),
    ).toEqual([
      "VRN-532 · P1: Синхронизировать 12 тем...",
      "VRN-531 · Huma",
    ]);

    const html = renderToStaticMarkup(
      <EntityConversation
        entity={task({
          unblocks: ["VRN-532 · P1: Длинный заголовок", "VRN-532"],
        })}
        remarks={[]}
        replyTargetId={null}
        onOpenRelatedTask={noop}
        onSelectReplyTarget={noop}
        onQuoteToReply={noop}
        onUpdateRemark={noop}
        onDeleteRemark={noop}
        onPromoteRemarkToSpec={noop}
        onAnswerQuestion={noop}
        onDecideCritical={noop}
        onOpenReturnDialog={noop}
        progress={null}
        handleVerifyMessage={noop}
        handleUseMessageInPlan={noop}
        handleDisputeMessage={noop}
        parentEntity={undefined}
        childEntities={[]}
      />,
    );

    const buttons = html.match(/<button\b[^>]*>.*?<\/button>/g) ?? [];
    const unblockButtons = buttons.filter((btn) => btn.includes("VRN-532"));
    expect(unblockButtons).toHaveLength(1);
    expect(unblockButtons[0]).toContain('title="VRN-532 · P1: Длинный заголовок"');
    expect(unblockButtons[0]).toContain("text-left");
    expect(unblockButtons[0]).toContain(
      '<span class="shrink-0 font-mono font-medium text-foreground">VRN-532</span>',
    );
    expect(unblockButtons[0]).toContain(
      '<span class="truncate text-muted-foreground">P1: Длинный заголовок</span>',
    );
  });
});
