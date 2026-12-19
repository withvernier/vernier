import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { ScreenshotLightbox, type ReviewArtifact } from "@/features/desk/sheets/review-artifacts-panel";
import {
  currentScreenshot, moveSelection, prepareReturn, relativePoint, ScreenshotReview, selectionArea,
} from "@/features/desk/sheets/screenshot-remark";
import { screenshotLabels } from "@/features/desk/sheets/screenshot-remark-labels";
import { submitReturnWithRemarks } from "@/features/desk/sliding/use-desk-controls";
import type { UnifiedRemark } from "@/features/stream/stream-diff-pane";
import { buildStreamEntities } from "@/lib/stream-items";

const tree = "a".repeat(40);
const shot: ReviewArtifact = {
  id: 21, request_id: 800, task_key: "VRN-19", part_key: "R2", tree_sha: tree,
  kind: "screenshot", provenance: "agent_uploaded", variant: "after", group_key: "pair",
  media_type: "image/png", size_bytes: 4096, blob_sha256: "abc", created_at: "",
  content_url: "/api/review-artifacts/21/content", caption: "After",
};

function reviewFixture() {
  const remarks: UnifiedRemark[] = [];
  const ref = {
    requestId: 800, partKey: "R2", taskId: "task-19",
    evidence: [{ tree_sha: tree, scenario: "smoke", required: true, status: "passed" as const }],
  };
  const [entity] = buildStreamEntities([], [{
    id: "live-req-800", task: shot.task_key, part: shot.part_key, title: "Test", kind: "review", level: "L2",
    status: "pending", liveRef: ref, risk: "low", riskReason: "", author: "", time: "", unread: true,
    body: [], messages: [], summary: "", unblocks: [], paths: [], timeline: [],
  }], []);
  let opens = 0;
  const review = {
    entity,
    onAddTextRemark: (anchor: string, note: string) => remarks.push({ anchor, note, id: "n", source: "text" }),
    onOpenReturnDialog: () => { opens++; },
  };
  return { review, remarks, opens: () => opens };
}

describe("screenshot return drafts", () => {
  const box = { left: 20, top: 10, width: 400, height: 200 };
  const area = { x: 25, y: 10, width: 75, height: 90 };

  it("measures a reverse drag relative to the rendered image, clipping outside its bounds", () => {
    const end = relativePoint(box, 120, 30)!;
    expect(selectionArea(relativePoint(box, 800, 430)!, end)).toEqual(area);
    expect(relativePoint(box, 0, 0)).toEqual({ x: 0, y: 0 });
    expect(relativePoint({ ...box, width: 0 }, 120, 30)).toBeNull();
    expect(selectionArea(end, end)).toBeNull();
    expect(selectionArea(end, { ...end, x: 0 })).toBeNull();
    expect(moveSelection(area, "ArrowRight", false)).toEqual(area);
    expect(moveSelection(area, "ArrowDown", true)).toEqual(area);
    expect(moveSelection(area, "ArrowUp", true)?.height).toBe(89);
    expect(moveSelection(null, "ArrowLeft", false)?.x).toBe(39);
  });

  it("keeps historical or unverified shots read-only even when paired with a current shot", () => {
    const { review, remarks, opens } = reviewFixture();
    const before = { ...shot, id: 20, variant: "before" as const, request_id: 799 };
    const render = (initialMode: "before" | "after") => renderToStaticMarkup(
      <ScreenshotReview.Provider value={review}>
        <ScreenshotLightbox artifact={shot} pair={{ groupKey: "pair", before, after: shot }}
          initialMode={initialMode} expectedTreeSha={tree} onClose={() => {}} />
      </ScreenshotReview.Provider>,
    );
    expect(render("before")).not.toContain("<textarea");
    expect(render("after")).toContain("<textarea");
    for (const change of [{ tree_sha: "" }, { tree_sha: "b".repeat(40) }, { request_id: 799 },
      { part_key: "R1" }, { task_key: "VRN-99" }]) {
      expect(prepareReturn(review, { ...shot, ...change }, area, "adjust", "shot #21")).toBe(false);
    }
    expect(prepareReturn(review, shot, null, "adjust", "shot #21")).toBe(false);
    expect(prepareReturn(review, shot, area, "  ", "shot #21")).toBe(false);
    expect(prepareReturn({ ...review, isMutating: true }, shot, area, "note", "shot #21")).toBe(false);
    review.entity.liveRef!.evidence = [];
    expect(currentScreenshot(review, shot)).toBe(false);
    expect(remarks).toHaveLength(0);
    expect(opens()).toBe(0);
  });

  it("only opens a draft and preserves coordinates, request, part and tree on explicit return", async () => {
    const { review, remarks, opens } = reviewFixture();
    expect(prepareReturn(review, shot, area, "  Resize  ", "shot #21")).toBe(true);
    expect(opens()).toBe(1);
    expect(remarks).toHaveLength(1);
    let submitted = "";
    await submitReturnWithRemarks({
      entity: review.entity, remarks, reason: "Existing draft",
      onDecide: (_items, _verdict, reason) => { submitted = reason ?? ""; },
      onSuccess: () => {},
    });
    for (const value of ["Existing draft", "shot #21", "VRN-19", "R2", "request #800",
      "xywh(25%, 10%, 75%, 90%)", tree, "Resize"]) expect(submitted).toContain(value);
  });

  it("includes the same actions for each locale", () => {
    expect(Object.keys(screenshotLabels)).toHaveLength(9);
    for (const labels of Object.values(screenshotLabels)) {
      expect(Object.values(labels).every(value => value.trim().length > 0)).toBe(true);
    }
  });
});
