import { readFileSync } from 'node:fs'
import { createServer } from 'node:https'
import { expect, test } from '@playwright/test'
import { WebSocketServer } from 'ws'
import { KnotUser } from './knot'
import { logIn, saveKey } from './users'

type Event = { type: string; doc_id: string; kind: string; at: string; workspace_id: string }

/** Starts a receiver that accepts only connections with the given token. */
function receive(token: string) {
  const events: Event[] = []
  const greetings = new Set<string>()
  const server = new WebSocketServer({ port: 9000 })
  // Other tests use this address too, but with other tokens.
  server.on('connection', (socket, request) => {
    if (request.headers.authorization !== `Bearer ${token}`) return socket.close()
    socket.on('message', (data) => {
      const message = JSON.parse(data.toString())
      if (message.type === 'hello') greetings.add(message.instance_id)
      else events.push(message)
    })
  })
  const stop = () =>
    new Promise((done) => {
      server.close(done)
      for (const client of server.clients) client.terminate()
    })
  return { events, greetings, stop }
}

test('an edit in Knot reaches the receiver once', async ({ page }) => {
  // Knot may need up to 30 seconds to notice that demux has started.
  test.setTimeout(90_000)
  const { events, greetings, stop } = receive('forwarding-test')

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
  await stop()
})

test('a receiver with a certificate of a private CA is trusted', async ({ page }) => {
  const https = createServer({ cert: readFileSync('/tls/tls.crt'), key: readFileSync('/tls/tls.key') }).listen(9443)
  const server = new WebSocketServer({ server: https })
  const owner = await KnotUser.owner()
  await owner.createPage('Private CA')
  await logIn(page, 'dave')
  await saveKey(page, await owner.createKey('read'))
  await expect(page.getByText('A key is stored.')).toBeVisible()
  await page.getByRole('link', { name: 'knot-demux' }).click()
  await page.getByLabel('Tenant name').fill('Certificates')
  await page.getByRole('button', { name: 'Create tenant' }).click()
  await page.getByRole('button', { name: 'Add sink' }).click()
  await page.getByLabel('Name', { exact: true }).fill('Secure')
  await page.getByLabel('URL').fill('wss://receiver:9443')
  await page.getByRole('button', { name: 'Create sink' }).click()
  await page.getByRole('listitem').filter({ hasText: 'Secure' }).getByRole('link', { name: 'Pages' }).click()
  await page.getByLabel('Follow Private CA').selectOption('This page')
  await expect(page.getByRole('button', { name: 'Remove Private CA' })).toBeVisible()
  await page.getByRole('link', { name: 'Back to the tenant' }).click()
  await expect(page.getByText('Connected', { exact: true })).toBeVisible({ timeout: 15_000 })

  await page.getByRole('button', { name: 'Delete tenant' }).click()
  await page.getByRole('button', { name: 'Delete Certificates' }).click()
  await expect(page.getByRole('heading', { name: 'Your tenants' })).toBeVisible()
  for (const client of server.clients) client.terminate()
  https.close()
})

test('a subtree is followed through moves, the archive and deletion', async ({ page }) => {
  test.setTimeout(90_000)
  const { events, stop } = receive('subtree-test')
  const owner = await KnotUser.owner()
  const root = await owner.createPage('Subtree root')
  const outside = await owner.createPage('Outside')
  await logIn(page, 'dave')
  await saveKey(page, await owner.createKey('read'))
  await expect(page.getByText('A key is stored.')).toBeVisible()
  await page.getByRole('link', { name: 'knot-demux' }).click()
  await page.getByLabel('Tenant name').fill('Subtrees')
  await page.getByRole('button', { name: 'Create tenant' }).click()
  await page.getByRole('button', { name: 'Add sink' }).click()
  await page.getByLabel('Name', { exact: true }).fill('Subtree')
  await page.getByLabel('URL').fill('ws://receiver:9000')
  await page.getByLabel('Token', { exact: true }).fill('subtree-test')
  await page.getByRole('button', { name: 'Create sink' }).click()
  await page.getByRole('listitem').filter({ hasText: 'Subtree' }).getByRole('link', { name: 'Pages' }).click()
  await page.getByLabel('Follow Subtree root').selectOption('Page and subpages')
  await expect(page.getByRole('button', { name: 'Remove Subtree root' })).toBeVisible()
  await page.getByRole('link', { name: 'Back to the tenant' }).click()
  await expect(page.getByText('Connected', { exact: true })).toBeVisible({ timeout: 15_000 })
  await expect(async () => {
    await owner.write(root, 'ready')
    await expect.poll(() => events.length, { timeout: 3000 }).toBeGreaterThan(0)
  }).toPass({ timeout: 60_000 })
  await page.waitForTimeout(2500)
  events.length = 0

  /** Waits for the events of a step, and a little longer for any others. */
  const expectEvents = async (...want: [string, string][]) => {
    const got = () => events.map((e) => `${e.kind} ${e.doc_id}`).sort()
    const wanted = want.map(([kind, id]) => `${kind} ${id}`).sort()
    await expect.poll(got).toEqual(wanted)
    await page.waitForTimeout(1500)
    expect(got()).toEqual(wanted)
    events.length = 0
  }
  const child = await owner.createPage('Child', root)
  await expectEvents(['created', child])
  const grandchild = await owner.createPage('Grandchild', child)
  await expectEvents(['created', grandchild])

  await owner.move(child, outside)
  await expectEvents(['moved', child])
  await owner.write(grandchild, 'outside')
  await expectEvents()
  await owner.move(child, root)
  await expectEvents(['moved', child])
  await owner.write(grandchild, 'inside')
  await expectEvents(['content', grandchild])

  await owner.archive(child)
  await expectEvents(['archived', child], ['archived', grandchild])
  await owner.restore(child)
  await expectEvents(['restored', child], ['restored', grandchild])
  await owner.archive(child)
  await expectEvents(['archived', child], ['archived', grandchild])
  await owner.purge(child)
  await expectEvents(['purged', child], ['purged', grandchild])

  await page.getByRole('button', { name: 'Delete tenant' }).click()
  await page.getByRole('button', { name: 'Delete Subtrees' }).click()
  await expect(page.getByRole('heading', { name: 'Your tenants' })).toBeVisible()
  await stop()
})
