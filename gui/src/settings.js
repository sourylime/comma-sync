// The Settings window: how syncs run, automatic syncing, extras and display.
import { $, agoText, bind, emit, get, info, install, invoke, listen, onSetting, onWindows, reopen, set, show } from "./common.js";

for (const id of ["atRiskFirst", "allFirst", "commaAddress", "limitSpeed", "autoSync", "trips", "mapStyle", "mapStreets", "extrasCodec", "indexOnOpen", "tray", "taskbar", "notifyOn", "wifiTip", "autoUpdate", "oneClick", "theme"]) bind(id);

// ---- tabs ----------------------------------------------------------------------
const tabs = [...document.querySelectorAll("[role=tab]")];
function open(tab) {
  for (const t of tabs) {
    t.setAttribute("aria-selected", t === tab);
    t.tabIndex = t === tab ? 0 : -1;
    show(t.getAttribute("aria-controls"), t === tab);
  }
}
tabs.forEach((t, i) => {
  t.onclick = () => open(t);
  t.onkeydown = (e) => {
    const to = tabs[i + (e.key === "ArrowRight" ? 1 : e.key === "ArrowLeft" ? -1 : 0)];
    if (to && to !== t) { open(to); to.focus(); }
  };
});
open(tabs[0]);
addEventListener("keydown", (e) => { if (e.key === "Escape") invoke("close_window"); });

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

// ---- about ---------------------------------------------------------------------
show("taskbarNote", !onWindows);
$("version").textContent = info.version;
async function drawTools() {
  const t = await invoke("tools");
  const at = (name) => t[name] || `not installed — ${install(name)}${reopen && "." + reopen}`;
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
      ? async () => { await invoke("show_main_window"); emit("do", { action: "update" }); }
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
emit("hello");
