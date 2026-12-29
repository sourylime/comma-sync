// Shared by the app's windows: the settings, what the core is told, and how things are worded.
const { core, event } = window.__TAURI__;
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
  extrasLast: true,        // every drive's individual videos before any extra one (main window)
  commaAddress: "",        // empty = the core finds the comma
  limitSpeed: false,
  autoSync: false, lastAutoSync: 0,
  nvCard: "",              // which NVIDIA card makes the extra videos, by its id; empty = automatic
  trips: false, mapStreets: true,
  mapStyle: "",            // light, dark, both; set once, from how the system looks
  indexOnOpen: true,       // scan each time the drives window opens, or only when asked to
  tray: false,
  taskbar: true,
  notifyOn: true,
  wifiTip: true,
  theme: "auto",
  autoUpdate: true,
  oneClick: false, updatingTo: "", // put new versions in from the app; the one being put in
};
const RAW = "Raw HEVC Chunks"; // the core's own name for the folder inside

const me = Math.random(); // tells this window's own news from the others'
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

// Before the first use of a new version (the main window does this).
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

// A checkbox or list that shows a setting and changes it, in whichever window it is.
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

// Whether a run can start. Asked in the window the button was pressed in; `quietly` never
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
    `Stitched videos will be saved in:\n${get("out")}\n\nRaw chunks go in:\n${chunksDir()}\n\n` +
    "A drive is about 6 GB an hour of driving. You can change either folder in the main window.",
    "Continue", "Choose Folders…");
  if (yes) set("foldersConfirmed", true); else invoke("show_main_window");
  return yes;
}

// ---- words ---------------------------------------------------------------------
export const plural = (n, word) => `${n} ${word}${n === 1 ? "" : "s"}`;
export const pad = (n) => String(n).padStart(2, "0");
export function stampNow() {
  const d = new Date();
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}_${pad(d.getHours())}-${pad(d.getMinutes())}-${pad(d.getSeconds())}`;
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
export function el(tag, cls = "", text = "") {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text) e.textContent = text;
  return e;
}
export const show = (e, on) => (typeof e === "string" ? $(e) : e).classList.toggle("hidden", !on);

const ICONS = {
  gear: '<circle cx="12" cy="12" r="3.1"/><path d="M19.4 14.6a1.6 1.6 0 0 0 .3 1.8l.1.1a2 2 0 1 1-2.8 2.8l-.1-.1a1.6 1.6 0 0 0-1.8-.3 1.6 1.6 0 0 0-1 1.5v.2a2 2 0 1 1-4 0v-.1a1.6 1.6 0 0 0-1.1-1.5 1.6 1.6 0 0 0-1.8.3l-.1.1a2 2 0 1 1-2.8-2.8l.1-.1a1.6 1.6 0 0 0 .3-1.8 1.6 1.6 0 0 0-1.5-1H3a2 2 0 1 1 0-4h.1a1.6 1.6 0 0 0 1.5-1.1 1.6 1.6 0 0 0-.3-1.8l-.1-.1a2 2 0 1 1 2.8-2.8l.1.1a1.6 1.6 0 0 0 1.8.3h.1a1.6 1.6 0 0 0 1-1.5V3a2 2 0 1 1 4 0v.1a1.6 1.6 0 0 0 1 1.5 1.6 1.6 0 0 0 1.8-.3l.1-.1a2 2 0 1 1 2.8 2.8l-.1.1a1.6 1.6 0 0 0-.3 1.8v.1a1.6 1.6 0 0 0 1.5 1h.2a2 2 0 1 1 0 4h-.1a1.6 1.6 0 0 0-1.5 1z"/>',
  list: '<rect x="3" y="4.5" width="18" height="15" rx="2.4"/><path d="M10 9h7.5M10 12h7.5M10 15h7.5M6.5 9h.01M6.5 12h.01M6.5 15h.01"/>',
  stop: '<rect x="6.5" y="6.5" width="11" height="11" rx="2"/>',
  warn: '<path d="M12 4L2.8 19.5h18.4z"/><path d="M12 10v4.5M12 17h.01"/>',
  update: '<circle cx="12" cy="12" r="9"/><path d="M12 7.5v8M8.5 12.5l3.5 3.5 3.5-3.5"/>',
  bulb: '<path d="M9 18h6M10 21h4M12 3a6 6 0 0 0-3.6 10.8c.7.6 1.1 1.3 1.1 2.2h5c0-.9.4-1.6 1.1-2.2A6 6 0 0 0 12 3z"/>',
  close: '<path d="M6 6l12 12M18 6L6 18"/>',
  refresh: '<path d="M20 11.5a8 8 0 1 0-2.3 6.2M20 5v6.5h-6.5"/>',
  down: '<circle cx="12" cy="12" r="9"/><path d="M12 7.5v8M8.5 12l3.5 3.5 3.5-3.5"/>',
  film: '<rect x="3" y="5" width="18" height="14" rx="2.4"/><path d="M7.5 5v14M16.5 5v14M3 9.5h4.5M3 14.5h4.5M16.5 9.5H21M16.5 14.5H21"/>',
  sound: '<path d="M4 9.5v5h3.5L12 18V6L7.5 9.5zM15.5 9a4.2 4.2 0 0 1 0 6M18 6.5a8 8 0 0 1 0 11"/>',
  mute: '<path d="M4 9.5v5h3.5L12 18V6L7.5 9.5zM16 9.8l4.5 4.5M20.5 9.8L16 14.3"/>',
  map: '<path d="M9 4.5L3.5 7v12.5L9 17l6 2.5 5.5-2.5V4.5L15 7zM9 4.5V17M15 7v12.5"/>',
  arrow: '<path d="M12 4.5v15M5.5 13l6.5 6.5 6.5-6.5"/>',
  spark: '<path d="M10 3.5l1.9 5.1 5.1 1.9-5.1 1.9L10 17.5l-1.9-5.1L3 10.5l5.1-1.9zM18 14.5l1 2.5 2.5 1-2.5 1-1 2.5-1-2.5-2.5-1 2.5-1z"/>',
  tick: '<path d="M5 12.8l4.6 4.7L19 7"/>',
  folder: '<path d="M3 7.5a2 2 0 0 1 2-2h4l2 2.2h8a2 2 0 0 1 2 2V17a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/>',
  check: '<circle cx="12" cy="12" r="9"/><path d="M8 12.3l2.8 2.8L16 9.5"/>',
  wifi: '<path d="M3.5 9.5a12.5 12.5 0 0 1 17 0M6.5 13a8 8 0 0 1 11 0M9.6 16.3a3.6 3.6 0 0 1 4.8 0M12 19.3h.01"/>',
  grip: '<path d="M5 9h14M5 15h14"/>',
  key: '<circle cx="7.5" cy="15.5" r="5.5"/><path d="M11.4 11.6L21 2M15.5 7.5l3 3L22 7l-3-3"/>',
};
export function icon(name) {
  const s = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  s.setAttribute("viewBox", "0 0 24 24");
  s.setAttribute("aria-hidden", "true");
  s.innerHTML = ICONS[name]; // only ever one of the drawings above
  return s;
}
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
  if (k === "f5" || (cmd && k === "r")) e.preventDefault();
  else if (cmd && k === "w") { e.preventDefault(); invoke("close_window"); }
  else if (cmd && k === "q") { e.preventDefault(); invoke("quit"); }
  else if (cmd && k === ",") { e.preventDefault(); invoke("open_window", { name: "settings" }); }
});
