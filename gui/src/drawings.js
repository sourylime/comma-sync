// The drawings and small building blocks of the pages. By themselves, as the web app's shell needs them too.
export function el(tag, cls = "", text = "") {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text) e.textContent = text;
  return e;
}

const ICONS = {
  gear: '<circle cx="12" cy="12" r="3.1"/><path d="M19.4 14.6a1.6 1.6 0 0 0 .3 1.8l.1.1a2 2 0 1 1-2.8 2.8l-.1-.1a1.6 1.6 0 0 0-1.8-.3 1.6 1.6 0 0 0-1 1.5v.2a2 2 0 1 1-4 0v-.1a1.6 1.6 0 0 0-1.1-1.5 1.6 1.6 0 0 0-1.8.3l-.1.1a2 2 0 1 1-2.8-2.8l.1-.1a1.6 1.6 0 0 0 .3-1.8 1.6 1.6 0 0 0-1.5-1H3a2 2 0 1 1 0-4h.1a1.6 1.6 0 0 0 1.5-1.1 1.6 1.6 0 0 0-.3-1.8l-.1-.1a2 2 0 1 1 2.8-2.8l.1.1a1.6 1.6 0 0 0 1.8.3h.1a1.6 1.6 0 0 0 1-1.5V3a2 2 0 1 1 4 0v.1a1.6 1.6 0 0 0 1 1.5 1.6 1.6 0 0 0 1.8-.3l.1-.1a2 2 0 1 1 2.8 2.8l-.1.1a1.6 1.6 0 0 0-.3 1.8v.1a1.6 1.6 0 0 0 1.5 1h.2a2 2 0 1 1 0 4h-.1a1.6 1.6 0 0 0-1.5 1z"/>',
  list: '<rect x="3" y="4.5" width="18" height="15" rx="2.4"/><path d="M10 9h7.5M10 12h7.5M10 15h7.5M6.5 9h.01M6.5 12h.01M6.5 15h.01"/>',
  stop: '<rect x="6.5" y="6.5" width="11" height="11" rx="2"/>',
  warn: '<path d="M12 4L2.8 19.5h18.4z"/><path d="M12 10v4.5M12 17h.01"/>',
  update: '<circle cx="12" cy="12" r="9"/><path d="M12 7.5v8M8.5 12.5l3.5 3.5 3.5-3.5"/>',
  bulb: '<path d="M9 18h6M10 21h4M12 3a6 6 0 0 0-3.6 10.8c.7.6 1.1 1.3 1.1 2.2h5c0-.9.4-1.6 1.1-2.2A6 6 0 0 0 12 3z"/>',
  close: '<path d="M6 6l12 12M18 6L6 18"/>',
  refresh: '<path d="M20 11.5a8 8 0 1 0-2.3 6.2M20 5v6.5h-6.5"/>',
  down: '<circle cx="12" cy="12" r="9"/><path d="M12 7.5v8M8.5 12l3.5 3.5 3.5-3.5"/>',
  film: '<rect x="3" y="5" width="18" height="14" rx="2.4"/><path d="M7.5 5v14M16.5 5v14M3 9.5h4.5M3 14.5h4.5M16.5 9.5H21M16.5 14.5H21"/>',
  sound: '<path d="M4 9.5v5h3.5L12 18V6L7.5 9.5zM15.5 9a4.2 4.2 0 0 1 0 6M18 6.5a8 8 0 0 1 0 11"/>',
  mute: '<path d="M4 9.5v5h3.5L12 18V6L7.5 9.5zM16 9.8l4.5 4.5M20.5 9.8L16 14.3"/>',
  map: '<path d="M9 4.5L3.5 7v12.5L9 17l6 2.5 5.5-2.5V4.5L15 7zM9 4.5V17M15 7v12.5"/>',
  arrow: '<path d="M12 4.5v15M5.5 13l6.5 6.5 6.5-6.5"/>',
  spark: '<path d="M10 3.5l1.9 5.1 5.1 1.9-5.1 1.9L10 17.5l-1.9-5.1L3 10.5l5.1-1.9zM18 14.5l1 2.5 2.5 1-2.5 1-1 2.5-1-2.5-2.5-1 2.5-1z"/>',
  tick: '<path d="M5 12.8l4.6 4.7L19 7"/>',
  folder: '<path d="M3 7.5a2 2 0 0 1 2-2h4l2 2.2h8a2 2 0 0 1 2 2V17a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/>',
  check: '<circle cx="12" cy="12" r="9"/><path d="M8 12.3l2.8 2.8L16 9.5"/>',
  wifi: '<path d="M3.5 9.5a12.5 12.5 0 0 1 17 0M6.5 13a8 8 0 0 1 11 0M9.6 16.3a3.6 3.6 0 0 1 4.8 0M12 19.3h.01"/>',
  key: '<circle cx="8" cy="15.5" r="4.6"/><path d="M11.3 12.2L20 3.5M16 7.5l3 3"/>',
  grip: '<path d="M5 9h14M5 15h14"/>',
  back: '<path d="M14.5 5L7.5 12l7 7"/>',
  watch: '<rect x="3" y="5" width="18" height="14" rx="2.4"/><path d="M10.2 9.2l4.6 2.8-4.6 2.8z" fill="currentColor"/>',
  sync: '<path d="M4 11a8 8 0 0 1 14-4.6L20 8.5M20 4v4.5h-4.5M20 13a8 8 0 0 1-14 4.6L4 15.5M4 20v-4.5h4.5"/>',
  play: '<path d="M8 5.5l11 6.5-11 6.5z"/>',
  pause: '<path d="M7.5 5.5h2.6v13H7.5zM13.9 5.5h2.6v13h-2.6z"/>',
  back10: '<path d="M5 12a7.5 7.5 0 1 0 2.4-5.5M7.7 3L7.2 6.8l3.8.5"/><path d="M10 10.2v4.6M12.6 11.4v2.2a1.2 1.2 0 0 0 2.4 0v-2.2a1.2 1.2 0 0 0-2.4 0z" stroke-width="1.4"/>',
  on10: '<path d="M19 12a7.5 7.5 0 1 1-2.4-5.5M16.3 3l.5 3.8-3.8.5"/><path d="M9 10.2v4.6M11.6 11.4v2.2a1.2 1.2 0 0 0 2.4 0v-2.2a1.2 1.2 0 0 0-2.4 0z" stroke-width="1.4"/>',
  subs: '<rect x="3" y="5" width="18" height="14" rx="2.6"/><path d="M10.4 10.3a2.1 2.1 0 1 0 0 3.4M17 10.3a2.1 2.1 0 1 0 0 3.4"/>',
  full: '<path d="M4.5 9V4.5H9M15 4.5h4.5V9M19.5 15v4.5H15M9 19.5H4.5V15"/>',
  clip: '<circle cx="6.5" cy="6.8" r="2.7"/><circle cx="6.5" cy="17.2" r="2.7"/><path d="M8.8 8.3L20 16.8M8.8 15.7L20 7.2"/>',
  // Drawn in their own size, see .made: how a vertical and a combined video are laid out.
  vertical: '<rect x="1" y="1" width="9" height="14" rx="2"/><path d="M1 8h9"/>',
  combined: '<rect x="1" y="1" width="14" height="13" rx="2"/><path d="M1 9h14M8 9v5"/>',
  around: '<circle cx="12" cy="12" r="8.6"/><path d="M3.4 12c0 1.9 3.9 3.4 8.6 3.4s8.6-1.5 8.6-3.4M12 3.4c-2.2 2.1-3.4 5-3.4 8.6s1.2 6.5 3.4 8.6"/>',
  save: '<path d="M12 4v10.5M7.5 10.5l4.5 4.5 4.5-4.5M5 19.5h14"/>',
};
const SIZES = { vertical: "0 0 11 16", combined: "0 0 16 15" };
export function icon(name) {
  const s = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  s.setAttribute("viewBox", SIZES[name] || "0 0 24 24");
  s.setAttribute("aria-hidden", "true");
  s.innerHTML = ICONS[name]; // only ever one of the drawings above
  return s;
}
