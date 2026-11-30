// Sets the colour theme before the page paints (loaded without defer, so
// there's no flash). "auto" follows the system; the choice is remembered.
(function () {
  "use strict";
  const KEY = "alog-theme";
  const media = window.matchMedia("(prefers-color-scheme: dark)");
  const stored = () => { try { return localStorage.getItem(KEY) || "auto"; } catch { return "auto"; } };
  function apply(choice) {
    const dark = choice === "dark" || (choice === "auto" && media.matches);
    document.documentElement.dataset.theme = dark ? "dark" : "light";
    document.documentElement.dataset.themeChoice = choice;
  }
  apply(stored());
  media.addEventListener("change", () => apply(stored()));
  window.alogTheme = {
    get: stored,
    set(choice) { try { localStorage.setItem(KEY, choice); } catch { /* private mode */ } apply(choice); },
  };
})();
