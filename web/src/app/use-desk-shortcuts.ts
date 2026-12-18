import * as React from "react";
import type { DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import { normalizeShortcutKey } from "@/lib/keyboard";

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
  // Global keyboard shortcuts (layout-independent: EN & RU) with Dialog > Overlay > Desk priority:
  // ⌘K (Search) · O (Overview) · S (Штаб) · M (Чат) · B (Knowledge) · G (Graph) · Esc (Close) · H / C T ?
  React.useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      const key = normalizeShortcutKey(e);
      const hasModalDialog =
        newTaskOpen ||
        shortcutsOpen ||
        Boolean(document.querySelector('[data-slot="dialog-content"]'));
      const hasOpenPopup = Boolean(
        document.querySelector('[data-popup-open], [role="menu"]'),
      );

      if ((e.metaKey || e.ctrlKey) && key === "k") {
        if (hasModalDialog) return;
        e.preventDefault();
        toggleOverlay({ kind: "search" });
        return;
      }

      if (
        key === "escape" &&
        activeOverlay !== null &&
        !e.defaultPrevented &&
        !hasModalDialog &&
        !hasOpenPopup
      ) {
        e.preventDefault();
        closeOverlay();
        return;
      }

      if (hasModalDialog) return;

      const target = e.target as HTMLElement | null;
      const inField =
        target?.tagName === "INPUT" ||
        target?.tagName === "TEXTAREA" ||
        target?.isContentEditable;
      if (inField || e.metaKey || e.ctrlKey || e.altKey) return;

      if (key === "o") {
        e.preventDefault();
        toggleOverlay({ kind: "expose" });
      } else if (key === "s") {
        e.preventDefault();
        toggleOverlay({ kind: "coordinator" });
      } else if (key === "m") {
        e.preventDefault();
        toggleOverlay({ kind: "chat" });
      } else if (key === "b") {
        e.preventDefault();
        toggleOverlay({ kind: "knowledge", tab: "catalog" });
      } else if (key === "g") {
        e.preventDefault();
        toggleOverlay({ kind: "graph" });
      } else if (activeOverlay !== null) {
        // Block background desk shortcuts while any blurred overlay is active
        return;
      } else if (key === "h") {
        e.preventDefault();
        openStreamSheet();
      } else if (key === "/") {
        e.preventDefault();
        openStreamSheet();
        requestAnimationFrame(() => searchInputRef.current?.focus());
      } else if (key === "?") {
        e.preventDefault();
        setShortcutsOpen((v) => !v);
      } else if (key === "c") {
        e.preventDefault();
        setNewTaskOpen(true);
      } else if (key === "t") {
        e.preventDefault();
        toggleTheme();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [
    openStreamSheet, activeOverlay, closeOverlay, toggleOverlay, newTaskOpen, shortcutsOpen,
    searchInputRef, setShortcutsOpen, setNewTaskOpen, toggleTheme,
  ]);
}
