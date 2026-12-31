// Shared by the app's pages: the settings, what the core is told, and how things are worded.
import { el, icon } from "./drawings.js";

export { el, icon };
// The pages are in frames of the app's one window, and it is the one that can talk to the app.
let around = null;
try { around = parent !== window && parent.pages ? parent : null; } catch { /* somebody else's page */ }
export const pages = around?.pages || window.pages;
const { core, event } = (around || window).__TAURI__;
export const { invoke, Channel } = core;
export const { listen, emit } = event;

export const $ = (id) => document.getElementById(id);
export const info = await invoke("about"); // { os, name, version, sep, defaultOut }
export const onWindows = info.os === "windows";

// ---- settings ------------------------------------------------------------------
// Kept in localStorage under the names 1.3.0 used, so an update keeps everyone's choices.
const DEFAULTS = {
  out: "",                 // stitched videos
  chunks: "",              // raw chunks; empty = a folder inside the one above
  foldersConfirmed: false,
  camRoad: true, camWide: true, camDriver: true,
  audio: true,
  clean: false,            // delete raw chunks after stitching
  combined: false, primaryCam: "road", secondaryCam: "wide", tertiaryCam: "driver",
  with360: false, vrView: "360", vrQuality: "best", // what the 360/180 video shows, see VR
  extrasCodec: "auto",     // h264 or h265: what the extra videos are made in; auto = what is made faster here
  withVertical: false, verticalPos: "bottom",
  syncOrder: "oldest",     // oldest, newest, choose
  atRiskFirst: true,
  allFirst: true,
  extrasLast: true,        // every drive's individual videos before any extra one (Sync page)
  commaAddress: "",        // empty = the core finds the comma
  limitSpeed: false,
  keyToAdd: false,         // an SSH key was made here, and isn't known to be on GitHub yet
  autoSync: false, lastAutoSync: 0,
  nvCard: "",              // which NVIDIA card makes the extra videos, by its id; empty = automatic
  trips: false, mapStreets: true,
  mapStyle: "",            // light, dark, both; set once, from how the system looks
  indexOnOpen: true,       // scan each time the Drives page opens, or only when asked to
  tray: false,
  taskbar: true,
  notifyOn: true,
  wifiTip: true,
  viewerPlays: true,       // a drive plays when it is opened
  theme: "auto",
  autoUpdate: true,
  oneClick: false, updatingTo: "", // put new versions in from the app; the one being put in
};
export const settingNames = Object.keys(DEFAULTS);
const RAW = "Raw HEVC Chunks"; // the core's own name for the folder inside

const me = Math.random(); // tells this page's own news from the others'
const values = {};
const watchers = [];
for (const [k, d] of Object.entries(DEFAULTS)) values[k] = parse(d, localStorage.getItem(k));

function parse(def, raw) {
  if (raw === null) return def;
  if (typeof def === "boolean") return raw === "1";
  if (typeof def === "number") return Number(raw) || 0;
  return raw;
}
export const get = (k) => values[k];
export function set(k, v) {
  if (values[k] === v) return;
  localStorage.setItem(k, typeof v === "boolean" ? (v ? "1" : "0") : String(v));
  changed(k, v);
  emit("setting", { k, v, from: me });
}
export const onSetting = (fn) => watchers.push(fn);
function changed(k, v) {
  if (values[k] === v) return;
  values[k] = v;
  if (k === "theme") applyTheme(v);
  for (const fn of watchers) fn(k, v);
}
listen("setting", (e) => { if (e.payload.from !== me) changed(e.payload.k, e.payload.v); });

// Before the first use of a new version (the Sync page does this).
export function firstRun() {
  // Folders set by an earlier version count as chosen; only a new install is asked to
  // confirm where footage goes.
  if (localStorage.getItem("foldersConfirmed") === null) {
    values.foldersConfirmed = get("out") !== "";
    localStorage.setItem("foldersConfirmed", get("foldersConfirmed") ? "1" : "0");
  }
  if (!get("out")) set("out", info.defaultOut);
  if (!get("mapStyle")) set("mapStyle", systemDark() ? "dark" : "light");
  // 1.3.0 always had the chunks folder chosen by hand, often as the one it would be anyway.
  if (get("chunks") === insideChunks()) set("chunks", "");
}
const systemDark = () => matchMedia("(prefers-color-scheme: dark)").matches;
export const darkNow = () => (get("theme") === "auto" ? systemDark() : get("theme") === "dark");
const insideChunks = () => get("out").replace(/[\\/]+$/, "") + info.sep + RAW;
export const chunksDir = () => get("chunks") || insideChunks();

// A checkbox or list that shows a setting and changes it, on whichever page it is.
export function bind(id, key = id) {
  const el = $(id), check = el.type === "checkbox";
  const show = () => { if (check) el.checked = get(key); else el.value = get(key); };
  show();
  el.addEventListener(el.type === "text" ? "input" : "change", () => set(key, check ? el.checked : el.value));
  onSetting((k) => { if (k === key) show(); });
}

// ---- cameras -------------------------------------------------------------------
export const CAMS = [["road", "camRoad"], ["wide", "camWide"], ["driver", "camDriver"]];
export function cameras() {
  const c = CAMS.filter(([, k]) => get(k)).map(([l]) => l);
  return c.length ? c : CAMS.map(([l]) => l);
}
// What the 360/180 video can show, by the core's names for it (VR_VIEW), and the cameras it takes.
export const VR = {
  "360": { cams: ["road", "wide", "driver"], what: "All three cameras, all around you", needs: "Needs all three cameras" },
  "driver": { cams: ["driver"], what: "The driver camera in front of you", needs: "Needs the driver camera" },
  "wide": { cams: ["wide"], what: "The wide camera in front of you", needs: "Needs the wide camera" },
  "wide-road": { cams: ["wide", "road"], what: "Wide, with the sharper road on top", needs: "Needs the wide and road cameras" },
};
export const vrView = () => (VR[get("vrView")] ? get("vrView") : "360");
export function canMake(c = cameras()) {
  const all = (need) => need.every((l) => c.includes(l));
  return {
    combined: c.length >= 2, vertical: all(["wide", "driver"]),
    vr360: all(VR[vrView()].cams),
    vrAny: Object.values(VR).some((v) => all(v.cams)), // in one view or another
  };
}

// What a run or a scan depends on. Extras the chosen cameras can't make aren't asked for.
export function opts() {
  const can = canMake();
  return {
    output: get("out"),
    chunks: get("chunks"),
    cameras: cameras().join(","),
    audio: get("audio"),
    clean: get("clean"),
    combined: get("combined") && can.combined,
    primary: get("primaryCam"),
    secondary: get("secondaryCam"),
    tertiary: get("tertiaryCam"),
    vr360: get("with360") && can.vr360,
    vr_view: vrView(),
    vr_quality: get("vrQuality"),
    extras_codec: get("extrasCodec"),
    vertical: get("withVertical") && can.vertical,
    vertical_pos: get("verticalPos"),
    all_first: get("allFirst"),
    extras_last: get("extrasLast"),
    newest_first: get("syncOrder") === "newest",
    at_risk_first: get("atRiskFirst"),
    trips: get("trips"),
    map_streets: get("mapStreets"),
    map_style: get("mapStyle"),
    limit_speed: get("limitSpeed"),
    comma_address: get("commaAddress").trim(),
    nvidia_card: get("nvCard"),
  };
}

// The settings that can be switched while a sync runs, by the core's names for them. `cams`
// is what the sync downloads: with other cameras chosen since, the roles may be for those.
export function live(cams) {
  const can = canMake(cams), flag = (on) => (on ? "1" : "0");
  return {
    SYNC_ORDER: get("allFirst") ? "all-first" : "per-drive",
    EXTRAS_LAST: flag(get("extrasLast")),
    CLEAN_RAW: flag(get("clean")),
    WITH_COMBINED: flag(get("combined") && can.combined),
    WITH_360: flag(get("with360") && can.vr360),
    VR_VIEW: vrView(),
    VR_QUALITY: get("vrQuality"),
    EXTRAS_CODEC: get("extrasCodec"),
    WITH_VERTICAL: flag(get("withVertical") && can.vertical),
    VERTICAL_DRIVER_POS: get("verticalPos"),
    ...(cams.join() === cameras().join()
      ? { PRIMARY_CAM: get("primaryCam"), SECONDARY_CAM: get("secondaryCam"), TERTIARY_CAM: get("tertiaryCam") } : {}),
  };
}

// Shows one of the pages, in front.
export function openPage(name) {
  if (around) around.pages.go(name); else invoke("open_window", { name });
  return invoke("show_main_window");
}

// ---- before a run --------------------------------------------------------------
export const ask = (title, body, ok, cancel = null) => invoke("ask", { title, body, ok, cancel });
export const say = (title, body) => ask(title, body, "OK");

export const install = (tool) => onWindows
  ? "winget install " + { ffmpeg: "Gyan.FFmpeg" }[tool]
  : "sudo apt install " + tool;
export const reopen = onWindows ? " Then close Comma Sync and open it again." : "";

export async function folderProblems() {
  const at = (path) => invoke("folder_status", { path }).catch(() => null);
  const out = await at(get("out"));
  return { out, chunks: get("chunks") ? await at(get("chunks")) : out };
}

// Whether a run can start. `quietly` never
// puts anything on screen (automatic syncs).
export async function ready(quietly = false) {
  const no = async (why) => { if (!quietly) await say("Can't sync yet", why); return false; };
  const f = await folderProblems();
  if (f.out || f.chunks) return no(f.out || f.chunks);
  const t = await invoke("tools");
  if (!t.ffmpeg || !t.ffprobe) {
    return no(`ffmpeg isn't installed, and Comma Sync needs it to make the videos. Install it with:\n${install("ffmpeg")}\n${reopen}`.trim());
  }
  if (get("foldersConfirmed")) return true;
  if (quietly) return false;
  const yes = await ask("Save footage here?",
    `Stitched videos will be saved in:\n${get("out")}\n\nTemporary files, such as the raw footage from the comma, go in:\n${chunksDir()}\n\n` +
    "A drive is about 6 GB an hour of driving. You can change either folder on the Sync page.",
    "Continue", "Choose Folders…");
  if (yes) set("foldersConfirmed", true); else openPage("sync");
  return yes;
}

// ---- words ---------------------------------------------------------------------
export const plural = (n, word) => `${n} ${word}${n === 1 ? "" : "s"}`;
export const pad = (n) => String(n).padStart(2, "0");
export function stampNow() {
  const d = new Date();
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}_${pad(d.getHours())}-${pad(d.getMinutes())}-${pad(d.getSeconds())}`;
}
// "Mar 14, 8:05 AM" from a drive's name; anything else stays as it is.
export function dateText(stamp, more = {}) {
  const m = /^(\d+)-(\d+)-(\d+)_(\d+)-(\d+)/.exec(stamp);
  return m ? new Date(m[1], m[2] - 1, m[3], m[4], m[5]).toLocaleString([], { month: "short", day: "numeric", hour: "numeric", minute: "2-digit", ...more }) : stamp;
}
export function byteText(b) {
  const gb = b / 1024 ** 3;
  return gb >= 1 ? gb.toFixed(1) + " GB" : Math.round(b / 1024 ** 2) + " MB";
}
// A drive's room, counted the way this system's file manager does.
export function diskText(b) {
  const k = onWindows ? 1024 : 1000;
  let i = 0;
  while (b >= k && i < 5) { b /= k; i++; }
  return Number(b.toFixed(b >= 100 || i < 3 ? 0 : b >= 10 ? 1 : 2)) + " " + ["bytes", "KB", "MB", "GB", "TB", "PB"][i];
}
export function agoText(ms) {
  const m = Math.round((Date.now() - ms) / 60000);
  if (m < 1) return "just now";
  if (m < 60) return plural(m, "minute") + " ago";
  if (m < 48 * 60) return plural(Math.round(m / 60), "hour") + " ago";
  return plural(Math.round(m / 1440), "day") + " ago";
}
export function distanceText(km) {
  const miles = /^en-(US|GB|LR)\b/i.test(navigator.language);
  return miles ? (km * 0.621371).toFixed(1) + " mi" : km.toFixed(1) + " km";
}

// ---- pages ---------------------------------------------------------------------
export const show = (e, on) => (typeof e === "string" ? $(e) : e).classList.toggle("hidden", !on);

for (const e of document.querySelectorAll("[data-icon]")) e.prepend(icon(e.dataset.icon));

export function setBar(e, fraction) { e.firstElementChild.style.width = Math.min(100, Math.max(0, fraction * 100)) + "%"; }

export async function copyText(text) {
  try { await navigator.clipboard.writeText(text); return; } catch { /* not allowed here: the old way */ }
  const t = el("textarea");
  t.value = text;
  document.body.append(t);
  t.select();
  document.execCommand("copy");
  t.remove();
}

// This is an app, not a web page: no reload (it would lose track of a run), no page menu
// except where text can be copied.
addEventListener("contextmenu", (e) => { if (!e.target.closest(".selectable, input[type=text]")) e.preventDefault(); });
addEventListener("keydown", (e) => {
  const cmd = e.ctrlKey || e.metaKey, k = e.key.toLowerCase();
  if (around?.pages.key(e)) { e.preventDefault(); return; }
  if (k === "f5" || (cmd && k === "r")) e.preventDefault();
  else if (cmd && k === "w") { e.preventDefault(); invoke("close_window"); }
  else if (cmd && k === "q") { e.preventDefault(); invoke("quit"); }
});
