import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from 'react'
import { api, unreachable, V1 } from './api'
import { recall, remember } from './vault'

// Tickets and boarding passes coming up, with their barcodes, from the apps
// that keep them (Pocket Wallet), through Hub. The last answer is kept on the
// device, encrypted, so a pass opens at the gate without a connection.
export type Pass = {
  app: string; app_name: string; id: string; kind: string; kind_label?: string; name: string; issuer?: string
  starts_at?: string; ends_at?: string; venue?: string; destination?: string; seat?: string; gate?: string; ref?: string; holder?: string
  color?: string; code_format?: string; code?: string; url?: string
}
type Passes = { passes: Pass[]; off?: { app: string; name: string; off: string }[] }
type Ctx = { passes: Pass[]; off: Passes['off']; savedAt: number | null; refresh: () => Promise<void> }

const PassesContext = createContext<Ctx>({ passes: [], off: [], savedAt: null, refresh: async () => {} })
export const usePasses = () => useContext(PassesContext)

const EVERY = 15 * 60_000

// over: the pass is behind us (as Wallet says it: a day-only pass lasts the
// day, a timed one without an end two hours).
export function passOver(p: Pass, now = new Date()): boolean {
  const end = p.ends_at || p.starts_at
  if (!end) return false
  if (end.length === 10) return end < localDate(now)
  const t = new Date(end)
  if (Number.isNaN(t.getTime())) return false
  return t.getTime() + (p.ends_at ? 0 : 2 * 3600_000) < now.getTime()
}
const localDate = (d: Date) => `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`

export function PassesProvider({ uid, children }: { uid: number; children: ReactNode }) {
  const [data, setData] = useState<Passes>({ passes: [] })
  const [savedAt, setSavedAt] = useState<number | null>(null)
  const loaded = useRef(false)
  const refresh = useCallback(async () => {
    try {
      const value = await api.get<Passes>(`${V1}/passes`)
      if (!Array.isArray(value.passes)) return
      loaded.current = true
      setData(value); setSavedAt(null)
      if (uid) void remember(uid, 'passes', value)
    } catch (err) {
      if (!unreachable(err) || loaded.current || !uid) return
      const kept = await recall<Passes>(uid, 'passes')
      if (kept && !loaded.current) { setData(kept.value); setSavedAt(kept.at) }
    }
  }, [uid])
  useEffect(() => {
    if (!uid) return
    let on = true
    void recall<Passes>(uid, 'passes').then(kept => { if (on && kept && !loaded.current) { setData(kept.value); setSavedAt(kept.at) } })
    void refresh()
    const timer = window.setInterval(() => { if (document.visibilityState === 'visible') void refresh() }, EVERY)
    const back = () => { void refresh() }
    window.addEventListener('online', back)
    return () => { on = false; window.clearInterval(timer); window.removeEventListener('online', back) }
  }, [uid, refresh])
  const passes = data.passes.filter(p => !passOver(p))
  return <PassesContext.Provider value={{ passes, off: data.off, savedAt, refresh }}>{children}</PassesContext.Provider>
}
