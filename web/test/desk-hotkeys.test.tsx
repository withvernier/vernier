import { expect, it } from "bun:test";
import { act, StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { useDeskShortcuts } from "@/app/use-desk-shortcuts";
import { overrideGlobals } from "./with-window";

it("dispatches Desk commands once with live scope, input, layout and Escape precedence", () => {
  const calls: string[] = [];
  let popup = false;
  const window = Object.assign(new EventTarget(), { HTMLIFrameElement: class {} });
  const doc = Object.assign(new EventTarget(), {
    nodeType: 9, defaultView: window, tagName: "BODY", isContentEditable: false,
    querySelector: (selector: string) => popup && selector.includes("role") ? {} : null,
  });
  const restore = overrideGlobals({
    IS_REACT_ACT_ENVIRONMENT: true, document: doc, window,
    requestAnimationFrame: (run: () => void) => run(),
  });
  const root = createRoot({
    nodeType: 1, tagName: "DIV", ownerDocument: doc, addEventListener() {},
  } as unknown as Element);
  function Probe({ graph, dialog }: { graph: boolean; dialog: boolean }) {
    useDeskShortcuts({
      activeOverlay: graph ? { kind: "graph" } : null,
      newTaskOpen: dialog,
      shortcutsOpen: false,
      closeOverlay: () => calls.push("close"),
      toggleOverlay: ({ kind }) => calls.push(kind),
      openStreamSheet: () => calls.push("stream"),
      searchInputRef: { current: { focus: () => calls.push("focus") } as unknown as HTMLInputElement },
      setNewTaskOpen: () => calls.push("new"),
      setShortcutsOpen: () => calls.push("help"),
      toggleTheme: () => calls.push("theme"),
    });
    return null;
  }
  const render = (graph = false, dialog = false) =>
    act(() => root.render(<StrictMode><Probe graph={graph} dialog={dialog} /></StrictMode>));
  function press(key: string, code: string, fields: KeyboardEventInit = {}, consumed = false) {
    const event = Object.assign(new Event("keydown", { cancelable: true }), { key, code, ...fields });
    if (consumed) event.preventDefault();
    doc.dispatchEvent(event);
    return event.defaultPrevented;
  }

  try {
    render();
    press("?", "Slash", { shiftKey: true });
    press("/", "Slash");
    press("?", "Digit7", { shiftKey: true });
    press("е", "KeyT");
    press("е", "KeyT", { repeat: true });
    press("е", "KeyT", { altKey: true });
    press("е", "KeyT", { isComposing: true });
    expect(calls.splice(0)).toEqual(["help", "stream", "focus", "help", "theme"]);

    render(true);
    press("с", "KeyC");
    press("щ", "KeyO");
    popup = true;
    expect(press("Escape", "Escape")).toBe(false);
    popup = false;
    press("Escape", "Escape", {}, true);
    expect(calls.splice(0)).toEqual(["expose"]);

    window.dispatchEvent(Object.assign(new Event("keydown"), { key: "k", code: "", metaKey: true }));
    expect(calls.splice(0)).toEqual(["search"]);
    doc.tagName = "INPUT";
    press("п", "KeyG");
    press("л", "KeyK", { metaKey: true });
    press("k", "KeyK", { ctrlKey: true });
    press("Escape", "Escape");
    expect(calls.splice(0)).toEqual(["search", "search", "close"]);
    doc.tagName = "BODY";
    doc.isContentEditable = true;
    press("g", "KeyG");
    doc.isContentEditable = false;
    render(true, true);
    press("k", "KeyK", { ctrlKey: true });
    press("Escape", "Escape");
    press("g", "KeyG");
    expect(calls).toEqual([]);
    render();
    press("п", "KeyG");
    expect(calls).toEqual(["graph"]);
  } finally {
    act(() => root.unmount());
    restore();
  }
  expect(press("g", "KeyG")).toBe(false);
});
