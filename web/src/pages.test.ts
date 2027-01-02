import { enableAutoUnmount } from '@vue/test-utils'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { answers, changes, empty, json, open, startBackend } from './testing/backend'

const sinkPath = '/tenants/t-docs/sinks/s-1'
const pages = [
  { id: 'p-handbook', title: 'Handbook', icon: '📘', parent_hidden: false },
  { id: 'p-private', title: 'Private', parent_hidden: false },
  { id: 'p-shared', title: 'Shared plan', parent_hidden: true },
  { id: 'p-guide', title: 'Guide', parent_id: 'p-handbook', parent_hidden: false },
  { id: 'p-setup', title: 'Setup', parent_id: 'p-guide', parent_hidden: false },
]
const byAlice = { added_by: 'Alice Allowed' }
const follow = (titles: string, ...subscriptions: unknown[]) =>
  (answers[`GET ${sinkPath}/subscriptions`] = () => json(200, { titles, subscriptions }))

enableAutoUnmount(afterEach)
beforeEach(() => {
  startBackend()
  const docs = { id: 't-docs', name: 'docs', role: 'member' }
  answers['GET /tenants'] = () => json(200, [docs])
  answers['GET /tenants/t-docs'] = () => json(200, docs)
  answers['GET /tenants/t-docs/members'] = () => json(200, [])
  answers['GET /tenants/t-docs/sinks'] = () =>
    json(200, [{ id: 's-1', name: 'Search index', type: 'knot-websocket', url: 'wss://hooks.example.com/', has_token: false, status: { state: 'connected' } }])
  answers[`GET ${sinkPath}`] = () => json(200, { id: 's-1', name: 'Search index', type: 'knot-websocket', url: 'wss://hooks.example.com/', has_token: false, status: { state: 'connected' } })
  answers['GET /knot-key'] = () => json(200, { stored: false })
  answers['GET /pages'] = () => json(200, pages)
  follow('shown')
})
afterEach(() => vi.unstubAllGlobals())

type Page = Awaited<ReturnType<typeof open>>['page']
const picker = (page: Page) => page.findAll('select[aria-label^="Follow "]').map((s) => s.attributes('aria-label')!.slice(7))
const choose = async (page: Page, title: string, value: string) => {
  await page.get(`select[aria-label="Follow ${title}"]`).setValue(value)
  await vi.waitFor(() => expect(page.get('select[aria-label^="Follow "]').attributes('disabled')).toBeUndefined())
}

test('a sink leads to its pages', async () => {
  const { page } = await open('/tenants/t-docs')
  expect(page.get(`a[href="${sinkPath}"]`).text()).toBe('Pages')
  const { page: sink } = await open(sinkPath)
  expect(sink.get('h1').text()).toBe('Search index')
  expect((sink.get('select[aria-label="Tenant"]').element as HTMLSelectElement).value).toBe('t-docs')
})

test('a sink that does not exist is reported', async () => {
  const { page } = await open('/tenants/t-docs/sinks/s-9')
  expect(page.text()).toContain('There is no such sink')
})

test('the picker shows the tree, and pages with a hidden parent separately', async () => {
  const { page } = await open(sinkPath)
  expect(picker(page)).toEqual(['Handbook', 'Private', 'Shared plan'])
  expect(page.text()).toContain('Shared with you')
  await page.get('button[aria-label="Show pages below Handbook"]').trigger('click')
  expect(picker(page)).toEqual(['Handbook', 'Guide', 'Private', 'Shared plan'])
  await page.get('button[aria-label="Show pages below Guide"]').trigger('click')
  expect(picker(page)).toEqual(['Handbook', 'Guide', 'Setup', 'Private', 'Shared plan'])
  await page.get('button[aria-label="Hide pages below Handbook"]').trigger('click')
  expect(picker(page)).toEqual(['Handbook', 'Private', 'Shared plan'])
})

test('pages can be found by title', async () => {
  const { page } = await open(sinkPath)
  await page.get('input[aria-label="Find a page"]').setValue('SET')
  expect(picker(page)).toEqual(['Setup'])
  expect(page.text()).toContain('Handbook / Guide')
  await page.get('input[aria-label="Find a page"]').setValue('nothing')
  expect(page.text()).toContain('No page matches')
})

test('a page is followed alone, with its subpages, or not at all', async () => {
  const { page } = await open(sinkPath)
  const answer = (...subscriptions: unknown[]) =>
    (answers[`PATCH ${sinkPath}/subscriptions`] = () => json(200, { titles: 'shown', subscriptions }))
  answer({ page_id: 'p-handbook', subtree: true, title: 'Handbook', ...byAlice })
  await choose(page, 'Handbook', 'subtree')
  expect(page.get('ul[aria-label="Followed pages"]').text()).toContain('Page and subpages')
  await page.get('button[aria-label="Show pages below Handbook"]').trigger('click')
  expect(page.text()).toContain('Included through Handbook')
  answer({ page_id: 'p-handbook', subtree: false, title: 'Handbook', ...byAlice })
  await choose(page, 'Handbook', 'page')
  expect(page.text()).not.toContain('Included through Handbook')
  answer()
  await choose(page, 'Handbook', 'none')
  expect(page.find('ul[aria-label="Followed pages"]').exists()).toBe(false)
  expect(changes).toEqual([
    `PATCH ${sinkPath}/subscriptions {"set":[{"page_id":"p-handbook","subtree":true}]}`,
    `PATCH ${sinkPath}/subscriptions {"set":[{"page_id":"p-handbook","subtree":false}]}`,
    `PATCH ${sinkPath}/subscriptions {"remove":["p-handbook"]}`,
  ])
})

test('a refused change shows the reason and the old choice', async () => {
  answers[`PATCH ${sinkPath}/subscriptions`] = () => json(502, { error: 'Knot is not responding: try again in a moment' })
  const { page } = await open(sinkPath)
  await choose(page, 'Handbook', 'page')
  expect(page.get('[role=alert]').text()).toBe('Knot is not responding: try again in a moment.')
  expect((page.get('select[aria-label="Follow Handbook"]').element as HTMLSelectElement).value).toBe('none')
})

test('a page the user cannot see is listed by ID and can be removed', async () => {
  follow('shown', { page_id: 'p-secret', subtree: false, added_by: 'Carol' })
  const { page } = await open(sinkPath)
  const list = page.get('ul[aria-label="Followed pages"]')
  expect(list.text()).toContain("A page you can't see in Knot")
  expect(list.text()).toContain('p-secret')
  expect(list.text()).toContain('Added by Carol')
  answers[`PATCH ${sinkPath}/subscriptions`] = () => json(200, { titles: 'shown', subscriptions: [] })
  await list.get('button').trigger('click')
  await vi.waitFor(() => expect(page.text()).not.toContain('p-secret'))
  expect(changes).toEqual([`PATCH ${sinkPath}/subscriptions {"remove":["p-secret"]}`])
})

test.each([
  ['no_key', 409, 'Add your Knot key'],
  ['key_rejected', 409, 'Knot no longer accepts your key'],
  ['unavailable', 502, 'Knot is not responding'],
])('without titles (%s), the reason is shown and subscriptions can still be removed', async (titles, status, reason) => {
  follow(titles, { page_id: 'p-handbook', subtree: false, ...byAlice })
  answers['GET /pages'] = () => json(status, { error: 'no' })
  const { page } = await open(sinkPath)
  expect(page.text()).toContain(reason)
  expect(page.text()).not.toContain("can't see in Knot") // that is not known
  expect(picker(page)).toEqual([])
  expect(page.get('ul[aria-label="Followed pages"] button').text()).toBe('Remove')
  expect(page.find('main a[href="/knot-key"]').exists()).toBe(titles !== 'unavailable')
})

test.each([
  ['left_tenant', 'Alice Allowed left the tenant'],
  ['no_key', 'Alice Allowed has no Knot key'],
  ['key_rejected', "Knot no longer accepts Alice Allowed's key"],
  ['page_not_visible', "Alice Allowed can't see the page in Knot any more, or it was deleted"],
])('a paused subscription (%s) says why and can be taken over', async (paused, reason) => {
  follow('shown', { page_id: 'p-handbook', subtree: true, title: 'Handbook', paused, ...byAlice })
  const { page } = await open(sinkPath)
  const list = page.get('ul[aria-label="Followed pages"]')
  expect(list.text()).toContain(`Paused: ${reason}.`)
  answers[`PATCH ${sinkPath}/subscriptions`] = () =>
    json(200, { titles: 'shown', subscriptions: [{ page_id: 'p-handbook', subtree: true, title: 'Handbook', added_by: 'Bob' }] })
  await list.get('button[aria-label="Take over Handbook"]').trigger('click')
  await vi.waitFor(() => expect(list.text()).toContain('Added by Bob'))
  expect(list.text()).not.toContain('Paused')
  expect(page.find('button[aria-label^="Take over"]').exists()).toBe(false)
  expect(changes).toEqual([`PATCH ${sinkPath}/subscriptions {"set":[{"page_id":"p-handbook","subtree":true}]}`])
})

test('pages that the user cannot see cannot be taken over', async () => {
  follow(
    'shown',
    { page_id: 'p-1', subtree: false, paused: 'left_tenant', ...byAlice },
    { page_id: 'p-2', subtree: false, paused: 'page_archived', ...byAlice },
  )
  const { page } = await open(sinkPath)
  expect(page.text()).toContain("Paused: The page is in Knot's archive.")
  expect(page.find('button[aria-label^="Take over"]').exists()).toBe(false)
})

test('the list of sinks shows paused pages', async () => {
  const sink = { id: 's-1', name: 'Search index', type: 'knot-websocket', url: 'wss://hooks.example.com/', has_token: false, status: { state: 'connected' } }
  answers['GET /tenants/t-docs/sinks'] = () => json(200, [{ ...sink, paused_pages: 2 }, { ...sink, id: 's-2', paused_pages: 1 }, { ...sink, id: 's-3', paused_pages: 0 }])
  const { page } = await open('/tenants/t-docs')
  expect(page.text()).toContain('2 followed pages are paused')
  expect(page.text()).toContain('1 followed page is paused')
  expect(page.text().match(/paused/g)).toHaveLength(2)
})

test('an expiring key causes a warning on every page until it is replaced', async () => {
  answers['GET /knot-key'] = () => json(200, { stored: true, expires_on: '2099-03-01', expiry_warning: 'soon' })
  const { page, router, submit } = await open('/')
  expect(page.text()).toContain('Your Knot key expires on 1 March 2099')
  await page.get('main a[href="/knot-key"]').trigger('click')
  await vi.waitFor(() => expect(router.currentRoute.value.path).toBe('/knot-key'))
  await vi.waitFor(() => expect(page.find('input[type=checkbox]').exists()).toBe(true))
  await page.get('input[type=checkbox]').setValue(true)
  answers['PUT /knot-key'] = () => json(200, { stored: true })
  await submit('Key', 'knot_abc')
  expect(page.text()).not.toContain('1 March 2099')
})

test('after the entered date, the warning asks for a new key', async () => {
  answers['GET /knot-key'] = () => json(200, { stored: true, expires_on: '2026-03-01', expiry_warning: 'expired' })
  const { page } = await open(sinkPath)
  expect(page.text()).toContain('Your Knot key was due to expire on 1 March 2026')
})

test('a key is stored with its expiry date', async () => {
  const { page, submit } = await open('/knot-key')
  expect(page.get('header a[href="/knot-key"]').text()).toBe('Knot key')
  expect(page.text()).toContain('read')
  expect(page.get('input[aria-label="Key"]').attributes('type')).toBe('password')
  await page.get('input[aria-label="Expires on"]').setValue('2099-03-01')
  answers['PUT /knot-key'] = () => json(200, { stored: true, expires_on: '2099-03-01' })
  await submit('Key', 'knot_abc')
  expect(changes).toEqual(['PUT /knot-key {"key":"knot_abc","expires_on":"2099-03-01"}'])
  expect(page.text()).toContain('1 March 2099')
  expect((page.get('input[aria-label="Key"]').element as HTMLInputElement).value).toBe('')
})

test('a key can be stored as one that never expires', async () => {
  const { page, submit } = await open('/knot-key')
  await page.get('input[type=checkbox]').setValue(true)
  answers['PUT /knot-key'] = () => json(200, { stored: true })
  await submit('Key', 'knot_abc')
  expect(changes).toEqual(['PUT /knot-key {"key":"knot_abc","never_expires":true}'])
  expect(page.text()).toContain('never expires')
})

test('a refused key shows the reason', async () => {
  answers['PUT /knot-key'] = () => json(400, { error: 'Knot does not accept this key' })
  const { page, submit } = await open('/knot-key')
  await page.get('input[type=checkbox]').setValue(true)
  await submit('Key', 'knot_abc')
  expect(page.get('[role=alert]').text()).toBe('Knot does not accept this key.')
})

test('a key can be deleted', async () => {
  answers['GET /knot-key'] = () => json(200, { stored: true, expires_on: '2099-03-01' })
  const { page, click } = await open('/knot-key')
  expect(page.text()).toContain('1 March 2099')
  answers['DELETE /knot-key'] = empty
  await click('Delete key')
  expect(changes).toEqual([])
  await click('Delete my Knot key')
  expect(changes).toEqual(['DELETE /knot-key'])
  expect(page.text()).not.toContain('1 March 2099')
})
