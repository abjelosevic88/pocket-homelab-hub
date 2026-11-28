// The phone's own copy of what Hub last showed, and the captures waiting to be
// sent, kept in IndexedDB and encrypted with AES-GCM. The key is made here,
// cannot be read out of the browser (non-extractable) and lives next to the
// data; it belongs to one signed-in person. Signing out, or someone else
// signing in, throws away the key and everything it locked.
//
// Nothing here is a source of truth: the server is. A browser without
// IndexedDB or WebCrypto simply has no offline copy.

const DB_NAME = 'pocket-hub-offline'
const DB_VERSION = 1
type Sealed = { iv: Uint8Array; data: ArrayBuffer }
type Owner = { id: 'owner'; uid: number; key: CryptoKey }
export type Stored<T> = { value: T; at: number }
export type Boxed = { id: string; uid: number; created: number } & Sealed

let opening: Promise<IDBDatabase> | null = null
function db(): Promise<IDBDatabase> {
  if (!opening) {
    opening = new Promise<IDBDatabase>((resolve, reject) => {
      if (typeof indexedDB === 'undefined' || !globalThis.crypto?.subtle) { reject(new Error('No offline storage in this browser')); return }
      const req = indexedDB.open(DB_NAME, DB_VERSION)
      req.onupgradeneeded = () => {
        const d = req.result
        if (!d.objectStoreNames.contains('meta')) d.createObjectStore('meta', { keyPath: 'id' })
        if (!d.objectStoreNames.contains('data')) d.createObjectStore('data', { keyPath: 'name' })
        if (!d.objectStoreNames.contains('outbox')) d.createObjectStore('outbox', { keyPath: 'id' })
      }
      req.onsuccess = () => {
        const d = req.result
        d.onversionchange = () => { d.close(); opening = null }
        resolve(d)
      }
      req.onerror = () => reject(req.error)
      req.onblocked = () => reject(new Error('Offline storage is busy'))
    }).catch(err => { opening = null; throw err })
  }
  return opening
}

function done<T>(req: IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => { req.onsuccess = () => resolve(req.result); req.onerror = () => reject(req.error) })
}

async function store(name: 'meta' | 'data' | 'outbox', mode: IDBTransactionMode = 'readonly') {
  return (await db()).transaction(name, mode).objectStore(name)
}

// keys: one in flight per person, so two tabs opening at once share it.
let keyFor: { uid: number; key: Promise<CryptoKey> } | null = null

// key is the person's key, made on first use. Someone else's key (and all it
// locked) is thrown away first.
function key(uid: number): Promise<CryptoKey> {
  if (keyFor?.uid === uid) return keyFor.key
  const made = (async () => {
    const owner = await done((await store('meta')).get('owner')) as Owner | undefined
    if (owner?.uid === uid && owner.key) return owner.key
    if (owner) await clearAll()
    const fresh = await crypto.subtle.generateKey({ name: 'AES-GCM', length: 256 }, false, ['encrypt', 'decrypt'])
    await done((await store('meta', 'readwrite')).put({ id: 'owner', uid, key: fresh } satisfies Owner))
    return fresh
  })()
  keyFor = { uid, key: made }
  made.catch(() => { if (keyFor?.key === made) keyFor = null })
  return made
}

async function seal(uid: number, value: unknown): Promise<Sealed> {
  const iv = crypto.getRandomValues(new Uint8Array(12))
  const data = await crypto.subtle.encrypt({ name: 'AES-GCM', iv }, await key(uid), new TextEncoder().encode(JSON.stringify(value)))
  return { iv, data }
}

async function open<T>(uid: number, sealed: Sealed): Promise<T> {
  const plain = await crypto.subtle.decrypt({ name: 'AES-GCM', iv: sealed.iv as BufferSource }, await key(uid), sealed.data)
  return JSON.parse(new TextDecoder().decode(plain)) as T
}

// owner is the person the offline copy belongs to, if any.
export async function owner(): Promise<number | null> {
  try { return ((await done((await store('meta')).get('owner'))) as Owner | undefined)?.uid ?? null } catch { return null }
}

// claim makes the offline copy this person's: anything someone else left is thrown away.
export async function claim(uid: number): Promise<void> { await key(uid) }

// remember keeps a value for the person, encrypted.
export async function remember(uid: number, name: string, value: unknown): Promise<void> {
  try {
    const sealed = await seal(uid, value)
    await done((await store('data', 'readwrite')).put({ name, uid, at: Date.now(), ...sealed }))
  } catch { /* no offline copy in this browser */ }
}

// recall reads what was kept for the person (null when nothing, someone else's, or unreadable).
export async function recall<T>(uid: number, name: string): Promise<Stored<T> | null> {
  try {
    if ((await owner()) !== uid) return null
    const row = await done((await store('data')).get(name)) as ({ uid: number; at: number } & Sealed) | undefined
    if (!row || row.uid !== uid) return null
    return { value: await open<T>(uid, row), at: row.at }
  } catch { return null }
}

// forgetShown drops what was shown (the read copy) but keeps the waiting captures and the key:
// for a session that ended without signing out (the person signs in again and they are sent).
export async function forgetShown(): Promise<void> {
  try { await done((await store('data', 'readwrite')).clear()) } catch { /* nothing kept */ }
}

// wipe throws away everything: the read copy, the waiting captures and the key.
export async function wipe(): Promise<void> {
  keyFor = null
  await clearAll()
}

async function clearAll(): Promise<void> {
  try {
    const d = await db()
    const tx = d.transaction(['meta', 'data', 'outbox'], 'readwrite')
    tx.objectStore('meta').clear(); tx.objectStore('data').clear(); tx.objectStore('outbox').clear()
    await new Promise<void>((resolve, reject) => { tx.oncomplete = () => resolve(); tx.onerror = () => reject(tx.error); tx.onabort = () => reject(tx.error) })
  } catch { /* nothing kept */ }
}

// ---- the outbox: sealed records, one per capture ----

export async function boxPut<T>(uid: number, id: string, created: number, value: T): Promise<void> {
  const sealed = await seal(uid, value)
  await done((await store('outbox', 'readwrite')).put({ id, uid, created, ...sealed } satisfies Boxed))
}

export async function boxAll<T>(uid: number): Promise<{ id: string; created: number; value: T }[]> {
  if ((await owner()) !== uid) return []
  const rows = await done((await store('outbox')).getAll()) as Boxed[]
  const out: { id: string; created: number; value: T }[] = []
  for (const row of rows) {
    if (row.uid !== uid) continue
    try { out.push({ id: row.id, created: row.created, value: await open<T>(uid, row) }) } catch { /* sealed with an old key: unreadable */ }
  }
  return out.sort((a, b) => a.created - b.created)
}

export async function boxDelete(id: string): Promise<void> {
  await done((await store('outbox', 'readwrite')).delete(id))
}
