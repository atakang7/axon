// Screenshots and images: placeholder, load, retry.

// Pictures the agent takes or looks at. Rows are rebuilt while a turn
// streams, so the pixels are kept here by key and asked for only once.
// A picture that has not decoded yet sits behind a placeholder and is
// fetched again; clicking a failed card retries immediately.
const MAX_PICTURE_TRIES = 3;
const PICTURE_RETRY_MS = 900;
const MAX_PICTURES = 80;
const pictures = new Map(); // key -> { data, tries, error, timer }
function clearPictures() {
  for (const p of pictures.values()) if (p && p.timer) clearTimeout(p.timer);
  pictures.clear();
}
function trimPictures() {
  while (pictures.size > 32) {
    const oldest = pictures.keys().next().value;
    if (!oldest) break;
    const p = pictures.get(oldest);
    if (p && p.timer) clearTimeout(p.timer);
    pictures.delete(oldest);
  }
}
const pictureFor = (key) => {
  let entry = pictures.get(key);
  if (!entry) {
    entry = { data: "", tries: 0, error: false, timer: 0 };
    pictures.set(key, entry);
    if (pictures.size > MAX_PICTURES) trimPictures();
  }
  return entry;
};
function shotCard(image) {
  const entry = pictureFor(image.key);
  const img = h("img", { alt: image.name, "data-shot": image.key, decoding: "async" });
  img.hidden = !entry.data;
  const slot = h("span", { class: "shot-rect", "aria-hidden": "true" });
  const card = h("button", {
    class: "browser-shot",
    title: image.path,
    "data-path": image.path,
    "aria-label": "Open image " + image.name,
    onclick: () => {
      if (entry.error) {
        entry.error = false;
        entry.tries = 0;
        entry.data = "";
        showPicture(card, image, entry);
        return;
      }
      post("openAttachment", { path: image.path });
    },
  }, slot, img);
  img.addEventListener("load", () => {
    card.classList.remove("loading", "failed");
    card.removeAttribute("aria-busy");
    img.hidden = false;
    slot.hidden = true;
  });
  img.addEventListener("error", () => {
    if (!img.getAttribute("src")) return;
    img.removeAttribute("src");
    img.hidden = true;
    entry.data = "";
    retryPicture(image.key);
  });
  showPicture(card, image, entry);
  return card;
}
// Puts one card into the state its picture is in: loading (and asks for the
// pixels), loaded, or a failed-to-load error.
function showPicture(card, image, entry) {
  const img = card.querySelector("img"), slot = card.querySelector(".shot-rect");
  if (entry.data) {
    card.classList.remove("loading", "failed");
    card.removeAttribute("aria-busy");
    card.title = image.path;
    entry.error = false;
    if (img.getAttribute("src") !== entry.data) img.src = entry.data;
    if (img.complete && img.naturalWidth > 0) {
      img.hidden = false;
      if (slot) slot.hidden = true;
    } else {
      img.hidden = false;
      if (slot) slot.hidden = true;
    }
    return;
  }
  if (entry.error) {
    card.classList.remove("loading");
    card.classList.add("failed");
    card.removeAttribute("aria-busy");
    img.hidden = true;
    if (slot) { slot.hidden = false; slot.textContent = "Image failed to load"; }
    card.title = "Could not load " + image.name + " (click to retry)";
    return;
  }
  card.classList.remove("failed");
  card.classList.add("loading");
  card.setAttribute("aria-busy", "true");
  card.title = "Loading image " + image.name + (entry.tries ? " (try " + Math.min(entry.tries + 1, MAX_PICTURE_TRIES) + " of " + MAX_PICTURE_TRIES + ")" : "");
  img.hidden = true;
  if (slot) { slot.hidden = false; slot.textContent = "Loading…"; }
  requestPicture(image.key, image.path, entry);
}
function requestPicture(key, path, entry) {
  if (!key) return;
  if (entry.timer) return;
  if (entry.tries >= MAX_PICTURE_TRIES) { entry.error = true; refreshPictures(key); return; }
  entry.tries += 1;
  post("loadImage", { path, key, attempt: entry.tries });
  entry.timer = setTimeout(() => { entry.timer = 0; retryPicture(key); }, PICTURE_RETRY_MS);
}
// No pixels came back (an empty preview or no answer at all): one driver per
// key. Retry state never depends on the DOM — the card may be rebuilt at any
// moment while a turn streams, so refreshPictures paints whatever is on
// screen and the counter alone decides when to give up.
function retryPicture(key) {
  const entry = pictures.get(key);
  if (!entry || entry.data || entry.error) return;
  clearTimeout(entry.timer);
  entry.timer = 0;
  if (entry.tries >= MAX_PICTURE_TRIES) { entry.error = true; refreshPictures(key); return; }
  refreshPictures(key);
}
// An empty answer (file not on disk yet, host busy) is asked again, a few
// times, instead of leaving the card blank for good.
function pictureLoaded(key, preview) {
  const entry = pictureFor(key);
  if (entry.timer) { clearTimeout(entry.timer); entry.timer = 0; }
  if (preview) { entry.data = preview; entry.error = false; refreshPictures(key); }
  else retryPicture(key);
}
const imageName = (card) => (card.getAttribute("aria-label") || "").replace(/^Open image /, "");
const cssEscape = (value) => (window.CSS && CSS.escape ? CSS.escape(value) : String(value).replace(/["\\]/g, "\\$&"));
function refreshPictures(key) {
  const entry = pictures.get(key);
  if (!entry) return;
  for (const img of document.querySelectorAll("img[data-shot]")) {
    if (img.dataset.shot !== key) continue;
    const card = img.closest(".browser-shot");
    if (card) showPicture(card, { key, name: imageName(card), path: card.dataset.path || "" }, entry);
  }
}
