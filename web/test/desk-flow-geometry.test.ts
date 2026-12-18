import { describe, expect, it } from "bun:test";
import {
  ARCH_STAGGER_STEP_PX,
  MIN_ARCH_APEX_Y,
  buildBezierPath,
  buildOverlapArchPath,
  computeOverlapArchApexY,
  computeStaggeredArchSourceX,
  computeVisibleRightEdges,
  expandHoveredTargetIds,
  matchesHoverSet,
  parseGhostTone,
  resolveGutterEndpoints,
  selectWireRouteMode,
  shouldRenderGhostHub,
  toneToCssVar,
  type SheetHorizontalBounds,
} from "@/features/desk/flow-geometry";

describe("DeskFlowLines pure geometry and tone helpers", () => {
  it("parses and styles the warning tone with var(--warning-fg) instead of falling back to c4", () => {
    expect(parseGhostTone("warning", "ghost-c4-auth-service")).toBe("warning");
    expect(toneToCssVar("warning")).toBe("var(--warning-fg)");
    expect(parseGhostTone("c4", "ghost-c4-auth-service")).toBe("c4");
    expect(parseGhostTone(undefined, "ghost-c4-auth-service")).toBe("c4");
    expect(parseGhostTone("danger", "ghost-diff-VRN-1")).toBe("danger");
    expect(parseGhostTone(undefined, "ghost-contradicts-1")).toBe("danger");
  });

  it("routes reordered adjacent sheets horizontally across the open gutter instead of forcing a sky-arch", () => {
    // User dragged Diff (idx 1) to the left of Task (idx 2), with a clean 28px gutter between them.
    const stream: SheetHorizontalBounds = {
      idx: 0,
      left: 16,
      right: 376,
      visibleRight: 376,
      dragging: false,
    };
    const diffTarget: SheetHorizontalBounds = {
      idx: 1,
      left: 404,
      right: 1164,
      visibleRight: 1164,
      dragging: false,
    };
    const taskSource: SheetHorizontalBounds = {
      idx: 2,
      left: 1192,
      right: 1832,
      visibleRight: 1832,
      dragging: false,
    };
    const sheets = [stream, diffTarget, taskSource];

    const endpoints = resolveGutterEndpoints(taskSource, diffTarget);
    expect(endpoints.reversed).toBe(true);
    expect(endpoints.x1Viewport).toBe(1192);
    expect(endpoints.x2Viewport).toBe(1164);
    expect(endpoints.gap).toBe(28);

    const mode = selectWireRouteMode({
      sourceIdx: taskSource.idx,
      targetIdx: diffTarget.idx,
      x1Viewport: endpoints.x1Viewport,
      x2Viewport: endpoints.x2Viewport,
      gap: endpoints.gap,
      allowOverlapArch: true,
      hasTargetSheet: true,
      sheets,
    });
    expect(mode).toBe("gutter");

    // Bezier curve must remain smoothly curved and x-monotonic inside [1164, 1192] when reversed.
    const path = buildBezierPath(1192, 120, 1164, 40);
    expect(path).toBe("M 1192 120 C 1176.3 120, 1179.7 40, 1164 40");
  });

  it("falls back to sky-arch for reordered sheets when an intervening sheet obstructs the gutter", () => {
    const diffTarget: SheetHorizontalBounds = {
      idx: 0,
      left: 16,
      right: 656,
      visibleRight: 656,
      dragging: false,
    };
    const specMiddle: SheetHorizontalBounds = {
      idx: 1,
      left: 684,
      right: 1324,
      visibleRight: 1324,
      dragging: false,
    };
    const taskSource: SheetHorizontalBounds = {
      idx: 2,
      left: 1352,
      right: 1992,
      visibleRight: 1992,
      dragging: false,
    };
    const sheets = [diffTarget, specMiddle, taskSource];

    const endpoints = resolveGutterEndpoints(taskSource, diffTarget);
    expect(endpoints.reversed).toBe(true);

    const mode = selectWireRouteMode({
      sourceIdx: taskSource.idx,
      targetIdx: diffTarget.idx,
      x1Viewport: endpoints.x1Viewport,
      x2Viewport: endpoints.x2Viewport,
      gap: endpoints.gap,
      allowOverlapArch: true,
      hasTargetSheet: true,
      sheets,
    });
    expect(mode).toBe("arch");
  });

  it("staggers concurrent overlap arch x1 offsets by +8px per source and clamps apexY >= 4", () => {
    // Expanded sheet: +8px per concurrent arch from the same source sheet
    const x0 = computeStaggeredArchSourceX(100, 640, 0);
    const x1 = computeStaggeredArchSourceX(100, 640, 1);
    const x2 = computeStaggeredArchSourceX(100, 640, 2);
    expect(x0).toBe(120);
    expect(x1 - x0).toBe(ARCH_STAGGER_STEP_PX);
    expect(x2 - x1).toBe(ARCH_STAGGER_STEP_PX);

    // Narrow tucked 38px spine: stays inside the visible top strip
    const narrow0 = computeStaggeredArchSourceX(54, 38, 0);
    const narrow1 = computeStaggeredArchSourceX(54, 38, 1);
    const narrow3 = computeStaggeredArchSourceX(54, 38, 3);
    expect(narrow0).toBe(73);
    expect(narrow1).toBe(81);
    expect(narrow3).toBeLessThanOrEqual(54 + 38 - 10);

    // Halo clipping guard: apexY is ALWAYS >= 4px (even for wide multi-sheet spans or shallow top padding)
    expect(computeOverlapArchApexY(16, 16, 1)).toBeGreaterThanOrEqual(MIN_ARCH_APEX_Y);
    expect(computeOverlapArchApexY(16, 16, 4)).toBe(MIN_ARCH_APEX_Y);
    expect(computeOverlapArchApexY(6, 6, 3)).toBe(MIN_ARCH_APEX_Y);

    const archPath = buildOverlapArchPath(120, 10, 500, 10, 4);
    const match = /C\s+[-\d.]+\s+([-\d.]+),\s+[-\d.]+\s+([-\d.]+),/.exec(archPath);
    expect(match).not.toBeNull();
    expect(Number(match![1])).toBeGreaterThanOrEqual(4);
    expect(Number(match![2])).toBeGreaterThanOrEqual(4);
  });

  it("gates ghost sky-arch and stem rendering on viewport visibility via shouldRenderGhostHub", () => {
    const viewportWidth = 1280;

    // Ghost cards scrolled completely off the right viewport edge -> suppress arch & stem
    expect(
      shouldRenderGhostHub(
        [
          { left: 1320, right: 1606 },
          { left: 1320, right: 1606 },
        ],
        1292,
        viewportWidth,
      ),
    ).toBe(false);

    // Ghost card barely overlapping [0, width + 4] but hubX is too far right (> width + 16) -> suppress
    expect(
      shouldRenderGhostHub([{ left: 1282, right: 1568 }], 1300, viewportWidth),
    ).toBe(false);

    // At least one ghost card overlaps [0, width + 4] AND hubX <= width + 16 -> render
    expect(
      shouldRenderGhostHub([{ left: 1240, right: 1526 }], 1224, viewportWidth),
    ).toBe(true);

    // Empty ghost list -> never render
    expect(shouldRenderGhostHub([], 900, viewportWidth)).toBe(false);
  });

  it("clamps tucked neighbors cleanly during drag without creating a bogus 640px cutout", () => {
    const visibleRights = computeVisibleRightEdges([
      { left: 16, right: 376, dragging: false }, // tucked stream
      { left: 54, right: 694, dragging: false }, // tucked 640px entity behind dragging diff
      { left: 92, right: 852, dragging: true }, // actively dragging diff
      { left: 880, right: 1520, dragging: false }, // open spec to the right
    ]);

    expect(visibleRights[0]).toBe(56);
    expect(visibleRights[1]).toBe(94); // clamped cleanly, NOT 694!
    expect(visibleRights[2]).toBe(852);
    expect(visibleRights[3]).toBe(1520);
  });

  it("resonates hover state bidirectionally between ghost.id and ghost.targetId", () => {
    const ghosts = [
      { id: "ghost-horizon-diff:VRN-12", targetId: "diff:VRN-12" },
      { id: "ghost-c4-auth", targetId: "c4:auth" },
    ];

    // Hovering ghost card illuminates both ghost.id and its open sheet targetId
    const fromGhost = expandHoveredTargetIds("ghost-horizon-diff:VRN-12", ghosts);
    expect(matchesHoverSet(fromGhost, ["diff:VRN-12"])).toBe(true);
    expect(matchesHoverSet(fromGhost, ["ghost-horizon-diff:VRN-12"])).toBe(true);
    expect(matchesHoverSet(fromGhost, ["c4:auth"])).toBe(false);

    // Hovering an in-sheet launcher for targetId illuminates the matching ghost card too
    const fromTarget = expandHoveredTargetIds("c4:auth", ghosts);
    expect(matchesHoverSet(fromTarget, ["ghost-c4-auth"])).toBe(true);
    expect(matchesHoverSet(fromTarget, ["c4:auth"])).toBe(true);
  });
});
