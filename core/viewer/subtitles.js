// Subtitles for a drive's videos: the ones in the file, or the ones the system writes from the sound by
// itself (macOS and iOS 27). The browser has them as text tracks. It would draw them too, but in a box
// of its own that isn't where the picture is. So it only hands over the words here (a track's mode
// "hidden"), and they are drawn on the picture, wherever that is.
import { el } from "./drawings.js";
import { kept } from "./app.js";

const $ = (id) => document.getElementById(id);
const CHOICE = "subtitles", SIZE = "subtitleSize";
const SIZES = [["Small", 0.8], ["Medium", 1], ["Large", 1.35]];

let videos = [], video = null;
let said = new Map(); // what was said when: all of a drive's videos have the same sound, so it outlasts a change
let source = "", shown = null;

const tracksOf = (v) => [...(v?.textTracks || [])].filter((t) => t.kind === "subtitles" || t.kind === "captions");
const key = (t) => t.language + "|" + t.label;
function nameOf(t, all) {
  let name = t.label;
  if (!name && t.language) try { name = new Intl.DisplayNames([navigator.language], { type: "language" }).of(t.language); } catch { name = t.language; }
  name ||= "Subtitles";
  const same = all.filter((o) => key(o) === key(t));
  return same.length > 1 ? `${name} ${same.indexOf(t) + 1}` : name;
}
// The track to show: the one that was chosen, or else one in the same language, or any.
function chosen(v) {
  const want = kept.get(CHOICE), all = tracksOf(v);
  if (!want || want === "off") return null;
  return all.find((t) => key(t) === want) || all.find((t) => t.language === want.split("|")[0]) || all[0] || null;
}

let last = 0, often = 0;
function apply() {
  // Never chosen here: as the system does it for all videos.
  if (kept.get(CHOICE) === undefined) {
    const on = tracksOf(video).find((t) => t.mode === "showing");
    if (on) kept.set(CHOICE, key(on));
  }
  if (Date.now() - last > 2000) { last = Date.now(); often = 0; }
  if (++often > 40) return; // the browser insists: better its way than a quarrel
  const mine = chosen(video);
  for (const v of videos) for (const t of tracksOf(v)) {
    const mode = v === video && t === mine ? "hidden" : "disabled";
    if (t.mode !== mode) t.mode = mode;
  }
  $("subsBtn").classList.toggle("hidden", !tracksOf(video).length); // nothing to choose from
  const from = mine ? key(mine) : "";
  if (from !== source) { source = from; said = new Map(); }
  $("subsBtn").setAttribute("aria-pressed", !!mine);
  draw();
}

const words = (c) => { try { const h = c.getCueAsHTML?.(); if (h) return h.textContent; } catch { /* as it is, then */ } return (c.text || "").replace(/<[^>]*>/g, ""); };
function draw() {
  const box = $("subs");
  if (!video || !box) return;
  const track = chosen(video), at = video.currentTime;
  let text = "";
  if (track) {
    // While something is still being said its words can grow, and its end isn't known.
    for (const c of track.activeCues || []) said.set(c.startTime.toFixed(2), { from: c.startTime, to: c.endTime, text: words(c).trim() });
    const now = [...said.values()].filter((c) => c.text && c.from <= at + 0.05 && at < (isFinite(c.to) ? c.to : c.from + 7)).sort((a, b) => a.from - b.from);
    text = [...new Set(now.slice(-2).map((c) => c.text))].join("\n");
  }
  if (text === shown) return;
  shown = text;
  box.replaceChildren(...(text ? [el("span", "", text)] : []));
  if (text) place();
}
// On the lower edge of the picture itself, which can be smaller than the room it has.
function place() {
  const box = $("subs"), room = $("screen");
  if (!video || !box) return;
  const W = room.clientWidth, H = room.clientHeight, w = video.videoWidth || 16, h = video.videoHeight || 9;
  const f = Math.min(W / w, H / h), wide = w * f, high = h * f;
  const size = Math.max(12, Math.min(34, Math.max(wide, W * 0.55) * 0.036)) * (+kept.get(SIZE) || 1);
  box.style.fontSize = size.toFixed(1) + "px";
  box.style.width = Math.min(W - 12, Math.max(wide * 0.92, Math.min(W * 0.92, 300))) + "px"; // a narrow picture's words may be wider than it
  box.style.bottom = Math.round((H - high) / 2 + Math.max(6, high * 0.04)) + "px";
}

export const subtitles = {
  // These are the videos of the drive that is open now.
  open(list) {
    videos = list;
    said = new Map();
    source = ""; shown = null;
    for (const v of list) this.listen(v);
    $("subs")?.remove();
    const box = el("div");
    box.id = "subs";
    $("screen").append(box);
  },
  add(v) { videos.push(v); this.listen(v); },
  listen(v) {
    for (const e of ["addtrack", "removetrack", "change"]) v.textTracks?.addEventListener(e, () => videos.includes(v) && apply());
    v.addEventListener("loadedmetadata", () => { if (videos.includes(v)) { apply(); place(); } });
  },
  show(v) { video = v; shown = null; apply(); place(); },
  draw,
  place,
};

// ---- the menu ------------------------------------------------------------------
$("subsBtn").onclick = () => {
  const all = tracksOf(video), mine = chosen(video), list = $("subsList");
  const row = (name, on, go) => { const b = el("button", "pickrow", name); b.setAttribute("aria-pressed", on); b.onclick = () => { go(); apply(); $("subsMenu").close(); }; return b; };
  list.replaceChildren(row("Off", !mine, () => kept.set(CHOICE, "off")), ...all.map((t) => row(nameOf(t, all), t === mine, () => kept.set(CHOICE, key(t)))));
  const now = +kept.get(SIZE) || 1;
  $("subsSizes").replaceChildren(...SIZES.map(([name, f]) => {
    const b = el("button", "chip", name);
    b.setAttribute("aria-selected", f === now);
    b.onclick = () => { kept.set(SIZE, f); place(); for (const o of $("subsSizes").children) o.setAttribute("aria-selected", o === b); };
    return b;
  }));
  $("subsMenu").showModal();
};
$("subsDone").onclick = () => $("subsMenu").close();
