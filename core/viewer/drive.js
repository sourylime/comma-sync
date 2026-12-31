// One drive: its videos, with the controls below them, and its map (map.js) with the car on it.
import { icon, el } from "./drawings.js";
import { app, dark, onTheme } from "./app.js";
import { tripMap } from "./map.js";
import { subtitles } from "./subtitles.js";
import { give, sizeText } from "./files.js";
import { clip } from "./clip.js";
import { lookAround } from "./around.js";
import { stream, endStream } from "./stream.js";

const $ = (id) => document.getElementById(id);
const asks = new URLSearchParams(location.search);
const show = (id, on) => $(id).classList.toggle("hidden", !on);
const NAMES = {
  road: "Road", wide: "Wide", driver: "Driver", combined: "Combined", vertical: "Vertical", vr360: "360°",
  driver_180: "180° driver", wide_180: "180° wide", wide_road_180: "180° wide + road", map: "Map", map_dark: "Map, dark", track: "GPS track",
};
const split = (kind) => /^(.*?)(?: \((\d+)\))?$/.exec(kind); // "combined (2)" is a combined one in another arrangement
const nameOf = (kind) => { const [, base, n] = split(kind); return (NAMES[base] || base.replace(/_/g, " ")) + (n ? " " + n : ""); };

const loading = $("loading"); // it is in the place that the videos take
let now = null; // the drive on screen
async function openDrive(stamp) {
  const drive = now = { stamp, files: [], track: null };
  try {
    const r = await fetch("api/drive?stamp=" + encodeURIComponent(stamp));
    const got = await r.json();
    if (!r.ok) throw got.error;
    Object.assign(drive, got);
  } catch { $("screen").append(el("small", "note", "This drive couldn't be read. Close the window and open it again.")); return; }
  drawVideos(drive);
  drawFiles(drive);
  drawMap(drive);
}

// ---- the videos ----------------------------------------------------------------
// The order of the cameras and of the files: what was made of several cameras, each camera, the maps.
const ORDER = ["vertical", "combined", "vr360", "", "wide", "road", "driver", "map", "map_dark", "track"];
const place = (f) => { const [, base, n] = split(f.kind), i = ORDER.indexOf(base); return (i >= 0 ? i : f.name.endsWith(".mp4") ? 3 : 9) + (n || 0) / 1000; };
const inOrder = (files) => [...files].sort((a, b) => place(a) - place(b) || a.name.localeCompare(b.name));
const FIRST = ["vertical", "wide", "road"]; // the one to begin with; the driver only if there is nothing else
const address = (drive, f) => `media/${drive.stamp}/${encodeURIComponent(f.name)}`;
// The smaller ones, and those that are made playable, come in pieces. Apple's web views play that by themselves.
// With h265=0 it is as in a web view that can do neither, to try that anywhere.
const can = (type) => document.createElement("video").canPlayType(type) !== "";
const streams = asks.get("h265") !== "0" && can("application/vnd.apple.mpegurl") && !navigator.userAgentData;
const hevc = asks.get("h265") !== "0" && can('video/mp4; codecs="hvc1.1.6.L153.B0"');
const h264 = can('video/mp4; codecs="avc1.640028"');
const inPieces = (p) => p.src.endsWith(".m3u8");
const listOf = (way, drive, f) => `${way}/${drive.stamp}/${encodeURIComponent(f.name)}/index.m3u8`;
// Loads it, from this moment on.
function load(p, t) {
  if (inPieces(p) && !streams) stream(p.v, p.src, t, () => instead(p, t));
  else p.v.src = p.src + "#t=" + Math.max(0.1, t).toFixed(2);
}
// It can't be had like that: the video itself is tried, or if that was it, one in H.264. False: neither.
function instead(p, t = p.v.currentTime) {
  const next = p.src.startsWith("light/") ? address(now, p.f) : p.src.startsWith("plain/") ? "" : listOf("plain", now, p.f), on = p.v === video && !p.v.paused;
  if (!next) { if (p.v === video || wanted === p) cantPlay(p); return false; }
  endStream(p.v);
  p.src = next;
  load(p, t);
  if (p.v === video) { show("light", inPieces(p)); if (on || asks.get("play") === "1") begin(); }
  return true;
}
const NOTHING = "This system has nothing to play videos with in here. Open the video from the list below instead. On Linux, the packages gstreamer1.0-libav and gstreamer1.0-plugins-bad make it work here (Fedora: gstreamer1-plugin-libav), but not in the AppImage.";
function cantPlay(p) {
  settle(p);
  document.querySelector("#screen .note")?.remove();
  $("screen").append(el("small", "note", h264 ? "This video can't be played here. Open it from the list below instead." : NOTHING));
}
let video = null; // the one that is shown
let players = [], wanted = null, minder = null;
const playing = (v) => !v.paused && !v.ended;
// How many seconds from this moment on a video has ready.
function ahead(v, t) {
  for (let i = 0; i < v.buffered.length; i++) if (v.buffered.start(i) <= t + 0.2 && v.buffered.end(i) > t) return v.buffered.end(i) - t;
  return 0;
}

function drawVideos(drive) {
  const all = inOrder(drive.files).filter((f) => f.name.endsWith(".mp4"));
  if (!all.length) {
    $("screen").append(el("small", "note", "There are no videos of this drive."));
    return;
  }
  // WebKit on Linux crashes when it gets a video and has none of its players.
  if (!h264 && !hevc) { $("screen").append(el("small", "note", NOTHING)); return; }
  players = all.map((f) => playerOf(drive, f));
  const first = FIRST.map((k) => players.find((p) => p.f.kind === k)).find(Boolean) || players.find((p) => p.f.kind !== "driver") || players[0];
  load(first, 0); // a first picture
  $("views").replaceChildren(...players.map((p) => p.b));
  $("screen").replaceChildren(...players.map((p) => p.v));
  subtitles.open(players.map((p) => p.v));
  for (const p of players) if (p.src.startsWith("light/")) fetch(p.src).then(() => fetch(p.src.replace("index.m3u8", "init.mp4"))).catch(() => {}); // it is made from now on, so that it's there when it is wanted
  around ??= lookAround({ room: $("screen"), tap: toggle, moved: (atStart) => show("ahead", !atStart && !$("aroundBtn").classList.contains("hidden") && !flat) });
  $("screen").append(...[around?.canvas, $("ahead"), $("light"), loading].filter(Boolean));
  let ticking = false;
  const tick = () => { ticking = now === drive && !!video && playing(video); map?.frame(); if (ticking) requestAnimationFrame(tick); };
  drive.moved = () => { drawBar(); if (!ticking) tick(); };
  show("controls", true);
  settle(first);
  clearInterval(minder);
  minder = setInterval(() => { unstick(); mind(); }, 1000);
  if (asks.get("play") === "1") begin();
}
// The app asks for this when a drive is opened, unless that is switched off in Settings.
// Told to play before it has anything, WebKit loads the first seconds of a video and then nothing more.
const begin = window.begin = () => {
  const v = video, asked = performance.now();
  if (!v || playing(v)) return;
  const go = () => {
    clearTimeout(anyway);
    v.removeEventListener("loadeddata", go);
    if (v === video && !wanted && !playing(v) && stopped < asked) v.play().catch(() => {});
  };
  const anyway = setTimeout(go, v.readyState >= 2 ? 0 : 8000);
  v.addEventListener("loadeddata", go);
};
// Another page of the app is shown: nothing goes on playing.
window.rest = () => { stopped = performance.now(); for (const p of players) p.v.pause(); };
function playerOf(drive, f) {
  const v = el("video"), b = el("button", "chip", nameOf(f.kind)), p = { f, v, b, src: f.hevc && !hevc ? listOf("plain", drive, f) : f.light ? listOf("light", drive, f) : address(drive, f), cued: 0, pictures: 0 };
  Object.assign(v, { playsInline: true, preload: "metadata" });
  v.onerror = () => {
    if (v !== video && wanted !== p || ![3, 4].includes(v.error?.code)) return;
    instead(p);
  };
  for (const e of ["play", "pause", "ended", "seeked", "timeupdate", "durationchange", "progress"]) v.addEventListener(e, () => { if (v === video) { drive.moved?.(); if (["play", "pause", "seeked"].includes(e)) setTimeout(mind, 250); } });
  v.onclick = toggle;
  b.setAttribute("role", "tab");
  b.onclick = () => switchTo(p);
  return p;
}
// Another video of this drive has been made (the app says so): it joins the others, and what plays goes on.
window.lookAgain = async () => {
  const drive = now;
  const got = await fetch("api/drive?stamp=" + encodeURIComponent(drive.stamp)).then((r) => (r.ok ? r.json() : null)).catch(() => null);
  if (!got || drive !== now) return;
  const was = new Map(drive.files.map((f) => [f.name, f.size]));
  if (got.files.length === was.size && got.files.every((f) => was.get(f.name) === f.size)) return;
  drive.files = got.files;
  drawFiles(drive);
  if (!players.length) { $("screen").replaceChildren(); drawVideos(drive); return; }
  for (const f of got.files.filter((f) => f.name.endsWith(".mp4"))) {
    const p = players.find((o) => o.f.name === f.name);
    if (!p) { const n = playerOf(drive, f); players.push(n); $("screen").prepend(n.v); subtitles.add(n.v); continue; }
    if (p.f.size !== f.size && p.v !== video && p !== wanted) forget(p); // made again: the new one is loaded when it's its turn
    p.f = f;
  }
  players.sort((a, b) => place(a.f) - place(b.f) || a.f.name.localeCompare(b.f.name));
  $("views").replaceChildren(...players.map((p) => p.b));
};
// A 360 or 180 video is shown as in a headset, unless its flat picture is asked for.
let around = null, flat = false;
const isRound = (kind) => /^vr360|_180\b/.test(kind);
function drawAround(p) {
  const can = !!around && isRound(p.f.kind);
  show("aroundBtn", can);
  around?.show(can && !flat ? p.v : null, !p.f.kind.startsWith("vr360"));
  $("aroundBtn").setAttribute("aria-pressed", !flat);
  $("aroundBtn").title = flat ? "Look around in it" : "Show the flat picture";
  $("aroundBtn").setAttribute("aria-label", $("aroundBtn").title);
  if (!can || flat) show("ahead", false); else around.start();
}
$("aroundBtn").append(icon("around"));
$("aroundBtn").onclick = () => { flat = !flat; const p = players.find((o) => o.v === video); if (p) drawAround(p); };
$("ahead").onclick = () => around?.start();
let stopped = -1e9; // when it was last paused with the button here
// Makes this the video that is shown. The one before it stops.
function settle(p) {
  const was = video;
  video = p.v;
  wanted = null;
  for (const o of players) {
    const on = o === p;
    o.v.classList.toggle("on", on);
    o.b.setAttribute("aria-selected", on);
    o.b.classList.remove("busy");
    o.v.classList.remove("coming");
    if (!on) o.v.pause();
    if (!on && inPieces(o) && !streams && o.v.src) forget(o); // or it would go on asking for what comes next
  }
  if (was && was !== video) video.muted = was.muted;
  subtitles.show(video);
  show("light", inPieces(p));
  $("light").title = p.src.startsWith("plain/") ? "This computer can't play H.265 videos in here, so this one is made playable while you watch. Its file stays as it is."
    : "The full-quality video is too large to play smoothly in here. Its file stays as it is: open it from the list below, or watch it in a headset.";
  drawAround(p);
  now?.moved?.();
}
function forget(p) {
  p.v.pause();
  endStream(p.v);
  p.v.removeAttribute("src");
  p.v.load();
  p.cued = 0;
}
// Counts the pictures a video really shows.
function count(p) {
  p.pictures = 0;
  if (p.counting || !p.v.requestVideoFrameCallback) return;
  p.counting = true;
  const one = () => { p.pictures++; if (p.v.isConnected && (wanted === p || p.v === video)) p.v.requestVideoFrameCallback(one); else p.counting = false; };
  p.v.requestVideoFrameCallback(one);
}
// Another camera. It gets ready behind the one that is shown, which goes on: it starts there, unheard,
// and is left alone while it loads. They change places only once it really runs: shown at its first
// picture, with nothing more there yet, it can stay black. What a browser says it has loaded comes late,
// and not at all while a video is paused, so running is what counts.
const takes = { media: 1, plain: 2, light: 4.5 }; // the seconds it took to get one running, the last time, by where it comes from
const way = (p) => p.src.split("/")[0];
function switchTo(p) {
  document.querySelector("#screen .note")?.remove();
  const v = p.v, from = video, now = () => performance.now();
  for (const o of players) { o.b.setAttribute("aria-selected", o === p); o.b.classList.toggle("busy", o === p && v !== from); o.v.classList.toggle("coming", o === p && v !== from); }
  if (v === from) { wanted = null; return; }
  wanted = p;
  const began = now(), had = v.readyState >= 3;
  // Others that have only just begun to load would take the connection from it.
  if (!had) for (const o of players) if (o !== p && o.v !== from && o.v.src && o.v.readyState < 3) forget(o);
  v.muted = true; // until it is shown
  count(p);
  const end = () => (v.duration || 1e9) - 0.05;
  let last = began, run = null, agreed = false, held = false, tries = 0, before = from.currentTime; // last: when it was last told to go somewhere; run: since when it runs
  const to = (t) => { last = now(); run = null; v.currentTime = Math.max(0, Math.min(t, end())); };
  const load = () => { prepare(p, from.currentTime + (playing(from) ? takes[way(p)] * from.playbackRate : 0)); last = now(); run = null; };
  if (!v.src) load(); else if (v.readyState && Math.abs(v.currentTime - from.currentTime) > 0.3) to(from.currentTime + (playing(from) ? 0.12 : 0));
  v.play().catch(() => {});
  const step = () => {
    const t = from.currentTime, at = v.currentTime, rate = from.playbackRate, late = now() - last > (inPieces(p) ? 9000 : 3000) && tries < 3;
    if (v.playbackRate !== rate) v.playbackRate = rate;
    const jumped = Math.abs(t - before) > 1;
    before = t;
    if (jumped && playing(from) && v.readyState) { agreed = held = false; to(t + 0.3); return false; } // moved by hand meanwhile
    if (late && (v.readyState < 3 || v.seeking)) { tries++; forget(p); load(); return false; } // nothing comes: once more
    if (!playing(from)) { // only the picture of this moment, then
      if (!v.paused) v.pause();
      run = null;
      if (v.readyState < 2 || v.seeking) return false;
      if (Math.abs(at - Math.min(t, end())) <= 0.15) return true;
      to(t);
      return false;
    }
    if (held && t < at - 0.15 && at < t + 5) return false; // it is ready, for a moment that is still to come
    if (v.paused) { held = false; run = null; v.play().catch(() => {}); return false; }
    if (now() - began > (inPieces(p) ? 15000 : 9000) && p.pictures > 0) return true; // the connection is too slow for both
    if (v.readyState < 3 || v.seeking) { run = null; return false; }
    run ||= { at, when: now(), pictures: p.pictures };
    const ran = at - run.at, since = now() - run.when, ready = ahead(v, at);
    if (since > 4000 && ran < 0.05 && tries < 3) { tries++; forget(p); load(); return false; } // it doesn't get going
    if (ran < (had ? 0.05 : ready > rate ? 0.15 : 0.6) * rate || p.pictures - run.pictures < 2 && since < 1500) return false;
    if (!had && !agreed) takes[way(p)] = Math.max(0.8, Math.min(way(p) === "media" ? 4 : 7, (now() - last) / 1000));
    // It took longer than thought, or less. So on to the same moment if that is loaded too, or it waits.
    if (Math.abs(at - t) > 0.35 && !agreed) {
      agreed = true;
      if (ahead(v, t + 0.15) > 0.9 * rate) { to(t + 0.15); return false; }
      if (at > t) { held = true; v.pause(); return false; }
    }
    return true;
  };
  const look = () => {
    if (wanted !== p || !v.isConnected) { if (video !== v) { v.pause(); v.classList.remove("coming"); } return; }
    if (v.error) return;
    if (!step()) { setTimeout(look, 30); return; }
    const on = playing(from);
    settle(p);
    if (on) stay(p);
  };
  look();
}
// For a few seconds after a change: if it stops by itself, or stands still though there is enough of
// it, it is set going again.
function stay(p) {
  const v = p.v, began = performance.now();
  let at = v.currentTime, moved = began, helped = 0;
  const look = () => {
    if (v !== video || wanted || stopped > began || v.ended || !v.isConnected) return;
    const now = performance.now();
    if (v.currentTime !== at) { at = v.currentTime; moved = now; }
    if (v.paused && !v.seeking) {
      helped++;
      v.play().catch(() => {});
    } else if (now - moved > 1500 && !v.seeking && ahead(v, at) > 1 && helped < 3) {
      helped++;
      moved = now;
      v.pause();
      v.currentTime = at;
      v.play().catch(() => {});
    }
    if (now - began < 5000) setTimeout(look, 250);
  };
  setTimeout(look, 250);
}
// Told where to begin, it asks for that part at once.
function prepare(p, t) {
  p.v.preload = "auto";
  p.cued = Date.now();
  load(p, t);
}
// The downloads of the others can keep the one that is watched from getting anything, though it says it
// plays. Then they are given up; mind() begins them again once there is time.
let stuck = { at: -1, since: 0, step: 0 };
function unstick() {
  const v = video, now = performance.now();
  if (!v || !playing(v) || v.currentTime !== stuck.at || document.visibilityState !== "visible") { stuck = { at: v ? v.currentTime : -1, since: now, step: 0 }; return; }
  if (now - stuck.since > 1800 && stuck.step < 1) {
    stuck.step = 1;
    for (const p of players) if (p.v !== v && p !== wanted && p.v.src) forget(p);
  } else if (now - stuck.since > 6000 && stuck.step < 2 && v.readyState >= 3 && !v.seeking) {
    stuck.step = 2;
    v.pause();
    v.currentTime = stuck.at;
    v.play().catch(() => {});
  } else if (now - stuck.since > 9000 && stuck.step < 3 && v.readyState < 3) { // nothing comes at all: asked for anew, from here
    stuck.step = 3;
    const p = players.find((o) => o.v === v), at = stuck.at;
    if (!p) return;
    prepare(p, at);
    begin();
  }
}
// While one is watched and has enough ready, the others get ready too, one after the other, at the same
// moment. So changing to them needs no waiting.
function mind() {
  if (!video?.isConnected || wanted || document.visibilityState !== "visible") return;
  const t = video.currentTime, left = (video.duration || 0) - t;
  if (video.readyState < 3 || video.seeking || ahead(video, t) < Math.min(10, left - 0.5)) return; // that one comes first
  for (const p of [...players].sort((a, b) => (place(a.f) < 4) - (place(b.f) < 4))) { // the cameras themselves first
    const v = p.v, since = Date.now() - p.cued;
    if (v === video || v.error || isRound(p.f.kind) || inPieces(p)) continue; // too large, or too much work, to have ready just in case
    if (!v.src) { prepare(p, t + 1); return; }
    if ((v.readyState < 3 || v.seeking || since < 2000) && since < 12000) return; // it is on its way
    if (Math.abs(v.currentTime - t) < 4) continue;
    p.cued = Date.now();
    v.currentTime = Math.min(t + 2, (v.duration || t + 1) - 0.05);
    return;
  }
}

// ---- the controls --------------------------------------------------------------
const clock = (s) => { s = Math.max(0, Math.floor(s || 0)); const h = Math.floor(s / 3600), m = Math.floor(s / 60) % 60; return (h ? h + ":" + String(m).padStart(2, "0") : m) + ":" + String(s % 60).padStart(2, "0"); };
const SPEEDS = [1, 1.5, 2, 4, 0.5];
let held = false; // the line is being dragged
let shown = "";
function drawBar() {
  if (!video) return;
  subtitles.draw();
  clip.draw();
  if ((playing(video) || video.ended) && !held && clip.over(video.currentTime)) { stopped = performance.now(); video.pause(); video.currentTime = clip.from(); }
  const all = video.duration || 0, t = held ? +$("seek").value : video.currentTime, on = playing(video);
  const now1 = `${on} ${video.muted} ${video.playbackRate}`;
  if (now1 !== shown) {
    shown = now1;
    const pic = (id, name, say) => { $(id).replaceChildren(icon(name)); $(id).setAttribute("aria-label", say); $(id).title = say; };
    pic("play", on ? "pause" : "play", on ? "Pause" : "Play");
    pic("sound", video.muted ? "mute" : "sound", video.muted ? "Sound on" : "Sound off");
    $("speedBtn").textContent = video.playbackRate + "×";
  }
  $("seek").max = all || 1;
  if (!held) $("seek").value = t;
  const share = (s) => (all ? Math.min(100, (s / all) * 100) : 0).toFixed(2) + "%";
  $("seek").style.setProperty("--at", share(t));
  $("seek").style.setProperty("--ready", share(t + ahead(video, t)));
  $("clock").textContent = clock(t);
  $("long").textContent = clock(all);
}
function toggle() {
  if (!video) return;
  if (playing(video)) { stopped = performance.now(); video.pause(); return; }
  if (video.ended) video.currentTime = clip.open() ? clip.from() : 0;
  if (video.readyState < 2) begin(); else video.play().catch(() => {});
}
// Goes to a moment because it was asked for by hand. A clip begins there, too.
function moveTo(t) {
  if (!video) return;
  video.currentTime = Math.max(0, Math.min((video.duration || 1e9) - (clip.open() ? 1 : 0.1), t));
  clip.moved(video.currentTime);
}
const skip = (by) => { if (video) moveTo(video.currentTime + by); };
clip.setUp(() => {
  const p = players.find((o) => o.v === video), kind = p?.f.kind || "";
  return { video, stamp: now?.stamp, file: p?.f.name, title: nameOf(kind), size: p?.f.size, round: isRound(kind) };
});
$("clipBtn").onclick = () => { if (clip.open()) clip.close(); else { stopped = performance.now(); video?.pause(); clip.start(); } };
for (const [id, by] of [["clipBack", -1], ["clipOn", 1]]) $(id).onclick = () => { video?.pause(); moveTo(clip.from() + by); };
$("play").onclick = toggle;
$("back10").onclick = () => skip(-10);
$("on10").onclick = () => skip(10);
$("back10").append(icon("back10"));
$("on10").append(icon("on10"));
$("full").append(icon("full"));
$("subsBtn").append(icon("subs"));
$("sound").onclick = () => { if (video) { video.muted = !video.muted; drawBar(); } };
$("speedBtn").onclick = () => { if (video) { video.playbackRate = SPEEDS[(SPEEDS.indexOf(video.playbackRate) + 1) % SPEEDS.length]; drawBar(); } };
// Full screen is the video with these same controls, so that the cameras can be changed there too.
// They go away while the mouse rests.
const stage = $("stage");
let rest = null;
function awake() {
  stage.classList.remove("idle");
  clearTimeout(rest);
  if (document.fullscreenElement) rest = setTimeout(() => { if (video && playing(video) && !stage.querySelector(".controls:hover")) stage.classList.add("idle"); }, 2500);
}
const fullScreen = () => { if (document.fullscreenElement) document.exitFullscreen(); else stage.requestFullscreen?.().catch(() => {}); };
$("full").onclick = fullScreen;
$("screen").ondblclick = fullScreen;
for (const e of ["pointermove", "pointerdown", "keydown"]) document.addEventListener(e, awake);
document.addEventListener("fullscreenchange", () => { if (document.fullscreenElement) clip.close(); awake(); subtitles.place(); });
$("seek").oninput = () => {
  held = true;
  drawBar();
  clip.moved(+$("seek").value);
  if (video && !video.seeking) video.currentTime = +$("seek").value; // the picture comes along as fast as it can
};
$("seek").onchange = () => { held = false; moveTo(+$("seek").value); };
addEventListener("keydown", (e) => {
  if (!video || document.querySelector("dialog[open]") || e.metaKey || e.ctrlKey || e.altKey) return;
  const go = { " ": toggle, ArrowLeft: () => skip(-10), ArrowRight: () => skip(10), f: fullScreen, m: () => $("sound").click() }[e.key];
  if (go) { e.preventDefault(); go(); }
});

function drawFiles(drive) {
  $("files").replaceChildren(...inOrder(drive.files).map((f) => {
    const row = el("div", "file"), open = el("button", "open"), file = { address: address(drive, f), name: f.name };
    open.append(icon(f.name.endsWith(".mp4") ? "film" : f.name.endsWith(".pdf") ? "map" : "spark"), el("span", "", nameOf(f.kind)), el("small", "", sizeText(f.size)));
    open.title = app ? "Open in its usual app" : "Download";
    open.onclick = () => give("open", file, open);
    row.append(open);
    if (app) for (const [what, name, say] of [...(app.shares ? [["share", "share", "Share"]] : []), ["reveal", "folder", app.folder]]) {
      const b = el("button", "get");
      b.append(icon(name));
      b.title = say;
      b.setAttribute("aria-label", say + ": " + nameOf(f.kind));
      b.onclick = () => give(what, file, b);
      row.append(b);
    }
    return row;
  }));
}

// ---- the map -------------------------------------------------------------------
let map = null;
function drawMap(drive) {
  const t = drive.track;
  show("right", t);
  if (!t) { $("fileNote").textContent = drive.files.length ? "There's no map of this drive. Trip maps are switched on in Settings, Maps." : ""; return; }
  map = tripMap({
    box: $("mapbox"), stamp: drive.stamp, points: t.points, dark,
    at: () => (video?.isConnected && t.fit !== "wait" ? video.currentTime - t.at : null),
    seek: (s) => moveTo(s + t.at),
  });
  lineUp(drive);
}
new ResizeObserver(() => subtitles.place()).observe($("screen"));
onTheme(() => map?.look());

// When in the video the track begins. For a track from before 2.1 the computer works it out from the
// pictures, once.
async function lineUp(drive) {
  const say = { wait: "Lining the map up with the video. This happens once for each older drive and can take a few minutes; you can watch meanwhile.",
    guess: "This older map can't be lined up exactly with the video. While the comma still has the drive, Redo Maps can do it." };
  while (now === drive) {
    const t = drive.track, any = players.length > 0;
    $("mapNote").textContent = any && say[t.fit] || (any ? "Click the route to go to that moment in the video." : "");
    drive.moved?.();
    if (t.fit !== "wait" || !any) return;
    await new Promise((go) => setTimeout(go, 4000));
    const got = await fetch("api/drive?stamp=" + encodeURIComponent(drive.stamp)).then((r) => r.json()).catch(() => null);
    if (got?.track) Object.assign(t, { at: got.track.at, fit: got.track.fit });
  }
}

// A video from a network drive can take a while to come: then it says so, and isn't just black.
let since = performance.now();
setInterval(() => {
  const waits = !document.querySelector("#screen .note") && (!video || video.readyState < 2 || playing(video) && video.readyState < 3);
  if (!waits) since = performance.now();
  loading.classList.toggle("hidden", !(waits && performance.now() - since > 350));
}, 150);

openDrive(asks.get("drive") || "");
