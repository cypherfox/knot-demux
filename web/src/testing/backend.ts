import { flushPromises, mount } from '@vue/test-utils'
import { vi } from 'vitest'
import App from '../App.vue'
import { createAppRouter } from '../router'

type Answer = (body: any) => Response

/** Answers by "METHOD /path". A test replaces the ones it is about. */
export let answers: Record<string, Answer>
/** Requests other than GET, as "METHOD /path body". */
export let changes: string[]
export let lastRequest: Request

export const alice = { id: 'u-alice', name: 'Alice Allowed', email: 'alice@example.com', email_verified: true }

export function json(status: number, body: unknown) {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}
export const empty = () => new Response(null, { status: 204 })
export const loggedOut = () => json(401, { error: 'log in first' })

export function startBackend() {
  changes = []
  answers = {
    'GET /session': () => json(200, { user: alice, csrf_token: 'csrf-1' }),
    'GET /tenants': () => json(200, []),
    'GET /invitations': () => json(200, []),
    'GET /tenants/t-docs/tokens': () => json(200, []),
    'GET /tenants/t-docs/access': () => json(200, { members: [], titles: 'shown' }),
  }
  vi.stubGlobal('fetch', async (request: Request) => {
    lastRequest = request.clone()
    const key = request.method + ' ' + new URL(request.url).pathname.replace(/^\/api/, '')
    const text = await request.text()
    if (request.method !== 'GET') changes.push((key + ' ' + text).trim())
    return (answers[key] ?? (() => json(404, { error: 'not found' })))(text && JSON.parse(text))
  })
}

export async function open(path = '/') {
  history.replaceState(null, '', path)
  const router = createAppRouter()
  const page = mount(App, { global: { plugins: [router] }, attachTo: document.body })
  await router.isReady()
  await flushPromises()
  const button = (name: string) => {
    const found = page.findAll('button').find((b) => b.text() === name)
    if (!found) throw new Error(`no button "${name}" in: ${page.text()}`)
    return found
  }
  return {
    page,
    router,
    hasButton: (name: string) => page.findAll('button').some((b) => b.text() === name),
    async click(name: string) {
      await button(name).trigger('click')
      await flushPromises()
    },
    async submit(label: string, value: string) {
      const input = page.get(`input[aria-label="${label}"]`)
      await input.setValue(value)
      await input.element.closest('form')!.dispatchEvent(new Event('submit', { cancelable: true }))
      await flushPromises()
    },
  }
}
