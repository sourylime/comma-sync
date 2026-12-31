// The Settings page: how syncs run, automatic syncing, extras and display.
import { $, agoText, bind, copyText, diskText, el, emit, get, info, install, invoke, listen, onSetting, onWindows, openPage, reopen, say, set, setBar, show } from "./common.js";

for (const id of ["atRiskFirst", "allFirst", "commaAddress", "limitSpeed", "autoSync", "trips", "mapStyle", "mapStreets", "extrasCodec", "indexOnOpen", "tray", "taskbar", "notifyOn", "wifiTip", "viewerPlays", "autoUpdate", "oneClick", "theme"]) bind(id);

// ---- tabs ----------------------------------------------------------------------
const tabs = [...document.querySelectorAll("[role=tab]")];
function open(tab) {
  for (const t of tabs) {
    t.setAttribute("aria-selected", t === tab);
    t.tabIndex = t === tab ? 0 : -1;
    show(t.getAttribute("aria-controls"), t === tab);
  }
  if (tab.id === "tab-maps") askMaps();
}
tabs.forEach((t, i) => {
  t.onclick = () => open(t);
  t.onkeydown = (e) => {
    const to = tabs[i + (e.key === "ArrowRight" ? 1 : e.key === "ArrowLeft" ? -1 : 0)];
    if (to && to !== t) { open(to); to.focus(); }
  };
});

// ---- sync ----------------------------------------------------------------------
const orders = [...document.querySelectorAll("[name=syncOrder]")];
for (const r of orders) r.onchange = () => set("syncOrder", r.value);
let commaHere = false;
function draw() {
  for (const r of orders) r.checked = r.value === get("syncOrder");
  $("orderDetail").textContent = {
    oldest: "The oldest unsynced drive downloads first, then the next — and they're rendered in that order.",
    newest: "The most recent drive downloads (and renders) first, so the drive you just finished is ready to watch soonest.",
    choose: "Sync New shows the drives it's about to sync. Drag them into any order — transfers and renders follow it — and untick any to leave for later.",
  }[get("syncOrder")];
  show("commaNow", get("autoSync"));
  $("commaNow").firstElementChild.classList.toggle("on", commaHere);
  $("commaNow").lastElementChild.textContent = (commaHere ? "The comma is on the network now" : "Waiting for the comma") +
    (get("lastAutoSync") ? ` · last automatic sync ${agoText(get("lastAutoSync"))}` : "");
  $("mapStreets").disabled = $("mapStyle").disabled = !get("trips");
}
onSetting((k) => {
  if (k === "tray" && get("tray")) show("trayError", false);
  draw();
});
listen("run", (e) => { commaHere = e.payload.commaHere; draw(); });
listen("tray-failed", (e) => {
  $("trayError").textContent = "The tray icon couldn't be shown: " + e.payload;
  show("trayError", true);
});

$("loginText").textContent = `Open ${info.name} at login`;
const drawLogin = async () => { $("login").checked = await invoke("login_item"); };
$("login").onchange = async () => {
  let why = "";
  await invoke("set_login_item", { on: $("login").checked }).catch((e) => { why = String(e); });
  $("loginError").textContent = "Couldn't change it: " + why;
  show("loginError", why);
  drawLogin();
};

// ---- maps to use without the internet ------------------------------------------
// The Sync page downloads them (main.js).
let places = [], byId = new Map(), inside = new Map(), free = 0, asked = 0;
let asking = false, askedAt = 0, noAnswer = false; // whether there are newer maps
let maps = { now: "", share: null, detail: "", waiting: [], problem: "" };

async function loadMaps() {
  const a = await invoke("map_regions").catch(() => null);
  if (!a) return;
  ({ places, free, asked } = a);
  byId = new Map(places.map((p) => [p.id, p]));
  inside = Map.groupBy ? Map.groupBy(places, (p) => p.in || "") : places.reduce((m, p) => m.set(p.in || "", [...(m.get(p.in || "") || []), p]), new Map());
  drawMaps();
  emit("maps-old", places.filter((p) => p.old).length);
}
async function askMaps() {
  if (asking || Date.now() - askedAt < 600e3) return;
  asking = true;
  drawMapsNews();
  noAnswer = await invoke("map_updates").then(() => false, () => true);
  asking = false;
  if (!noAnswer) askedAt = Date.now();
  loadMaps();
}
const mapName = (id) => (id === "world" ? "the whole world" : id === "updates" ? "the newer maps" : byId.get(id)?.name || id);
// The maps a place stands for: itself, or everything in it.
const leaves = (id) => (id === "world" ? places.filter((p) => p.get)
  : byId.get(id)?.get ? [byId.get(id)] : (inside.get(id) || []).flatMap((p) => leaves(p.id)));
const toGet = (id) => (id === "updates" ? places.reduce((n, p) => n + (p.old ? p.get : 0), 0) : leaves(id).reduce((n, p) => n + (p.have ? 0 : p.get), 0));
const isHere = (id) => { const l = leaves(id); return l.length > 0 && l.every((p) => p.have); };
const rough = (b) => (b < 1e9 ? Math.max(1, Math.round(b / 1e6)) + " MB" : (b / 1e9).toFixed(1) + " GB");
function within(p) {
  const out = [];
  for (let q = byId.get(p.in); q; q = byId.get(q.in)) out.push(q.name);
  return out.slice(0, -1).join(", "); // the continent goes without saying
}

async function getMap(id) {
  const bytes = toGet(id);
  if (bytes > 2e9 && !(await invoke("ask", {
    title: id === "updates" ? "Download the newer maps?" : `Download the maps of ${mapName(id)}?`,
    body: `They are about ${rough(bytes)}, and ${diskText(free)} is free on this computer. You can stop at any time and go on later.`,
    ok: "Download", cancel: "Cancel",
  }))) return;
  emit("do", { action: "get-map", id });
}

function button(text, go, title = "") {
  const b = el("button", "btn small", text);
  if (title) b.title = title;
  b.onclick = (e) => { e.preventDefault(); go(); }; // not also open the place it is in
  return b;
}
function placeRow(name, sub, size, ...buttons) {
  const r = el("div", "place"), n = el("span", "pname", name);
  if (sub) n.append(el("small", "", sub));
  r.append(n, el("small", "psize", size), ...buttons);
  return r;
}
function getButton(id, part) {
  if (isHere(id)) return el("small", "here", "✓ Here");
  if (maps.now === id) return el("small", "", "Downloading");
  if (maps.waiting.includes(id)) return button("Waiting", () => emit("do", { action: "forget-map", id }), "Click to take it off the list");
  const b = button(part ? "Go On" : "Download", () => getMap(id));
  b.setAttribute("aria-label", "Download the map of " + mapName(id));
  return b;
}
const offer = (p, path) => placeRow(p.name, path ? within(p) : "", isHere(p.id) ? "" : "about " + rough(toGet(p.id)), getButton(p.id, p.part));

// A place, and what's in it once it's opened. opened: which are, kept when the list is drawn again.
function branch(p, row, opened, wanted = () => true) {
  const kids = inside.get(p.id)?.filter(wanted);
  if (!kids) return row(p);
  const d = el("details"), s = el("summary");
  s.append(row(p));
  d.append(s);
  const fill = () => { if (d.childElementCount === 1) { const w = el("div", "inside"); w.append(...kids.map((k) => branch(k, row, opened, wanted))); d.append(w); } };
  if (opened.has(p.id)) { d.open = true; fill(); }
  d.ontoggle = () => { if (d.open) { opened.add(p.id); fill(); } else opened.delete(p.id); };
  return d;
}

const openedHere = new Set(), openedAll = new Set();
// A row of the maps that are here: one of them, or what is here of a country or continent.
function kept(p) {
  const here = leaves(p.id).filter((q) => q.have), old = here.filter((q) => q.old).length;
  const size = diskText(here.reduce((n, q) => n + q.have, 0));
  if (!p.get) return placeRow(p.name, `${here.length} map${here.length === 1 ? "" : "s"}`, size, ...(old ? [el("small", "newer", `${old} update${old === 1 ? "" : "s"}`)] : []));
  const made = new Date(p.made * 1000).toLocaleDateString(undefined, { dateStyle: "medium" });
  const b = [button("Remove", async () => {
    await invoke("drop_maps", { id: p.id }).catch((e) => say("It couldn't be removed", String(e)));
    loadMaps();
  }, `Downloaded on ${made}`)];
  if (old) b.unshift(button("Update", () => getMap(p.id), `There is a newer map than this one, from ${made}`));
  for (const x of b) { x.disabled = !!maps.now; x.setAttribute("aria-label", `${x.textContent} the map of ${p.name}`); }
  return placeRow(p.name, "", size, ...b);
}

// Whether the maps here are the newest, above them.
function drawMapsNews() {
  const here = places.filter((p) => p.have).length, old = places.filter((p) => p.old).length;
  const text = !here ? "" : old ? (old === 1 ? "1 map has a newer version" : `${old} maps have a newer version`)
    : noAnswer ? "Couldn't check for newer maps" : asked ? "✓ All maps are up to date" : asking ? "Checking for newer maps…" : "";
  show("mapsNews", text);
  $("mapsNewsText").textContent = text;
  $("mapsNewsText").classList.toggle("good", text.startsWith("✓"));
  $("mapsNewsSize").textContent = old ? "about " + rough(toGet("updates")) : "";
  show("mapsUpdate", old);
  $("mapsUpdate").disabled = !!maps.now;
  $("tab-maps").classList.toggle("news", old > 0);
  $("tab-maps").title = old ? text : "";
}
$("mapsUpdate").onclick = () => getMap("updates");

function drawMaps() {
  const here = places.filter((p) => p.have), some = (p) => leaves(p.id).some((q) => q.have);
  $("mapsHere").replaceChildren(...(inside.get("") || []).filter(some).map((p) => branch(p, kept, openedHere, some)));
  drawMapsNews();
  $("mapsTotal").textContent = here.length
    ? `${here.length} map${here.length === 1 ? "" : "s"}, ${diskText(here.reduce((n, p) => n + p.have, 0))}. ${diskText(free)} is free on this computer.`
    : maps.now ? "" : "None yet. Download the places you drive in, and trip maps get their streets without the internet.";
  show($("mapsTotal").parentElement, $("mapsTotal").textContent);
  const plain = (t) => t.normalize("NFD").replace(/\p{M}/gu, "").toLowerCase(), q = plain($("mapsFind").value.trim());
  if (q) {
    const found = places.filter((p) => plain(p.name).includes(q)).sort((a, b) => plain(b.name).startsWith(q) - plain(a.name).startsWith(q));
    $("mapsAll").replaceChildren(...(found.length ? found.slice(0, 40).map((p) => offer(p, true)) : [el("div", "place", "Nothing by that name")]));
    return;
  }
  const yours = places.filter((p) => p.drives && !p.have).sort((a, b) => b.drives - a.drives);
  $("mapsAll").replaceChildren(
    ...(yours.length ? [el("small", "group", "Where you drive"), ...yours.map((p) => offer(p, true)), el("small", "group", "Everywhere")] : []),
    ...(inside.get("") || []).map((p) => branch(p, (q) => offer(q, false), openedAll)),
    ...(places.length ? [placeRow("The whole world", "", isHere("world") ? "" : "about " + rough(toGet("world")), getButton("world"))] : []));
}

function drawMapsNow() {
  show("mapsNow", maps.now);
  $("mapsName").textContent = "Downloading " + mapName(maps.now);
  $("mapsShare").textContent = maps.share === null ? "" : Math.floor(maps.share * 100) + "%";
  $("mapsBar").classList.toggle("busy", maps.share === null);
  setBar($("mapsBar"), maps.share ?? 0);
  const twice = mapName(maps.now) + " · "; // one region: its name is in the line above
  $("mapsDetail").textContent = (maps.detail.startsWith(twice) ? maps.detail.slice(twice.length) : maps.detail) || "Looking up what it needs…";
  $("mapsNext").textContent = maps.waiting.length ? "Then: " + maps.waiting.map(mapName).join(", ") : "";
  show("mapsProblem", maps.problem);
  $("mapsProblem").firstElementChild.textContent = maps.problem;
}
$("mapsStop").onclick = () => emit("do", { action: "stop-map" });
$("mapsFind").oninput = drawMaps;
listen("maps", ({ payload }) => {
  const changed = payload.now !== maps.now || payload.done !== maps.done || payload.waiting.join() !== maps.waiting.join();
  maps = payload;
  drawMapsNow();
  if (changed) loadMaps();
});
loadMaps();
open(tabs[0]);

// ---- the video format ----------------------------------------------------------
// The core tries both once, for a few seconds, and remembers which was faster. Another card can
// be faster at the other.
async function drawFaster() {
  const best = await invoke("video_format", { card: get("nvCard") }).catch(() => "");
  $("faster").textContent = best ? `: ${best === "h265" ? "H.265" : "H.264"}` : "";
}
drawFaster();
onSetting((k) => { if (k === "nvCard") drawFaster(); });

// ---- the NVIDIA card -----------------------------------------------------------
(async () => {
  const cards = await invoke("nvidia_cards").catch(() => []), box = $("nvCard"), chosen = get("nvCard");
  for (const c of cards) {
    const alike = cards.filter((o) => o.name === c.name);
    box.add(new Option(alike.length > 1 ? `${c.name} (${alike.indexOf(c) + 1})` : c.name, c.id));
  }
  if (chosen && !cards.some((c) => c.id === chosen)) box.add(new Option("A card that isn't here now", chosen));
  bind("nvCard");
  box.disabled = !cards.length;
  if (!cards.length) $("nvNote").textContent = "No NVIDIA card with a working driver was found, so the processor makes the combined, 360/180 and vertical videos.";
})();

// ---- this computer's key --------------------------------------------------------
async function drawKey(create = false) {
  let k = null, why = "";
  try { k = await invoke("ssh_key", { create }); if (create) set("keyToAdd", true); } catch (e) { why = String(e); }
  $("keyState").textContent = why || (k.state === "ready" ? "If the comma doesn't let this computer in, add the key to your GitHub account. Then enter your GitHub username on the comma again, under Settings → Developer."
    : k.state === "none" ? "This computer has no SSH key yet. The comma needs one to let it in." : `The key can't be used: ${k.why}`);
  show("keyMake", k?.state === "none");
  for (const id of ["keyCopy", "keyPage"]) show(id, !!k?.public);
  $("keyCopy").textContent = "Copy Key";
  $("keyCopy").onclick = async () => { await copyText(k.public); $("keyCopy").textContent = "Copied"; };
}
$("keyMake").onclick = () => drawKey(true);
$("keyPage").onclick = () => invoke("open_key_page");
onSetting((k) => { if (k === "keyToAdd") drawKey(); }); // made on the Sync page

// ---- about ---------------------------------------------------------------------
show("taskbarNote", !onWindows);
$("version").textContent = info.version;
async function drawTools() {
  const t = await invoke("tools");
  const at = (name) => (t.included ? "included in the app" : t[name]) || `not installed — ${install(name)}${reopen && "." + reopen}`;
  $("ffmpeg").textContent = at("ffmpeg");
}
$("logs").onclick = () => invoke("show_logs");
$("check").onclick = async () => {
  $("checked").textContent = "Checking…";
  show("get", false);
  const r = await invoke("check_update").catch((e) => ({ error: String(e) }));
  $("checked").textContent = r.updateAvailable ? `${r.tag} is available.`
    : r.error ? "GitHub couldn't be reached. Try again later." : "You have the newest version.";
  if (r.updateAvailable) {
    const oneClick = get("oneClick") && !$("oneClick").disabled;
    $("get").textContent = oneClick ? "Update…" : "Download";
    $("get").onclick = oneClick
      ? async () => { await openPage("sync"); emit("do", { action: "update" }); }
      : () => invoke("open_url", { url: r.url });
    show("get", true);
  }
};

// Some copies can't replace themselves (the beta, or one that was only unpacked).
(async () => {
  const s = /beta/i.test(info.name) ? { why: "The beta doesn't update itself. This works in the regular app" }
    : await invoke("update_support").catch((e) => ({ why: String(e) }));
  if (s.kind) return;
  $("oneClick").disabled = true;
  $("oneClickWhy").textContent = `${s.why[0].toUpperCase()}${s.why.slice(1)}.`;
})();

addEventListener("focus", () => { drawLogin(); drawTools(); });
draw();
drawLogin();
drawTools();
drawKey();
emit("hello");
