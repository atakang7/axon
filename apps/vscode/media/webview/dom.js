// Building DOM nodes and icons.

const PROPS = new Set(["value", "disabled", "checked", "selected", "open", "tabIndex", "type", "title", "placeholder", "id", "href", "target", "rel"]);

function h(tag, attrs, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k === "class") el.className = v;
    else if (k === "text") el.textContent = v;
    else if (k === "html") el.innerHTML = v; // fixed icon markup only
    else if (k.startsWith("on") && typeof v === "function") el.addEventListener(k.slice(2), v);
    else if (PROPS.has(k)) el[k] = v;
    else el.setAttribute(k, v === true ? "" : String(v));
  }
  for (const kid of kids.flat(Infinity)) if (kid !== null && kid !== undefined && kid !== false) el.append(kid);
  return el;
}

const ICONS = {
  chevron: '<svg viewBox="0 0 16 16"><path d="m4 6 4 4 4-4"/></svg>',
  plus: '<svg viewBox="0 0 16 16"><path d="M8 3v10M3 8h10"/></svg>',
  gear: '<svg viewBox="0 0 16 16"><circle cx="8" cy="8" r="2.2"/><path d="M8 1.5v2M8 12.5v2M1.5 8h2M12.5 8h2M3.4 3.4l1.4 1.4M11.2 11.2l1.4 1.4M3.4 12.6l1.4-1.4M11.2 4.8l1.4-1.4"/></svg>',
  pulse: '<svg viewBox="0 0 16 16"><path d="M1.5 8h3l2-5 3 10 2-5h3"/></svg>',
  layers: '<svg viewBox="0 0 16 16"><path d="m8 2 6 3-6 3-6-3z"/><path d="m2 8 6 3 6-3M2 11l6 3 6-3"/></svg>',
  close: '<svg viewBox="0 0 16 16"><path d="m4 4 8 8M12 4l-8 8"/></svg>',
  folder: '<svg viewBox="0 0 16 16"><path d="M1.5 4.5a1 1 0 0 1 1-1h3.5l1.5 1.5h6a1 1 0 0 1 1 1v6a1 1 0 0 1-1 1h-11a1 1 0 0 1-1-1z"/></svg>',
  cpu: '<svg viewBox="0 0 16 16"><rect x="4" y="4" width="8" height="8" rx="1"/><path d="M6 1.5v2M10 1.5v2M6 12.5v2M10 12.5v2M1.5 6h2M1.5 10h2M12.5 6h2M12.5 10h2"/></svg>',
  mic: '<svg viewBox="0 0 16 16"><rect x="6" y="1.5" width="4" height="8" rx="2"/><path d="M3.5 7.5a4.5 4.5 0 0 0 9 0M8 12v2.5M5.5 14.5h5"/></svg>',
  send: '<svg viewBox="0 0 16 16"><path d="M8 13V3M3.5 7.5 8 3l4.5 4.5"/></svg>',
  stop: '<svg viewBox="0 0 16 16"><rect x="4" y="4" width="8" height="8" rx="1.5"/></svg>',
  slash: '<svg viewBox="0 0 16 16"><path d="M10.5 2.5 5.5 13.5"/></svg>',
  sidebar: '<svg viewBox="0 0 16 16"><rect x="1.5" y="2.5" width="13" height="11" rx="1.5"/><path d="M10 2.5v11"/></svg>',
  terminal: '<svg viewBox="0 0 16 16"><path d="m3 5 3 3-3 3M7.5 11H13"/></svg>',
  desktop: '<svg viewBox="0 0 16 16"><rect x="2" y="2.5" width="12" height="8.5" rx="1.2"/><path d="M5.5 13.5h5M8 11v2.5"/></svg>',
  paperclip: '<svg viewBox="0 0 16 16"><path d="m13.2 7.3-5.6 5.6a3.2 3.2 0 0 1-4.5-4.5l5.9-5.9a2.1 2.1 0 0 1 3 3L6.3 11.2a1 1 0 0 1-1.4-1.4l5.1-5.1"/></svg>',
  file: '<svg viewBox="0 0 16 16"><path d="M4 2h5l3 3v9H4z"/><path d="M9 2v3h3"/></svg>',
  eye: '<svg viewBox="0 0 16 16"><path d="M1.5 8s2.5-4.5 6.5-4.5S14.5 8 14.5 8s-2.5 4.5-6.5 4.5S1.5 8 1.5 8z"/><circle cx="8" cy="8" r="1.8"/></svg>',
  globe: '<svg viewBox="0 0 16 16"><circle cx="8" cy="8" r="6"/><path d="M2 8h12M8 2a9.5 9.5 0 0 1 0 12M8 2a9.5 9.5 0 0 0 0 12"/></svg>',
  bolt: '<svg viewBox="0 0 16 16"><path d="M9.2 1.5 3.5 9h4l-.7 5.5L12.5 7h-4z"/></svg>',
  spark: '<svg viewBox="0 0 16 16"><path d="M8 1.8 9.6 6.4 14.2 8 9.6 9.6 8 14.2 6.4 9.6 1.8 8 6.4 6.4z"/></svg>',
  search: '<svg viewBox="0 0 16 16"><circle cx="7" cy="7" r="4.5"/><path d="m10.4 10.4 3.6 3.6"/></svg>',
  pencil: '<svg viewBox="0 0 16 16"><path d="M10.8 2.6l2.6 2.6L5.6 13H3v-2.6z"/><path d="M9 4.4 11.6 7"/></svg>',
  compass: '<svg viewBox="0 0 16 16"><circle cx="8" cy="8" r="6"/><path d="m10.6 5.4-1.5 3.7-3.7 1.5 1.5-3.7z"/></svg>',
  thought: '<svg viewBox="0 0 16 16"><path d="M2 3h12v8.5H7.5L4.5 14v-2.5H2z"/><path d="M5 7.2h.01M8 7.2h.01M11 7.2h.01"/></svg>',
  cursor: '<svg viewBox="0 0 16 16"><path d="m3 2.5 10 4.2-4.2 1.6-1.6 4.2z"/></svg>',
  list: '<svg viewBox="0 0 16 16"><path d="m2 4 1 1 2-2M2 8.5l1 1 2-2M2 13l1 1 2-2M7.5 4H14M7.5 8.5H14M7.5 13H14"/></svg>',
  page: '<svg viewBox="0 0 16 16"><rect x="2" y="2.5" width="12" height="11"/><path d="M2 5.5h12"/></svg>',
  camera: '<svg viewBox="0 0 16 16"><path d="M2 4.5h3l1-1.5h4l1 1.5h3V13H2z"/><circle cx="8" cy="8.5" r="2.3"/></svg>',
  people: '<svg viewBox="0 0 16 16"><circle cx="6" cy="5" r="2.3"/><path d="M1.8 13c0-2.6 1.7-4 4.2-4s4.2 1.4 4.2 4M10.5 3a2.2 2.2 0 0 1 0 4.1M12 9.3c1.4.5 2.2 1.800 2.2 3.700"/></svg>',
  flag: '<svg viewBox="0 0 16 16"><path d="M3.5 14V2.500h8.500l-2 3 2 3H3.500"/></svg>',
  fold: '<svg viewBox="0 0 16 16"><path d="M8 1.500v4M5.800 3.800 8 6l2.200-2.200M8 14.500v-4M5.800 12.200 8 10l2.200 2.200M2 8h12"/></svg>',
  alert: '<svg viewBox="0 0 16 16"><path d="M8 2 14.500 13.500h-13z"/><path d="M8 6.500v3.500M8 12h.01"/></svg>',
  info: '<svg viewBox="0 0 16 16"><circle cx="8" cy="8" r="6"/><path d="M8 7.500V11M8 5.200h.01"/></svg>',
  more: '<svg viewBox="0 0 16 16"><circle cx="3.5" cy="8" r="1.15" fill="currentColor" stroke="none"/><circle cx="8" cy="8" r="1.15" fill="currentColor" stroke="none"/><circle cx="12.5" cy="8" r="1.15" fill="currentColor" stroke="none"/></svg>',
};
const icon = (name) => h("span", { html: ICONS[name], "aria-hidden": "true", style: "display:inline-grid" });
const iconButton = (name, label, onclick, extra) => h("button", Object.assign({ class: "icon-button", "aria-label": label, title: label, onclick }, extra || {}), icon(name));
