import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { Editable } from "@/components/dice/editable";
import {
  SelectionActions,
  SelectionComposer,
  SelectionPlanActions,
} from "@/components/dice/selection-toolbar-content";
import {
  readSelectionAnchor,
  selectionToolbarPosition,
} from "@/components/dice/selection-toolbar-state";
import { Timeline, TimelineItem } from "@/components/dice/timeline";
import { CommandPalettePanel } from "@/components/ui/command-palette";
import { PlanDraftBlock } from "@/components/ui/plan-draft-block";
import { parseProposalPlanDraftPayload } from "@/lib/proposal-plan-draft";

const noAction = () => {};

function textSelection(
  text: string,
  rect: {
    top: number;
    bottom: number;
    left: number;
    width: number;
    height: number;
  },
) {
  const node = {} as Node;
  const container = {
    contains: (descendant: Node) => descendant === node,
  } as HTMLElement;
  const selection = {
    isCollapsed: false,
    rangeCount: 1,
    toString: () => text,
    getRangeAt: () => ({
      commonAncestorContainer: node,
      getBoundingClientRect: () => rect,
    }),
  } as unknown as Selection;
  return { selection, container };
}

describe("selection toolbar boundaries and actions", () => {
  it("normalizes the selected text and anchors its complete visible range", () => {
    const { selection, container } = textSelection("  Акт\n  принят\t  ", {
      left: 260,
      width: 120,
      top: 90,
      bottom: 116,
      height: 26,
    });
    const anchor = readSelectionAnchor(container, selection, 720);
    expect(anchor).toEqual({
      text: "Акт принят",
      centerX: 320,
      top: 90,
      bottom: 116,
    });
    expect(selectionToolbarPosition(anchor!, false, 390, 720)).toEqual({
      placement: "top",
      left: 213,
      top: 80,
    });
    expect(selectionToolbarPosition(anchor!, true, 390, 720)).toEqual({
      placement: "bottom",
      left: 202,
      top: 126,
    });
  });

  it("ignores an outside, short, offscreen, or zero-size selection", () => {
    const rect = { left: 0, width: 100, top: 10, bottom: 20, height: 10 };
    const visible = textSelection("Фрагмент", rect);
    expect(readSelectionAnchor(null, visible.selection, 720)).toBeNull();
    expect(
      readSelectionAnchor(
        { contains: () => false } as unknown as HTMLElement,
        visible.selection,
        720,
      ),
    ).toBeNull();
    for (const candidate of [
      textSelection("да", rect),
      textSelection("Снаружи", { ...rect, top: 810, bottom: 820 }),
      textSelection("Невидимый", { ...rect, width: 0, height: 0 }),
    ]) {
      expect(
        readSelectionAnchor(candidate.container, candidate.selection, 720),
      ).toBeNull();
    }
  });

  it("keeps dispute precedence, all three plan destinations and the composer controls", () => {
    const actions = renderToStaticMarkup(
      <SelectionActions
        copied={false}
        onCopy={noAction}
        onVerify={noAction}
        onUse={noAction}
        onDispute={noAction}
        onAnnotate={noAction}
        onQuote={noAction}
      />,
    );
    expect(actions).toContain("Проверить");
    expect(actions).toContain("Оспорить");
    expect(actions).not.toContain("Замечание");
    expect(actions).toContain('aria-label="Копировать"');
    expect(actions.indexOf("В план…")).toBeLessThan(
      actions.indexOf("Ответить"),
    );

    const plan = renderToStaticMarkup(
      <SelectionPlanActions onSelect={noAction} onDismiss={noAction} />,
    );
    expect(plan).toContain("Черновик плана / критерий");
    expect(plan).toContain("Предложение OpenSpec");
    expect(plan).toContain("Архитектурное решение (ADR)");

    const draft = renderToStaticMarkup(
      <SelectionComposer
        mode="dispute"
        text="Цитата"
        sourceLabel="Письмо"
        inputRef={{ current: null }}
        note=" "
        onChange={noAction}
        onDismiss={noAction}
        onSubmit={noAction}
      />,
    );
    expect(draft).toContain("Оспорить утверждение · Письмо");
    expect(draft).toContain("«Цитата»");
    expect(draft).toContain('disabled=""');
  });
});

it("retains accessible preview, step states and palette shortcuts", () => {
  const editable = renderToStaticMarkup(
    <Editable value="" onSave={noAction} placeholder="Новый заголовок" />,
  );
  expect(editable).toContain('aria-label="Редактировать текст"');
  expect(editable).toContain("Новый заголовок");
  expect(editable).not.toContain("editable-input");
  for (const orientation of ["horizontal", "vertical"] as const) {
    const timeline = renderToStaticMarkup(
      <Timeline orientation={orientation}>
        <TimelineItem index={0} title="Подготовка" state="done" />
        <TimelineItem
          index={1}
          title="Проверка"
          state="current"
          time="10:30"
          detail="В процессе"
          isLast
        />
      </Timeline>,
    );
    expect(timeline).toContain(`data-orientation="${orientation}"`);
    expect(timeline).toContain('data-state="current" aria-current="step"');
    expect(timeline.match(/data-slot="timeline-connector"/g)).toHaveLength(1);
    expect(timeline).toContain("10:30");
  }
  const palette = renderToStaticMarkup(
    <CommandPalettePanel actions={[]} onClose={noAction} />,
  );
  expect(palette).toContain('role="combobox"');
  expect(palette).toContain('aria-expanded="false"');
  expect(palette).toContain('placeholder="Поиск"');
  expect(palette).not.toContain("навигация");
  expect(palette).not.toContain("Esc");
});

it("retains plan source, input action, checks and selected draft errors", () => {
  const rawCode =
    '[{"text":"Критерий","source":21,"inputs":[{"task":"VRN-17","part":"R2"}],"required_checks":["Проверка"]}]';
  const markup = renderToStaticMarkup(
    <PlanDraftBlock
      parsed={parseProposalPlanDraftPayload(rawCode)}
      rawCode={rawCode}
      role="server-selected"
      blockNumber={1}
      totalServerBlocks={2}
      allowOneClickPlanDraft
    />,
  );
  expect(markup).toContain('data-plan-block-role="server-selected"');
  expect(markup).toContain("Источник #21");
  expect(markup).toContain("Вход: VRN-17 · R2");
  expect(markup).toContain("Проверка");

  const error = renderToStaticMarkup(
    <PlanDraftBlock
      parsed={parseProposalPlanDraftPayload("{")}
      rawCode="{"
      role="server-selected"
      blockNumber={1}
      totalServerBlocks={2}
      allowOneClickPlanDraft
    />,
  );
  expect(error).toContain('data-slot="vrn-plan-draft-error"');
  expect(error).toContain("сервер отклонит принятие письма");
  expect(error).toContain("<code>{</code>");
});
