// The Drives page: the list of every drive on this computer and on the comma.
import {
  $, bind, byteText, cameras, Channel, darkNow, dateText, distanceText, el, emit, get, icon, info, invoke, listen,
  onSetting, opts, pad, pages, plural, ready, say, setBar, show, stampNow, chunksDir,
} from "./common.js";

let drives = [];
let run = { running: false, routes: [], transferred: [], done: [], failed: [], blocked: "" };
const ix = {                // the scan
  loading: false,
  checkingComma: false,     // the footage folder is done; still looking for the comma
  progress: null,           // { stage, done, total }
  folderSecs: null, at: null,
  diag: "", why: "",        // what went wrong here, and why the comma didn't answer
  offline: false,
  answered: false,          // the latest scan reached the comma; else what is known of it is from some earlier day
  comma: null,              // how full the comma is
};

const onComma = (d) => d.location === "device";
const videosOnly = (d) => d.location === "stitched";
const marked = (d) => !!d.deleteSoon && !d.synced; // when the comma was last asked
const atRisk = (d) => ix.answered && marked(d);
const sizeText = (kb) => byteText(kb * 1024);
const newestFirst = (a, b) => (a.stamp < b.stamp ? 1 : a.stamp > b.stamp ? -1 : 0);
const downloadable = () => drives.filter((d) => onComma(d) && !d.synced);

function subtitle(d) {
  return [
    (d.cameras || []).join(", "),
    d.hasAudio === true ? "audio" : d.hasAudio === false ? "no audio" : "",
    sizeText(d.sizeKB || 0), `${d.segments || 0} min`,
    d.trip ? distanceText(d.trip.distanceKm) : "",
  ].filter(Boolean).join(" · ");
}

// ---- scanning ------------------------------------------------------------------
const CACHE = "driveIndex"; // the last list, shown until a new one is in
function loadCache() {
  try {
    const v = JSON.parse(localStorage.getItem(CACHE));
    return Array.isArray(v?.drives) ? v : { drives: [] };
  } catch { return { drives: [] }; }
}
const folders = () => get("out") + "\n" + chunksDir();
function saveCache() {
  try { localStorage.setItem(CACHE, JSON.stringify({ at: +ix.at, from: folders(), drives, comma: ix.comma, offline: ix.offline })); } catch { /* full: it just isn't kept */ }
}
// Drives last seen on the comma stay in the list while the comma can't be asked.
function withRemembered(list) {
  const routes = new Set(list.map((d) => d.route)), stamps = new Set(list.map((d) => d.stamp));
  const kept = loadCache().drives.filter((d) => onComma(d) && !routes.has(d.route) && !stamps.has(d.stamp));
  return [...list, ...kept].sort(newestFirst);
}

let scanNo = 0;
async function scan(searchNew = false) {
  const n = ++scanNo; // a newer scan takes over from this one
  Object.assign(ix, { loading: true, checkingComma: false, progress: null, folderSecs: null });
  draw();
  const started = Date.now();
  let local = null, final = null, comma = null, problem = "";
  const lines = new Channel();
  lines.onmessage = (text) => {
    if (n !== scanNo) return;
    let m;
    try { m = JSON.parse(text); } catch { return; }
    if (m.phase === "progress") {
      // The comma is looked for at the same time; its steps only matter once the folder is done.
      if (m.stage === "comma" && !ix.checkingComma) return;
      ix.progress = { stage: m.stage, done: m.done || 0, total: m.total || 0 };
      drawHead();
    } else if (m.phase === "problem") {
      problem = m.message || "";
    } else if (m.phase === "local") {
      local = m.drives || [];
      ix.checkingComma = true;
      ix.folderSecs = (Date.now() - started) / 1000;
      ix.progress = null;
      if (local.length) drives = withRemembered(local);
      draw();
    } else if (m.phase === "final") {
      final = m.drives || [];
      comma = m.comma;
    } else if (m.phase === "end") {
      finish(m);
    }
  };
  const finish = (end) => {
    // Stopped while waiting for the comma: what's in the footage folder still stands.
    const found = final ?? local ?? [];
    if (end.gaveUp && !local) problem = "Your footage folder stopped answering, so the scan was stopped. Check that its drive or NAS is connected, then scan again. It carries on from where it was.";
    if (!problem && !found.length && !final) problem = "The scan ended before it finished. Scan again; details are in the index log.";
    Object.assign(ix, {
      loading: false, checkingComma: false, progress: null, at: new Date(),
      diag: problem, why: end.why || "",
      offline: !final || !!end.why,  // not "nothing is on the comma": it may all be synced
    });
    ix.answered = !ix.offline;
    if (ix.answered) set("keyToAdd", false); // it let this computer in
    if (end.localSecs != null) ix.folderSecs = end.localSecs;
    if (comma) ix.comma = comma;
    if (found.length) {
      ix.diag = "";
      drives = ix.offline ? withRemembered(found) : found.sort(newestFirst);
      saveCache();
    }
    draw();
    if (!ix.offline) fetchPictures();
  };
  try {
    await invoke("scan_drives", { opts: opts(), searchNew, when: stampNow(), lines });
  } catch (e) {
    if (n === scanNo) { problem = String(e); finish({}); }
  }
}

function stepText(p) {
  const count = p.total > 0 ? ` — ${p.done} of ${p.total}` : "…";
  switch (p.stage) {
    case "folders": return "Looking through your footage folder" + count;
    case "chunks": return "Looking through your raw footage" + count;
    case "videos": return "Reading new videos" + count;
    case "trips": return "Reading trip maps" + count;
    case "comma": return "Searching your network for your comma" + (p.total > 0 ? ` — ${Math.floor(p.done * 100 / p.total)}%` : "…");
    default: return "Working…";
  }
}

// ---- the top of the page -----------------------------------------------------
const newNetwork = () => ix.why.includes("hasn't been found on this network before");
// Why the comma's own drives aren't here, in a few words. The full reason is the tooltip.
function commaShort() {
  const wrongAddress = ix.why.indexOf(". Searching for the comma");
  if (wrongAddress > 0) return ix.why.slice(0, wrongAddress); // the one in Settings
  if (!ix.why || newNetwork()) return "your comma is offline";
  return ix.why.startsWith("no comma found") ? "your comma wasn't found on this network" : ix.why;
}

function headText() {
  const checked = " · footage folder checked" + (ix.folderSecs != null ? ` in ${ix.folderSecs.toFixed(1)}s` : "");
  const count = `${plural(drives.length, "drive")} · ${sizeText(drives.reduce((a, d) => a + (d.sizeKB || 0), 0))} total`;
  if (ix.loading) {
    const step = ix.progress && stepText(ix.progress);
    if (ix.checkingComma) return drives.length ? count + checked : step || "Searching your network for your comma…";
    if (!drives.length) return "Scanning your footage folder and looking for your comma";
    return (step || "Scanning again…") + " · showing the previous list until it finishes";
  }
  if (!drives.length) return ""; // the middle of the page says why
  if (ix.diag) return ix.diag;
  if (info.web) return count + (ix.offline ? ` · ${commaShort()}` : "");
  const at = ix.at ? `${checked} at ${pad(ix.at.getHours())}:${pad(ix.at.getMinutes())}` + (ix.at.toDateString() === new Date().toDateString()
    ? `:${pad(ix.at.getSeconds())}` : ` on ${ix.at.toLocaleDateString(undefined, { day: "numeric", month: "short" })}`) : "";
  return count + (ix.offline ? ` · ${commaShort()}` : " — on this computer and still on the comma") + at;
}

function drawHead() {
  const after = ix.loading && ix.checkingComma && drives.length > 0; // this computer's part is complete
  const p = ix.progress, bar = p && p.total > 0;
  $("sub").textContent = headText();
  $("sub").title = ix.why;
  show("searching", after);
  show("headBar", ix.loading && !after && bar && drives.length);
  show("headSpin", ix.loading && !after && !(bar && drives.length));
  if (bar) { setBar($("headBar"), p.done / p.total); setBar($("midBar"), p.done / p.total); }
  $("refresh").title = ix.loading ? "Start the scan again" : "Look for the comma again and refresh the list";
  show("netNote", newNetwork() && !ix.loading);

  const c = ix.comma;
  show("storage", c && ix.answered);
  if (c) {
    const [, meter, text] = $("storage").children;
    setBar(meter, (c.totalKB - c.freeKB) / Math.max(c.totalKB, 1));
    meter.classList.toggle("tight", c.freeKB - c.reserveKB < c.hourKB);
    text.textContent = `${sizeText(c.freeKB)} free of ${sizeText(c.totalKB)}`;
    text.title = `The comma deletes its oldest drives to keep ${sizeText(c.reserveKB)} free. An hour of driving records about ${sizeText(c.hourKB)}.`;
  }
  const risky = drives.filter(atRisk).length;
  show("atRisk", risky && !run.running);
  $("atRisk").lastElementChild.textContent = `${plural(risky, "drive")} not synced yet will be deleted by the comma soon to make room — it's nearly full.` +
    (get("atRiskFirst") ? " Sync New downloads them first." : "");

  show("middle", !drives.length);
  if (drives.length) return;
  show("midBar", ix.loading && bar);
  show("midSpin", ix.loading && !bar);
  if (ix.loading) {
    $("midText").textContent = p ? stepText(p) : ix.checkingComma ? "Searching your network for your comma…" : "Opening your footage folder…";
    $("midMore").textContent = p?.stage === "videos" ? "The first scan of a folder takes the longest. After that, only new videos are read." : "";
  } else {
    $("midText").textContent = ix.diag ? "The scan didn't finish" : "No drives found";
    $("midMore").textContent = ix.diag || (ix.offline
      ? `There are no drives in ${get("out")}, and ${commaShort()}.`
      : `There are no drives in ${get("out")} or on your comma yet.`);
    $("midMore").title = ix.why;
  }
}

// ---- the list ------------------------------------------------------------------
const rows = new Map();      // route -> its parts on screen
const selected = new Set();
let anchor = null;           // where a Shift-click range starts: the last drive clicked without it

function drawList() {
  show("list", drives.length);
  const list = $("list"), top = list.scrollTop;
  for (const r of [...selected]) if (!drives.some((d) => d.route === r)) selected.delete(r);
  rows.clear();
  list.replaceChildren(...drives.map(makeRow));
  list.scrollTop = top;
  drawSelection();
  drawStatuses();
}

function makeRow(d) {
  const row = el("div", "drive" + (atRisk(d) ? " risk" : ""));
  const box = el("input");
  box.type = "checkbox";
  box.setAttribute("aria-label", `Select ${d.stamp}`);
  const thumb = el("div", "thumb");
  thumb.append(icon(onComma(d) && !d.synced ? "down" : "film"));
  // Only this opens the Viewer; a click anywhere else selects the drive.
  const play = el("button", "watch hidden");
  play.append(icon("play"));
  play.title = "Watch this drive";
  play.setAttribute("aria-label", `Watch ${d.stamp}`);
  play.onclick = () => pages?.watch({ route: d.route, stamp: d.stamp, onComma: onComma(d) && !watchable(d), subtitle: subtitle(d) });
  const name = el("div", "name");
  if (d.hasAudio != null) { // null: the drive hasn't been read yet
    const sound = el("span", d.hasAudio ? "on" : "");
    sound.title = d.hasAudio ? "Recorded with audio" : "No audio in this drive";
    sound.append(icon(d.hasAudio ? "sound" : "mute"));
    name.append(sound);
  }
  name.append(el("b", "", info.web ? dateText(d.stamp, { weekday: "short" }) : d.stamp));
  const meta = el("div", "meta");
  meta.append(name, el("small", "", subtitle(d)));
  meta.lastChild.title = subtitle(d);
  const status = el("div", "status");
  const picture = el("div", "picture");
  picture.append(thumb, play);
  row.append(box, picture, meta, status);
  row.addEventListener("click", (e) => {
    if (run.running || e.target.closest("button")) return;
    pick(d.route, e, e.target === box);
  });
  row.addEventListener("mousedown", (e) => { if (e.shiftKey) e.preventDefault(); }); // don't select text
  rows.set(d.route, { d, row, box, thumb, play, status, shows: "" });
  thumb.dataset.stamp = d.stamp;
  thumbs.observe(thumb);
  return row;
}

// As in a file manager. Click: just this drive. Ctrl-click, or its box: add or remove it.
// Shift-click: every drive from the last one clicked to this one, added to the selection.
function pick(route, e, box) {
  const i = drives.findIndex((d) => d.route === anchor), j = drives.findIndex((d) => d.route === route);
  if (e.shiftKey && i >= 0) {
    for (const d of drives.slice(Math.min(i, j), Math.max(i, j) + 1)) selected.add(d.route);
  } else {
    if (box || e.ctrlKey || e.metaKey) {
      if (!selected.delete(route)) selected.add(route);
    } else {
      selected.clear();
      selected.add(route);
    }
    anchor = route;
  }
  drawSelection();
}
function selectAll(on) {
  selected.clear();
  if (on) for (const d of drives) selected.add(d.route);
  anchor = null;
  drawSelection();
}

function drawSelection() {
  for (const [route, r] of rows) {
    r.box.checked = selected.has(route);
    r.row.classList.toggle("selected", selected.has(route) && !run.running);
  }
  $("selAll").checked = drives.length > 0 && selected.size === drives.length;
  $("selAll").indeterminate = selected.size > 0 && selected.size < drives.length;
  $("selCount").textContent = `${selected.size} selected` + downloadEstimate();
  drawFoot();
}
// What the selected drives still on the comma come to, with only the chosen cameras.
function downloadEstimate() {
  let want = 0, all = 0;
  for (const d of drives) {
    const s = d.cameraSizesKB;
    if (!selected.has(d.route) || !onComma(d) || d.synced || !s) continue;
    want += cameras().reduce((a, c) => a + (s[c] || 0), 0) + (get("audio") ? s.audio || 0 : 0);
    all += d.sizeKB || 0;
  }
  if (!all) return "";
  const gb = (kb) => (kb / 1024 / 1024).toFixed(1);
  return want < all ? ` · will download ${gb(want)} of ${gb(all)} GB` : ` · will download ${gb(all)} GB`;
}

// Its videos are here. In a run that is under way that can be sooner than the list knows.
const watchable = (d) => d.synced || videosOnly(d) || (run.watchable || []).includes(d.route) || run.done.includes(d.route);

// The right side of each row: where the drive is and its buttons, or how it is getting on.
function drawStatuses() {
  const done = new Set(run.done), failed = new Set(run.failed), got = new Set(run.transferred), early = new Set(run.watchable), queued = new Set(run.routes);
  document.body.classList.toggle("running", run.running);
  for (const r of rows.values()) {
    const d = r.d, at = d.route;
    show(r.play, pages?.watch && watchable(d));
    let shows, build;
    if (run.running && run.route === at) {
      const bar = run.progress !== null;
      shows = bar ? "bar" : "busy";
      build = () => (bar ? [el("span", "meter"), el("small")] : [el("i", "spinner"), el("small")]);
    } else if (run.running) {
      const [cls, name, text] = done.has(at) ? ["good", "check", "Synced"] : failed.has(at) ? ["bad", "warn", "Failed"]
        : early.has(at) ? ["good", "film", "Ready to watch"] : got.has(at) ? ["", "folder", "Transferred"] : queued.has(at) ? ["", "", "Queued"] : ["", "", ""];
      const made = watchable(d) ? d.extras || [] : null;
      shows = "run " + text + (made || "none");
      build = () => {
        const s = el("small", cls, text);
        if (name) s.prepend(icon(name));
        if (made && !text) return [extrasMade(made)];
        if (made && done.has(at)) return [s, extrasMade(made)];
        if (!early.has(at) || done.has(at)) return [s];
        s.title = "The individual videos are done. The extra ones come after the other drives.";
        return [s, extrasMade(made), iconButton("folder", "Show this drive's videos", () => reveal(d))];
      };
    } else {
      shows = "idle " + (done.has(at) ? "done" : failed.has(at) ? "failed" : "") + (d.extras || "");
      build = () => idleStatus(d, done.has(at), failed.has(at));
    }
    if (shows !== r.shows) {
      r.status.replaceChildren(...build());
      if (shows === "bar") r.status.firstElementChild.append(el("i"));
      r.shows = shows;
    }
    if (shows === "bar") {
      setBar(r.status.firstElementChild, run.progress);
      r.status.lastElementChild.textContent = Math.floor(run.progress * 100) + "%" + (run.rate ? ` · ${run.rate.toFixed(1)} MB/s` : "");
    } else if (shows === "busy") {
      r.status.lastElementChild.textContent = run.status || "Starting…";
    }
  }
}

function badge(text, cls, why) {
  const b = el("span", "badge " + cls, text);
  if (why) b.title = why;
  return b;
}
function iconButton(name, why, go) {
  const b = el("button", "btn plain");
  b.title = why;
  b.setAttribute("aria-label", why);
  b.append(icon(name));
  b.onclick = go;
  return b;
}
const reveal = (d) => invoke("reveal_drive", { output: get("out"), chunks: chunksDir(), stamp: d.stamp });
async function openMap(d) {
  const noStreets = await invoke("open_trip_map", { output: get("out"), stamp: d.stamp, streets: get("mapStreets"), style: get("mapStyle"), dark: darkNow() })
    .catch((e) => { const why = String(e); say("The trip map couldn't be opened", why[0].toUpperCase() + why.slice(1) + "."); });
  if (noStreets) say("This map has no streets yet", `They couldn't be fetched: ${noStreets}. Comma Sync tries again when you next open the map from here, and at the end of the next sync. To have the streets without the internet, download your state or country in Settings, Maps.`);
}
// Which extra videos a drive has, close together on the right: a missing one leaves no gap.
const ROUND = { vr360: "360°", driver_180: "180° driver", wide_180: "180° wide", wide_road_180: "180° wide and road" };
function extrasMade(kinds) {
  const box = el("span", "made"), round = Object.keys(ROUND).filter((k) => kinds.includes(k));
  const place = (cls, has, what, mark) => {
    if (!has) return;
    const e = el("span", cls);
    e.append(mark());
    e.title = `Has a ${what} video`;
    e.setAttribute("role", "img");
    e.setAttribute("aria-label", e.title);
    box.append(e);
  };
  place("vertical", kinds.includes("vertical"), "vertical", () => icon("vertical"));
  place("combined", kinds.includes("combined"), "combined", () => icon("combined"));
  place("round", round.length, round.map((k) => ROUND[k]).join(" and a "), () => el("b", "", round.includes("vr360") ? "360°" : "180°"));
  return box;
}
function idleStatus(d, done, failed) {
  const out = [];
  if (done || failed) {
    const s = el("span", done ? "good" : "bad");
    s.title = done ? "Synced this session" : "Last attempt had problems: see the output on the Sync page";
    s.append(icon(done ? "check" : "warn"));
    out.push(s);
  } else {
    if (atRisk(d)) out.push(badge("at risk", "risk", "The comma will delete this drive soon to make room, and it isn't synced yet"));
    out.push(videosOnly(d)
      ? badge("videos only", "", "Raw chunks are gone — rebuild new outputs (combined, 360/180, vertical, trip map) from what is in its folder")
      : badge(onComma(d) ? "on comma" : "on this computer", ""));
    if (d.synced && !videosOnly(d)) out.push(badge("synced", "synced", "Already stitched — the videos are in your output folder"));
  }
  const here = d.synced || videosOnly(d) || done;
  if (here) out.push(extrasMade(d.extras || []));
  if (d.trip) out.push(iconButton("map", "Open the map of this drive (the .pdf next to its videos)", () => openMap(d)));
  if (d.synced || videosOnly(d)) out.push(iconButton("folder", "Show this drive's videos", () => reveal(d)));
  const act = el("button", "btn small", videosOnly(d) ? "Rebuild" : done || !onComma(d) || d.synced ? "Re-stitch" : "Download");
  if (act.textContent !== "Download") act.title = "Makes the extra videos and maps that are switched on and that this drive doesn't have yet. Good ones are kept.";
  act.onclick = () => startBatch([d.route]);
  out.push(act);
  return out;
}

// ---- thumbnails ----------------------------------------------------------------
// Made as they come into view, two at a time, and kept in the app's own cache folder.
const pictures = new Map(); // stamp -> address, or null when there is none
const thumbs = new IntersectionObserver((seen) => {
  for (const s of seen) if (s.isIntersecting) { thumbs.unobserve(s.target); drawThumb(s.target); }
}, { root: $("list"), rootMargin: "200px" });
async function drawThumb(box) {
  const stamp = box.dataset.stamp;
  if (!pictures.has(stamp)) {
    pictures.set(stamp, invoke("thumbnail", { output: get("out"), stamp })
      .then((b) => (b.byteLength ? URL.createObjectURL(new Blob([b], { type: "image/jpeg" })) : null), () => null));
  }
  const src = await pictures.get(stamp);
  if (!src) return;
  const img = el("img");
  img.alt = "";
  img.src = src;
  box.replaceChildren(img);
}
// Small stills of the drives that are only on the comma. They come in after the list, so it
// isn't held up, and each is fetched once.
let fetching = false;
async function fetchPictures() {
  if (fetching) return;
  fetching = true;
  const lines = new Channel();
  lines.onmessage = (stamp) => {
    pictures.delete(stamp);
    for (const r of rows.values()) if (r.d.stamp === stamp) drawThumb(r.thumb);
  };
  const want = drives.filter((d) => onComma(d) && !d.synced).map((d) => [d.route, d.stamp]);
  await invoke("comma_pictures", { opts: opts(), want, lines }).catch(() => {}); // they just stay without
  fetching = false;
}
async function forgetMissingThumbs() {
  for (const [stamp, p] of pictures) if (!(await p)) pictures.delete(stamp);
}

// ---- the bottom ----------------------------------------------------------------
function drawFoot() {
  const any = drives.length > 0, idle = !run.running;
  show("selRow", any && idle);
  show("idleFoot", idle && !(ix.loading && !any));
  show("runFoot", !idle);
  $("runText").textContent = (run.counter ? `${run.counter} · ` : "") + (run.tally || "");
  $("stopBtn").disabled = run.stopping;
  $("stopBtn").textContent = run.stopping ? "Stopping…" : "Stop";
  $("blocked").lastElementChild.textContent = run.blocked;
  show("blocked", idle && run.blocked);

  const order = get("syncOrder"), sel = drives.filter((d) => selected.has(d.route)), all = downloadable().length;
  $("syncBtn").lastChild.textContent = order === "choose" ? "Sync New…" : "Sync New";
  $("syncBtn").title = {
    oldest: "Download and stitch every new drive, oldest first",
    newest: "Download and stitch every new drive, newest first",
    choose: "Pick and order the drives to sync, then download and stitch them in that order",
  }[order];
  $("syncBtn").disabled = !!run.blocked;
  const toGet = sel.filter((d) => onComma(d) && !d.synced).length;
  $("selBtn").textContent = !sel.length ? "Download Selected"
    : (toGet === sel.length ? "Download" : toGet ? "Sync" : "Re-stitch") + ` Selected (${sel.length})`;
  $("selBtn").title = toGet && toGet < sel.length
    ? `Downloads ${toGet} of the selected drives from the comma and makes what the other ${sel.length - toGet}, which are already here, don't have yet, in the sync order.`
    : "Downloads the selected drives that are still on the comma and makes what the ones already here don't have yet, in the sync order.";
  $("selBtn").disabled = !sel.length || !!run.blocked;
  const maps = canRedoMaps(sel).length;
  $("mapsBtn").textContent = `Redo Maps (${maps})`;
  $("mapsBtn").disabled = !!run.blocked;
  show("mapsBtn", maps);
  $("allBtn").textContent = `Download All (${all})`;
  $("allBtn").disabled = !all || !!run.blocked;
  show("selBtn", any);
  show("allBtn", any);
}

// Finished drives with a GPS track here, or logs for one on the comma.
const canRedoMaps = (list) => list.filter((d) => d.trip || (d.synced && onComma(d)));

// ---- starting work -------------------------------------------------------------
async function begin(args, routes) {
  if (run.running || !(await ready())) return;
  emit("do", { action: "start", args, routes });
}
const startBatch = (routes, skipSynced = false) => begin(["batch", ...(skipSynced ? ["--skip-synced"] : []), ...routes], routes);

// The chosen order ("let me choose" starts from oldest), with drives the comma will delete
// soon on top when that's switched on.
function inOrder(list) {
  const newest = get("syncOrder") === "newest", riskFirst = get("atRiskFirst");
  return [...list].sort((a, b) => (riskFirst && marked(b) - marked(a)) || (newest ? newestFirst(a, b) : newestFirst(b, a)));
}
function syncNew() {
  const list = inOrder(drives.filter((d) => !d.synced && !videosOnly(d)));
  // With nothing known to be waiting, the core looks for itself.
  if (get("syncOrder") === "choose" && list.length) openOrder(list, true); else begin(["sync"], []);
}
function process(list, skipSynced) {
  const ordered = inOrder(list);
  if (get("syncOrder") === "choose" && ordered.length > 1) openOrder(ordered, skipSynced);
  else startBatch(ordered.map((d) => d.route), skipSynced);
}

$("syncBtn").append(""); // its words, after the drawing
$("syncBtn").onclick = syncNew;
$("selBtn").onclick = () => process(drives.filter((d) => selected.has(d.route)), false);
$("mapsBtn").onclick = () => {
  const routes = canRedoMaps(drives.filter((d) => selected.has(d.route))).map((d) => d.route);
  begin(["maps", ...routes], routes);
};
$("allBtn").onclick = () => process(downloadable(), true);
$("stopBtn").onclick = () => emit("do", { action: "stop" });
$("refresh").onclick = () => scan();
$("searchNet").onclick = () => scan(true);
$("selAll").onchange = (e) => selectAll(e.target.checked);
bind("syncOrder");

// ---- "let me choose" -----------------------------------------------------------
// The drives, dragged (or moved with the arrow keys) into the order they should download,
// and then render, in. Unticked ones are left for another time.
let orderSkipsSynced = true;
function openOrder(list, skipSynced) {
  orderSkipsSynced = skipSynced;
  $("olist").replaceChildren(...list.map(orderRow));
  countOrder();
  if (!$("order").open) $("order").showModal();
}
function orderRow(d) {
  const row = el("div", "orow");
  row.drive = d;
  const grip = el("button", "btn plain grip");
  grip.append(icon("grip"));
  grip.title = "Drag to move, or use the up and down arrow keys";
  grip.setAttribute("aria-label", `Move ${d.stamp}`);
  const box = el("input");
  box.type = "checkbox";
  box.checked = true;
  box.setAttribute("aria-label", `Sync ${d.stamp}`);
  box.onchange = countOrder;
  const meta = el("div", "meta");
  meta.append(el("b", "", d.stamp), el("small", "", subtitle(d)));
  row.append(grip, box, el("span", "number"), meta);
  if (atRisk(d)) row.append(badge("at risk", "risk"));
  row.append(el("small", "", onComma(d) ? "on comma" : "on this computer"));
  grip.onpointerdown = (e) => dragRow(row, grip, e);
  grip.onkeydown = (e) => {
    const to = e.key === "ArrowUp" ? row.previousElementSibling : e.key === "ArrowDown" ? row.nextElementSibling : null;
    if (!to) return;
    e.preventDefault();
    if (e.key === "ArrowUp") to.before(row); else to.after(row);
    grip.focus();
    row.scrollIntoView({ block: "nearest" });
    countOrder();
  };
  return row;
}
function dragRow(row, grip, start) {
  const list = $("olist");
  start.preventDefault();
  grip.setPointerCapture(start.pointerId);
  row.classList.add("dragging");
  let y = start.clientY;
  const place = () => {
    const over = [...list.children].find((r) => {
      const b = r.getBoundingClientRect();
      return r !== row && y >= b.top && y < b.bottom;
    });
    if (!over) return;
    const b = over.getBoundingClientRect(), upper = y < b.top + b.height / 2;
    if (upper && over.previousElementSibling !== row) over.before(row);
    else if (!upper && over.nextElementSibling !== row) over.after(row);
  };
  const edge = setInterval(() => { // held near an edge, the list moves on
    const b = list.getBoundingClientRect();
    const by = y < b.top + 30 ? -12 : y > b.bottom - 30 ? 12 : 0;
    if (by) { list.scrollTop += by; place(); }
  }, 30);
  grip.onpointermove = (e) => { y = e.clientY; place(); };
  grip.onpointerup = grip.onpointercancel = () => {
    clearInterval(edge);
    grip.onpointermove = grip.onpointerup = grip.onpointercancel = null;
    row.classList.remove("dragging");
    countOrder();
  };
}
const ticked = () => [...$("olist").children].filter((r) => r.querySelector("input").checked);
function countOrder() {
  [...$("olist").children].forEach((r, i) => {
    r.querySelector(".number").textContent = i + 1 + ".";
    r.classList.toggle("skip", !r.querySelector("input").checked);
  });
  const n = ticked().length;
  $("orderCount").textContent = `${n} of ${$("olist").children.length} drives`;
  $("orderStart").disabled = !n;
}
for (const b of document.querySelectorAll("[data-sort]")) {
  b.onclick = () => {
    const by = { newest: newestFirst, oldest: (a, c) => newestFirst(c, a), risk: (a, c) => marked(c) - marked(a) || newestFirst(c, a) }[b.dataset.sort];
    $("olist").append(...[...$("olist").children].sort((a, c) => by(a.drive, c.drive)));
    countOrder();
  };
}
$("orderCancel").onclick = () => $("order").close();
$("orderStart").onclick = () => {
  const routes = ticked().map((r) => r.drive.route);
  $("order").close();
  startBatch(routes, orderSkipsSynced);
};

// ---- keeping up ----------------------------------------------------------------
function draw() { drawHead(); drawList(); }

listen("run", (e) => {
  const was = run;
  run = e.payload;
  if (was.running !== run.running) { drawHead(); drawSelection(); }
  drawStatuses();
  drawFoot();
  if (run.chooseOrder) {
    emit("do", { action: "order-taken" });
    if (!$("order").open) syncNew();
  }
});
listen("run-ended", async () => {
  await forgetMissingThumbs();
  if (get("indexOnOpen")) { scan(); return; }
  // Without a scan, the list still has to know what the run did.
  const done = new Set(run.done);
  for (const d of drives) if (done.has(d.route) && !videosOnly(d)) d.synced = true;
  saveCache();
  draw();
});
// Opened: scan, or show the last list if that's what is wanted and it's of these folders.
function opened() {
  if (ix.loading) return;
  if (get("indexOnOpen") || !drives.length || loadCache().from !== folders()) scan(); else draw();
}
listen("drives-shown", opened);
// An extra video is in its folder: the list has it at once, while the run goes on.
listen("core-event", (e) => {
  if (!String(e.payload).includes('"type":"extra"')) return;
  const { route, phase } = JSON.parse(e.payload), d = drives.find((o) => o.route === route || o.stamp === route);
  if (!d || !phase || d.extras?.includes(phase)) return;
  d.extras = [...(d.extras || []), phase];
  saveCache();
  drawStatuses();
});
// The web app's server notices when the comma leaves, also while nobody scans.
listen("comma-here", (e) => { if (!e.payload && ix.answered && !ix.loading) { ix.answered = false; draw(); } });
onSetting((k) => {
  if (k === "out" || k === "chunks") { pictures.clear(); scan(); }
  else if (k === "syncOrder") drawFoot();
  else if (k === "atRiskFirst") drawHead();
  else if (/^cam/.test(k) || k === "audio") drawSelection();
});
addEventListener("keydown", (e) => {
  if ($("order").open) return;
  const cmd = e.ctrlKey || e.metaKey, k = e.key.toLowerCase();
  if (cmd && k === "a" && !run.running && drives.length) { e.preventDefault(); selectAll(selected.size !== drives.length); }
});

const last = loadCache();
drives = last.drives.sort(newestFirst);
ix.comma = last.comma || null;
if (last.at) ix.at = new Date(last.at);
ix.offline = !!last.offline;
emit("hello");
opened();
