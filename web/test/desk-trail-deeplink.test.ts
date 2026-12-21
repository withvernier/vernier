import { describe, expect, it } from "bun:test";
import { resolveInitialDeepLink } from "@/app/use-desk-trail";
import type { DeskSheet } from "@/features/desk/sliding-desk";
import { withWindow } from "./with-window";

const STREAM_SHEET: DeskSheet = { id: "stream:root", kind: "stream" };

describe("resolveInitialDeepLink hash overlay routing", () => {
  it("routes #day to the Today Shift overlay", () => {
    const result = withWindow({ location: { search: "", hash: "#day" } }, () =>
      resolveInitialDeepLink([], [], null, {}, STREAM_SHEET),
    );
    expect(result).toEqual({
      overlayOverride: { kind: "today" },
      suppressSavedSpace: true,
      markApplied: true,
    });
  });

  it("routes #chat to the Agent Chat overlay", () => {
    const result = withWindow({ location: { search: "", hash: "#chat" } }, () =>
      resolveInitialDeepLink([], [], null, {}, STREAM_SHEET),
    );
    expect(result).toEqual({
      overlayOverride: { kind: "chat" },
      suppressSavedSpace: true,
      markApplied: true,
    });
  });

  it("routes #coordinator and its tab variants to the Coordinator overlay", () => {
    const base = withWindow({ location: { search: "", hash: "#coordinator" } }, () =>
      resolveInitialDeepLink([], [], null, {}, STREAM_SHEET),
    );
    expect(base).toEqual({
      overlayOverride: { kind: "coordinator", tab: undefined },
      suppressSavedSpace: true,
      markApplied: true,
    });

    const runners = withWindow({ location: { search: "", hash: "#coordinator/runners" } }, () =>
      resolveInitialDeepLink([], [], null, {}, STREAM_SHEET),
    );
    expect(runners).toEqual({
      overlayOverride: { kind: "coordinator", tab: "runners" },
      suppressSavedSpace: true,
      markApplied: true,
    });

    const dispatches = withWindow(
      { location: { search: "", hash: "#coordinator/dispatches" } },
      () => resolveInitialDeepLink([], [], null, {}, STREAM_SHEET),
    );
    expect(dispatches).toEqual({
      overlayOverride: { kind: "coordinator", tab: "dispatches" },
      suppressSavedSpace: true,
      markApplied: true,
    });
  });

  it("routes ?open=coordinator to the Coordinator overlay", () => {
    const result = withWindow({ location: { search: "?open=coordinator", hash: "" } }, () =>
      resolveInitialDeepLink([], [], null, {}, STREAM_SHEET),
    );
    expect(result).toEqual({
      overlayOverride: { kind: "coordinator" },
      suppressSavedSpace: true,
      markApplied: true,
    });
  });
});
