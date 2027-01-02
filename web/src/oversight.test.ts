import { enableAutoUnmount } from '@vue/test-utils'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { answers, json, open, startBackend } from './testing/backend'

enableAutoUnmount(afterEach)
const haveRole = (role: string) => {
  const docs = { id: 't-docs', name: 'docs', role }
  answers['GET /tenants'] = () => json(200, [docs])
  answers['GET /tenants/t-docs'] = () => json(200, docs)
}
beforeEach(() => {
  startBackend()
  haveRole('admin')
  answers['GET /tenants/t-docs/members'] = () => json(200, [])
  answers['GET /tenants/t-docs/invitations'] = () => json(200, [])
  answers['GET /tenants/t-docs/sinks'] = () => json(200, [])
})
afterEach(() => vi.unstubAllGlobals())

const member = (name: string, state: string, ...hidden_pages: unknown[]) => ({ user_id: `u-${name}`, name, state, hidden_pages })
const report = (titles: string, ...members: unknown[]) =>
  (answers['GET /tenants/t-docs/access'] = () => json(200, { titles, members }))
const heading = 'Access to followed pages'

test('admins see who cannot see which followed pages', async () => {
  report(
    'shown',
    member('Alice', 'checked'),
    member('Bob', 'checked', { page_id: 'p-1', title: 'Handbook' }, { page_id: 'p-2' }),
    member('Carol', 'no_key'),
    member('Dave', 'key_rejected'),
    member('Erin', 'unavailable'),
  )
  const { page } = await open('/tenants/t-docs')
  const text = page.get('[aria-label="Members without full access"]').text()
  expect(text).not.toContain('Alice')
  expect(text).toContain("Bob can't see 2 followed pages")
  expect(text).toContain('Handbook')
  expect(text).toContain("A page you can't see in Knot")
  expect(text).toContain('p-2')
  expect(text).toContain("Carol can't be checked: no Knot key.")
  expect(text).toContain("Dave can't be checked: Knot no longer accepts their key.")
  expect(text).toContain("Erin can't be checked: Knot is not responding.")
})

test('admins see that nothing is missing', async () => {
  report('shown', member('Alice', 'checked'))
  const { page } = await open('/tenants/t-docs')
  expect(page.text()).toContain('All members can see all followed pages.')
})

test('without followed pages, nothing is said about access', async () => {
  report('shown')
  const { page } = await open('/tenants/t-docs')
  expect(page.text()).toContain('Members')
  expect(page.text()).not.toContain(heading)
})

test('other members are not shown the oversight of admins', async () => {
  haveRole('member')
  const { page } = await open('/tenants/t-docs')
  expect(page.text()).not.toContain(heading)
  expect(page.text()).not.toContain('Audit log')
  expect(page.find('[role=alert]').exists()).toBe(false)
})

test('a failed access check is explained', async () => {
  answers['GET /tenants/t-docs/access'] = () => json(500, { error: 'internal error' })
  const { page } = await open('/tenants/t-docs')
  expect(page.get('[role=alert]').text()).toContain('not responding')
})

const entry = (id: number, action: string, more = {}) => ({ id, at: '2027-01-02T10:00:00Z', user: 'Alice', action, ...more })
const log = (titles: string, more: boolean, ...entries: unknown[]) => () => json(200, { titles, more, entries })

test.each([
  ['tenant_created', { object: 'docs' }, 'Alice created the tenant'],
  ['sink_created', { object: 'Search' }, 'Alice added the sink Search'],
  ['sink_created', { object: 'Search', api_token: 'CI' }, 'Alice added the sink Search with the API token CI'],
  ['sink_changed', { object: 'Index', old_name: 'Search', changed: ['name', 'url', 'token'] }, 'Alice changed the name (before: Search), URL and token of the sink Index'],
  ['sink_changed', { object: 'Index', changed: ['url'] }, 'Alice changed the URL of the sink Index'],
  ['sink_deleted', { object: 'Search' }, 'Alice deleted the sink Search'],
  ['page_followed', { object: 'Search', subtree: true }, 'Alice made Search follow a page and its subpages'],
  ['page_followed', { object: 'Search', subtree: false }, 'Alice made Search follow a page'],
  ['page_changed', { object: 'Search', subtree: true }, 'Alice made Search follow the subpages of a page too'],
  ['page_changed', { object: 'Search', subtree: false }, 'Alice made Search no longer follow the subpages of a page'],
  ['page_taken_over', { object: 'Search', subtree: true }, 'Alice took over a page and its subpages that Search follows'],
  ['page_removed', { object: 'Search' }, 'Alice made Search no longer follow a page'],
  ['member_invited', { object: 'bob@example.com' }, 'Alice invited bob@example.com'],
  ['invitation_withdrawn', { object: 'bob@example.com' }, 'Alice withdrew the invitation to bob@example.com'],
  ['invitation_declined', { object: 'bob@example.com' }, 'Alice declined the invitation to bob@example.com'],
  ['member_joined', {}, 'Alice joined the tenant'],
  ['member_left', {}, 'Alice left the tenant'],
  ['member_removed', { object: 'Bob' }, 'Alice removed Bob'],
  ['role_changed', { object: 'Bob', role: 'admin' }, 'Alice made Bob an admin'],
  ['role_changed', { object: 'Bob', role: 'member' }, 'Alice made Bob an ordinary member'],
  ['token_created', { object: 'CI' }, 'Alice created the API token CI'],
  ['token_revoked', { object: 'CI' }, 'Alice revoked the API token CI'],
  ['token_revoked_at_login', { object: 'CI' }, 'Alice was refused at login, which revoked the API token CI'],
])('the audit log describes %s %j', async (action, more, text) => {
  answers['GET /tenants/t-docs/audit-log'] = log('shown', false, entry(1, action, more))
  const { page } = await open('/tenants/t-docs/audit-log')
  expect(page.get('[aria-label="Audit log"] li p').text()).toBe(text)
  expect(page.get('[aria-label="Audit log"] li').text()).toContain('2027')
})

test('the audit log names pages only if the admin can see them', async () => {
  answers['GET /tenants/t-docs/audit-log'] = log(
    'shown', false,
    entry(2, 'page_removed', { object: 'Search', page: { page_id: 'p-1', title: 'Handbook' } }),
    entry(1, 'page_removed', { object: 'Search', page: { page_id: 'p-2' } }),
  )
  const { page } = await open('/tenants/t-docs/audit-log')
  expect(page.text()).toContain('Handbook')
  expect(page.text()).toContain("A page you can't see in Knot")
  expect(page.text()).toContain('p-2')
})

test('titles that are missing for lack of a key are explained', async () => {
  answers['GET /tenants/t-docs/audit-log'] = log('no_key', false, entry(1, 'page_removed', { object: 'S', page: { page_id: 'p-2' } }))
  const { page } = await open('/tenants/t-docs/audit-log')
  expect(page.text()).toContain('Add your Knot key')
  expect(page.text()).not.toContain("A page you can't see")
})

test('older entries are loaded on request', async () => {
  const queries: string[] = []
  const plain = globalThis.fetch
  vi.stubGlobal('fetch', (request: Request) => {
    if (request.url.includes('audit-log')) queries.push(new URL(request.url).search)
    return plain(request)
  })
  answers['GET /tenants/t-docs/audit-log'] = log('shown', true, entry(7, 'member_joined'))
  const { page, click, hasButton } = await open('/tenants/t-docs')
  await page.get('a[href="/tenants/t-docs/audit-log"]').trigger('click')
  await vi.waitFor(() => expect(hasButton('Show older')).toBe(true))
  answers['GET /tenants/t-docs/audit-log'] = log('shown', false, entry(3, 'tenant_created'))
  await click('Show older')
  expect(page.text()).toContain('Alice joined the tenant')
  expect(page.text()).toContain('Alice created the tenant')
  expect(hasButton('Show older')).toBe(false)
  expect(queries).toEqual(['', '?before=7'])
})

test('a refused audit log is explained', async () => {
  answers['GET /tenants/t-docs/audit-log'] = () => json(403, { error: 'only admins of the tenant can do this' })
  const { page } = await open('/tenants/t-docs/audit-log')
  expect(page.get('[role=alert]').text()).toBe('Only admins of the tenant can do this.')
})
