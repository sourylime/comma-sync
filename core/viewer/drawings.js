// The drawings and small building blocks of the viewer.
export function el(tag, cls = "", text = "") {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text) e.textContent = text;
  return e;
}

const ICONS = {
  close: '<path d="M6 6l12 12M18 6L6 18"/>',
  film: '<rect x="3" y="5" width="18" height="14" rx="2.4"/><path d="M7.5 5v14M16.5 5v14M3 9.5h4.5M3 14.5h4.5M16.5 9.5H21M16.5 14.5H21"/>',
  sound: '<path d="M4 9.5v5h3.5L12 18V6L7.5 9.5zM15.5 9a4.2 4.2 0 0 1 0 6M18 6.5a8 8 0 0 1 0 11"/>',
  mute: '<path d="M4 9.5v5h3.5L12 18V6L7.5 9.5zM16 9.8l4.5 4.5M20.5 9.8L16 14.3"/>',
  map: '<path d="M9 4.5L3.5 7v12.5L9 17l6 2.5 5.5-2.5V4.5L15 7zM9 4.5V17M15 7v12.5"/>',
  spark: '<path d="M10 3.5l1.9 5.1 5.1 1.9-5.1 1.9L10 17.5l-1.9-5.1L3 10.5l5.1-1.9zM18 14.5l1 2.5 2.5 1-2.5 1-1 2.5-1-2.5-2.5-1 2.5-1z"/>',
  folder: '<path d="M3 7.5a2 2 0 0 1 2-2h4l2 2.2h8a2 2 0 0 1 2 2V17a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/>',
  play: '<path d="M8 5.5l11 6.5-11 6.5z"/>',
  pause: '<path d="M7.5 5.5h2.6v13H7.5zM13.9 5.5h2.6v13h-2.6z"/>',
  back10: '<path d="M5 12a7.5 7.5 0 1 0 2.4-5.5M7.7 3L7.2 6.8l3.8.5"/><path d="M10 10.2v4.6M12.6 11.4v2.2a1.2 1.2 0 0 0 2.4 0v-2.2a1.2 1.2 0 0 0-2.4 0z" stroke-width="1.4"/>',
  on10: '<path d="M19 12a7.5 7.5 0 1 1-2.4-5.5M16.3 3l.5 3.8-3.8.5"/><path d="M9 10.2v4.6M11.6 11.4v2.2a1.2 1.2 0 0 0 2.4 0v-2.2a1.2 1.2 0 0 0-2.4 0z" stroke-width="1.4"/>',
  subs: '<rect x="3" y="5" width="18" height="14" rx="2.6"/><path d="M10.4 10.3a2.1 2.1 0 1 0 0 3.4M17 10.3a2.1 2.1 0 1 0 0 3.4"/>',
  full: '<path d="M4.5 9V4.5H9M15 4.5h4.5V9M19.5 15v4.5H15M9 19.5H4.5V15"/>',
  clip: '<circle cx="6.5" cy="6.8" r="2.7"/><circle cx="6.5" cy="17.2" r="2.7"/><path d="M8.8 8.3L20 16.8M8.8 15.7L20 7.2"/>',
  around: '<circle cx="12" cy="12" r="8.6"/><path d="M3.4 12c0 1.9 3.9 3.4 8.6 3.4s8.6-1.5 8.6-3.4M12 3.4c-2.2 2.1-3.4 5-3.4 8.6s1.2 6.5 3.4 8.6"/>',
  share: '<path d="M12 14.5V3.5M8 7l4-3.7L16 7M7 10.5H5.5V20.5h13v-10H17"/>',
};
export function icon(name) {
  const s = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  s.setAttribute("viewBox", "0 0 24 24");
  s.setAttribute("aria-hidden", "true");
  s.innerHTML = ICONS[name]; // only ever one of the drawings above
  return s;
}
