// 360 and 180 videos as they look in a headset: one looks around in them by dragging, with a mouse or a
// finger, and closer by scrolling or with two fingers. The flat picture in the file (equirectangular)
// is laid around the viewer by the graphics card, with nothing but WebGL.

const SHAPE = `#version 300 es
in vec2 at; out vec2 p; void main() { p = at; gl_Position = vec4(at, 0, 1); }`;
// Each point of the screen is a direction to look in, and that is a place in the flat picture.
const PAINT = `#version 300 es
precision highp float;
in vec2 p; out vec4 color;
uniform sampler2D film; uniform vec2 open; uniform vec2 look; uniform float wide; // half the view, its middle, and how much of the circle the film covers
const float PI = 3.14159265359;
void main() {
  vec3 d = normalize(vec3(p * open, 1.0));
  float c = cos(look.y), s = sin(look.y);
  d = vec3(d.x, c * d.y + s * d.z, c * d.z - s * d.y);
  c = cos(look.x); s = sin(look.x);
  d = vec3(c * d.x + s * d.z, d.y, c * d.z - s * d.x);
  float along = atan(d.x, d.z) / (2.0 * PI * wide), up = asin(clamp(d.y, -1.0, 1.0)) / PI;
  color = abs(along) > 0.5 ? vec4(0, 0, 0, 1) : vec4(texture(film, vec2(along + 0.5, 0.5 - up)).rgb, 1);
}`;
const START = { x: 0, y: 0, open: 80 }, CLOSE = 25, FAR = 115; // degrees across the longer side
const rad = (a) => (a * Math.PI) / 180;

// room is where the canvas goes; tap() is a click that moved nothing; moved(atStart) says when the view did.
export function lookAround({ room, tap, moved }) {
  const canvas = document.createElement("canvas"), g = canvas.getContext("webgl2", { antialias: false, alpha: false, powerPreference: "high-performance" });
  if (!g) return null;
  canvas.className = "around hidden";
  let film = null, half = false, view = { ...START }, asked = false, filled = false, lost = false, place = {};
  function setUp() {
    const part = (kind, text) => { const s = g.createShader(kind); g.shaderSource(s, text); g.compileShader(s); return s; };
    const all = g.createProgram();
    g.attachShader(all, part(g.VERTEX_SHADER, SHAPE));
    g.attachShader(all, part(g.FRAGMENT_SHADER, PAINT));
    g.linkProgram(all);
    if (!g.getProgramParameter(all, g.LINK_STATUS)) return false;
    g.useProgram(all);
    g.bindBuffer(g.ARRAY_BUFFER, g.createBuffer());
    g.bufferData(g.ARRAY_BUFFER, new Float32Array([-1, -1, 3, -1, -1, 3]), g.STATIC_DRAW); // one triangle that covers it all
    const at = g.getAttribLocation(all, "at");
    g.enableVertexAttribArray(at);
    g.vertexAttribPointer(at, 2, g.FLOAT, false, 0, 0);
    g.bindTexture(g.TEXTURE_2D, g.createTexture());
    for (const [k, v] of [[g.TEXTURE_MIN_FILTER, g.LINEAR], [g.TEXTURE_MAG_FILTER, g.LINEAR], [g.TEXTURE_WRAP_S, g.REPEAT], [g.TEXTURE_WRAP_T, g.CLAMP_TO_EDGE]]) g.texParameteri(g.TEXTURE_2D, k, v);
    place = Object.fromEntries(["open", "look", "wide"].map((n) => [n, g.getUniformLocation(all, n)]));
    filled = false;
    return true;
  }
  if (!setUp()) return null;
  canvas.addEventListener("webglcontextlost", (e) => { e.preventDefault(); lost = true; });
  canvas.addEventListener("webglcontextrestored", () => { lost = !setUp(); draw(true); });

  const open = () => { // half the view, across and down
    const W = canvas.clientWidth || 1, H = canvas.clientHeight || 1, t = Math.tan(rad(view.open) / 2);
    return W >= H ? [t, (t * H) / W] : [(t * W) / H, t];
  };
  function paint() {
    asked = false;
    if (!film || lost || !canvas.clientWidth) return;
    const f = Math.min(2, devicePixelRatio || 1), w = Math.round(canvas.clientWidth * f), h = Math.round(canvas.clientHeight * f);
    if (canvas.width !== w || canvas.height !== h) { canvas.width = w; canvas.height = h; }
    if (fresh && film.readyState >= 2) {
      g.texImage2D(g.TEXTURE_2D, 0, g.RGBA, g.RGBA, g.UNSIGNED_BYTE, film);
      fresh = false;
      filled = true;
    }
    g.viewport(0, 0, w, h);
    if (!filled) { g.clearColor(0, 0, 0, 1); g.clear(g.COLOR_BUFFER_BIT); return; }
    g.uniform2f(place.open, ...open());
    g.uniform2f(place.look, rad(view.x), rad(view.y));
    g.uniform1f(place.wide, half ? 0.5 : 1);
    g.drawArrays(g.TRIANGLES, 0, 3);
    pictures++;
  }
  let fresh = false, pictures = 0, waits = null;
  function draw(newPicture) { fresh ||= newPicture; if (!asked) { asked = true; requestAnimationFrame(paint); } }
  // Each new picture of the video, whether it plays or was moved.
  function follow() {
    const v = film;
    if (!v || waits === v) return;
    waits = v;
    v.requestVideoFrameCallback(() => { waits = null; if (v === film) { draw(true); follow(); } });
  }
  const turn = (x, y, zoom = 1) => {
    view.open = Math.max(CLOSE, Math.min(FAR, view.open / zoom));
    view.x = half ? Math.max(-80, Math.min(80, view.x + x)) : ((view.x + x + 540) % 360) - 180;
    view.y = Math.max(-88, Math.min(88, view.y + y));
    moved(isStart());
    draw(false);
  };
  const isStart = () => Math.abs(view.x) < 1 && Math.abs(view.y) < 1 && Math.abs(view.open - START.open) < 1;

  const down = new Map();
  let was = null, far = 0;
  const middle = () => {
    const p = [...down.values()], n = p.length;
    return { n, x: p.reduce((a, q) => a + q.x, 0) / n, y: p.reduce((a, q) => a + q.y, 0) / n, d: n > 1 ? Math.hypot(p[0].x - p[1].x, p[0].y - p[1].y) : 0 };
  };
  canvas.onpointerdown = (e) => { if (e.button) return; canvas.setPointerCapture(e.pointerId); down.set(e.pointerId, { x: e.clientX, y: e.clientY }); was = middle(); far = down.size > 1 ? 99 : 0; };
  canvas.onpointermove = (e) => {
    if (!down.has(e.pointerId)) return;
    down.set(e.pointerId, { x: e.clientX, y: e.clientY });
    const m = middle();
    if (was && m.n === was.n) {
      far += Math.hypot(m.x - was.x, m.y - was.y);
      const each = view.open / Math.max(canvas.clientWidth, canvas.clientHeight); // degrees: what is held stays under the finger
      if (far > 5) turn((was.x - m.x) * each, (m.y - was.y) * each, m.d && was.d ? m.d / was.d : 1);
    }
    was = m;
  };
  canvas.onpointerup = canvas.onpointercancel = (e) => {
    if (!down.delete(e.pointerId)) return;
    was = down.size ? middle() : null;
    if (!down.size && far <= 5 && e.type === "pointerup") tap();
  };
  canvas.onwheel = (e) => { e.preventDefault(); turn(0, 0, Math.exp(-e.deltaY / (e.ctrlKey ? 90 : 400))); };
  let spread = 1; // two fingers on a trackpad, which WebKit has events of its own for
  canvas.addEventListener("gesturestart", (e) => { e.preventDefault(); spread = 1; });
  canvas.addEventListener("gesturechange", (e) => { e.preventDefault(); if (down.size < 2) turn(0, 0, e.scale / spread); spread = e.scale; });
  new ResizeObserver(() => draw(false)).observe(canvas);
  room.append(canvas);

  return {
    // The video to look around in, and whether it is only the half in front; null for none.
    show(video, front) {
      if (video !== film || front !== half) filled = false;
      film = video;
      half = front;
      canvas.classList.toggle("hidden", !video);
      if (video) { follow(); draw(true); }
    },
    start() { view = { ...START }; moved(true); draw(false); },
    canvas, turn, view: () => ({ ...view }), pictures: () => pictures,
  };
}
