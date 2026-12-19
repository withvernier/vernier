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
    expect(render(makeIntakeJob())).toMatch(/Chief Coordinator|Шеф-Координатор/);
  });

  it("omits the handoff for public, pending and unprocessed items", () => {
    for (const change of [
      { confidentiality: "public" }, { status: "queued" }, { intake_brief: undefined },
    ]) {
      expect(render({ ...makeIntakeJob(), ...change })).not.toMatch(/Chief Coordinator|Шеф-Координатор/);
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
});
