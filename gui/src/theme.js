// Runs before the page is drawn, so it never flashes the wrong appearance. Auto leaves
// data-theme off and the stylesheet follows the system.
function applyTheme(t) {
  if (t === "light" || t === "dark") document.documentElement.dataset.theme = t;
  else delete document.documentElement.dataset.theme;
}
try { applyTheme(localStorage.getItem("theme")); } catch { /* no storage: follow the system */ }
