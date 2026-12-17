const CACHE_KEY = "nanodrop-pwa-v2";
const scope = typeof globalThis !== "undefined" && typeof globalThis.addEventListener === "function" ? globalThis : self;

async function precacheManifest() {
  const bucket = await caches.open(CACHE_KEY);
  const resp = await fetch("/asset-manifest.json");
  const urls = await resp.json();
  return bucket.addAll(urls);
}

async function cleanupAndClaim() {
  if (typeof caches.keys === "function" && typeof caches.delete === "function") {
    const keys = await caches.keys();
    await Promise.all(keys.filter((k) => k !== CACHE_KEY).map((k) => caches.delete(k)));
  }
  return clients.claim();
}

scope.addEventListener("install", (ev) => {
  ev.waitUntil(precacheManifest());
});

scope.addEventListener("activate", (ev) => {
  ev.waitUntil(cleanupAndClaim());
});

scope.addEventListener("fetch", (ev) => {
  ev.respondWith(
    caches.match(ev.request).then((hit) => hit || fetch(ev.request))
  );
});
