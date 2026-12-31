// The Sync page: folders, cameras, extra videos, and the run. It is always there (hidden
// at most), so it also keeps track of the run for the other pages and the tray, and does
// what goes on by itself: automatic syncs, notifications, the update check.
import {
  $, ask, bind, byteText, cameras, CAMS, canMake, Channel, chunksDir, copyText, dateText, diskText, el, emit, firstRun,
  folderProblems, get, icon, info, install, invoke, listen, live, onSetting, opts, openPage, plural, ready, reopen, say,
  set, setBar, show, stampNow, VR, vrView,
} from "./common.js";

firstRun();
const isBeta = /beta/i.test(info.name);

// ---- the run -------------------------------------------------------------------
const blank = () => ({
  running: false, stopping: false,
  routes: [],              // what it was asked to do; Sync New finds its drives by itself
  total: 0, index: 0,      // "drive 3 of 7", as the core counts them
  phase: "", route: "",
  progress: null, rate: 0, status: "",
  kind: "download", title: "", detail: "", mapsOnly: false, // the same for the large display
  transferred: new Set(), done: new Set(), failed: new Set(),
  watchable: new Set(),    // individual videos done, extra ones still to come
  cams: [], audio: true,   // what it downloads, settled when it started
  sent: null,              // the settings the core has, once it runs
  driveBytes: 0, driveTotal: 0, runBytes: 0, runTotal: 0, finishedBytes: 0,
  wifi: false, busy: "",
  what: "", leftRecording: false, unfinished: false, // what an automatic sync has to know afterwards
  side: {},                // what goes on at the same time: { out or in: { text, share, rate } }
});
let run = blank();
let byItself = false; // the run under way is an automatic sync

const counter = () => (run.total && run.index
  ? `${countedWord()} ${run.index}/${run.total}` : "");
// While everything downloads first nothing is stitched yet, so "0 done" would read as stuck.
function tally() {
  if (run.phase === "download") return `${run.transferred.size} transferred`;
  const watchable = new Set([...run.watchable, ...run.done]).size;
  return watchable > run.done.size ? `${watchable} ready to watch` : `${run.done.size} done`;
}
const transferring = () => !run.phase || run.phase === "download";

function etaText(secs) {
  if (!isFinite(secs) || secs < 0) return "";
  if (secs < 90) return "under 2 min left";
  const m = Math.round(secs / 60);
  return m < 60 ? `about ${m} min left` : `about ${Math.floor(m / 60)} h ${String(m % 60).padStart(2, "0")} min left`;
}
// "4.2 of 9.8 GB · about 6 min left" while transferring.
function transferSummary() {
  if (!transferring() || !run.rate) return "";
  const whole = run.runTotal > 0;
  const total = whole ? Math.max(run.runTotal, run.runBytes) : run.driveTotal;
  const done = whole ? run.runBytes : run.driveBytes;
  if (!total) return "";
  return `${byteText(done)} of ${byteText(total)}${whole ? "" : " (this drive)"} · ${etaText((total - done) / (run.rate * 1e6))}`;
}

function begin(args, routes, auto) {
  run = blank();
  if (args[0] === "maps") { run.phase = run.kind = "maps"; run.mapsOnly = true; }
  byItself = auto;
  run.what = args[0];
  run.running = true;
  run.routes = routes;
  run.total = routes.length;
  run.cams = cameras();
  run.audio = get("audio");
  lines = [];
  log("", true);
  startBatteryWatch();
  draw(true);
}
async function start(args, routes = [], auto = false) {
  if (run.running || updating) return;
  begin(args, routes, auto);
  const has = live(run.cams);
  try {
    await invoke("start_job", { opts: opts(), args, when: stampNow(), about: { args, routes, auto, cams: run.cams, audio: run.audio, sent: has } });
    run.sent = has;
    switchLive(); // whatever was switched in the meantime
  } catch (e) {
    log("!! " + e);
    ended(null);
  }
}

// In the web app the run belongs to the computer. Another device started this one, or it went on
// while this page was asleep; what it has said so far follows as if it were happening now.
listen("run-adopt", ({ payload: { args, routes, auto, cams, audio, sent } }) => {
  begin(args, routes || [], auto);
  Object.assign(run, { cams, audio, sent });
  draw(true);
});

// Passes on what was switched since the run started. The core takes it up at the next step.
function switchLive() {
  if (!run.running || run.stopping || !run.sent) return;
  const now = live(run.cams);
  const settings = Object.fromEntries(Object.entries(now).filter(([k, v]) => run.sent[k] !== v));
  if (!Object.keys(settings).length) return;
  Object.assign(run.sent, settings);
  invoke("switch_live", { settings }).catch(() => {}); // it has just finished
}

function stop() {
  if (markStopping()) invoke("cancel_job");
}
function markStopping() {
  if (!run.running || run.stopping) return false;
  run.stopping = true;
  run.status = "Stopping…";
  log("==> Stopping…");
  draw(true);
  return true;
}
listen("core-stopping", markStopping); // quitting stops it without asking this page

async function ended(code) {
  if (!run.running) return;
  if (code === 3 && !run.busy) {
    run.busy = "Another Comma Sync run is already working on this footage folder. Wait for it to finish (or stop it in the app that started it), then try again.";
  }
  run.running = false;
  drawOptions();
  run.route = "";
  run.progress = null;
  log(run.stopping ? "— stopped —" : "— all done —");
  stopBatteryWatch();
  if (!run.stopping && !run.busy) notifyFinished();
  if (code !== 0 || [...run.failed].some((r) => !run.done.has(r))) run.unfinished = true;
  if (run.what === "sync") afterSync();
  draw(true);
  emit("run-ended");
  checkFolders();
  checkSpace();
  if (run.busy && !byItself) {
    await openPage("sync");
    say("Already syncing", run.busy);
  }
}

listen("core-done", (e) => ended(e.payload));
listen("core-stderr", (e) => plain(e.payload));
listen("core-event", (e) => {
  let ev;
  try { ev = JSON.parse(e.payload); } catch { plain(e.payload); return; }
  apply(ev);
});
function plain(line) {
  if (!line.trim()) return;
  log(line);
  if (line.includes("already working on this footage folder")) {
    const s = line.replace("!! ", "");
    run.busy = s[0].toUpperCase() + s.slice(1);
  }
}

function apply(ev) {
  let now = true; // worth showing at once, unlike each step of a bar
  switch (ev.type) {
    case "progress":
      now = false;
      run.progress = ev.phase === "stitch" ? null : (ev.percent || 0) / 100;
      if (ev.phase === "check") { // there may be nothing to do: the steps stay as they are
        Object.assign(run, { rate: 0, progress: null, status: ev.message + "…", title: ev.message, detail: "" });
      } else if (ev.phase === "stitch" || ev.phase === "analyze" || ev.phase === "render") {
        run.rate = 0;
        run.status = ev.phase === "stitch" ? "Stitching video…"
          : ev.phase === "analyze" ? (ev.message || "Analyzing") + "…"
          : `Rendering ${ev.message || "video"}…`;
        Object.assign(run, stepWords(ev.phase, ev.message || ""));
      } else if (ev.phase === "maps") {
        run.rate = 0;
        run.status = `Trip map: ${(ev.message || "drawing").toLowerCase().replace("gps", "GPS")}…`;
        Object.assign(run, { kind: "maps", title: "Making the trip map", detail: ev.message || "" });
      } else {
        const checking = ev.message === "verifying"; // the bytes are in; comparing them with the comma's
        if (checking) run.rate = 0; else if (ev.rateMBps > 0) run.rate = ev.rateMBps;
        run.status = (checking ? "Verifying" : "Downloading") + (ev.route ? " · " + ev.route : "");
        Object.assign(run, { kind: "download", title: checking ? "Checking the download" : "Downloading", detail: "" });
        if (ev.totalBytes > 0) {
          run.driveTotal = ev.totalBytes;
          run.driveBytes = ev.doneBytes || 0;
          run.runBytes = run.finishedBytes + run.driveBytes;
        }
      }
      if (run.stopping) run.status = "Stopping…";
      if (ev.route) run.route = ev.route;
      break;
    case "routedone":
      if (!ev.route) break;
      if (ev.phase === "download") { // a finished transfer isn't a finished drive
        run.transferred.add(ev.route);
        run.finishedBytes += run.driveTotal;
        run.driveBytes = run.driveTotal = 0;
        run.runBytes = run.finishedBytes;
      } else if (ev.phase === "videos") {
        run.watchable.add(ev.route);
        if (run.route === ev.route) run.route = "";
      } else {
        run.done.add(ev.route);
        run.failed.delete(ev.route);
        if (run.route === ev.route) run.route = "";
      }
      break;
    case "plan": // how many drives this run covers, before any transfer starts
      if (ev.total > 0) run.total = ev.total;
      if (ev.totalBytes > 0) run.runTotal = ev.totalBytes;
      run.index = 0;
      log(ev.message);
      break;
    case "drive":
      run.progress = null;
      if (ev.index > 0) run.index = ev.index;
      if (ev.total > 0) run.total = ev.total;
      if (ev.route) run.route = ev.route;
      run.phase = ev.phase || "";
      if (PHASES[run.phase]) Object.assign(run, { kind: run.phase, title: PHASES[run.phase], detail: "" });
      if (ev.message) log("==> " + ev.message);
      break;
    case "side":
      if (ev.message) run.side[ev.phase] = { text: ev.message, share: (ev.percent || 0) / 100, rate: ev.rateMBps || 0 };
      else delete run.side[ev.phase];
      now = false;
      break;
    case "link":
      run.wifi = ev.phase === "wifi";
      break;
    case "log":
    case "done":
      if (run.kind !== "maps") run.progress = null; // maps come so quickly that the bar would only flicker
      log(ev.message);
      if (ev.message?.includes(": still recording")) run.leftRecording = true;
      break;
    case "error":
      if (ev.message) log("!! " + ev.message);
      if (ev.route && !run.done.has(ev.route)) run.failed.add(ev.route);
      break;
    case "phasedone":
      log(ev.message);
      // Every drive that is going to download has: the comma can be put away.
      if (ev.phase === "download" && ev.total > 0) {
        const got = ev.index || 0, left = ev.total - got;
        if (left) run.unfinished = true;
        notify(left ? "Transfers finished" : "Transfers complete",
          `${got} of ${plural(ev.total, "drive")} downloaded` +
          (left ? ` — ${left} didn't finish and will be picked up next sync` : "") +
          (got ? ". Stitching continues." : ""));
      } else if (ev.phase === "videos" && ev.index > 0) {
        notify("Ready to watch", `The individual videos of ${plural(ev.index, "drive")} are done. The extra videos are being made now.`);
      }
      break;
    default:
      return;
  }
  draw(now);
}

// ---- showing it ----------------------------------------------------------------
// Progress comes many times a second; the windows get it at most four times a second. A
// hidden window's timers may hardly run, so what can go out right away does.
let drawnAt = 0, drawTimer = null;
function draw(now = false) {
  const wait = 250 - (Date.now() - drawnAt);
  if (now || wait <= 0) {
    clearTimeout(drawTimer);
    drawTimer = null;
    drawnAt = Date.now();
    drawRun();
    share();
  } else {
    drawTimer ??= setTimeout(() => draw(true), wait);
  }
}

// The step under way in a few words, and what else there is to say about it.
// What the engine is counting. Extra videos that come right after their drive aren't counted by themselves.
const countedWord = () => (run.phase === "extras" ? "Extra video" : run.phase === "maps" && run.kind === "maps" ? "Map" : "Drive");
const PHASES = { download: "Downloading", stitch: "Stitching the videos", extras: "Making the extra videos", maps: "Making the trip map" };
function stepWords(phase, said) {
  const same = ["maps", "extras"].includes(run.kind) ? "extras" : "stitch"; // some extra videos need the footage looked at again
  if (phase === "stitch") return { kind: same, title: PHASES.stitch, detail: "" };
  if (phase === "analyze") return { kind: same, title: said ? said[0].toUpperCase() + said.slice(1) : "Checking the footage", detail: "" };
  const kind = /^(individual videos|audio)/.test(said) || said.endsWith(")") ? "stitch" : "extras";
  const [, what, detail] = /^(.*?): (.*)$/.exec(said) || /^(.*) \((.*)\)$/.exec(said) || [, said || "video", ""];
  return { kind, title: "Making the " + (what === "extras" ? "extra videos" : what), detail: detail.replace("/", " of ") };
}
const STEPS = { download: ["Download", "arrow"], stitch: ["Stitch", "film"], maps: ["Maps", "map"], extras: ["Extras", "spark"] }; // in the order they come in
function stepsOfRun() {
  if (run.mapsOnly) return ["maps"];
  const has = run.sent || live(run.cams);
  return Object.keys(STEPS).filter((k) => k === run.kind || (k === "extras" ? ["WITH_COMBINED", "WITH_360", "WITH_VERTICAL"].some((e) => has[e] === "1")
    : k === "maps" ? get("trips") : true));
}
// "Mar 14, 8:05 AM", from the list of drives. A drive that isn't in it goes by its name.
let stamps = null;
function driveName(route) {
  if (!route) return "";
  if (!stamps?.has(route) && stamps?.last !== route) {
    try { stamps = new Map(JSON.parse(localStorage.getItem("driveIndex")).drives.map((d) => [d.route, d.stamp])); } catch { stamps = new Map(); }
    stamps.last = route; // looked for once
  }
  return dateText(stamps.get(route) || route);
}

let shownSteps = "";
function drawSteps() {
  const all = stepsOfRun(), at = all.indexOf(run.kind);
  if (shownSteps !== all + run.kind) {
    shownSteps = all + run.kind;
    $("steps").replaceChildren(...all.map((k, i) => {
      const e = el("span", i < at ? "done" : i === at ? "on" : "");
      e.append(icon(i < at ? "tick" : STEPS[k][1]), el("b", "", STEPS[k][0]));
      return e;
    }));
    fitSteps();
  }
  const count = run.total && run.index ? `${countedWord()} ${run.index} of ${run.total}` : "";
  const ready = new Set([...run.watchable, ...run.done]).size;
  $("stepTitle").textContent = run.stopping ? "Stopping…" : run.title || "Starting";
  $("percent").textContent = run.progress === null ? "" : Math.floor(run.progress * 100) + "%";
  write($("stepWhich"), [count, driveName(run.route)]);
  write($("figures"), [transferring() && run.rate ? run.rate.toFixed(1) + " MB/s" : "", ...transferSummary().split(" · "), run.detail,
    run.kind === "extras" && ready ? `${plural(ready, "drive")} ${ready === 1 ? "is" : "are"} ready to watch` : ""]);
}
// One line that gets a little smaller rather than being cut off. It stays when there's nothing in it.
function write(e, words) {
  const text = words.filter(Boolean).join("  ·  ") || "\u00a0";
  if (e.textContent === text) return;
  e.textContent = text;
  shrink(e);
}
function shrink(e) {
  e.style.setProperty("--fit", 1);
  if (e.scrollWidth > e.clientWidth) e.style.setProperty("--fit", Math.max(0.7, (e.clientWidth / e.scrollWidth) * 0.99));
}
// How large the progress is shown, from the room there is for it.
function sizeSteps() {
  const w = innerWidth, h = innerHeight, stacked = w < 780 && h >= 690;
  const side = Math.min(360, Math.max(296, w * 0.38));
  $("panel").style.setProperty("--s", Math.min(1.8, Math.max(0.82, Math.min((w - (stacked ? 28 : side + 42)) / 520, h / (stacked ? 860 : 640)))));
}
// The steps are as wide as each other where there is room. Where their names don't fit, the drawings go first.
function fitSteps() {
  const box = $("steps");
  box.className = "steps";
  for (const c of ["bare", "small"]) if (box.scrollWidth > box.clientWidth) box.classList.add(c);
  shrink($("stepWhich"));
  shrink($("figures"));
}

function drawRun() {
  const on = run.running;
  drawSync();
  show("stopBtn", on);
  $("stopBtn").disabled = run.stopping;
  $("stopBtn").lastChild.textContent = run.stopping ? "Stopping…" : "Stop";
  show("progress", on);
  if (on) {
    drawSteps();
    $("bar").classList.toggle("busy", run.progress === null);
    setBar($("bar"), run.progress ?? 0);
    drawSide();
    show("wifiTip", run.wifi && get("wifiTip") && transferring());
  }
  drawTaskbar();
  drawTray();
  if (on !== wasOn) fit(); // the output needs more room while the bar shows
  wasOn = on;
}
// A smaller bar for each thing that is copied while the main work goes on.
function drawSide() {
  const all = ["out", "in"].filter((k) => run.side[k]), box = $("side");
  while (box.children.length > all.length) box.lastChild.remove();
  while (box.children.length < all.length) {
    const d = el("div"), line = el("div", "sideline"), m = el("div", "meter");
    line.append(el("span"), el("b"));
    m.append(el("i"));
    d.append(line, m);
    box.append(d);
  }
  all.forEach((k, i) => {
    const w = run.side[k], [line, meter] = box.children[i].children;
    line.firstChild.textContent = "At the same time: " + w.text[0].toLowerCase() + w.text.slice(1);
    line.lastChild.textContent = Math.floor(w.share * 100) + "%" + (w.rate ? ` · ${w.rate.toFixed(1)} MB/s` : "");
    setBar(meter, w.share);
  });
}
let wasOn = false;

let onTaskbar = "";
function drawTaskbar() {
  const running = run.running && get("taskbar");
  const percent = running && run.progress !== null ? Math.floor(run.progress * 100) : null;
  if (onTaskbar === `${running} ${percent}`) return;
  onTaskbar = `${running} ${percent}`;
  invoke("taskbar", { running, percent }).catch(() => {});
}

// What the other pages show of the run.
function share() {
  emit("run", {
    running: run.running, stopping: run.stopping, route: run.route, progress: run.progress, rate: run.rate,
    status: run.status, counter: counter(), tally: tally(), routes: run.routes,
    transferred: [...run.transferred], watchable: [...run.watchable], done: [...run.done], failed: [...run.failed],
    blocked: updating ? "A new version of Comma Sync is being installed." : blocked(), commaHere: auto.here, chooseOrder,
  });
}
listen("hello", share);
listen("do", (e) => {
  const { action, args, routes } = e.payload;
  if (action === "start") start(args, routes);
  else if (action === "stop") stop();
  else if (action === "update") offerUpdate();
  else if (action === "order-taken") chooseOrder = false;
  else if (action === "get-map") getMap(e.payload.id);
  else if (action === "forget-map") { maps.waiting = maps.waiting.filter((id) => id !== e.payload.id); shareMaps(); }
  else if (action === "stop-map") { maps.waiting = []; invoke("stop_maps"); }
});

// ---- maps to use without the internet ------------------------------------------
// Downloaded here, as this page is always there; the Settings page shows how it goes.
const next = { update: 0, maps: 0 }; // when to look again for a newer version and for newer maps
const maps = { now: "", share: null, detail: "", waiting: [], problem: "", done: 0 };
const shareMaps = () => emit("maps", maps);
listen("hello", shareMaps);
// A dot on Settings says that there are newer maps than the ones here.
const countOld = async () => { const a = await invoke("map_regions").catch(() => null); if (a) emit("maps-old", a.places.filter((p) => p.old).length); };
async function checkMaps() {
  if (!get("autoUpdate")) return;
  next.maps = Date.now() + 12 * 3600e3;
  await invoke("map_updates").catch(() => (next.maps = Date.now() + 900e3)); // offline: what was known before still holds
  countOld();
}
async function getMap(id) {
  maps.problem = "";
  if (maps.now) {
    if (maps.now !== id && !maps.waiting.includes(id)) maps.waiting.push(id);
    return shareMaps();
  }
  Object.assign(maps, { now: id, share: null, detail: "" });
  shareMaps();
  let at = 0;
  const lines = new Channel();
  lines.onmessage = (l) => {
    let ev;
    try { ev = JSON.parse(l); } catch { return; }
    if (ev.type === "routedone") maps.done++;
    else if (ev.type === "progress") {
      const { doneBytes: d = 0, totalBytes: t = 0, rateMBps: r = 0 } = ev;
      maps.share = (ev.percent || 0) / 100;
      maps.detail = [ev.message, t ? `${byteText(d)} of ${byteText(t)}` : "", r ? r.toFixed(1) + " MB/s" : "", r && t ? etaText((t - d) / (r * 1e6)) : ""].filter(Boolean).join(" · ");
      if (Date.now() - at < 250) return;
      at = Date.now();
    } else return;
    shareMaps();
  };
  const here = await invoke("get_maps", { id, lines }).catch((e) => { const w = String(e); maps.problem = w[0].toUpperCase() + w.slice(1) + "."; return false; });
  maps.now = "";
  maps.done++;
  if (!here) maps.waiting = [];
  countOld();
  if (maps.waiting.length) getMap(maps.waiting.shift()); else shareMaps();
}

// ---- output --------------------------------------------------------------------
const MAX_LINES = 2000; // each run's full log is saved
let lines = [], logTimer = null;
function log(text, now = false) {
  if (text) {
    lines.push(...text.split("\n"));
    if (lines.length > MAX_LINES) lines.splice(0, lines.length - MAX_LINES);
  }
  if (now) drawLog(); else logTimer ??= setTimeout(drawLog, 200);
}
function drawLog() {
  clearTimeout(logTimer);
  logTimer = null;
  const e = $("log");
  const atEnd = e.scrollHeight - e.scrollTop - e.clientHeight < 40; // else someone is reading back
  e.textContent = lines.length ? lines.join("\n") : "Output will appear here…";
  e.classList.toggle("empty", !lines.length);
  if (atEnd) e.scrollTop = e.scrollHeight;
}

// ---- buttons -------------------------------------------------------------------
$("syncBtn").append(""); // its words, after the drawing
$("syncBtn").onclick = () => syncNew();
function drawSync() {
  $("syncBtn").lastChild.textContent = get("syncOrder") === "choose" ? "Sync New…" : "Sync New";
  $("syncBtn").disabled = !!updating || !!blocked();
  show("syncBtn", !run.running);
}
$("stopBtn").onclick = stop;
$("logsBtn").onclick = () => invoke("show_logs");
$("wifiTipOff").onclick = () => set("wifiTip", false);

// "Let me choose": the Drives page shows the list to put in order.
let chooseOrder = false;
async function syncNew() {
  if (run.running || updating) return;
  if (get("syncOrder") === "choose") {
    chooseOrder = true;
    await openPage("drives");
    share();
  } else {
    if (!document.hasFocus()) await invoke("show_main_window"); // it may have something to ask
    if (await ready()) start(["sync"]);
  }
}
listen("tray", (e) => {
  if (e.payload === "sync") syncNew();
  else if (e.payload === "stop") stop();
  else if (e.payload === "footage") invoke("open_footage", { output: get("out") });
  else openPage(e.payload);
});

// ---- folders -------------------------------------------------------------------
let problems = { out: null, chunks: null };
const blocked = () => problems.out || problems.chunks || "";

function drawFolders() {
  $("outPath").textContent = $("outPath").title = get("out");
  $("chunksPath").textContent = get("chunks") || "Inside the stitched videos folder";
  $("chunksPath").title = chunksDir();
  show("chunksDefault", get("chunks"));
  for (const [id, why] of [["outWarn", problems.out], ["chunksWarn", problems.chunks]]) {
    $(id).lastElementChild.textContent = why || "";
    show(id, why);
  }
  fit();
}
let checking = false;
async function checkFolders() {
  if (checking) return; // a share that went away can take a while to say so
  checking = true;
  const was = blocked();
  problems = await folderProblems();
  checking = false;
  drawFolders();
  if (was !== blocked()) { drawSync(); share(); checkSpace(); }
}
async function checkSpace() {
  const paths = [get("out"), chunksDir()];
  const rooms = (await invoke("folder_space", { paths }).catch(() => null)) || [];
  if (paths[0] !== get("out") || paths[1] !== chunksDir()) return; // changed meanwhile
  ["outSpace", "chunksSpace"].forEach((id, i) => {
    const r = rooms[i], ok = r && r.total > 0 && !(i ? problems.chunks : problems.out);
    show(id, ok);
    if (!ok) return;
    const [meter, text] = $(id).children;
    setBar(meter, (r.total - r.free) / r.total);
    meter.classList.toggle("low", r.free / r.total < 0.1);
    text.textContent = `${diskText(r.free)} free of ${diskText(r.total)}`;
  });
  fit();
}
async function pick(key) {
  const dir = await invoke("pick_folder", { start: key === "out" ? get("out") : chunksDir() });
  if (!dir) return;
  set(key, dir);
  set("foldersConfirmed", true);
}
$("pickOut").onclick = () => pick("out");
$("pickChunks").onclick = () => pick("chunks");
$("chunksDefault").onclick = () => set("chunks", "");
// It clears by itself once the drive is plugged in.
setInterval(checkFolders, 5000);
setInterval(checkSpace, 60000);
addEventListener("focus", () => { checkFolders(); checkSpace(); });

// ---- cameras and extra videos --------------------------------------------------
for (const id of ["camRoad", "camWide", "camDriver", "audio", "clean", "combined", "primaryCam", "secondaryCam",
  "tertiaryCam", "with360", "vrView", "vrQuality", "withVertical", "verticalPos", "extrasLast"]) bind(id);

function drawOptions() {
  const cams = cameras(), can = canMake(), vr = VR[vrView()];
  Object.assign($("with360").closest(".opt").querySelector(".detail").dataset, { what: vr.what, why: vr.needs });
  for (const [, id] of CAMS) $(id).disabled = cams.length === 1 && get(id); // never none
  for (const [id, ok] of [["combined", can.combined], ["with360", can.vr360], ["withVertical", can.vertical]]) {
    const row = $(id).closest(".opt"), detail = row.querySelector(".detail");
    detail.dataset.what ??= detail.textContent;
    $(id).disabled = !ok;
    row.classList.toggle("off", !ok); // then it says why, however small the window is
    detail.textContent = ok ? detail.dataset.what : detail.dataset.why;
  }
  show("roles", get("combined") && can.combined);
  show("vrRoles", can.vrAny && (get("with360") || !can.vr360)); // also the way to a view that can be made
  show("vrQuality", get("with360") && can.vr360);
  show("verticalPos", get("withVertical") && can.vertical);
  show("extrasOrder", (get("combined") && can.combined) || (get("with360") && can.vr360) || (get("withVertical") && can.vertical));
  const why = $("extrasLast").closest(".opt").querySelector(".detail");
  why.textContent = get("extrasLast") ? "Extras wait until every drive is done" : "Extras are made drive by drive";
  // What a sync downloads is settled when it starts.
  show("nextSync", run.running && (run.cams.join() !== cams.join() || run.audio !== get("audio")));
  show("camWarn", get("clean") && cams.length < 3);
  for (const id of ["primaryCam", "secondaryCam", "tertiaryCam"]) {
    for (const o of $(id).options) o.hidden = o.disabled = o.value !== "none" && !cams.includes(o.value);
  }
  fit();
}
// The combined layout only uses cameras that are downloaded, each once.
function fixRoles() {
  const cams = cameras();
  if (cams.length < 2) return;
  const free = (...taken) => cams.find((c) => !taken.includes(c));
  if (!cams.includes(get("primaryCam"))) set("primaryCam", free(get("secondaryCam")));
  const p = get("primaryCam");
  if (!cams.includes(get("secondaryCam")) || get("secondaryCam") === p) set("secondaryCam", free(p));
  const s = get("secondaryCam"), t = get("tertiaryCam");
  if (t !== "none" && (!cams.includes(t) || t === p || t === s)) set("tertiaryCam", free(p, s) || "none");
}

// The short explanations show when there is room for them, and the folders take less of it
// when there is little. It scrolls only as a last resort, when warnings fill a window that is
// already small.
function fit() {
  const o = $("options"), body = document.body.classList;
  body.remove("compact", "tight");
  sizeSteps();
  if (run.running) fitSteps();
  for (const c of ["compact", "tight"]) if (o.scrollHeight > o.clientHeight + 1) body.add(c);
}
addEventListener("resize", fit);

onSetting((k) => {
  if (k === "out" || k === "chunks") { drawFolders(); checkFolders(); checkSpace(); }
  else if (/^cam/.test(k) || /Cam$/.test(k)) { fixRoles(); drawOptions(); }
  else if (["audio", "clean", "combined", "with360", "vrView", "withVertical", "extrasLast"].includes(k)) drawOptions();
  else if (k === "wifiTip" || k === "taskbar") drawRun();
  else if (k === "syncOrder") drawSync();
  else if (k === "tray") setTray();
  else if (k === "autoSync") watchForComma();
  else if (k === "theme") invoke("set_appearance", { theme: get("theme") });
  else if (k === "autoUpdate") { if (get(k)) { checkUpdate(); checkMaps(); } else if (!updating) { release = null; drawUpdate(); } }
  else if (k === "oneClick") drawUpdate();
  else if (k === "keyToAdd") checkKey();
  switchLive();
});

// ---- banners -------------------------------------------------------------------
$("ffmpegCmd").textContent = install("ffmpeg");
$("ffmpegThen").textContent = reopen && "." + reopen;
$("ffmpegCopy").onclick = () => copyText(install("ffmpeg"));
$("ffmpegCheck").onclick = checkTools;
async function checkTools() {
  const t = await invoke("tools");
  show("ffmpegBanner", !t.ffmpeg || !t.ffprobe);
  fit();
}

// The comma only lets in computers whose key is on its owner's GitHub account. Without one there is nothing
// to log in with, so this makes one and leads it to GitHub. That goes on after a restart, until it's done
// or the comma was reached.
let noKey = false, keyClosed = false;
async function checkKey() {
  noKey = (await invoke("ssh_key", { create: false }).catch(() => null))?.state === "none";
  drawKey();
}
function drawKey(copied = false) {
  const add = get("keyToAdd") && !noKey;
  $("keyTitle").textContent = add ? "Add this computer's key to GitHub" : "This computer needs a key to reach your comma";
  $("keySub").textContent = !add ? "The comma only lets in computers whose key is on your GitHub account."
    : (copied ? "Copied. Now paste" : "Copy it, paste") + " it on GitHub and save. Then on the comma, under Settings → Developer, turn on SSH and enter your GitHub username. If it's there already, remove it and enter it again.";
  show("keyMake", !add);
  show("keyClose", !add);
  for (const id of ["keyCopy", "keyPage", "keyDone"]) show(id, add);
  show("keyBanner", add || noKey && !keyClosed);
  fit();
}
$("keyMake").onclick = async () => {
  $("keyMake").disabled = true;
  try { await invoke("ssh_key", { create: true }); set("keyToAdd", true); } catch (e) { say("No key was made", String(e)); }
  $("keyMake").disabled = false;
  checkKey();
};
$("keyCopy").onclick = async () => {
  const k = await invoke("ssh_key", { create: false }).catch((e) => ({ why: String(e) }));
  if (!k.public) return say("The key can't be read", k.why || "It isn't there any more.");
  await copyText(k.public);
  drawKey(true);
};
$("keyPage").onclick = () => invoke("open_key_page");
$("keyDone").onclick = () => { set("keyToAdd", false); drawKey(); };
$("keyClose").onclick = () => { keyClosed = true; drawKey(); };
addEventListener("focus", () => { if (noKey) checkKey(); }); // one may have been made elsewhere

// A newer version is only ever pointed out, unless "Install updates for me" is on: then the
// button puts it in, after asking once.
let release = null;       // the newer version on GitHub, once there is one
let updating = null;      // how far putting it in is: { text, done } (done is 0 to 1, or null)
let cantUpdate = isBeta;  // whether this copy can't replace itself
if (!isBeta) invoke("update_support").then((s) => { cantUpdate = !s.kind; drawUpdate(); }, () => { cantUpdate = true; });

let closed = "";          // the one whose notice was closed: it isn't shown again until the next start
async function checkUpdate() {
  if (!get("autoUpdate") || updating) return;
  await lookForUpdate(closed);
}
async function lookForUpdate(but) {
  next.update = Date.now() + 600e3; // without an answer; else later
  const r = await invoke("check_update").catch(() => null);
  if (r && !r.error) next.update = Date.now() + 2 * 3600e3;
  if (r?.updateAvailable && r.tag !== but) { release = r; drawUpdate(); }
}
function drawUpdate() {
  const r = release, oneClick = get("oneClick") && !cantUpdate;
  show("updateBanner", r);
  if (r) {
    $("updateTitle").textContent = `Update available — ${r.tag}`;
    $("updateSub").textContent = updating ? updating.text
      : `You're on ${info.version}. ` + (oneClick ? "Installs itself, then opens again." : "Download the latest version.");
    $("updateGet").textContent = oneClick ? "Update…" : "Download";
    $("updateGet").title = oneClick ? "Downloads and installs it, after asking once"
      : "Opens the release page. Settings, About can install updates for you.";
    show("updateGet", !updating);
    show("updateNews", oneClick && !updating);
    show("updateClose", !updating);
    show("updateBar", updating);
    $("updateBar").classList.toggle("busy", updating?.done === null);
    setBar($("updateBar"), updating?.done ?? 0);
  }
  fit();
}
const openRelease = () => invoke("open_url", { url: release.url }).catch((e) => log("!! " + e));
$("updateNews").onclick = openRelease;
$("updateGet").onclick = () => (get("oneClick") && !cantUpdate ? offerUpdate() : openRelease());
$("updateClose").onclick = () => { closed = release.tag; release = null; drawUpdate(); };

async function offerUpdate() {
  if (!release) await lookForUpdate();
  if (!release || updating || cantUpdate) return;
  if (run.running) { say("A sync is running", "The update can be installed once the sync is done."); return; }
  const tag = release.tag;
  if (!(await ask(`Update to ${tag}?`,
    "Comma Sync downloads it from the project's GitHub page and checks it, then closes and opens again as the new version. " +
    "Your settings and footage stay as they are." + (info.os === "linux" ? "\n\nYour system may ask for your password to install it." : ""),
    "Update Now", "Cancel"))) return;
  if (updating || run.running) return;
  const step = (text, done) => { updating = { text, done }; drawUpdate(); };
  step("Starting…", null);
  set("updatingTo", tag); // so that the new version can say how it went
  share();
  const lines = new Channel();
  lines.onmessage = (l) => {
    let ev;
    try { ev = JSON.parse(l); } catch { return; }
    if (ev.type === "progress") step(ev.message, ev.percent < 100 ? (ev.percent || 0) / 100 : null);
  };
  try {
    await invoke("install_update", { lines });
    invoke("quit"); // it opens again by itself
  } catch (e) {
    updating = null;
    set("updatingTo", "");
    drawUpdate();
    share();
    const why = String(e);
    if (await ask("The update couldn't be installed",
      `${why[0].toUpperCase()}${why.slice(1)}.\n\nNothing was changed. You can still download it from GitHub.`, "Open GitHub Page", "Close")) openRelease();
  }
}
// The first start after an update says how it went.
function afterUpdate() {
  const tag = get("updatingTo");
  if (!tag) return;
  set("updatingTo", "");
  if (tag.replace(/^v/, "") !== info.version) {
    say("The update didn't go through", `This is still version ${info.version}, and it works as before. You can try again, or download ${tag} from GitHub.`);
    return;
  }
  $("updatedTitle").textContent = `Updated to ${tag}`;
  show("updatedBanner", true);
  $("updatedNews").onclick = () => invoke("open_url", { url: `https://github.com/sourylime/comma-sync/releases/tag/${tag}` });
  $("updatedClose").onclick = () => { show("updatedBanner", false); fit(); };
  fit();
}
// For an app that is left open. By the clock: a timer may not count the hours the computer sleeps.
setInterval(() => {
  if (Date.now() >= next.update) checkUpdate();
  if (Date.now() >= next.maps) checkMaps();
}, 60e3);

// ---- notifications and battery -------------------------------------------------
function notify(title, body, urgent = false) {
  if (get("notifyOn")) invoke("notify", { title, body, urgent }).catch(() => {});
}
function notifyFinished() {
  const done = run.done.size, failed = run.failed.size;
  if (!done && !failed && byItself) return; // nobody asked, and there is nothing to say
  if (!done && !failed) { notify("Sync finished", "There were no new drives to stitch."); return; }
  notify(failed ? "Stitching finished" : "Stitching complete",
    `${plural(done, "drive")} stitched` + (failed ? `, ${failed} with problems — see the log` : "") + ".");
}

// A computer that dies partway loses the file in progress (the next run redoes it).
let batteryTimer = null, warnedAt = 101;
function startBatteryWatch() {
  stopBatteryWatch();
  warnedAt = 101;
  batteryTimer = setInterval(async () => {
    const b = await invoke("battery").catch(() => null);
    if (!b) return;
    if (!b.onBattery) { warnedAt = 101; return; }
    const level = b.percent <= 5 ? 5 : b.percent <= 10 ? 10 : 101;
    if (level >= warnedAt) return;
    warnedAt = level;
    if (level === 5) notify(`Battery at ${b.percent}% — plug in now`, "Comma Sync is still working. If the computer shuts down, the next sync resumes where it stopped.", true);
    else notify(`Battery at ${b.percent}%`, "Comma Sync is still transferring or stitching — plug in to let it finish.", true);
  }, 30000);
}
function stopBatteryWatch() { clearInterval(batteryTimer); }

// ---- tray ----------------------------------------------------------------------
let trayText = "";
async function setTray() {
  trayText = "";
  try {
    await invoke("set_tray", { on: get("tray") });
    drawTray();
  } catch (e) {
    set("tray", false);
    emit("tray-failed", String(e));
  }
}
function drawTray() {
  if (!get("tray")) return;
  const text = !run.running ? "Nothing running" : [
    counter() ? `${counter()}, ${tally()}` : "Working",
    run.progress === null ? "" : Math.floor(run.progress * 100) + "%",
  ].filter(Boolean).join(", ");
  if (text === trayText) return;
  trayText = text;
  invoke("tray_status", { text, running: run.running }).catch(() => {});
}

// ---- sync automatically when the comma comes home ------------------------------
// A quiet look every few minutes: the comma's last address and its name, never the whole
// network. It syncs only when the comma was away for a while (it came home from a drive),
// or at the first sighting after starting if the last automatic sync was over an hour ago;
// never again and again while the comma sits on the network.
const LOOK_EVERY = 3 * 60000, AWAY = 10 * 60000;
const auto = {
  here: false, awaySince: 0, timer: null, looking: false,
  due: 0, waiting: null, starting: false, // from when on a sync is wanted
  tries: 0, announced: false,             // syncs in a row that didn't finish
};
function watchForComma() {
  clearInterval(auto.timer);
  auto.here = false;
  auto.awaySince = 0; // not seen since starting
  wantSync(0);
  if (get("autoSync") && !info.web) { // the web app's server looks by itself
    auto.timer = setInterval(lookForComma, LOOK_EVERY);
    setTimeout(lookForComma, 15000);
  }
  share();
}
listen("comma-here", (e) => { auto.here = e.payload; share(); });
async function lookForComma() {
  if (!get("autoSync") || auto.looking || run.running || updating) return;
  auto.looking = true;
  const here = await invoke("comma_here", { output: get("out"), address: get("commaAddress").trim() }).catch(() => false);
  auto.looking = false;
  if (!get("autoSync") || run.running || updating) return;
  const was = auto.here;
  auto.here = here;
  if (here !== was) share();
  if (!here) { if (was) auto.awaySince = Date.now(); return; }
  if (auto.awaySince === null) return;
  const home = auto.awaySince ? Date.now() - auto.awaySince > AWAY : Date.now() - get("lastAutoSync") > 3600000;
  auto.awaySince = null;
  if (!home) return;
  Object.assign(auto, { tries: 0, announced: false });
  wantSync(Date.now());
  autoSyncNow();
}
function wantSync(when) {
  auto.due = when;
  clearInterval(auto.waiting);
  auto.waiting = when ? setInterval(autoSyncNow, 15000) : null;
}
// Starts the sync that is wanted, or leaves it for the next turn: another one may be running, the
// footage drive may be away, or the battery low.
async function autoSyncNow() {
  const may = () => get("autoSync") && auto.here && auto.due && auto.due <= Date.now() && !run.running && !updating && !blocked();
  if (auto.starting || !may()) return;
  auto.starting = true;
  const b = await invoke("battery").catch(() => null), can = !(b?.onBattery && b.percent < 20) && await ready(true);
  auto.starting = false;
  if (!can || !may()) return;
  wantSync(0); // before it starts: how it ends may want another
  set("lastAutoSync", Date.now());
  if (!auto.announced) notify("Comma found", "Syncing new drives automatically.");
  auto.announced = true;
  start(["sync"], [], true);
}
// How a Sync New went, whoever started it.
function afterSync() {
  if (!get("autoSync") || info.web) return;
  if (run.stopping) { auto.tries = 0; wantSync(0); } // not again until the next drive
  else if (run.leftRecording) { auto.tries = 0; wantSync(Date.now() + 135000); } // the core leaves out what was written to in the last two minutes
  else if (run.unfinished) { if (++auto.tries < 3) wantSync(Date.now() + 600000); }
  else auto.tries = 0;
}

// ---- go ------------------------------------------------------------------------
fixRoles();
drawOptions();
drawFolders();
drawRun();
checkFolders();
checkSpace();
checkTools();
checkKey();
afterUpdate();
checkUpdate();
checkMaps();
if (get("tray")) setTray();
if (get("theme") !== "auto") invoke("set_appearance", { theme: get("theme") });
watchForComma();
