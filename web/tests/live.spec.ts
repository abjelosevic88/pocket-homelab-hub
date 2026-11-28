import { test, expect, origin } from './fixtures'

const event = { id: 41, topic: 'tasks.created', source: 'tasks', subject: 'task:7', payload: { user_email: 'alex@example.test', title: 'Dentist at three' }, created_at: new Date().toISOString() }

test('a live event refreshes just that widget, puts a dot on the app and shows in the open feed', async ({ page, harness }) => {
  void harness
  let calls = 0
  const daily: string[] = []
  page.on('request', r => { const u = new URL(r.url()); if (u.pathname === '/api/v1/daily') daily.push(u.search) })
  await page.route('**/api/v1/live', route => {
    calls++
    if (calls > 1) return route.fulfill({ status: 204 })
    return route.fulfill({ contentType: 'text/event-stream', body: `retry: 60000\n\nevent: status\ndata: {"live":true}\n\nid: 41\ndata: ${JSON.stringify(event)}\n\n` })
  })
  await page.goto(origin + '/activity')
  await expect(page.getByText('Dentist at three')).toBeVisible()
  const tasks = page.getByRole('button', { name: 'Open Pocket Tasks' })
  await expect(tasks.getByLabel('Something new')).toBeVisible()
  await expect.poll(() => daily.some(q => q.includes('only=tasks'))).toBe(true)
  expect(daily.filter(q => q.includes('only=')).length).toBe(1)
  await tasks.click()
  await expect(page).toHaveURL(/\/app\/tasks-1$/)
  await expect(tasks.getByLabel('Something new')).toHaveCount(0)
})

test('an app open in a tab can set its own count, and nobody else can', async ({ page, harness }) => {
  void harness
  await page.route('**/api/v1/live', route => route.fulfill({ status: 204 }))
  await page.goto(origin + '/app/notes-0')
  await expect(page.frameLocator('iframe').getByRole('heading')).toHaveText('notes.pocket.test')
  const frame = page.frames().find(f => f.url().includes('notes.pocket.test'))!
  await page.evaluate(() => window.postMessage({ type: 'pocket-app:report', count: 5 }, '*')) // the hub page itself is not an app
  await frame.evaluate(() => window.parent.postMessage({ type: 'pocket-app:report', count: 3 }, '*'))
  const tab = page.locator('.workspace-tabs').getByRole('button', { name: /^Notes/ })
  await expect(tab.getByLabel('3 new')).toBeVisible()
  await expect(page.getByLabel('5 new')).toHaveCount(0)
  await frame.evaluate(() => window.parent.postMessage({ type: 'pocket-app:report', count: 0 }, '*'))
  await expect(tab.getByLabel('3 new')).toHaveCount(0)
})
