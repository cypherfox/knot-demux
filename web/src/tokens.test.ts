import { enableAutoUnmount } from '@vue/test-utils'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { answers, changes, empty, json, open, startBackend } from './testing/backend'

enableAutoUnmount(afterEach)
beforeEach(() => {
  startBackend()
  const docs = { id: 't-docs', name: 'docs', role: 'member' }
  answers['GET /tenants'] = () => json(200, [docs])
  answers['GET /tenants/t-docs'] = () => json(200, docs)
  answers['GET /tenants/t-docs/members'] = () => json(200, [])
  answers['GET /tenants/t-docs/sinks'] = () => json(200, [])
})
afterEach(() => vi.unstubAllGlobals())

const ci = { id: 'k-1', name: 'CI', created_by: 'Bob Builder', created_at: '2027-01-02T10:00:00Z' }
const haveTokens = (...tokens: unknown[]) => (answers['GET /tenants/t-docs/tokens'] = () => json(200, tokens))

test('a new API token is shown once, with the address to use', async () => {
  answers['POST /tenants/t-docs/tokens'] = () => {
    haveTokens(ci)
    return json(201, { id: 'k-1', token: 'demux_SECRET' })
  }
  const first = await open('/tenants/t-docs')
  expect(first.page.text()).toContain('/api/tenants/t-docs/sinks')
  await first.submit('Token name', 'CI')
  expect(changes).toEqual(['POST /tenants/t-docs/tokens {"name":"CI"}'])
  expect(first.page.text()).toContain('demux_SECRET')
  expect(first.page.text()).toContain('not shown again')
  expect((first.page.get('input[aria-label="Token name"]').element as HTMLInputElement).value).toBe('')
  first.page.unmount()

  const { page } = await open('/tenants/t-docs')
  expect(page.text()).toContain('CI')
  expect(page.text()).toContain('Bob Builder')
  expect(page.text()).not.toContain('demux_SECRET')
})

test('an API token is revoked after confirming', async () => {
  haveTokens(ci)
  answers['DELETE /tenants/t-docs/tokens/k-1'] = () => {
    haveTokens()
    return empty()
  }
  const { page, click } = await open('/tenants/t-docs')
  await click('Revoke')
  expect(changes).toEqual([])
  await click('Revoke CI')
  expect(changes).toEqual(['DELETE /tenants/t-docs/tokens/k-1'])
  expect(page.text()).not.toContain('Bob Builder')
})

test('a revoked token is no longer shown as new', async () => {
  answers['POST /tenants/t-docs/tokens'] = () => {
    haveTokens(ci)
    return json(201, { id: 'k-1', token: 'demux_SECRET' })
  }
  answers['DELETE /tenants/t-docs/tokens/k-1'] = empty
  const { page, click, submit } = await open('/tenants/t-docs')
  await submit('Token name', 'CI')
  await click('Revoke')
  await click('Revoke CI')
  expect(page.text()).not.toContain('demux_SECRET')
})

test('a refused API token keeps the name and shows the reason', async () => {
  answers['POST /tenants/t-docs/tokens'] = () => json(400, { error: 'the name is too long' })
  const { page, submit } = await open('/tenants/t-docs')
  await submit('Token name', 'CI')
  expect(page.get('[role=alert]').text()).toBe('The name is too long.')
  expect((page.get('input[aria-label="Token name"]').element as HTMLInputElement).value).toBe('CI')
})
