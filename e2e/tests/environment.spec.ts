import { expect, test } from '@playwright/test'

// Later slices rely on both services, so a broken environment should fail
// here and not in the middle of a login.

test('Zitadel uses the address that the browser and demux share', async ({ request }) => {
  const res = await request.get('http://zitadel:8080/.well-known/openid-configuration')
  expect(res.status()).toBe(200)
  expect((await res.json()).issuer).toBe('http://zitadel:8080')
})

test('Knot is ready', async ({ request }) => {
  const res = await request.get('http://knot/api/readyz')
  expect(res.status()).toBe(200)
})
