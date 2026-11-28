import { test as base, expect, chromium, type Browser } from '@playwright/test'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

// The suite is entirely isolated: no real customer accounts or live services.
const dist = fileURLToPath(new URL('../dist/', import.meta.url))
export const origin = 'https://hub.pocket.test'
const user = { id: 7, name: 'Alex', email: 'alex@example.test', role: 'member', created_at: '2026-01-01' }
const tiles = ['notes', 'tasks', 'kitchen', 'habits', 'bookshelf', 'podcasts'].map((type, i) => ({ key: `${type}-${i}`, id: i, type, name: `Pocket ${type.charAt(0).toUpperCase() + type.slice(1)}`, pocket: true, status: 'ok', group: 'Pocket', icon: `/icons/pocket-${type}.svg`, url: `https://${type}.pocket.test/`, open_url: `https://${type}.pocket.test/` }))
export const test = base.extend<{ harness: { prefs: Record<string, any>; saveFails: boolean; userId: number; apps: typeof tiles; activity: { events: any[]; scope: string }; daily: any; dailyFails: boolean; captures: any[]; passes: any[]; signedOut: boolean } }>({
  browser: [async ({}, use) => {
    let browser: Browser
    if (process.env.PLAYWRIGHT_CDP_URL) browser = await chromium.connectOverCDP(process.env.PLAYWRIGHT_CDP_URL)
    else browser = await chromium.launch()
    await use(browser)
    await browser.close()
  }, { scope: 'worker' }],
  harness: async ({ context }, use) => {
    const state = { prefs: {} as Record<string, any>, saveFails: false, userId: 7, apps: [...tiles], activity: { events: [] as any[], scope: 'mine' }, daily: { date: '2026-10-21', refreshed_at: new Date().toISOString(), sources: [], more: [], destinations: [{ app_key: 'tasks-1', kind: 'tasks', name: 'Pocket Tasks', capture_kind: 'task', label: 'Task', fields: ['title', 'due'] }, { app_key: 'notes-0', kind: 'notes', name: 'Pocket Notes', capture_kind: 'note', label: 'Note', fields: ['title'] }] } as any, dailyFails: false, captures: [] as any[], passes: [] as any[], signedOut: false }
    await context.route('**/*', async route => {
      const request = route.request(), url = new URL(request.url())
      if (url.origin !== origin) return route.fulfill({ contentType: 'text/html', body: `<html><body><h1>${url.hostname}</h1><label>Draft <input aria-label="Draft"></label><script>window.bootId = Math.random()</script></body></html>` })
      if (url.pathname === '/api/v1/auth/status') return route.fulfill({ json: { user: state.signedOut ? null : { ...user, id: state.userId }, authenticated: !state.signedOut, needs_setup: false, oidc: true } })
      if (url.pathname === '/api/v1/auth/logout') { state.signedOut = true; return route.fulfill({ status: 204, body: '' }) }
      if (url.pathname === '/api/v1/system') return route.fulfill({ json: { version: '0.5.0', uptime_s: 120, core: { configured: true, registered: true, public_url: 'https://core.pocket.test' } } })
      if (url.pathname === '/api/v1/auth/me') return route.fulfill({ json: { core_linked: true } })
      if (url.pathname === '/api/v1/launcher') return route.fulfill({ json: { core: 'ok', me: { ...user, id: state.userId }, prefs: state.prefs, apps: state.apps, box: { name: 'Pocket Box', apps_up: 6, apps_checked: 6 }, refresh_seconds: 45 } })
      if (url.pathname === '/api/v1/daily') return state.dailyFails ? route.fulfill({ status: 503, json: { error: 'Unavailable' } }) : route.fulfill({ json: state.daily })
      if (url.pathname === '/api/v1/capture') { const body = request.postDataJSON(); state.captures.push(body); return route.fulfill({ status: 201, json: { status: 'saved', app_key: body.app_key, kind: body.kind, id: 123 } }) }
      if (url.pathname === '/api/v1/passes') return route.fulfill({ json: { passes: state.passes } })
      if (url.pathname === '/api/v1/activity') return route.fulfill({ json: state.activity })
      if (url.pathname === '/api/v1/prefs') {
        if (request.method() === 'PUT') {
          if (state.saveFails) return route.fulfill({ status: 503, json: { error: 'offline' } })
          state.prefs = request.postDataJSON()
        }
        return route.fulfill({ json: state.prefs })
      }
      if (url.pathname.startsWith('/api/')) return route.fulfill({ json: {} })
      const file = path.join(dist, url.pathname === '/' || !path.extname(url.pathname) ? 'index.html' : url.pathname)
      const types: Record<string, string> = { '.html': 'text/html', '.js': 'application/javascript', '.css': 'text/css', '.svg': 'image/svg+xml', '.png': 'image/png' }
      try { await route.fulfill({ body: await readFile(file), contentType: types[path.extname(file)] || 'application/octet-stream' }) }
      catch { await route.fulfill({ status: 404, body: 'Not found' }) }
    })
    await use(state)
  },
})


export { expect }
