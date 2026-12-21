import { useHotkeys } from "react-hotkeys-hook";
import { normalizeShortcutKey } from "@/lib/keyboard";

interface DeskHotkeyOptions {
  enabled: boolean;
  mode?: "command" | "search" | "dismiss";
  useKey?: boolean;
}

// Boolean enabled detaches inactive groups. Check transient dialogs and menus
// at event time because they may be mounted in portals outside the desk.
export function useDeskHotkeys(
  keys: string,
  run: (event: KeyboardEvent, key: string) => void,
  { enabled, mode = "command", useKey = false }: DeskHotkeyOptions,
) {
  // When mode is "search" with useKey, listen on window for code-less search events.
  // The library calls only add/removeEventListener on its document option.
  const windowSearch = mode === "search" && useKey;
  useHotkeys(keys, (event) => run(event, normalizeShortcutKey(event)), {
    enabled,
    useKey,
    document: windowSearch && typeof window !== "undefined" ? window as unknown as Document : undefined,
    enableOnFormTags: mode !== "command",
    enableOnContentEditable: mode !== "command",
    // Preserve Shift on letters, physical Slash and RU punctuation.
    ignoreModifiers: true,
    ignoreEventWhen(event) {
      if (event.defaultPrevented || event.isComposing || event.repeat) return true;
      if (windowSearch && event.code) return true;
      if (mode === "command" && (event.metaKey || event.ctrlKey || event.altKey)) return true;
      if (mode === "search" && !event.metaKey && !event.ctrlKey) return true;
      if (document.querySelector('[data-slot="dialog-content"]')) return true;
      return mode === "dismiss" && Boolean(document.querySelector('[data-popup-open], [role="menu"]'));
    },
  });
}
