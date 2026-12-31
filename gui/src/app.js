// The one window: its pages are always in reach on the left. Sync, Drives and Settings are pages of
// their own in frames, which stay as they were left. The Viewer's page comes from the core (viewer.rs).
import { $, darkNow, dateText, emit, get, icon, info, invoke, listen, onSetting, opts, plural, ready, say, show } from "./common.js";

const PAGES = ["sync", "drives", "viewer", "settings"];
const FILES = { sync: "index.html", drives: "drives.html", settings: "settings.html" };
let page = "";
const frame = (name) => $("page-" + name);

function go(name) {
  if (!PAGES.includes(name)) return;
  const was = page;
  page = name;
  for (const p of PAGES) {
    $("go-" + p).setAttribute("aria-selected", p === name);
    $("go-" + p).tabIndex = p === name ? 0 : -1;
    frame(p).classList.toggle("on", p === name);
    frame(p).inert = p !== name; // its keys, too
  }
  if (FILES[name] && !frame(name).getAttribute("src")) frame(name).src = FILES[name]; // made when it is first opened
  else if (name === "drives") emit("drives-shown");
  if (name === "viewer") { if (!drive) again(); } else if (was === "viewer") tell({ call: "rest" });
  if (name === "viewer" ? !$("vframe").classList.contains("hidden") : frame(name).src) (name === "viewer" ? $("vframe") : frame(name)).contentWindow?.focus();
}
for (const p of PAGES) $("go-" + p).onclick = () => go(p);
document.querySelector(".rail").addEventListener("keydown", (e) => {
  const to = PAGES[PAGES.indexOf(page) + (e.key === "ArrowDown" ? 1 : e.key === "ArrowUp" ? -1 : 0)];
  if (to && to !== page) { e.preventDefault(); go(to); $("go-" + to).focus(); }
});
// The keys that are the same on every page. Each page passes on its own.
function key(e) {
  if (!(e.ctrlKey || e.metaKey) || e.altKey) return false;
  const k = e.key.toLowerCase(), to = k === "," ? "settings" : PAGES[Number(k) - 1];
  if (to) go(to);
  else if (k === "s" && e.shiftKey) emit("tray", "sync");
  else if (k === ".") emit("do", { action: "stop" });
  else return false;
  return true;
}
addEventListener("keydown", (e) => { if (key(e)) e.preventDefault(); });
window.pages = { go, key, watch };

// ---- what the names on the left say --------------------------------------------
show("beta", /beta/i.test(info.name));
let run = { running: false, routes: [], watchable: [], done: [], blocked: "" };
listen("run", (e) => {
  const was = run;
  run = e.payload;
  $("syncWord").textContent = !run.running ? "Sync" : run.progress === null ? "Syncing" : Math.floor(run.progress * 100) + "%";
  // Its videos may have come in meanwhile.
  if (missing && (was.running !== run.running || was.watchable.length !== run.watchable.length || was.done.length !== run.done.length)) look();
  if (missing || failed) drawNote();
});
listen("maps-old", ({ payload: n }) => {
  $("go-settings").classList.toggle("news", n > 0);
  $("go-settings").title = n ? `${n === 1 ? "1 map has" : `${plural(n, "map")} have`} a newer version: see Maps in Settings` : "Settings (Ctrl+4)";
});

// ---- the Viewer ----------------------------------------------------------------
// One page, which keeps the drive that was opened last.
let drive = null, address = "", missing = "", failed = "", looked = 0;
const tell = (what) => { if (address) $("vframe").contentWindow?.postMessage(what, new URL(address).origin); };

// plays: it was opened by its play button, and not only because the page was gone to.
async function watch(d, plays = true) {
  const play = plays && get("viewerPlays"), same = drive?.stamp === d.stamp && address && !missing && !failed;
  drive = d;
  localStorage.setItem("lastViewed", d.stamp);
  if (plays) go("viewer");
  $("vname").textContent = dateText(d.stamp, { weekday: "short", year: "numeric" });
  $("vsub").textContent = d.subtitle || "";
  show("vhead", true);
  if (same) { if (play) tell({ call: "begin" }); return; }
  await look(play);
}
// The drive that was watched last, from the list of drives.
function again() {
  const stamp = localStorage.getItem("lastViewed");
  let d = null;
  try { d = JSON.parse(localStorage.getItem("driveIndex")).drives.find((o) => o.stamp === stamp); } catch { /* no list yet */ }
  if (d) watch({ route: d.route, stamp: d.stamp, onComma: d.location === "device", subtitle: localStorage.getItem("lastViewedSays") || "" }, false); else drawNote();
}
async function look(play = false) {
  const mine = ++looked, d = drive;
  if (!d) return;
  missing = failed = "";
  const has = await invoke("has_videos", { output: get("out"), stamp: d.stamp }).catch(() => false);
  if (mine !== looked) return;
  if (!has) {
    const away = await invoke("folder_status", { path: get("out") }).catch(() => null);
    if (mine !== looked) return;
    missing = away || (d.onComma ? "This drive is still on the comma. Download it to watch it." : "This drive's videos haven't been stitched yet.");
    return drawNote();
  }
  drawNote();
  try { address = await invoke("open_viewer", { opts: opts() }); } catch (e) {
    if (mine !== looked) return;
    failed = `The viewer couldn't be opened: ${e}.`;
    return drawNote();
  }
  if (mine !== looked) return;
  const miles = /^en-(US|GB|LR)\b/i.test(navigator.language) ? 1 : 0;
  $("vframe").src = `${address}?drive=${encodeURIComponent(d.stamp)}&play=${play ? 1 : 0}&miles=${miles}&theme=${darkNow() ? "dark" : "light"}`;
  $("vframe").onload = () => { if (page === "viewer") $("vframe").contentWindow?.focus(); }; // the space bar plays
  drawNote();
}
function drawNote() {
  const why = missing || failed, looking = drive && !why;
  show("vframe", looking && address);
  show("vnote", !(looking && address));
  $("vpic").replaceChildren(icon(failed ? "warn" : missing ? "film" : "watch"));
  $("vtext").textContent = why || (drive ? "" : "Pick a drive to watch: point at it in Drives and click its play button.");
  const comes = missing && run.running;
  show("vmore", comes && run.routes.includes(drive.route));
  show("vbtn", !looking && !comes && !(missing && run.blocked));
  $("vbtn").textContent = failed ? "Try Again" : missing ? (drive.onComma ? "Download" : "Stitch") : "Go to Drives";
}
$("vbtn").onclick = async () => {
  if (failed) look();
  else if (!missing) go("drives");
  else if (await ready()) emit("do", { action: "start", args: ["batch", drive.route], routes: [drive.route] });
};
function closeViewer() {
  looked++;
  drive = null;
  address = missing = failed = "";
  $("vframe").removeAttribute("src");
  show("vhead", false);
  invoke("close_viewer");
  drawNote();
}
listen("window-hidden", closeViewer); // nothing goes on playing or running
listen("viewer-ended", () => {
  if (!address) return;
  address = "";
  failed = "The viewer couldn't be opened: it stopped unexpectedly.";
  drawNote();
});
// An extra video of the drive that is shown is in its folder: it joins the others there.
listen("core-event", (e) => {
  if (!drive || !String(e.payload).includes('"type":"extra"')) return;
  const { route } = JSON.parse(e.payload);
  if (route !== drive.route && route !== drive.stamp) return;
  if (missing) look(); else tell({ call: "lookAgain" });
});
addEventListener("message", (e) => {
  if (!address || e.source !== $("vframe").contentWindow || e.origin !== new URL(address).origin) return;
  const m = e.data?.viewer;
  if (m?.what === "key") key({ key: String(m.key), shiftKey: !!m.shift, ctrlKey: true });
  else if (m && drive) invoke("viewer_file", { what: String(m.what), file: String(m.file), stamp: drive.stamp }).catch((why) => say("That didn't work", String(why)[0].toUpperCase() + String(why).slice(1) + "."));
});
const themeIs = () => tell({ theme: darkNow() ? "dark" : "light" });
matchMedia("(prefers-color-scheme: dark)").addEventListener("change", themeIs);
onSetting((k) => {
  if (k === "theme") themeIs();
  else if ((k === "out" || k === "chunks") && drive) look();
});

drawNote();
go("sync");
emit("hello");
