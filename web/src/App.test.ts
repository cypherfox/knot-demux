import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import App from './App.vue'
import { leaveTo } from './navigate'

vi.mock('./navigate', () => ({ leaveTo: vi.fn() }))

const session = { user: { name: 'Alice Allowed', email: 'alice@example.com' }, csrf_token: 'csrf-1' }
const loggedOut = () => json(401, { error: 'log in first' })

let answers: Record<string, () => Response>
let requests: Request[]

function json(status: number, body: unknown) {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

beforeEach(() => {
  requests = []
  vi.stubGlobal('fetch', async (request: Request) => {
    requests.push(request)
    return answers[request.method]!()
  })
})

afterEach(() => {
  vi.unstubAllGlobals()
  vi.clearAllMocks()
  history.replaceState(null, '', '/')
})

async function open(path = '/') {
  history.replaceState(null, '', path)
  const page = mount(App)
  await flushPromises()
  return page
}

test('a visitor learns what the app is for and can log in', async () => {
  answers = { GET: loggedOut }
  const page = await open()
  expect(page.get('h1').text()).toBe('knot-demux')
  expect(page.text()).toContain('Send Knot page events to your own receivers')
  expect(page.get('a').text()).toBe('Log in')
  expect(page.get('a').attributes('href')).toBe('/auth/login')
  expect(page.find('[role=alert]').exists()).toBe(false)
})

test('a logged-in user sees their name', async () => {
  answers = { GET: () => json(200, session) }
  const page = await open()
  expect(page.text()).toContain('Alice Allowed')
  expect(page.find('a[href^="/auth/login"]').exists()).toBe(false)
})

test('logging out sends the CSRF token and follows the redirect', async () => {
  answers = {
    GET: () => json(200, session),
    DELETE: () => json(200, { redirect_url: 'https://idp.example.com/logout' }),
  }
  const page = await open()
  await page.get('button').trigger('click')
  await flushPromises()
  expect(requests.at(-1)!.headers.get('X-CSRF-Token')).toBe('csrf-1')
  expect(leaveTo).toHaveBeenCalledWith('https://idp.example.com/logout')
})

test('logging out after the session expired leads to the start page', async () => {
  answers = { GET: () => json(200, session), DELETE: loggedOut }
  const page = await open()
  await page.get('button').trigger('click')
  await flushPromises()
  expect(page.get('a').text()).toBe('Log in')
})

test('a failed logout is not hidden', async () => {
  answers = { GET: () => json(200, session), DELETE: () => json(500, { error: 'internal error' }) }
  const page = await open()
  await page.get('button').trigger('click')
  await flushPromises()
  expect(page.get('[role=alert]').text()).toContain('still logged in')
  expect(page.text()).toContain('Alice Allowed')
})

test('a user without the required group learns why and can switch accounts', async () => {
  answers = { GET: loggedOut }
  const page = await open('/?error=not_allowed')
  expect(page.get('[role=alert]').text()).toContain('Your account is not allowed to use knot-demux')
  expect(page.get('a').attributes('href')).toBe('/auth/login?switch_account')
  expect(location.search).toBe('') // a reload does not repeat the message
})

test.each([
  ['login_failed', 'The login did not complete'],
  ['unavailable', 'The login is unavailable'],
  ['<b>anything else</b>', 'The login did not complete'],
])('the error %s is explained', async (code, message) => {
  answers = { GET: loggedOut }
  const page = await open('/?error=' + encodeURIComponent(code))
  expect(page.get('[role=alert]').text()).toContain(message)
})

test('a server failure is not mistaken for being logged out', async () => {
  answers = { GET: () => json(500, { error: 'internal error' }) }
  const page = await open()
  expect(page.get('[role=alert]').text()).toContain('knot-demux is not responding')
  expect(page.find('a').exists()).toBe(false)
})

test('an unreachable server is reported', async () => {
  answers = {
    GET: () => {
      throw new TypeError('Failed to fetch')
    },
  }
  const page = await open()
  expect(page.get('[role=alert]').text()).toContain('knot-demux is not responding')
})
