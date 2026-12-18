(function () {
  window.__VRN_BOOT_START__ = performance.now();
  try {
    var themes = {
      alabaster: false,
      paper: false,
      "nordic-light": false,
      "sage-light": false,
      "rose-light": false,
      graphite: true,
      midnight: true,
      forest: true,
      espresso: true,
      velvet: true,
      nord: true,
      obsidian: true,
    };
    var raw = new URLSearchParams(location.search).get("theme");
    if (!raw) {
      try {
        var saved = localStorage.getItem("vernier-theme");
        raw =
          saved !== null ? saved : localStorage.getItem("vrn-next-ui-theme");
      } catch {}
    }
    var normalized = raw ? raw.trim().toLowerCase() : "";
    if (normalized === "light") normalized = "alabaster";
    else if (normalized === "dark") normalized = "graphite";
    var hasTheme = Object.prototype.hasOwnProperty.call(themes, normalized);
    var isDark = hasTheme
      ? themes[normalized]
      : Boolean(
          window.matchMedia &&
            window.matchMedia("(prefers-color-scheme: dark)").matches,
        );
    var themeId = hasTheme ? normalized : isDark ? "graphite" : "alabaster";
    var root = document.documentElement;
    root.dataset.theme = themeId;
    root.classList.toggle("dark", isDark);
    root.style.colorScheme = isDark ? "dark" : "light";
  } catch {}
})();
