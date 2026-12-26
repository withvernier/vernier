import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { makeIntakeJob } from "../../../test/coordinator-ui-fixtures";
import { buildCoordinatorHandoff, CoordinatorIntakePanel } from "./coordinator-intake-panel";
import type { CoordinatorIntakeJobView } from "./types";

function render(job: CoordinatorIntakeJobView) {
  let enqueues = 0;
  const markup = renderToStaticMarkup(
    <CoordinatorIntakePanel jobs={[job]} enabled busyAction={null} onEnqueue={() => { enqueues++; }} />,
  );
  expect(enqueues).toBe(0);
  return markup;
}

describe("meeting summary handoff", () => {
  it("offers a review action on a completed private brief with no automatic submission", () => {
    expect(render(makeIntakeJob())).toMatch(/Chief Coordinator|Шеф-координатор/);
  });

  it("omits the handoff for public, pending and unprocessed items", () => {
    for (const change of [
      { confidentiality: "public" }, { status: "queued" }, { intake_brief: undefined },
    ]) {
      expect(render({ ...makeIntakeJob(), ...change })).not.toMatch(/Chief Coordinator|Шеф-координатор/);
    }
  });

  it("sends only the edited text and keeps a stable reference on retry", () => {
    const sourceRef = "chief-summary:retry-id";
    const draft = "  Согласовать срок релиза с командой.  ";
    const request = buildCoordinatorHandoff(draft, sourceRef);
    expect(request).toEqual({
      source_kind: "derived",
      source_ref: sourceRef,
      body: "Согласовать срок релиза с командой.",
      confidentiality: "public",
      sync: false,
    });
    expect(buildCoordinatorHandoff(draft, sourceRef)).toEqual(request);
    expect(buildCoordinatorHandoff(" \n ", sourceRef)).toBeNull();
  });

  it("renders human-readable IFC badges and preserves technical labels in title tooltips", () => {
    const privateHtml = render({ ...makeIntakeJob(), integrity: "untrusted", confidentiality: "private" });
    expect(privateHtml).toContain('title="integrity:untrusted"');
    expect(privateHtml).toContain('title="private"');
    expect(privateHtml).toMatch(/Внешний источник|External input/);
    expect(privateHtml).toMatch(/Только для команды|Team only/);
    expect(privateHtml).not.toContain(">integrity:untrusted<");
    expect(privateHtml).not.toContain(">private<");

    const publicHtml = render({ ...makeIntakeJob(), integrity: "verified", confidentiality: "public" });
    expect(publicHtml).toContain('title="integrity:verified"');
    expect(publicHtml).toContain('title="public"');
    expect(publicHtml).toMatch(/Видно агентам|Visible to agents/);
    expect(publicHtml).not.toContain(">public<");
  });
});
