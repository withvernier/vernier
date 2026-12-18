/**
 * Layout-independent keyboard shortcut normalization.
 * Maps physical key codes (`KeyA`-`KeyZ`, `Digit1`-`Digit9`, `BracketLeft`/`Right`, `Slash`)
 * so every single-key and modifier shortcut works identically on Russian, English,
 * and any other keyboard layout.
 */
export function normalizeShortcutKey(e: KeyboardEvent): string {
  if (e.key === "?") return "?";
  if (e.key === "/") return "/";

  const code = e.code;
  if (code === "Escape") return "escape";
  if (code === "Space") return " ";
  if (code === "BracketLeft") return "[";
  if (code === "BracketRight") return "]";
  if (code === "Slash") return e.shiftKey ? "?" : "/";
  if (code && /^Key([A-Z])$/.test(code)) {
    return code.slice(3).toLowerCase();
  }
  if (!e.shiftKey && code && /^Digit([0-9])$/.test(code)) {
    return code.slice(5);
  }
  return e.key.toLowerCase();
}
