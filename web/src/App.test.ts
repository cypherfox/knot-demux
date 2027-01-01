import { enableAutoUnmount } from '@vue/test-utils'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { leaveTo } from './navigate'
import { alice, answers, changes, empty, json, lastRequest, loggedOut, open, startBackend } from './testing/backend'

vi.mock('./navigate', () => ({ leaveTo: vi.fn() }))

enableAutoUnmount(afterEach)
beforeEach(startBackend)
afterEach(() => {
  vi.unstubAllGlobals()
  vi.clearAllMocks()
})

const docs = { id: 't-docs', name: 'docs', role: 'admin' }
const search = { id: 't-search', name: 'search', role: 'member' }
const members = [
  { user_id: 'u-alice', name: 'Alice Allowed', email: 'alice@example.com', role: 'admin' },
  { user_id: 'u-bob', name: 'Bob', email: 'bob@example.com', role: 'member' },
]
const in14Days = '2027-01-15T12:00:00Z'

function haveTenants() {
  answers['GET /tenants'] = () => json(200, [docs, search])
  answers['GET /tenants/t-docs'] = () => json(200, docs)
  answers['GET /tenants/t-docs/members'] = () => json(200, members)
  answers['GET /tenants/t-docs/invitations'] = () =>
    json(200, [{ id: 'i-1', email: 'carol@example.com', expires_at: in14Days }])
  answers['GET /tenants/t-search'] = () => json(200, search)
  answers['GET /tenants/t-docs/sinks'] = answers['GET /tenants/t-search/sinks'] = () => json(200, [])
  answers['GET /tenants/t-search/members'] = () =>
    json(200, [{ ...members[1], role: 'admin' }, { ...members[0], role: 'member' }])
}

// Login

test('a visitor learns what the app is for and can log in', async () => {
  answers['GET /session'] = loggedOut
  const { page } = await open()
  expect(page.get('h1').text()).toBe('knot-demux')
  expect(page.text()).toContain('Send Knot page events to your own receivers')
  expect(page.get('a').text()).toBe('Log in')
  expect(page.get('a').attributes('href')).toBe('/auth/login')
  expect(page.find('[role=alert]').exists()).toBe(false)
})

test('a logged-in user sees their name', async () => {
  const { page } = await open()
  expect(page.text()).toContain('Alice Allowed')
  expect(page.find('a[href^="/auth/login"]').exists()).toBe(false)
})

test('logging out sends the CSRF token and follows the redirect', async () => {
  answers['DELETE /session'] = () => json(200, { redirect_url: 'https://idp.example.com/logout' })
  const { click } = await open()
  await click('Log out')
  expect(lastRequest.headers.get('X-CSRF-Token')).toBe('csrf-1')
  expect(leaveTo).toHaveBeenCalledWith('https://idp.example.com/logout')
})

test('a failed logout is not hidden', async () => {
  answers['DELETE /session'] = () => json(500, { error: 'internal error' })
  const { page, click } = await open()
  await click('Log out')
  expect(page.get('[role=alert]').text()).toContain('still logged in')
  expect(page.text()).toContain('Alice Allowed')
})

test('any request after the session expired leads back to the login', async () => {
  answers['POST /tenants'] = loggedOut
  const { page, submit } = await open()
  await submit('Tenant name', 'docs')
  expect(page.get('a').text()).toBe('Log in')
  expect(page.text()).not.toContain('Alice Allowed')
})

test('a user without the required group learns why and can switch accounts', async () => {
  answers['GET /session'] = loggedOut
  const { page } = await open('/?error=not_allowed')
  expect(page.get('[role=alert]').text()).toContain('Your account is not allowed to use knot-demux')
  expect(page.get('a').attributes('href')).toBe('/auth/login?switch_account')
  expect(location.search).toBe('') // a reload does not repeat the message
})

test.each([
  ['login_failed', 'The login did not complete'],
  ['unavailable', 'The login is unavailable'],
  ['<b>anything else</b>', 'The login did not complete'],
])('the error %s is explained', async (code, message) => {
  answers['GET /session'] = loggedOut
  const { page } = await open('/?error=' + encodeURIComponent(code))
  expect(page.get('[role=alert]').text()).toContain(message)
})

test.each([
  ['failing', () => json(500, { error: 'internal error' })],
  [
    'unreachable',
    () => {
      throw new TypeError('Failed to fetch')
    },
  ],
])('a %s server is not mistaken for being logged out', async (_, answer) => {
  answers['GET /session'] = answer
  const { page } = await open()
  expect(page.get('[role=alert]').text()).toContain('knot-demux is not responding')
  expect(page.find('a').exists()).toBe(false)
})

// Tenants

test('a user without tenants can create one and lands in it', async () => {
  const { page, router, submit } = await open()
  expect(page.text()).toContain("You don't belong to a tenant yet")
  answers['POST /tenants'] = () => {
    haveTenants()
    return json(201, docs)
  }
  await submit('Tenant name', 'docs')
  expect(changes).toEqual(['POST /tenants {"name":"docs"}'])
  expect(router.currentRoute.value.path).toBe('/tenants/t-docs')
  expect(page.get('h1').text()).toBe('docs')
})

test('a refused change shows the reason from the server', async () => {
  answers['POST /tenants'] = () => json(409, { error: 'you have reached the limit of 10 created tenants' })
  const { page, submit } = await open()
  await submit('Tenant name', 'docs')
  expect(page.get('[role=alert]').text()).toContain('You have reached the limit of 10 created tenants')
})

test('the user can switch between tenants', async () => {
  haveTenants()
  const { page, router } = await open('/tenants/t-docs')
  const select = page.get('select[aria-label="Tenant"]')
  expect((select.element as HTMLSelectElement).value).toBe('t-docs')
  await select.setValue('t-search')
  await vi.waitFor(() => expect(page.get('h1').text()).toBe('search'))
  expect(router.currentRoute.value.path).toBe('/tenants/t-search')
})

test('a tenant the user does not belong to is not found', async () => {
  const { page } = await open('/tenants/t-other')
  expect(page.text()).toContain('There is no such tenant, or you no longer belong to it')
})

// Invitations to the user

test('an invitation can be accepted', async () => {
  answers['GET /invitations'] = () => json(200, [{ id: 'i-9', tenant_name: 'docs', expires_at: in14Days }])
  const { page, router, click } = await open()
  expect(page.text()).toContain('You are invited to docs')
  answers['POST /invitations/i-9/accept'] = () => {
    haveTenants()
    return json(200, docs)
  }
  await click('Accept')
  expect(router.currentRoute.value.path).toBe('/tenants/t-docs')
})

test('an invitation can be declined', async () => {
  answers['GET /invitations'] = () => json(200, [{ id: 'i-9', tenant_name: 'docs', expires_at: in14Days }])
  const { page, click } = await open()
  answers['DELETE /invitations/i-9'] = () => {
    answers['GET /invitations'] = () => json(200, [])
    return empty()
  }
  await click('Decline')
  expect(changes).toEqual(['DELETE /invitations/i-9'])
  expect(page.text()).not.toContain('You are invited')
})

test('a user with an unverified address learns why no invitations arrive', async () => {
  answers['GET /session'] = () => json(200, { user: { ...alice, email_verified: false }, csrf_token: 'x' })
  const { page } = await open()
  expect(page.text()).toContain('has not verified your email address')
})

// Managing a tenant

test('an admin can invite and withdraw', async () => {
  haveTenants()
  const { page, click, submit } = await open('/tenants/t-docs')
  expect(page.text()).toContain('carol@example.com')
  answers['POST /tenants/t-docs/invitations'] = () =>
    json(201, { id: 'i-2', email: 'dave@example.com', expires_at: in14Days })
  await submit('Email address', 'dave@example.com')
  expect(page.text()).toContain('knot-demux sends no email') // so the admin has to tell dave

  answers['DELETE /tenants/t-docs/invitations/i-1'] = empty
  await click('Withdraw')
  expect(changes).toEqual([
    'POST /tenants/t-docs/invitations {"email":"dave@example.com"}',
    'DELETE /tenants/t-docs/invitations/i-1',
  ])
})

test('an admin can change roles and remove members after confirming', async () => {
  haveTenants()
  const { page, click } = await open('/tenants/t-docs')
  answers['PATCH /tenants/t-docs/members/u-bob'] = () => json(200, { ...members[1], role: 'admin' })
  answers['DELETE /tenants/t-docs/members/u-bob'] = empty
  await page.get('select[aria-label="Role of Bob"]').setValue('admin')
  await click('Remove')
  expect(changes).toEqual(['PATCH /tenants/t-docs/members/u-bob {"role":"admin"}'])
  await click('Remove Bob')
  expect(changes.at(-1)).toBe('DELETE /tenants/t-docs/members/u-bob')
})

test('a refused role change is undone on the page', async () => {
  haveTenants()
  const { page } = await open('/tenants/t-docs')
  answers['PATCH /tenants/t-docs/members/u-alice'] = () => json(409, { error: 'a tenant needs an admin' })
  const select = page.get('select[aria-label="Role of Alice Allowed"]')
  await select.setValue('member')
  await vi.waitFor(() => expect(page.get('[role=alert]').text()).toContain('A tenant needs an admin'))
  expect((page.get('select[aria-label="Role of Alice Allowed"]').element as HTMLSelectElement).value).toBe('admin')
})

test('deleting a tenant needs a confirmation', async () => {
  haveTenants()
  const { page, router, click } = await open('/tenants/t-docs')
  await click('Delete tenant')
  expect(page.text()).toContain('cannot be undone')
  await click('Cancel')
  expect(changes).toEqual([])
  answers['DELETE /tenants/t-docs'] = () => {
    answers['GET /tenants'] = () => json(200, [search])
    return empty()
  }
  await click('Delete tenant')
  await click('Delete docs')
  expect(changes).toEqual(['DELETE /tenants/t-docs'])
  expect(router.currentRoute.value.path).toBe('/')
  expect(page.text()).not.toContain('docs')
})

test('a member sees the members and can leave, but manages nothing', async () => {
  haveTenants()
  const { page, router, click, hasButton } = await open('/tenants/t-search')
  expect(page.text()).toContain('Bob')
  expect(page.find('select[aria-label^="Role of"]').exists()).toBe(false)
  expect(page.find('input[aria-label="Email address"]').exists()).toBe(false)
  for (const name of ['Remove', 'Withdraw', 'Delete tenant']) expect(hasButton(name)).toBe(false)

  answers['DELETE /tenants/t-search/members/u-alice'] = empty
  await click('Leave tenant')
  await click('Leave search')
  expect(changes).toEqual(['DELETE /tenants/t-search/members/u-alice'])
  expect(router.currentRoute.value.path).toBe('/')
})
