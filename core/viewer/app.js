// What the page and the app around it say to each other. On a Mac the app is told directly; on Linux and
// Windows the page is in a frame of the app's own page. In a browser there is no app, and app is null.
const asks = new URLSearchParams(location.search);
const mac = window.webkit?.messageHandlers?.app, framed = parent !== window;
export const app = mac ? { tell: (what) => mac.postMessage(what), shares: true, folder: "Show in Finder" }
  : framed ? { tell: (what) => parent.postMessage({ viewer: what }, "*"), shares: false, folder: "Show in its folder" } : null;

if (framed) {
  addEventListener("message", (e) => {
    if (e.source !== parent) return;
    if (["begin", "lookAgain", "rest"].includes(e.data?.call)) window[e.data.call]?.();
    if (e.data?.theme) setTheme(e.data.theme);
  });
  // Keys that are the app's.
  addEventListener("keydown", (e) => {
    if (!(e.ctrlKey || e.metaKey)) return;
    e.preventDefault();
    app.tell({ what: "key", key: e.key, shift: e.shiftKey });
  });
  addEventListener("contextmenu", (e) => e.preventDefault());
}

// Light or dark: as the app says, or else as the system is.
const night = matchMedia("(prefers-color-scheme: dark)"), watchers = [];
let theme = asks.get("theme");
function setTheme(t) {
  theme = t;
  if (t === "light" || t === "dark") document.documentElement.dataset.theme = t; else delete document.documentElement.dataset.theme;
  for (const go of watchers) go();
}
setTheme(theme);
night.addEventListener("change", () => { for (const go of watchers) go(); });
export const dark = () => (theme === "dark" || (theme !== "light" && night.matches));
export const onTheme = (go) => watchers.push(go);

// What was chosen here before. It is kept by the engine: a page's own storage goes with its address,
// which is new every time.
const all = await fetch("api/kept").then((r) => r.json()).catch(() => ({}));
export const kept = {
  get: (k) => all[k],
  set(k, v) { all[k] = v; fetch("api/kept", { method: "POST", body: JSON.stringify(all) }).catch(() => {}); },
};
