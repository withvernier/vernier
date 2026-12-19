import { afterEach, expect, it } from "bun:test";
import { act, createElement } from "react";
import { createRoot } from "react-dom/client";
import { toast } from "sonner";
import { t } from "@/lib/i18n";
import { copyWithFeedback, useClipboard } from "@/components/ui/use-clipboard";
import { overrideGlobals } from "./with-window";

let cleanup: (() => void) | undefined;
afterEach(() => { cleanup?.(); cleanup = undefined; });

function mount(writeText?: (text: string) => Promise<void>) {
  const timers = new Map<number, () => void>();
  let seq = 0;
  const window = {
    HTMLIFrameElement: class {},
    setTimeout(fn: () => void, ms: number) {
      expect(ms).toBe(1600);
      timers.set(++seq, fn);
      return seq;
    },
    clearTimeout(id: number) { timers.delete(id); },
  };
  const doc = { nodeType: 9, defaultView: window, addEventListener() {} };
  const restore = overrideGlobals({
    IS_REACT_ACT_ENVIRONMENT: true, window, document: doc,
    navigator: { clipboard: writeText ? { writeText } : undefined },
  });
  const root = createRoot({
    nodeType: 1, tagName: "DIV", ownerDocument: doc, addEventListener() {},
  } as unknown as Element);
  let current: ReturnType<typeof useClipboard>;
  function Probe({ text }: { text: string }) {
    current = useClipboard(text, 1600);
    return null;
  }
  const render = (text: string) => act(() => root.render(createElement(Probe, { text })));
  const unmount = () => act(() => root.unmount());
  cleanup = () => { try { unmount(); } finally { restore(); } };
  render("first");
  return { render, unmount, timers, get state() { return current; } };
}

it("shows success only after writing and restarts the feedback timer on repeat", async () => {
  const writes: string[] = [];
  let resolve!: () => void;
  const view = mount((text) => {
    writes.push(text);
    return new Promise<void>((done) => { resolve = done; });
  });
  for (let i = 1; i <= 2; i++) {
    let result!: Promise<boolean>;
    act(() => { result = view.state.copy(); });
    expect(view.state.copied).toBe(false);
    expect(view.timers.size).toBe(0);
    await act(async () => { resolve(); expect(await result).toBe(true); });
    expect(view.state.copied).toBe(true);
    expect([...view.timers.keys()]).toEqual([i]);
  }
  expect(writes).toEqual(["first", "first"]);
  act(() => { view.timers.get(2)!(); });
  expect(view.state.copied).toBe(false);
});

for (const reason of ["denied", "unavailable"]) {
  it(`does not claim success when clipboard is ${reason}`, async () => {
    const view = mount(reason === "denied" ? () => Promise.reject(new Error("denied")) : undefined);
    await act(async () => { expect(await view.state.copy()).toBe(false); });
    expect(view.state.copied).toBe(false);
    expect(view.timers.size).toBe(0);
  });
}

it("ignores late results from superseded clicks, changed text and unmount", async () => {
  const writes: Array<() => void> = [];
  const view = mount(() => new Promise<void>((resolve) => writes.push(resolve)));
  let first!: Promise<boolean>;
  let second!: Promise<boolean>;
  act(() => { first = view.state.copy(); second = view.state.copy(); });
  await act(async () => { writes[1](); expect(await second).toBe(true); });
  await act(async () => { writes[0](); expect(await first).toBe(false); });
  expect([...view.timers.keys()]).toEqual([1]);
  view.render("second");
  expect(view.timers.size).toBe(0);
  expect(view.state.copied).toBe(false);
  act(() => { first = view.state.copy(); });
  view.render("third");
  writes[2]();
  expect(await first).toBe(false);
  act(() => { second = view.state.copy(); });
  view.unmount();
  writes[3]();
  expect(await second).toBe(false);
  expect(view.timers.size).toBe(0);
});

it("reports clipboard failures safely and waits for a successful write before confirming", async () => {
  const { success, error } = toast;
  const confirmations: unknown[] = [];
  const failures: unknown[] = [];
  toast.success = (message) => confirmations.push(message);
  toast.error = (message) => failures.push(message);
  const restore = overrideGlobals({ navigator: {} });
  cleanup = () => { toast.success = success; toast.error = error; restore(); };
  expect(await copyWithFeedback("private", "ok", () => false)).toBe(false);
  expect(failures.at(-1)).toBe(t("clipboard.unavailable"));
  let finish!: () => void;
  const clipboard = {
    writeText: async () => { throw new DOMException("private", "NotAllowedError"); },
  } as Pick<Clipboard, "writeText">;
  Object.assign(navigator, { clipboard });
  expect(await copyWithFeedback("private", "ok")).toBe(false);
  expect(failures.at(-1)).toBe(t("clipboard.denied"));
  clipboard.writeText = () => { throw new Error("private"); };
  expect(await copyWithFeedback("private", "ok")).toBe(false);
  expect(failures.at(-1)).toBe(t("clipboard.failed"));
  expect(JSON.stringify(failures)).not.toContain("private");
  clipboard.writeText = () => new Promise<void>((resolve) => { finish = resolve; });
  const result = copyWithFeedback("private", "ok");
  expect(confirmations).toEqual([]);
  finish();
  expect(await result).toBe(true);
  expect(confirmations).toEqual(["ok"]);
});
