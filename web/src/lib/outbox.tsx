import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from 'react'
import { api, ApiError, unreachable, V1 } from './api'
import { boxAll, boxDelete, boxPut } from './vault'

// Captures that could not reach Hub (no network, or Hub or the app did not
// answer) wait here, encrypted on this device, and are sent again on their
// own: when the connection comes back, when Hub opens, and every little while.
// Each keeps the request id it was made with, so sending it again never makes
// a second copy (Hub and the app both answer the same for the same id).
// Any app's quick capture goes through it; nothing here names an app.

export type CaptureBody = { request_id: string; app_key: string; kind: string; title: string; text: string; due: string; date: string }
// waiting: will be sent; failed: the app or Hub said no (the reason is kept);
// unsure: it may have arrived, and sending again could make a copy: check the app.
export type Waiting = { id: string; body: CaptureBody; label: string; app: string; state: 'waiting' | 'failed' | 'unsure'; error?: string; tries: number; next: number; first: number }
type Ctx = { items: Waiting[]; add: (body: CaptureBody, label: string, app: string) => Promise<boolean>; remove: (id: string) => Promise<void>; flush: (now?: boolean) => Promise<void>; sending: boolean }

const OutboxContext = createContext<Ctx>({ items: [], add: async () => false, remove: async () => {}, flush: async () => {}, sending: false })
export const useOutbox = () => useContext(OutboxContext)

const TICK = 15_000
// An in-flight answer (409) that never settles stops being retried after this.
const SETTLE = 10 * 60_000
const backoff = (tries: number) => Math.min(10 * 60_000, TICK * 2 ** Math.max(0, tries - 1))
export const preview = (b: CaptureBody) => (b.title || b.text).split('\n')[0].slice(0, 80)

// sendable: a capture worth sending again later (nothing reached the app, or
// Hub says the same request id is safe to send again).
export function sendable(err: unknown): boolean {
  if (unreachable(err)) return true
  if (!(err instanceof ApiError)) return false
  if (err.data.retry === true) return true
  return err.status >= 500 && !err.data.status
}

// flushOutbox sends what is waiting now (before signing out); nothing when no outbox is open.
let current: ((now?: boolean) => Promise<void>) | null = null
export const flushOutbox = () => current ? current(true) : Promise.resolve()

export function OutboxProvider({ uid, onSent, children }: { uid: number; onSent?: () => void; children: ReactNode }) {
  const [items, setItems] = useState<Waiting[]>([])
  const [sending, setSending] = useState(false)
  const busy = useRef(false)
  const sent = useRef(onSent)
  sent.current = onSent
  const load = useCallback(async () => {
    try { const all = await boxAll<Waiting>(uid); setItems(all.map(r => r.value)); return all.map(r => r.value) } catch { return [] }
  }, [uid])
  const save = async (w: Waiting) => { await boxPut(uid, w.id, w.first, w); setItems(list => list.some(x => x.id === w.id) ? list.map(x => x.id === w.id ? w : x) : [...list, w]) }
  const drop = async (id: string) => { await boxDelete(id); setItems(list => list.filter(x => x.id !== id)) }

  const flush = useCallback(async (now = false) => {
    if (busy.current || !uid) return
    busy.current = true
    const run = async () => {
      let delivered = false
      for (const w of await load()) {
        if (w.state !== 'waiting' || (!now && w.next > Date.now())) continue
        setSending(true)
        try {
          const result = await api.post<{ status: string }>(`${V1}/capture`, w.body)
          if (result?.status !== 'saved') throw new ApiError(502, 'No save confirmation received', { status: 'unknown' })
          await drop(w.id); delivered = true
        } catch (err) {
          const tries = w.tries + 1
          if (err instanceof ApiError && err.status === 401) break // signed out: they wait for the person
          if (sendable(err)) {
            await save({ ...w, tries, next: Date.now() + backoff(tries) })
            if (unreachable(err)) break // no connection: the rest waits too
            continue
          }
          const message = err instanceof Error ? err.message : ''
          if (err instanceof ApiError && err.status === 409 && err.data.status === 'unknown' && Date.now() - w.first < SETTLE) {
            await save({ ...w, tries, next: Date.now() + backoff(tries) }) // still on its way somewhere
          } else if (err instanceof ApiError && err.data.status === 'unknown') {
            await save({ ...w, tries, state: 'unsure', error: `Not sure it arrived. Check ${w.app} before adding it again.` })
          } else {
            await save({ ...w, tries, state: 'failed', error: message || 'It could not be sent.' })
          }
        }
      }
      setSending(false)
      if (delivered) sent.current?.()
    }
    try {
      const locks = (navigator as Navigator & { locks?: LockManager }).locks
      // One tab sends at a time; the request id keeps it safe even without this.
      if (locks) await locks.request('pocket-hub-outbox', run)
      else await run()
    } catch { setSending(false) } finally { busy.current = false }
  }, [uid, load])

  const add = useCallback(async (body: CaptureBody, label: string, app: string) => {
    const now = Date.now()
    const w: Waiting = { id: body.request_id, body, label, app, state: 'waiting', tries: navigator.onLine === false ? 0 : 1, next: now + (navigator.onLine === false ? 0 : TICK), first: now }
    try { await save(w); return true } catch { return false }
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [uid])
  const remove = useCallback(async (id: string) => { try { await drop(id) } catch { /* already gone */ } }, [])

  useEffect(() => { current = flush; return () => { if (current === flush) current = null } }, [flush])
  useEffect(() => {
    void load().then(list => { if (list.some(w => w.state === 'waiting')) void flush(true) })
    const online = () => { void flush(true) }
    const tick = () => { if (document.visibilityState === 'visible' && navigator.onLine !== false) void flush() }
    const timer = window.setInterval(tick, TICK)
    window.addEventListener('online', online)
    document.addEventListener('visibilitychange', tick)
    return () => { window.clearInterval(timer); window.removeEventListener('online', online); document.removeEventListener('visibilitychange', tick) }
  }, [load, flush])

  return <OutboxContext.Provider value={{ items, add, remove, flush, sending }}>{children}</OutboxContext.Provider>
}
