// Pocket Hub's service worker (built by vite.config.ts into dist/sw.js).
//
// It keeps the app itself on the device so hub.bjelke.org opens without a
// connection. It never touches /api/: the person's data is kept by the page,
// encrypted in IndexedDB (src/lib/vault.ts), never here in plain text.
//
// A new version is never trapped behind an old one: pages are always asked
// from the network first (the cached page is only for when there is none),
// index.html and sw.js are served with no-cache, and a new worker takes over
// at once and drops the old version's files.

const VERSION = '__VERSION__'
const SHELL = `pocket-hub-shell-${VERSION}`
const IMAGES = 'pocket-hub-images'
const PRECACHE = __ASSETS__
const NAV_TIMEOUT = 4000
const MAX_IMAGES = 300

self.addEventListener('install', event => {
  event.waitUntil(caches.open(SHELL).then(cache => cache.addAll(PRECACHE)).then(() => self.skipWaiting()))
})

self.addEventListener('activate', event => {
  event.waitUntil((async () => {
    for (const name of await caches.keys()) {
      if (name.startsWith('pocket-hub-shell-') && name !== SHELL) await caches.delete(name)
    }
    await self.clients.claim()
  })())
})

// Never through the worker: the API (data, sign-in, live events) and anything
// that must always be the server's own answer.
const passThrough = path => path.startsWith('/api/') || path === '/healthz' || path === '/readyz' || path === '/metrics' || path === '/pocket-ask.js' || path === '/sw.js'

self.addEventListener('fetch', event => {
  const req = event.request
  if (req.method !== 'GET') return
  const url = new URL(req.url)
  if (url.origin === self.location.origin) {
    if (passThrough(url.pathname)) return
    if (req.mode === 'navigate') { event.respondWith(page(req)); return }
    if (url.pathname.startsWith('/assets/')) { event.respondWith(cacheFirst(req)); return }
    event.respondWith(fresh(req, SHELL))
    return
  }
  // App icons from other addresses (Pocket Core, the apps): kept so Home looks right offline.
  if (req.destination === 'image') event.respondWith(fresh(req, IMAGES, true))
})

// page: the network's index.html when it answers in time, else the kept one.
async function page(req) {
  const cache = await caches.open(SHELL)
  try {
    const res = await Promise.race([fetch(req), new Promise((_, reject) => setTimeout(() => reject(new Error('slow')), NAV_TIMEOUT))])
    if (res.ok && res.type === 'basic') cache.put('/', res.clone())
    return res
  } catch {
    return (await cache.match('/')) || (await cache.match('/index.html')) || Response.error()
  }
}

// cacheFirst: built files never change under the same name.
async function cacheFirst(req) {
  const hit = await caches.match(req)
  if (hit) return hit
  const res = await fetch(req)
  if (res.ok) (await caches.open(SHELL)).put(req, res.clone())
  return res
}

// fresh: the network's answer (kept for later), or the kept one without a network.
async function fresh(req, name, trim) {
  const cache = await caches.open(name)
  try {
    const res = await fetch(req)
    if (res.ok || res.type === 'opaque') {
      await cache.put(req, res.clone())
      if (trim) { const keys = await cache.keys(); for (const k of keys.slice(0, Math.max(0, keys.length - MAX_IMAGES))) await cache.delete(k) }
    }
    return res
  } catch (err) {
    const hit = await cache.match(req)
    if (hit) return hit
    throw err
  }
}
