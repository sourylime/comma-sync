// Plays a video that comes in pieces (servelight.go) where the web view can't do that by itself: the
// pieces from the moment that is watched on are fetched and handed to the video.
const AHEAD = 20, BEHIND = 40; // seconds that are kept
const running = new WeakMap();

export function endStream(v) {
  const s = running.get(v);
  if (!s) return;
  running.delete(v);
  s.over.abort();
  URL.revokeObjectURL(s.address);
}

// list is its index.m3u8, at the second to begin with. failed() is called when it can't be had.
export function stream(v, list, at, failed) {
  endStream(v);
  const source = new MediaSource(), over = new AbortController(), s = { over, address: URL.createObjectURL(source) };
  running.set(v, s);
  source.addEventListener("sourceopen", () => feed(v, source, list, at, over.signal).catch((e) => { if (!over.signal.aborted) failed(e); }), { once: true });
  v.src = s.address;
}

async function feed(v, source, list, at, over) {
  const base = list.slice(0, list.lastIndexOf("/") + 1);
  const get = async (name, signal) => {
    const r = await fetch(base + name, { signal });
    if (!r.ok) throw new Error(`${name}: ${r.status}`);
    return r;
  };
  const words = await (await get("index.m3u8", over)).text(), begins = [0];
  for (const m of words.matchAll(/#EXTINF:([\d.]+)/g)) begins.push(begins.at(-1) + Number(m[1]));
  const count = begins.length - 1, piece = (t) => Math.max(0, begins.findLastIndex((b, i) => i < count && b <= t));
  const head = new Uint8Array(await (await get("init.mp4?then=" + piece(at), over)).arrayBuffer());
  const into = source.addSourceBuffer(`video/mp4; codecs="${codecs(head)}"`);
  const work = (go) => new Promise((done, no) => {
    into.addEventListener("updateend", done, { once: true });
    into.addEventListener("error", () => no(new Error("it can't be read")), { once: true });
    try { go(); } catch (e) { no(e); }
  });
  await work(() => into.appendBuffer(head));
  source.duration = begins[count];
  if (at > 0) v.currentTime = Math.min(at, begins[count] - 0.05);
  const has = (t) => { for (let i = 0; i < into.buffered.length; i++) if (into.buffered.start(i) <= t && into.buffered.end(i) > t) return true; return false; };
  // The first piece that is needed next.
  const next = () => {
    const t = v.currentTime;
    for (let n = piece(t); n < count && begins[n] < t + AHEAD; n++) if (!has((begins[n] + begins[n + 1]) / 2)) return n;
    return -1;
  };
  let asking = null; // the piece that is on its way
  v.addEventListener("seeking", () => { if (asking && next() !== asking.n) asking.stop.abort(); }, { signal: over });
  while (!over.aborted) {
    const n = next();
    if (n < 0) {
      if (source.readyState === "open" && has(begins[count] - 0.3)) source.endOfStream();
      await new Promise((go) => setTimeout(go, 120));
      continue;
    }
    asking = { n, stop: new AbortController() };
    let bytes;
    try { bytes = await (await get(n + ".m4s", AbortSignal.any([over, asking.stop.signal]))).arrayBuffer(); } catch (e) {
      if (!asking.stop.signal.aborted || over.aborted) throw e;
      continue; // moved meanwhile: that piece isn't needed now
    }
    asking = null;
    const from = v.currentTime - BEHIND;
    if (into.buffered.length && into.buffered.start(0) < from - 10) await work(() => into.remove(0, from));
    await work(() => into.appendBuffer(bytes));
  }
}

// What is in it, by the names a web view knows: "avc1.640028,mp4a.40.2".
function codecs(b) {
  const find = (name) => { for (let i = 4; i < b.length - 4; i++) if (String.fromCharCode(b[i], b[i + 1], b[i + 2], b[i + 3]) === name) return i + 4; return -1; };
  const hex = (n) => n.toString(16).toUpperCase(), a = find("avcC"), h = find("hvcC"), all = [];
  if (a > 0) all.push("avc1." + [1, 2, 3].map((i) => hex(b[a + i]).padStart(2, "0")).join(""));
  if (h > 0) {
    let flags = 0;
    for (let i = 0; i < 32; i++) if (b[h + 2 + (i >> 3)] & (128 >> (i & 7))) flags |= 1 << i;
    all.push(`hvc1.${b[h + 1] & 31}.${hex(flags >>> 0)}.${b[h + 1] & 32 ? "H" : "L"}${b[h + 12]}.B0`);
  }
  if (find("mp4a") > 0) all.push("mp4a.40.2");
  return all.join(",");
}
