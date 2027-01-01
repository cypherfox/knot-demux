import { expect, test } from '@playwright/test'
import { WebSocketServer } from 'ws'
import { KnotUser } from './knot'
import { logIn, saveKey } from './users'

test('an edit in Knot reaches the receiver once', async ({ page }) => {
  // Knot may need up to 30 seconds to notice that demux has started.
  test.setTimeout(90_000)
  const events: { type: string; doc_id: string; kind: string; at: string; workspace_id: string }[] = []
  const greetings = new Set<string>()
  const receiver = new WebSocketServer({ port: 9000 })
  // Other tests use this address too, but with other tokens.
  receiver.on('connection', (socket, request) => {
    if (request.headers.authorization !== 'Bearer forwarding-test') return socket.close()
    socket.on('message', (data) => {
      const message = JSON.parse(data.toString())
      if (message.type === 'hello') greetings.add(message.instance_id)
      else events.push(message)
    })
  })

  const owner = await KnotUser.owner()
  const followed = await owner.createPage('Followed')
  const ignored = await owner.createPage('Ignored')
  await logIn(page, 'dave')
  await saveKey(page, await owner.createKey('read'))
  await expect(page.getByText('A key is stored.')).toBeVisible()
  await page.getByRole('link', { name: 'knot-demux' }).click()
  await page.getByLabel('Tenant name').fill('Forwarding')
  await page.getByRole('button', { name: 'Create tenant' }).click()
  // Two sinks for the same receiver must not double the events.
  for (const name of ['First', 'Second']) {
    await page.getByRole('button', { name: 'Add sink' }).click()
    await page.getByLabel('Name', { exact: true }).fill(name)
    await page.getByLabel('URL').fill('ws://receiver:9000')
    await page.getByLabel('Token', { exact: true }).fill('forwarding-test')
    await page.getByRole('button', { name: 'Create sink' }).click()
    await page.getByRole('listitem').filter({ hasText: name }).getByRole('link', { name: 'Pages' }).click()
    await page.getByLabel('Follow Followed').selectOption('This page')
    await expect(page.getByRole('button', { name: 'Remove Followed' })).toBeVisible()
    await page.getByRole('link', { name: 'Back to the tenant' }).click()
  }
  await expect(page.getByText('Connected', { exact: true })).toHaveCount(2, { timeout: 15_000 })
  expect(greetings.size).toBe(2) // one per replica of demux

  await expect(async () => {
    await owner.write(ignored, 'ignored')
    await owner.write(followed, 'followed')
    await expect.poll(() => events.length, { timeout: 3000 }).toBeGreaterThan(0)
  }).toPass({ timeout: 60_000 })

  // From here on, nothing is lost: each edit causes exactly one event.
  await page.waitForTimeout(2500)
  events.length = 0
  await owner.write(ignored, 'again')
  await owner.write(followed, 'again')
  await expect.poll(() => events.length).toBe(1)
  await page.waitForTimeout(2000)
  expect(events).toEqual([
    { type: 'page_changed', doc_id: followed, workspace_id: expect.any(String), kind: 'content', at: expect.any(String) },
  ])
  await expect(page.getByText('Last delivery:')).toHaveCount(2, { timeout: 15_000 })

  await page.getByRole('button', { name: 'Delete tenant' }).click()
  await page.getByRole('button', { name: 'Delete Forwarding' }).click()
  await expect(page.getByRole('heading', { name: 'Your tenants' })).toBeVisible()
  receiver.close()
})
