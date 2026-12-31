// A drive's files, and clips: the app opens, shares, saves or shows them. In a browser they are downloaded.
import { app } from "./app.js";

const $ = (id) => document.getElementById(id);
export const sizeText = (b) => (b >= 1e9 ? (b / 1e9).toFixed(1) + " GB" : b >= 1e6 ? Math.round(b / 1e6) + " MB" : Math.max(1, Math.round(b / 1e3)) + " KB");

// what: open, share, save or reveal. from is the button that was clicked: the share menu opens there.
export function give(what, file, from) {
  const r = from.getBoundingClientRect();
  if (app) { app.tell({ what, file: file.address, at: [r.x, r.y, r.width, r.height] }); return; }
  const a = document.createElement("a");
  a.href = file.address + "?save=1";
  a.download = file.name;
  a.click();
}

let stop = null; // what is being made
function ask(title, text, buttons) {
  $("giveTitle").textContent = title;
  $("giveText").textContent = text;
  $("giveBar").classList.add("hidden");
  $("giveKeys").replaceChildren(...buttons.map(([name, go], i) => {
    const b = document.createElement("button");
    b.className = i && i === buttons.length - 1 ? "btn primary" : "btn";
    b.textContent = name;
    b.onclick = () => go(b);
    return b;
  }));
  if (!$("give").open) $("give").showModal();
}
const cancel = () => { stop?.abort(); $("give").close(); };
$("give").oncancel = (e) => { e.preventDefault(); cancel(); }; // the Esc key

// A file that has to be made first. work(signal, told) says what it is then.
export async function make(title, text, work) {
  stop?.abort();
  const mine = stop = new AbortController();
  ask(title, text, [["Cancel", cancel]]);
  $("giveBar").classList.remove("hidden");
  const bar = $("giveBar").firstElementChild;
  bar.style.width = "0";
  let file;
  try {
    file = await work(mine.signal, (share) => { bar.style.width = (share * 100).toFixed(1) + "%"; });
  } catch (e) {
    if (!mine.signal.aborted) ask("That didn't work", typeof e === "string" ? e : "The clip couldn't be made. Try again in a moment.", [["Cancel", cancel], ["Try Again", () => make(title, text, work)]]);
    return;
  }
  if (mine.signal.aborted) return;
  const done = (what) => (b) => { give(what, file, b); if (what === "save") $("give").close(); };
  ask("The clip is ready", `${file.name}, ${sizeText(file.size)}`, app ? [["Close", cancel], ["Save…", done("save")], app.shares ? ["Share…", done("share")] : ["Show in Folder", done("reveal")]] : [["Close", cancel], ["Save", done("save")]]);
}
