// The map of a drive. The computer sends the piece that is on screen as drawing commands
// (core/servemap.go), for this size and zoom, so streets and names always have their right size and
// there are more of them the closer one looks. The route and the car are drawn here, on top.

// ---- drawing commands ----------------------------------------------------------
// The few kinds core/pdf.go writes.
function parse(text) {
  const out = [], re = /\((?:\\.|[^\\)])*\)|\[[^\]]*\]|[^\s[\]()]+/g;
  let args = [];
  for (let m; (m = re.exec(text));) {
    const w = m[0], c = w[0];
    if (c === "(") args.push(w.slice(1, -1).replace(/\\(.)/g, "$1"));
    else if (c === "[") args.push(w.slice(1, -1).trim().split(/\s+/).filter(Boolean).map(Number));
    else if (c === "/" || /^[-.\d]/.test(w)) args.push(c === "/" ? w : +w);
    else { out.push([w, args]); args = []; }
  }
  return out;
}
const css = (a) => `rgb(${a.map((v) => Math.round(v * 255)).join(" ")})`;
const FONTS = { "/F1": "", "/F2": "bold ", "/F3": "italic " };
const latin = new TextDecoder("windows-1252");
const letters = (s) => latin.decode(Uint8Array.from(s, (c) => c.charCodeAt(0)));
function paint(g, cmds, h) {
  let font = "", mode = 0, tm = null;
  g.save();
  g.transform(1, 0, 0, -1, 0, h); // its zero is at the bottom
  g.beginPath();
  for (const [op, a] of cmds) {
    switch (op) {
      case "m": g.moveTo(a[0], a[1]); break;
      case "l": g.lineTo(a[0], a[1]); break;
      case "c": g.bezierCurveTo(...a); break;
      case "h": g.closePath(); break;
      case "re": g.rect(...a); break;
      case "f": g.fill(); g.beginPath(); break;
      case "f*": g.fill("evenodd"); g.beginPath(); break;
      case "S": g.stroke(); g.beginPath(); break;
      case "B": g.fill(); g.stroke(); g.beginPath(); break;
      case "rg": g.fillStyle = css(a); break;
      case "RG": g.strokeStyle = css(a); break;
      case "w": g.lineWidth = a[0]; break;
      case "J": g.lineCap = ["butt", "round", "square"][a[0]]; break;
      case "j": g.lineJoin = ["miter", "round", "bevel"][a[0]]; break;
      case "d": g.setLineDash(a[0]); break;
      case "Tf": font = `${FONTS[a[0]]}${a[1]}px Helvetica, Arial, sans-serif`; break;
      case "Tr": mode = a[0]; break;
      case "Tm": tm = a; break;
      case "Tj":
        g.save();
        g.transform(...tm);
        g.scale(1, -1);
        g.font = font;
        if (mode) g.strokeText(letters(a[0]), 0, 0); else g.fillText(letters(a[0]), 0, 0);
        g.restore();
        break;
    }
  }
  g.restore();
}

const LARGER = 1.25; // the names are made for paper

// ---- the map -------------------------------------------------------------------
// box holds the canvas and the buttons. points are [second, x, y, km/h], x and y in the world from 0
// to 1. at() is the second the car is at, or null; seek(second) goes there.
export function tripMap({ box, stamp, points: pts, dark, at, seek }) {
  const canvas = box.querySelector("canvas"), g = canvas.getContext("2d"), part = (c) => box.querySelector(c);
  let W = 0, H = 0, dpr = 1, v = null, over = false, asking = null, timer = null;
  let near = null, far = null; // pieces of the map: of what is on screen, and of the whole trip below it
  let [x0, y0, x1, y1] = [1, 1, 0, 0];
  for (const [, x, y] of pts) { x0 = Math.min(x0, x); x1 = Math.max(x1, x); y0 = Math.min(y0, y); y1 = Math.max(y1, y); }
  const EARTH = 40075017 / Math.cosh(Math.PI * (1 - y0 - y1)); // metres around it, here
  const size = (z) => 512 * 2 ** z; // points the world is across
  const between = (z, a, b, c, d) => b + (d - b) * Math.max(0, Math.min(1, (z - a) / (c - a)));

  const whole = () => {
    const room = Math.min(46, W / 9, H / 9), z = Math.log2(Math.min((W - 2 * room) / Math.max(x1 - x0, 1e-9), (H - 2 * room) / Math.max(y1 - y0, 1e-9)) / 512);
    return { z: Math.min(z, Math.log2((Math.min(W, H) * EARTH) / 900 / 512)), x: (x0 + x1) / 2, y: (y0 + y1) / 2 }; // a drive around the block gets its neighbourhood
  };
  const held = (to) => { // the trip can't get lost
    const z = Math.max(whole().z - 3, Math.min(18.5, to.z)), rx = (W * 0.4) / size(z), ry = (H * 0.4) / size(z);
    return { z, x: Math.max(x0 - rx, Math.min(x1 + rx, to.x)), y: Math.max(y0 - ry, Math.min(y1 + ry, to.y)) };
  };
  const isWhole = () => { const w = whole(), s = size(v.z); return Math.abs(v.z - w.z) < 0.03 && Math.hypot(v.x - w.x, v.y - w.y) * s < 12; };
  const place = (p) => [(p[1] - v.x) * size(v.z) + W / 2, (p[2] - v.y) * size(v.z) + H / 2];

  function move(to) {
    v = held(to);
    const all = isWhole();
    part(".whole").classList.toggle("hidden", all);
    frame();
    clearTimeout(timer);
    timer = setTimeout(ask, 150);
  }
  // Asks for what is on screen and some more around it, unless that is here.
  async function ask() {
    if (over || !W) return;
    const s = size(v.z), has = near && !near.stale && near.dark === dark() && Math.abs(near.z - v.z) < 0.02 &&
      Math.abs(near.x - v.x) * s + W / 2 <= near.w / 2 + 1 && Math.abs(near.y - v.y) * s + H / 2 <= near.h / 2 + 1;
    if (has) return;
    asking?.abort();
    const mine = asking = new AbortController();
    const want = { stamp, x: v.x, y: v.y, zoom: Math.max(1, v.z - Math.log2(LARGER)), dark: dark(),
      w: Math.round(Math.min(2500, W * 1.35) / LARGER), h: Math.round(Math.min(2500, H * 1.35) / LARGER) };
    const z = v.z;
    let head, text;
    try {
      const r = await fetch("api/map", { method: "POST", body: JSON.stringify(want), signal: mine.signal });
      if (!r.ok) throw new Error(r.status);
      const b = new Uint8Array(await r.arrayBuffer()), cut = b.indexOf(10);
      head = JSON.parse(new TextDecoder().decode(b.subarray(0, cut)));
      text = new TextDecoder("latin1").decode(b.subarray(cut));
    } catch {
      if (!mine.signal.aborted) { clearTimeout(timer); timer = setTimeout(ask, 6000); }
      return;
    }
    if (over || mine.signal.aborted) return;
    const sheet = { ...want, z, w: want.w * LARGER, h: want.h * LARGER, canvas: document.createElement("canvas") };
    const sharp = Math.min(dpr, Math.sqrt(12e6 / (sheet.w * sheet.h))); // no more than a browser allows
    sheet.canvas.width = Math.round(sheet.w * sharp);
    sheet.canvas.height = Math.round(sheet.h * sharp);
    const c = sheet.canvas.getContext("2d");
    c.setTransform(sheet.canvas.width / want.w, 0, 0, sheet.canvas.height / want.h, 0, 0);
    paint(c, parse(text), want.h);
    if (near && near !== far) near.canvas.width = 0; // its memory
    near = sheet;
    if (!far || far.dark !== sheet.dark || isWhole()) far = sheet;
    part(".credit").textContent = head.credit || "";
    if (head.why) { clearTimeout(timer); timer = setTimeout(() => { near = near === far ? null : near; if (near) near.stale = true; ask(); }, 20000); }
    frame();
  }

  function frame() {
    if (!v || over) return;
    const s = size(v.z), night = dark();
    g.setTransform(1, 0, 0, 1, 0, 0);
    g.fillStyle = night ? "#22252a" : "#f5f3ee";
    g.fillRect(0, 0, canvas.width, canvas.height);
    g.setTransform(dpr, 0, 0, dpr, 0, 0);
    for (const m of new Set([far, near])) {
      if (!m) continue;
      const f = s / size(m.z);
      g.drawImage(m.canvas, (m.x - v.x) * s + W / 2 - (m.w * f) / 2, (m.y - v.y) * s + H / 2 - (m.h * f) / 2, m.w * f, m.h * f);
    }
    // The route is as wide at every zoom, or nearly: it mustn't hide the streets.
    const line = between(v.z, 11, 3.4, 18, 5.5);
    g.lineCap = g.lineJoin = "round";
    g.beginPath();
    let last = null;
    pts.forEach((p, i) => {
      const q = place(p);
      if (last && i < pts.length - 1 && Math.abs(q[0] - last[0]) + Math.abs(q[1] - last[1]) < 1) return;
      if (last) g.lineTo(q[0], q[1]); else g.moveTo(q[0], q[1]);
      last = q;
    });
    g.lineWidth = line + 2.6;
    g.strokeStyle = night ? "#0f1114" : "#ffffff";
    g.stroke();
    g.lineWidth = line;
    g.strokeStyle = night ? "#5b9bff" : "#1f5fd6";
    g.stroke();
    const dot = (p, r, ring, color) => {
      const [x, y] = place(p);
      g.beginPath(); g.arc(x, y, r + ring, 0, 7); g.fillStyle = "#fff"; g.fill();
      g.beginPath(); g.arc(x, y, r, 0, 7); g.fillStyle = color; g.fill();
    };
    dot(pts[pts.length - 1], 4.5, 1.8, "#d63031");
    dot(pts[0], 4.5, 1.8, "#1f9d55");
    const p = where(), badge = part(".speed");
    badge.classList.toggle("hidden", !p);
    if (!p) return;
    g.shadowColor = "rgba(0,0,0,.45)"; g.shadowBlur = 5 * dpr;
    dot(p, 6.5, 2.8, "#0a6fdf");
    g.shadowBlur = 0;
    badge.textContent = miles ? Math.round(p[3] * 0.621371) + " mph" : Math.round(p[3]) + " km/h";
  }
  // Where the car is now.
  function where() {
    const t = at();
    if (t === null) return null;
    let lo = 0, hi = pts.length - 1;
    if (t <= pts[0][0]) return pts[0];
    if (t >= pts[hi][0]) return pts[hi];
    while (hi - lo > 1) { const m = (lo + hi) >> 1; if (pts[m][0] <= t) lo = m; else hi = m; }
    const a = pts[lo], b = pts[hi], f = (t - a[0]) / Math.max(0.001, b[0] - a[0]);
    return a.map((q, i) => q + (b[i] - q) * f);
  }

  function fit() {
    const w = canvas.clientWidth, h = canvas.clientHeight;
    if (!w || !h || (w === W && h === H)) return;
    const all = !v || isWhole();
    [W, H, dpr] = [w, h, Math.min(3, devicePixelRatio || 1)];
    canvas.width = Math.round(W * dpr); canvas.height = Math.round(H * dpr);
    move(all ? whole() : v); // what one was looking at stays in the middle
  }
  const watch = new ResizeObserver(fit);
  watch.observe(canvas);

  // ---- the mouse, and fingers ----
  const fingers = new Map();
  let was = null, moved = 0, tapAt = 0;
  const middle = () => {
    const p = [...fingers.values()], r = canvas.getBoundingClientRect();
    const x = p.reduce((a, q) => a + q.x, 0) / p.length - r.left, y = p.reduce((a, q) => a + q.y, 0) / p.length - r.top;
    return { n: p.length, x, y, d: p.length > 1 ? Math.hypot(p[0].x - p[1].x, p[0].y - p[1].y) : 0 };
  };
  // The place under (x, y) goes to (tx, ty), so many times larger.
  const zoom = (f, x, y, tx = x, ty = y) => {
    const s = size(v.z), z = Math.max(whole().z - 3, Math.min(18.5, v.z + Math.log2(f))), n = size(z);
    const wx = v.x + (x - W / 2) / s, wy = v.y + (y - H / 2) / s;
    move({ z, x: wx - (tx - W / 2) / n, y: wy - (ty - H / 2) / n });
  };
  canvas.onpointerdown = (e) => { canvas.setPointerCapture(e.pointerId); fingers.set(e.pointerId, { x: e.clientX, y: e.clientY }); was = middle(); moved = fingers.size === 1 ? 0 : 99; };
  canvas.onpointermove = (e) => {
    if (!fingers.has(e.pointerId)) { canvas.style.cursor = onRoute(e.offsetX, e.offsetY) ? "pointer" : ""; return; }
    fingers.set(e.pointerId, { x: e.clientX, y: e.clientY });
    const m = middle();
    if (was && m.n === was.n) {
      moved += Math.hypot(m.x - was.x, m.y - was.y);
      if (moved > 5) zoom(m.d && was.d ? m.d / was.d : 1, was.x, was.y, m.x, m.y);
    }
    was = m;
  };
  canvas.onpointerup = canvas.onpointercancel = (e) => {
    const one = fingers.size === 1 && e.type === "pointerup" && moved <= 5, r = canvas.getBoundingClientRect(), x = e.clientX - r.left, y = e.clientY - r.top;
    fingers.delete(e.pointerId);
    was = fingers.size ? middle() : null;
    if (!one) return;
    if (Date.now() - tapAt < 300) { zoom(2, x, y); tapAt = 0; return; }
    tapAt = Date.now();
    jump(x, y);
  };
  canvas.onwheel = (e) => { e.preventDefault(); const r = canvas.getBoundingClientRect(); zoom(Math.exp(-e.deltaY / (e.ctrlKey ? 90 : 300)), e.clientX - r.left, e.clientY - r.top); };
  // Two fingers on a trackpad, which WebKit has events of its own for.
  let spread = 1;
  canvas.addEventListener("gesturestart", (e) => { e.preventDefault(); spread = 1; });
  canvas.addEventListener("gesturechange", (e) => { e.preventDefault(); const r = canvas.getBoundingClientRect(); zoom(e.scale / spread, e.clientX - r.left, e.clientY - r.top); spread = e.scale; });
  part(".whole").onclick = () => move(whole());
  part(".in").onclick = () => zoom(2, W / 2, H / 2);
  part(".out").onclick = () => zoom(0.5, W / 2, H / 2);

  // How far (x, y) is from the piece of the route that ends at point i, and how far along that piece.
  function off(i, x, y) {
    const [ax, ay] = place(pts[i - 1]), [bx, by] = place(pts[i]), dx = bx - ax, dy = by - ay;
    const f = Math.max(0, Math.min(1, ((x - ax) * dx + (y - ay) * dy) / (dx * dx + dy * dy || 1)));
    return [Math.hypot(ax + dx * f - x, ay + dy * f - y), f];
  }
  function onRoute(x, y) {
    if (at() === null) return false;
    for (let i = 1; i < pts.length; i++) if (off(i, x, y)[0] <= REACH) return true;
    return false;
  }
  function jump(x, y) {
    const now = at();
    if (now === null) return;
    // Every time the car came by here, each at its nearest moment.
    const by = [];
    for (let i = 1, close = null; i < pts.length; i++) {
      const [d, f] = off(i, x, y), t = pts[i - 1][0] + (pts[i][0] - pts[i - 1][0]) * f;
      if (d > REACH) { close = null; continue; }
      if (!close) by.push(close = { d, t }); else if (d < close.d) Object.assign(close, { d, t });
    }
    if (!by.length) return;
    // The nearest; another click at the same spot goes on to the next time it came by.
    const least = Math.min(...by.map((c) => c.d)), like = by.filter((c) => c.d < least + 9), here = like.findIndex((c) => Math.abs(c.t - now) < 4);
    seek((here >= 0 ? like[(here + 1) % like.length] : like.find((c) => c.d === least)).t);
    frame();
  }
  fit();
  return { frame, look: () => { if (v) move(v); } };
}
const REACH = matchMedia("(pointer: fine)").matches ? 14 : 34; // of the mouse, or a fingertip
const miles = new URLSearchParams(location.search).get("miles") === "1";
