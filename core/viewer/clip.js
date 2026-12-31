// A short piece of the video that is shown, to send to somebody. It begins where the video was moved to
// last; playing shows just the clip.
import { icon, el } from "./drawings.js";
import { make, sizeText } from "./files.js";
import { kept } from "./app.js";

const $ = (id) => document.getElementById(id);
const LONG = [15, 30, 60, 120], SMALL_MOST = 4.1e6 / 8; // bytes a second (cutClip in serveclip.go)
const longText = (s) => (s < 60 ? s + " s" : s / 60 + " min");
const clock = (s) => { s = Math.floor(s + 0.001); const h = Math.floor(s / 3600), m = Math.floor(s / 60) % 60; return (h ? h + ":" + String(m).padStart(2, "0") : m) + ":" + String(s % 60).padStart(2, "0"); };
const want = { long: 30, small: false, sound: true, ...kept.get("clip") };

let from = null; // the second it begins at, or null while there is no clip
let shown = null; // () => { video, stamp, file, title, size }
const isOpen = () => from !== null;
const end = () => Math.min(shown().video.duration || 1e9, from + want.long);

export const clip = {
  open: isOpen,
  setUp(get) { shown = get; },
  start() {
    const { video } = shown();
    if (!video?.duration) return;
    from = 0;
    this.moved(video.currentTime);
    $("clip").classList.remove("hidden");
    $("clipBtn").setAttribute("aria-pressed", "true");
    draw();
    $("clip").scrollIntoView({ block: "nearest", behavior: "smooth" });
  },
  close() {
    from = null;
    $("clip").classList.add("hidden");
    $("clipBtn").setAttribute("aria-pressed", "false");
    $("seek").classList.remove("clipping");
  },
  // The video was moved to this moment by hand.
  moved(t) {
    if (!isOpen()) return;
    from = Math.max(0, Math.min(t, (shown().video.duration || 1e9) - 1));
    draw();
  },
  // While it plays: true once the clip is over.
  over: (t) => isOpen() && t >= end(),
  from: () => from,
  draw,
};

function chip(text, on, set) {
  const b = el("button", "chip", text);
  b.setAttribute("aria-pressed", on);
  b.onclick = () => { set(); kept.set("clip", want); draw(); };
  return b;
}
let drawn = "";
function draw() {
  if (!isOpen()) return;
  const { video, file, title, size, round } = shown(), all = video.duration || 0;
  if (!all) return;
  const long = end() - from, small = want.small && !round;
  const state = JSON.stringify([from, long, want, file, all]);
  $("seek").classList.add("clipping");
  if (state === drawn && $("clipLong").firstChild) return;
  drawn = state;
  $("seek").style.setProperty("--from", (from / all * 100).toFixed(2) + "%");
  $("seek").style.setProperty("--to", (Math.max(from / all + 0.006, end() / all) * 100).toFixed(2) + "%");
  $("clipSpan").textContent = `${clock(from)} – ${clock(end())}`;
  $("clipSub").textContent = `${title}, ${small ? "up to" : "about"} ${sizeText(long * (small ? SMALL_MOST : size / all))}`;
  $("clipLong").replaceChildren(...LONG.map((s) => chip(longText(s), want.long === s, () => { want.long = s; })));
  $("clipHow").replaceChildren(
    ...(round ? [] : [chip("Full quality", !small, () => { want.small = false; }), chip("Smaller", small, () => { want.small = true; })]),
    chip("Sound", want.sound, () => { want.sound = !want.sound; }));
}

$("clipBtn").append(icon("clip"));
$("clipNo").append(icon("close"));
$("clipNo").onclick = () => clip.close();
$("clipGo").onclick = () => {
  const { video, stamp, file, title, round } = shown();
  video.pause();
  const ask = { stamp, file, from: Math.round(from * 100) / 100, long: Math.round((end() - from) * 100) / 100, small: want.small && !round, sound: want.sound };
  make(`Clip, ${title}`, ask.small ? "Making the clip. A smaller one takes a little while…" : "Making the clip…", async (signal, told) => {
    const r = await fetch("api/clip", { method: "POST", signal, body: JSON.stringify(ask) });
    if (!r.ok) throw new Error(r.status);
    const read = r.body.getReader(), words = new TextDecoder();
    let last = null;
    for (let rest = ""; ;) {
      const { value, done } = await read.read();
      if (done) break;
      const lines = (rest + words.decode(value, { stream: true })).split("\n");
      rest = lines.pop();
      for (const l of lines) { last = JSON.parse(l); if (last.at) told(last.at); }
    }
    if (last?.error) throw last.error;
    if (!last?.address) throw new Error("cut short");
    return last;
  });
};
