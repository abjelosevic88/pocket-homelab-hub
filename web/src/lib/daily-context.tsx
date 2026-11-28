import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useApp } from './app-context'
import { api, unreachable, V1 } from './api'
import { recall, remember } from './vault'
import { homeWidgets } from './widgets'
import type { Tile } from './types'

// kind is the app's type in Core ("tasks"); what an app shows and keeps comes
// from its manifest, so nothing here names an app.
// app_url is set for an app Pocket Core lets Hub use for the person that is
// not on their launcher list: there is no tile to open, so it carries its address.
export type DailyApp = { app_key: string; kind: string; name: string; icon?: string; app_url?: string }
export type DailyItem = { id: number; ref?: string; title: string; detail?: string; done?: boolean; url?: string }
export type Figure = { label: string; value: string }
// One thing a quick line can become in one app: capture_kind is the app's word for it.
export type Destination = DailyApp & { capture_kind: string; label: string; what?: string; fields: string[] }
export type DailySource = DailyApp & { title?: string; what?: string; state: 'ready' | 'unavailable'; message?: string; line?: string; url?: string; items: DailyItem[]; metrics: { label: string; value: number }[]; figures?: Figure[] }
// An app with a widget that was not asked this time: it waits its turn (the server asks a bounded
// number per refresh), or Pocket Core does not let Hub read it for this person (off says why).
export type DailyOffer = DailyApp & { title?: string; what?: string; off?: string }
export type Daily = { date: string; refreshed_at: string; sources: DailySource[]; more?: DailyOffer[]; destinations: Destination[] }
// The numbers as the app worded them ("4 of 6"); metrics holds only the whole numbers.
export const figuresOf = (s: DailySource): Figure[] => s.figures ?? s.metrics.map(m => ({ label: m.label, value: String(m.value) }))
export const localDay = () => { const d = new Date(); return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}` }
// refreshApps asks only these apps' widgets again (their slugs), after a live event.
// savedAt: data is the copy kept on this device from then (Hub could not be reached); null when fresh.
type DailyCtx = { data: Daily | null; loading: boolean; error: boolean; savedAt: number | null; refresh: () => Promise<void>; refreshApps: (kinds: string[]) => Promise<void> }
const DailyContext = createContext<DailyCtx>({ data: null, loading: false, error: false, savedAt: null, refresh: async () => {}, refreshApps: async () => {} })
export const useDaily = () => useContext(DailyContext)
// The launcher tile behind an app of the day, and how to open the app. An app
// that is not on the launcher list gets a stand-in tile (for its icon and
// name) and opens in a new browser tab, at its own address.
export function useDailyApps() {
  const { allTiles, open } = useApp()
  return useMemo(() => {
    const listed = (app: DailyApp | undefined) => app && allTiles.find(t => t.key === app.app_key)
    const tileOf = (app: DailyApp | undefined): Tile | undefined => listed(app) || (app?.app_url ? { key: app.app_key, id: 0, type: app.kind, name: app.name, group: 'Pocket', url: app.app_url, open_url: app.app_url, icon: app.icon || '', pocket: true, status: '' } : undefined)
    const openApp = (app: DailyApp | undefined, at?: string) => {
      const tile = listed(app)
      if (tile) open(tile, at)
      else if (app?.app_url) window.open(at || app.app_url, '_blank', 'noopener')
    }
    return { tileOf, openApp }
  }, [allTiles, open])
}
export const capture = (kind?: string) => window.dispatchEvent(new CustomEvent('hub:capture', { detail: { kind } }))
export function DailyProvider({ children }: { children: ReactNode }) {
  const { launcher, prefs, user } = useApp()
  const uid = user?.id || 0
  // The apps whose widget is on Home are asked first, however many apps have one.
  const want = useMemo(() => [...new Set(homeWidgets(prefs.home_widgets).flatMap(w => w.kind === 'app' && w.config.appKey ? [w.config.appKey] : []))].sort().join(','), [prefs.home_widgets])
  const [data, setData] = useState<Daily | null>(null), [loading, setLoading] = useState(false), [error, setError] = useState(false)
  const [savedAt, setSavedAt] = useState<number | null>(null)
  const shown = useRef<Daily | null>(null)
  shown.current = data
  const busy = useRef(false), alive = useRef(true), again = useRef(false), latest = useRef<() => Promise<void>>(async () => {})
  useEffect(() => { alive.current = true; return () => { alive.current = false } }, [])
  const refresh = useCallback(async () => {
    if (busy.current) { again.current = true; return }
    busy.current = true; setLoading(true)
    try {
      const value = await api.get<Daily>(`${V1}/daily?date=${localDay()}${want ? `&want=${encodeURIComponent(want)}` : ''}`)
      if (!Array.isArray(value.sources) || !Array.isArray(value.destinations)) throw Error('Unsupported daily response')
      if (alive.current) { setData(value); setError(false); setSavedAt(null) }
      if (uid) void remember(uid, 'daily', value)
    } catch (err) {
      if (!alive.current) return
      // Without Hub, the last day this device saw stays up, marked with its time.
      const kept = unreachable(err) && uid ? (shown.current ? null : await recall<Daily>(uid, 'daily')) : null
      if (unreachable(err) && (shown.current || kept)) {
        if (kept) { setData(kept.value); setSavedAt(kept.at) } else setSavedAt(at => at ?? Date.now())
        setError(false)
      } else { setError(true); setData(null); setSavedAt(null) }
    }
    finally {
      busy.current = false; if (alive.current) setLoading(false)
      // Something changed while this was on its way (a widget was added): ask once more.
      if (again.current) { again.current = false; if (alive.current) void latest.current() }
    }
  }, [want, uid])
  latest.current = refresh
  // Just the apps that changed: their new widgets take the place of the old ones.
  // While a full refresh is on its way, it is asked once more instead.
  const refreshApps = useCallback(async (kinds: string[]) => {
    if (!kinds.length) return
    if (busy.current) { again.current = true; return }
    try {
      const value = await api.get<Daily>(`${V1}/daily?date=${localDay()}&only=${encodeURIComponent(kinds.join(','))}`)
      if (!Array.isArray(value.sources) || !alive.current) return
      setData(d => {
        if (!d || d.date !== value.date) return d
        const fresh = new Map(value.sources.map(s => [s.app_key, s]))
        return { ...d, sources: d.sources.map(s => fresh.get(s.app_key) || s), refreshed_at: value.refreshed_at }
      })
    } catch { /* the next full refresh tries again */ }
  }, [])
  // Open with the copy kept on this device while the real day loads.
  useEffect(() => {
    if (!uid || launcher?.core !== 'ok') return
    let on = true
    void recall<Daily>(uid, 'daily').then(kept => { if (on && kept && !shown.current) { setData(kept.value); setSavedAt(kept.at) } })
    return () => { on = false }
  }, [uid, launcher?.core])
  useEffect(() => {
    if (launcher?.core !== 'ok') { setData(null); return }
    void refresh()
    const tick = () => { if (document.visibilityState === 'visible') void refresh() }
    const timer = window.setInterval(tick, 60000)
    document.addEventListener('visibilitychange', tick)
    return () => { window.clearInterval(timer); document.removeEventListener('visibilitychange', tick) }
  }, [launcher?.core, refresh])
  return <DailyContext.Provider value={{ data, loading, error, savedAt, refresh, refreshApps }}>{children}</DailyContext.Provider>
}
