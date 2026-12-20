import type * as React from "react";
import { useCoordinatorUIStore } from "@/features/coordinator/ui-store";
import type { DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import { useDeskHotkeys } from "@/lib/use-desk-hotkeys";

interface DeskShortcutOptions {
  activeOverlay: DeskOverlayMode;
  closeOverlay: () => void;
  toggleOverlay: (target: Exclude<DeskOverlayMode, null>) => void;
  openStreamSheet: () => void;
  searchInputRef: React.RefObject<HTMLInputElement | null>;
  newTaskOpen: boolean;
  setNewTaskOpen: (open: boolean) => void;
  shortcutsOpen: boolean;
  setShortcutsOpen: React.Dispatch<React.SetStateAction<boolean>>;
  toggleTheme: () => void;
}

export function useDeskShortcuts({
  activeOverlay, closeOverlay, toggleOverlay, openStreamSheet, searchInputRef,
  newTaskOpen, setNewTaskOpen, shortcutsOpen, setShortcutsOpen, toggleTheme,
}: DeskShortcutOptions) {
  const settingsOpen = useCoordinatorUIStore((s) => s.settingsOpen);
  const available = !newTaskOpen && !shortcutsOpen && !settingsOpen;
  const onDesk = available && activeOverlay === null;

  // Cmd/Ctrl+K and Escape remain available in the overlay's input.
  function search(event: KeyboardEvent) {
    event.preventDefault();
    toggleOverlay({ kind: "search" });
  }
  useDeskHotkeys("k", search, { enabled: available, mode: "search" });
  useDeskHotkeys("k", search, { enabled: available, mode: "search", useKey: true });

  useDeskHotkeys("escape", (event) => {
    event.preventDefault();
    closeOverlay();
  }, { enabled: available && activeOverlay !== null, mode: "dismiss" });

  useDeskHotkeys("o,s,m,b,g", (event, key) => {
    event.preventDefault();
    switch (key) {
      case "o": return toggleOverlay({ kind: "expose" });
      case "s": return toggleOverlay({ kind: "coordinator" });
      case "m": return toggleOverlay({ kind: "chat" });
      case "b": return toggleOverlay({ kind: "knowledge", tab: "catalog" });
      case "g": return toggleOverlay({ kind: "graph" });
    }
  }, { enabled: available });

  function deskCommand(event: KeyboardEvent, key: string) {
    event.preventDefault();
    switch (key) {
      case "h": return openStreamSheet();
      case "/":
        openStreamSheet();
        requestAnimationFrame(() => searchInputRef.current?.focus());
        return;
      case "?": return setShortcutsOpen((v) => !v);
      case "c": return setNewTaskOpen(true);
      case "t": return toggleTheme();
    }
  }
  useDeskHotkeys("h,slash,c,t", deskCommand, { enabled: onDesk });
  // Some layouts produce / and ? on other physical keys (e.g. Shift+Digit7).
  useDeskHotkeys("/,?", deskCommand, { enabled: onDesk, useKey: true });
}
