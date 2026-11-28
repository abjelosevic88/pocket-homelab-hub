import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useLocation } from 'react-router-dom'
import { useApp } from './app-context'
import { useDaily } from './daily-context'
import { V1 } from './api'
import type { Activity, CoreEvent, Tile } from './types'

// Live: the server passes on each of the person's own events from Pocket Core
// as it happens (GET /api/v1/live, Server-Sent Events). For an event from app X:
// X's widget is asked again (once for a burst), X's icon gets a dot until the
// person opens X, and an open activity feed shows it. Without a live stream
// (signed in without Pocket Core, or Core can't be followed) everything keeps
// polling as before. Badges are static: no animation, nothing on a timer.
//
// Apps open in a tab hear about their own events, and can set their own count:
//   Hub → app   postMessage({ type: 'pocket-hub:event', event: { id, topic, subject, created_at } }, appOrigin)
//   app → Hub   window.parent.postMessage({ type: 'pocket-app:report', count: 3 }, hubOrigin)   (0 clears it)
// See docs/widgets.md, "Live events".

export type Badge = { dot?: boolean; count?: number }
type Listener = (e: CoreEvent | null) => void // null: something may have been missed, refresh

type LiveCtx = {
  live: boolean
  badges: Record<string, Badge>
  clear: (key: string) => void
  subscribe: (fn: Listener) => () => void
  registerFrame: (key: string, frame: HTMLIFrameElement | null) => void
}

const Live = createContext<LiveCtx>({ live: false, badges: {}, clear: () => {}, subscribe: () => () => {}, registerFrame: () => {} })
export const useLive = () => useContext(Live)

// useLiveEvents calls fn for each live event, and with null when the page
// should refresh once (it may have missed some).
export function useLiveEvents(fn: Listener) {
  const { subscribe } = useLive()
  const ref = useRef(fn)
  ref.current = fn
  useEffect(() => subscribe(e => ref.current(e)), [subscribe])
}

const REFRESH_DELAY = 1500 // a burst of events in one app asks its widget once

// tileOfEvent is the launcher entry of the app an event came from.
export function tileOfEvent(tiles: Tile[], e: CoreEvent): Tile | undefined {
  const app = e.source || e.topic.split('.')[0]
  return tiles.find(t => t.slug === app) || tiles.find(t => t.pocket && t.type === app)
}

const originOf = (address: string) => { try { return new URL(address).origin } catch { return '' } }

export function LiveProvider({ children }: { children: ReactNode }) {
  const { allTiles, launcher, user } = useApp()
  const { refreshApps, refresh } = useDaily()
  const loc = useLocation()
  const [live, setLive] = useState(false)
  const [badges, setBadges] = useState<Record<string, Badge>>({})
  const listeners = useRef(new Set<Listener>())
  const frames = useRef(new Map<string, HTMLIFrameElement>())
  const pending = useRef(new Set<string>())
  const timer = useRef<number | undefined>(undefined)
  // The latest of everything the stream's handlers read, without reopening it.
  const now = useRef({ allTiles, path: loc.pathname, refreshApps, refresh })
  now.current = { allTiles, path: loc.pathname, refreshApps, refresh }

  const clear = useCallback((key: string) => setBadges(b => {
    if (!b[key]?.dot) return b
    const next = { ...b, [key]: { ...b[key], dot: false } }
    if (!next[key].count) delete next[key]
    return next
  }), [])
  const subscribe = useCallback((fn: Listener) => { listeners.current.add(fn); return () => { listeners.current.delete(fn) } }, [])
  const registerFrame = useCallback((key: string, frame: HTMLIFrameElement | null) => { if (frame) frames.current.set(key, frame); else frames.current.delete(key) }, [])

  // Opening an app clears its dot; so does being on it.
  useEffect(() => {
    const onLaunch = (e: Event) => clear(String((e as CustomEvent).detail))
    window.addEventListener('hub:launch', onLaunch)
    return () => window.removeEventListener('hub:launch', onLaunch)
  }, [clear])
  const current = loc.pathname.startsWith('/app/') ? safeDecode(loc.pathname.slice(5)) : ''
  useEffect(() => {
    if (!current) return
    clear(current)
    const onShow = () => { if (document.visibilityState === 'visible') clear(current) }
    document.addEventListener('visibilitychange', onShow)
    return () => document.removeEventListener('visibilitychange', onShow)
  }, [current, clear])

  // An app open in a tab may set its own count (pocketApp.report({ count })).
  useEffect(() => {
    const onMessage = (e: MessageEvent) => {
      const data = e.data as { type?: unknown; count?: unknown } | null
      if (!data || data.type !== 'pocket-app:report' || data.count === undefined) return
      for (const [key, frame] of frames.current) {
        if (frame.contentWindow !== e.source) continue
        const tile = now.current.allTiles.find(t => t.key === key)
        if (!tile || originOf(frame.src) !== e.origin) return
        const count = Math.max(0, Math.min(9999, Math.floor(Number(data.count) || 0)))
        setBadges(b => {
          const next = { ...b, [key]: { ...b[key], count } }
          if (!count && !next[key].dot) delete next[key]
          return next
        })
        return
      }
    }
    window.addEventListener('message', onMessage)
    return () => window.removeEventListener('message', onMessage)
  }, [])

  const signedIn = !!user && launcher?.core === 'ok'
  useEffect(() => {
    if (!signedIn || typeof EventSource === 'undefined') return
    const flush = () => {
      timer.current = undefined
      if (document.visibilityState !== 'visible') return // Daily refreshes everything when the page is back
      const kinds = [...pending.current]
      pending.current.clear()
      if (kinds.length) void now.current.refreshApps(kinds)
    }
    const source = new EventSource(`${V1}/live`)
    source.onmessage = msg => {
      let e: CoreEvent
      try { e = JSON.parse(msg.data) } catch { return }
      if (!e || typeof e.topic !== 'string') return
      const tile = tileOfEvent(now.current.allTiles, e)
      if (tile) {
        const kind = tile.slug || tile.type
        pending.current.add(kind)
        if (timer.current === undefined) timer.current = window.setTimeout(flush, REFRESH_DELAY)
        const looking = now.current.path === `/app/${encodeURIComponent(tile.key)}` && document.visibilityState === 'visible'
        if (!looking) setBadges(b => b[tile.key]?.dot ? b : { ...b, [tile.key]: { ...b[tile.key], dot: true } })
        const frame = frames.current.get(tile.key), origin = frame && originOf(frame.src)
        if (frame?.contentWindow && origin) frame.contentWindow.postMessage({ type: 'pocket-hub:event', event: { id: e.id, topic: e.topic, subject: e.subject, created_at: e.created_at } }, origin)
      }
      for (const fn of listeners.current) fn(e)
    }
    source.addEventListener('status', msg => { try { setLive(!!JSON.parse((msg as MessageEvent).data).live) } catch { /* ignore */ } })
    source.addEventListener('resync', () => {
      void now.current.refresh()
      for (const fn of listeners.current) fn(null)
    })
    // A closed stream (204: no live stream for this account) stays closed; the
    // browser retries a dropped one by itself.
    source.onerror = () => { if (source.readyState === EventSource.CLOSED) setLive(false) }
    return () => { source.close(); setLive(false); if (timer.current !== undefined) window.clearTimeout(timer.current); timer.current = undefined; pending.current.clear() }
  }, [signedIn])

  // Badges of apps no longer on the list go.
  useEffect(() => {
    setBadges(b => {
      const keys = Object.keys(b).filter(k => !allTiles.some(t => t.key === k))
      if (!keys.length) return b
      const next = { ...b }
      for (const k of keys) delete next[k]
      return next
    })
  }, [allTiles])

  const value = useMemo(() => ({ live, badges, clear, subscribe, registerFrame }), [live, badges, clear, subscribe, registerFrame])
  return <Live.Provider value={value}>{children}</Live.Provider>
}

function safeDecode(s: string) { try { return decodeURIComponent(s) } catch { return s } }

// LiveBadge is the dot (or the app's own count) on an app's icon.
export function LiveBadge({ tileKey }: { tileKey: string }) {
  const b = useLive().badges[tileKey]
  if (!b || (!b.dot && !b.count)) return null
  if (b.count) return <span className="live-badge count" aria-label={`${b.count} new`}>{b.count > 99 ? '99+' : b.count}</span>
  return <span className="live-badge" aria-label="Something new" />
}

// addLiveEvent puts a live event at the top of an activity feed, the way the
// server lists them: newest first, no repeats, the same thing twice in a row once.
export function addLiveEvent(a: Activity | null, e: CoreEvent): Activity | null {
  if (!a || a.events.some(x => x.id === e.id)) return a
  const top = a.events[0]
  const rest = top && top.topic === e.topic && top.subject === e.subject ? a.events.slice(1) : a.events
  return { ...a, events: [{ ...e, payload: e.payload || {} }, ...rest].slice(0, 100) }
}
