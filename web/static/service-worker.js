const CACHE_KEY = "nanodrop-pwa-v1";
const scope = typeof globalThis !== "undefined" && typeof globalThis.addEventListener === "function" ? globalThis : self;

async function precacheManifest() {
  const bucket = await caches.open(CACHE_KEY);
  const resp = await fetch("/asset-manifest.json");
  const urls = await resp.json();
  return bucket.addAll(urls);
}

scope.addEventListener("install", (ev) => {
  ev.waitUntil(precacheManifest());
});

scope.addEventListener("activate", (ev) => {
  ev.waitUntil(clients.claim());
});

scope.addEventListener("fetch", (ev) => {
  ev.respondWith(
    caches.match(ev.request).then((hit) => hit || fetch(ev.request))
  );
});
