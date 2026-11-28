import { test, expect, origin } from './fixtures'
import type { BrowserContext, Page } from '@playwright/test'

// Without a connection Hub keeps working on the phone: captures wait on the
// device and are sent on their own (never twice), and Home and Today open
// with the last copy, encrypted at rest and thrown away on sign-out.

const tasks = { kind: 'tasks', name: 'Pocket Tasks', app_key: 'tasks-1', state: 'ready', metrics: [{ label: 'Today', value: 3 }], items: [{ id: 1, title: 'Call the plumber', detail: '2026-10-21' }] }
const svg = 'data:image/svg+xml;base64,' + Buffer.from('<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10"><rect width="10" height="10"/></svg>').toString('base64')
const flight = { app: 'wallet', app_name: 'Pocket Wallet', id: '12', kind: 'boarding', kind_label: 'Boarding pass', name: 'Flight to Vienna', starts_at: '2099-11-29T07:15', venue: 'SJJ', destination: 'VIE', seat: '12A', ref: 'KX9PQ2', code_format: 'qr', code: svg, url: 'https://wallet.pocket.test/cards/12' }

// cut makes every API call fail as without a network; the app's own files still load.
async function cut(context: BrowserContext) {
  await context.route('**/api/**', route => route.abort('internetdisconnected'))
}
async function mend(context: BrowserContext) {
  await context.unroute('**/api/**')
}
// An app that keeps one item per request id, as the contract asks; down while `down` is true.
function captureApp(context: BrowserContext, opts: { down: () => boolean | 'retry' | 'refuse' }) {
  const seen: any[] = [], kept = new Map<string, number>()
  return context.route('**/api/v1/capture', async route => {
    const body = route.request().postDataJSON(); seen.push(body)
    const down = opts.down()
    if (down === true) return route.abort('internetdisconnected')
    if (down === 'retry') return route.fulfill({ status: 502, json: { status: 'unknown', retry: true, app_key: body.app_key, error: 'The app did not confirm this capture.' } })
    if (down === 'refuse') return route.fulfill({ status: 400, json: { status: 'failed', app_key: body.app_key, error: 'The list is full' } })
    if (!kept.has(body.request_id)) kept.set(body.request_id, kept.size + 1)
    return route.fulfill({ status: 201, json: { status: 'saved', app_key: body.app_key, kind: body.kind, id: kept.get(body.request_id) } })
  }).then(() => ({ seen, kept }))
}
const online = (page: Page) => page.evaluate(() => window.dispatchEvent(new Event('online')))
async function addTask(page: Page, title: string) {
  await page.getByRole('button', { name: 'Quick capture', exact: true }).click()
  await page.getByLabel('Task title').fill(title)
  await page.getByRole('button', { name: 'Save task', exact: true }).click()
}
// raw reads what IndexedDB holds, as anyone with the disk would see it.
const raw = (page: Page) => page.evaluate(() => new Promise<{ owner: any; data: any[]; outbox: any[] }>((resolve, reject) => {
  const req = indexedDB.open('pocket-hub-offline')
  req.onerror = () => reject(req.error)
  req.onsuccess = () => {
    const db = req.result, tx = db.transaction(['meta', 'data', 'outbox'])
    const out: any = {}
    const get = (name: string, r: IDBRequest) => { r.onsuccess = () => { out[name] = r.result } }
    get('owner', tx.objectStore('meta').get('owner')); get('data', tx.objectStore('data').getAll()); get('outbox', tx.objectStore('outbox').getAll())
    tx.oncomplete = () => {
      const text = (b: any) => b?.data ? new TextDecoder('latin1').decode(b.data) : ''
      resolve({ owner: out.owner ? { uid: out.owner.uid, extractable: out.owner.key?.extractable, algorithm: out.owner.key?.algorithm?.name } : null, data: (out.data || []).map((r: any) => ({ name: r.name, uid: r.uid, text: text(r) })), outbox: (out.outbox || []).map((r: any) => ({ id: r.id, text: text(r) })) })
      db.close()
    }
  }
}))

test('a capture without a connection waits on the device and is sent once when the connection is back', async ({ page, context, harness }) => {
  let down = true
  const app = await captureApp(context, { down: () => down })
  await page.goto(origin)
  await addTask(page, 'Buy stamps')
  await expect(page.getByRole('dialog')).toContainText('kept on this device')
  await expect(page.getByRole('dialog')).toContainText('It goes to Pocket Tasks when you’re online')
  await page.getByRole('button', { name: 'Close' }).first().click()
  await expect(page.getByRole('button', { name: '1 waiting to send' })).toBeVisible()
  // Encrypted at rest: the words are not readable in the browser's storage.
  const stored = await raw(page)
  expect(stored.outbox).toHaveLength(1)
  expect(stored.outbox[0].text).not.toContain('Buy stamps')
  // Still down: trying again keeps it waiting under the same request id.
  await online(page)
  await expect.poll(() => app.seen.length).toBe(2)
  await expect(page.getByRole('button', { name: '1 waiting to send' })).toBeVisible()
  down = false
  await online(page)
  await expect(page.getByRole('button', { name: '1 waiting to send' })).toHaveCount(0)
  expect(new Set(app.seen.map(b => b.request_id)).size).toBe(1)
  expect(app.kept.size).toBe(1)
  expect(app.seen.at(-1)).toMatchObject({ app_key: 'tasks-1', kind: 'task', title: 'Buy stamps' })
  // Sending again later (another tab, a reload) changes nothing: the app keeps one.
  await online(page)
  await page.waitForTimeout(300)
  expect(app.kept.size).toBe(1)
  expect((await raw(page)).outbox).toHaveLength(0)
})

test('the browser saying it is offline keeps the capture without trying, and it survives a reload', async ({ page, context, harness }) => {
  let down: boolean | 'retry' = true
  const app = await captureApp(context, { down: () => down })
  await page.goto(origin)
  await context.setOffline(true)
  await addTask(page, 'Water the plants')
  await expect(page.getByRole('dialog')).toContainText('kept on this device')
  expect(app.seen).toHaveLength(0)
  await context.setOffline(false)
  // Hub answers but the app did not confirm: safe to send again, so it keeps waiting.
  down = 'retry'
  await online(page)
  await expect.poll(() => app.seen.length).toBe(1)
  await page.reload()
  await expect(page.getByRole('button', { name: '1 waiting to send' })).toBeVisible()
  down = false
  await page.reload()
  await expect.poll(() => app.kept.size).toBe(1)
  await expect(page.getByRole('button', { name: '1 waiting to send' })).toHaveCount(0)
  expect(new Set(app.seen.map(b => b.request_id)).size).toBe(1)
})

test('any app\'s quick capture waits the same way: a Money expense typed offline', async ({ page, context, harness }) => {
  harness.apps.push({ key: 'money-9', id: 9, type: 'money', name: 'Pocket Money', pocket: true, status: 'ok', group: 'Pocket', icon: '/icons/pocket-notes.svg', url: 'https://money.pocket.test/', open_url: 'https://money.pocket.test/' } as any)
  harness.daily.destinations.push({ app_key: 'money-9', kind: 'money', name: 'Pocket Money', capture_kind: 'expense', label: 'Expense', what: 'A new expense on your usual account', fields: ['date'] })
  let down = true
  const app = await captureApp(context, { down: () => down })
  await page.goto(origin)
  await context.setOffline(true)
  await page.getByRole('button', { name: 'Quick capture', exact: true }).click()
  await page.getByLabel('More things to add').selectOption({ label: 'Expense' })
  await page.getByLabel('Your expense').fill('12.50 lunch')
  await page.getByRole('button', { name: 'Save expense', exact: true }).click()
  await expect(page.getByRole('dialog')).toContainText('Expense kept on this device')
  await expect(page.getByRole('dialog')).toContainText('It goes to Pocket Money')
  down = false
  await context.setOffline(false)
  await expect.poll(() => app.kept.size).toBe(1)
  expect(app.seen).toHaveLength(1)
  expect(app.seen[0]).toMatchObject({ app_key: 'money-9', kind: 'expense', text: '12.50 lunch', title: '' })
})

test('a waiting capture the app refuses says why and can be removed', async ({ page, context, harness }) => {
  let down: boolean | 'refuse' = true
  await captureApp(context, { down: () => down })
  await page.goto(origin)
  await addTask(page, 'Too many')
  await page.getByRole('button', { name: 'Close' }).first().click()
  down = 'refuse'
  await online(page)
  await page.getByRole('button', { name: '1 not sent' }).click()
  await expect(page.getByRole('dialog')).toContainText('The list is full')
  await page.getByRole('button', { name: 'Remove' }).click()
  await expect(page.getByRole('button', { name: /not sent|waiting/ })).toHaveCount(0)
})

test('Home and Today open offline with the last copy, marked with its time, and the copy is encrypted', async ({ page, context, harness }) => {
  harness.daily.sources = [tasks]
  await page.goto(origin + '/today')
  await expect(page.getByRole('article', { name: 'Pocket Tasks summary' })).toContainText('Call the plumber')
  await expect(page.locator('.offline-note')).toHaveCount(0)
  await expect.poll(async () => (await raw(page)).data.map(r => r.name).sort().join(',')).toBe('daily,launcher,passes,status')
  const stored = await raw(page)
  expect(stored.owner).toEqual({ uid: 7, extractable: false, algorithm: 'AES-GCM' })
  for (const r of stored.data) { expect(r.text).not.toContain('plumber'); expect(r.text).not.toContain('alex@example.test') }
  await cut(context)
  await page.reload()
  await expect(page.getByRole('article', { name: 'Pocket Tasks summary' })).toContainText('Call the plumber')
  await expect(page.locator('.offline-note')).toContainText(/^Offline · last updated \d{1,2}:\d{2}/)
  // Quick capture still knows where things go, and keeps the line.
  await addTask(page, 'Offline task')
  await expect(page.getByRole('dialog')).toContainText('kept on this device')
  await page.getByRole('button', { name: 'Close' }).first().click()
  await page.getByRole('link', { name: 'Home', exact: true }).first().click()
  await expect(page.getByRole('heading', { level: 1 })).toContainText('Alex')
  // Back online: the real day replaces the copy and the capture is sent.
  await mend(context)
  await online(page)
  await expect(page.locator('.offline-note')).toHaveCount(0)
  await expect.poll(() => harness.captures.length).toBe(1)
  expect(harness.captures[0]).toMatchObject({ title: 'Offline task' })
})

test('signing out throws away the copy and its key; someone else signing in never sees it', async ({ page, context, harness }) => {
  harness.daily.sources = [tasks]
  await page.goto(origin + '/today')
  await expect(page.getByRole('article', { name: 'Pocket Tasks summary' })).toBeVisible()
  await expect.poll(async () => (await raw(page)).data.length).toBe(4)
  await page.getByRole('button', { name: 'Sign out' }).click()
  await expect.poll(async () => { const r = await raw(page); return r.owner === null && r.data.length === 0 && r.outbox.length === 0 }).toBe(true)
  // Someone else on the same browser.
  harness.signedOut = false
  await page.goto(origin + '/today')
  await expect.poll(async () => (await raw(page)).data.length).toBe(4)
  harness.userId = 8
  harness.daily.sources = []
  await page.reload()
  await expect.poll(async () => (await raw(page)).owner?.uid).toBe(8)
  await cut(context)
  await page.reload()
  await expect(page.getByText('Call the plumber')).toHaveCount(0)
})

test('upcoming passes show their barcode, offline too', async ({ page, context, harness }, testInfo) => {
  harness.passes = [flight, { ...flight, id: '9', name: 'Old concert', starts_at: '2020-01-01T20:00' }]
  await page.goto(origin)
  const shelf = page.getByRole('region', { name: 'Passes' })
  await expect(shelf.getByRole('button')).toHaveCount(1)
  await expect(shelf).toContainText('Flight to Vienna')
  await expect(shelf).toContainText('SJJ → VIE')
  await expect.poll(async () => (await raw(page)).data.some(r => r.name === 'passes')).toBe(true)
  expect((await raw(page)).data.find(r => r.name === 'passes')!.text).not.toContain('KX9PQ2')
  await cut(context)
  await page.reload()
  await page.getByRole('region', { name: 'Passes' }).getByRole('button', { name: /Flight to Vienna/ }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.getByRole('img', { name: 'Barcode for Flight to Vienna' })).toHaveAttribute('src', svg)
  await expect(dialog).toContainText('12A')
  await expect(dialog).toContainText('KX9PQ2')
  // No "Open in Wallet" while offline.
  await expect(dialog.getByRole('button', { name: /Open in/ })).toHaveCount(0)
  await page.setViewportSize({ width: 390, height: 844 })
  await page.screenshot({ path: testInfo.outputPath('pass-mobile.png') })
  await page.keyboard.press('Escape')
  await addTask(page, 'At the gate')
  await page.getByRole('button', { name: 'Close' }).first().click()
  await expect(page.getByRole('button', { name: '1 waiting to send' })).toBeVisible()
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  await page.screenshot({ path: testInfo.outputPath('offline-home-mobile.png') })
})

test.describe('the app itself', () => {
  test.use({ serviceWorkers: 'allow' })
  test('opens without a connection once it has been opened, and the network wins again when it is back', async ({ page, context, harness }) => {
    harness.daily.sources = [tasks]
    await page.goto(origin + '/today')
    await page.evaluate(() => navigator.serviceWorker.ready.then(() => true))
    await page.reload()
    await expect.poll(() => page.evaluate(() => !!navigator.serviceWorker.controller)).toBe(true)
    await expect(page.getByRole('article', { name: 'Pocket Tasks summary' })).toBeVisible()
    // Nothing from /api/ is kept by the worker.
    const cached = await page.evaluate(async () => { const out: string[] = []; for (const name of await caches.keys()) for (const r of await (await caches.open(name)).keys()) out.push(new URL(r.url).pathname); return out })
    expect(cached).toContain('/')
    expect(cached.some(p => p.startsWith('/api/'))).toBe(false)
    expect(cached.some(p => p.startsWith('/assets/'))).toBe(true)
    // No network at all: nothing answers, not even the page itself.
    let asked = 0
    const nothing = (route: any) => { asked++; return route.abort('internetdisconnected') }
    await context.route('**/*', nothing)
    await context.setOffline(true)
    await page.reload()
    await expect(page.getByRole('article', { name: 'Pocket Tasks summary' })).toContainText('Call the plumber')
    await expect(page.locator('.offline-note')).toContainText('Offline')
    expect(asked).toBeGreaterThan(0)
    // Back online, a new deploy: the page comes from the network first, so the new version shows.
    await context.setOffline(false)
    await context.unroute('**/*', nothing)
    harness.daily.sources = [{ ...tasks, items: [{ id: 2, title: 'New version day' }] }]
    await page.reload()
    await expect(page.getByRole('article', { name: 'Pocket Tasks summary' })).toContainText('New version day')
    await expect(page.locator('.offline-note')).toHaveCount(0)
  })
})
