import { enableAutoUnmount } from '@vue/test-utils'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { answers, changes, empty, json, open, startBackend } from './testing/backend'

enableAutoUnmount(afterEach)
beforeEach(() => {
  startBackend()
  const docs = { id: 't-docs', name: 'docs', role: 'member' } // plain members manage sinks too
  answers['GET /tenants'] = () => json(200, [docs])
  answers['GET /tenants/t-docs'] = () => json(200, docs)
  answers['GET /tenants/t-docs/members'] = () => json(200, [])
  haveSinks(index)
})
afterEach(() => vi.unstubAllGlobals())

const index = {
  id: 's-1',
  name: 'Search index',
  type: 'knot-websocket',
  url: 'wss://hooks.example.com/knot',
  has_token: true,
  status: { state: 'connected' },
}
const haveSinks = (...sinks: unknown[]) => (answers['GET /tenants/t-docs/sinks'] = () => json(200, sinks))

test('a tenant without sinks explains what they are', async () => {
  haveSinks()
  const { page } = await open('/tenants/t-docs')
  expect(page.text()).toContain('A sink is a receiver')
})

test('the sinks are listed', async () => {
  const { page } = await open('/tenants/t-docs')
  expect(page.text()).toContain('Search index')
  expect(page.text()).toContain('wss://hooks.example.com/knot')
  expect(page.text()).toContain('token stored')
})

test('a sink can be added', async () => {
  const { page, click, submit } = await open('/tenants/t-docs')
  await click('Add sink')
  await page.get('input[aria-label="Name"]').setValue('CI')
  await page.get('input[aria-label="Token"]').setValue('s3cret')
  expect(page.get('input[aria-label="Token"]').attributes('type')).toBe('password')
  answers['POST /tenants/t-docs/sinks'] = () => {
    haveSinks({ ...index, id: 's-2', name: 'CI' })
    return json(201, {})
  }
  await submit('URL', 'wss://ci.example.com')
  expect(changes).toEqual([
    'POST /tenants/t-docs/sinks {"name":"CI","url":"wss://ci.example.com","token":"s3cret","type":"knot-websocket"}',
  ])
  expect(page.find('form input[aria-label="URL"]').exists()).toBe(false) // the form has closed
  expect(page.text()).toContain('CI')
})

test('a refused sink keeps what was entered and shows the reason', async () => {
  answers['POST /tenants/t-docs/sinks'] = () => json(400, { error: 'the host must have a public address' })
  const { page, click, submit } = await open('/tenants/t-docs')
  await click('Add sink')
  await page.get('input[aria-label="Name"]').setValue('CI')
  await submit('URL', 'wss://10.0.0.1')
  expect(page.get('[role=alert]').text()).toBe('The host must have a public address.')
  expect((page.get('input[aria-label="Name"]').element as HTMLInputElement).value).toBe('CI')
  await click('Cancel')
  expect(page.find('[role=alert]').exists()).toBe(false)
})

test('editing leaves the stored token alone unless a new one is entered', async () => {
  const { page, click, submit } = await open('/tenants/t-docs')
  await click('Edit')
  const token = page.get('input[aria-label="Token"]')
  expect((token.element as HTMLInputElement).value).toBe('')
  expect(page.text()).toContain('Leave the token empty to keep the stored one')
  answers['PATCH /tenants/t-docs/sinks/s-1'] = () => json(200, index)
  await submit('Name', 'Index')
  await click('Edit')
  await page.get('input[aria-label="Token"]').setValue('new')
  await submit('Name', 'Index')
  expect(changes).toEqual([
    'PATCH /tenants/t-docs/sinks/s-1 {"name":"Index","url":"wss://hooks.example.com/knot"}',
    'PATCH /tenants/t-docs/sinks/s-1 {"name":"Index","url":"wss://hooks.example.com/knot","token":"new"}',
  ])
})

test('a stored token can be removed', async () => {
  const { page, click, submit } = await open('/tenants/t-docs')
  await click('Edit')
  await page.get('input[type=checkbox]').setValue(true)
  answers['PATCH /tenants/t-docs/sinks/s-1'] = () => json(200, index)
  await submit('Name', 'Index')
  expect(changes[0]).toContain('"token":""')
})

test('deleting a sink needs a confirmation', async () => {
  const { page, click } = await open('/tenants/t-docs')
  await click('Delete')
  expect(changes).toEqual([])
  answers['DELETE /tenants/t-docs/sinks/s-1'] = () => {
    haveSinks()
    return empty()
  }
  await click('Delete Search index')
  expect(changes).toEqual(['DELETE /tenants/t-docs/sinks/s-1'])
  expect(page.text()).not.toContain('Search index')
})

test.each([
  ['connecting', 'Connecting'],
  ['connected', 'Connected'],
  ['partly', 'Partly connected'],
  ['disconnected', 'Not connected'],
])('the state %s is shown', async (state, text) => {
  haveSinks({ ...index, status: { state } })
  const { page } = await open('/tenants/t-docs')
  expect(page.text()).toContain(text)
  expect(page.text()).toContain('Nothing delivered yet')
  expect(page.text()).not.toContain('Last problem')
})

test('the last delivery and the last problem are shown', async () => {
  haveSinks({
    ...index,
    status: {
      state: 'disconnected',
      last_delivery_at: '2026-12-31T10:00:00Z',
      last_error: 'the receiver stopped answering',
      last_error_at: '2026-12-31T11:00:00Z',
    },
  })
  const { page } = await open('/tenants/t-docs')
  expect(page.text()).toMatch(/Last delivery: 31 Dec 2026/)
  expect(page.text()).toMatch(/Last problem: the receiver stopped answering \(31 Dec 2026/)
})

test('the status stays up to date, also while a sink is edited', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
  try {
    haveSinks({ ...index, status: { state: 'connecting' } }, { ...index, id: 's-2', name: 'Chat' })
    const { page } = await open('/tenants/t-docs')
    await page.findAll('button').filter((b) => b.text() === 'Edit')[1]!.trigger('click')
    await page.get('input[aria-label="Name"]').setValue('Chat room')
    haveSinks({ ...index, status: { state: 'disconnected' } }, { ...index, id: 's-2', name: 'Chat' })
    vi.advanceTimersByTime(5000)
    await vi.waitFor(() => expect(page.text()).toContain('Not connected'))
    expect((page.get('input[aria-label="Name"]').element as HTMLInputElement).value).toBe('Chat room')
    // A failed refresh keeps what is there.
    answers['GET /tenants/t-docs/sinks'] = () => json(500, {})
    vi.advanceTimersByTime(5000)
    await new Promise((done) => setTimeout(done, 20))
    expect(page.text()).toContain('Not connected')
    expect(page.find('[role=alert]').exists()).toBe(false)
  } finally {
    vi.useRealTimers()
  }
})
