import { expect, request, test } from '@playwright/test'
import { logIn } from './users'

test('a script manages sinks with an API token until it is revoked', async ({ page }) => {
  await logIn(page, 'alice')
  await page.getByLabel('Tenant name').fill('Script users')
  await page.getByRole('button', { name: 'Create tenant' }).click()
  await page.getByLabel('Token name').fill('CI')
  await page.getByRole('button', { name: 'Create token' }).click()
  const token = (await page.getByText(/^demux_\w+$/).textContent())!
  const sinks = (await page.getByText(/\/api\/tenants\/[0-9a-f-]+\/sinks$/).textContent())!

  // Without the cookies of the browser.
  const script = await request.newContext({ extraHTTPHeaders: { Authorization: `Bearer ${token}` } })
  const added = await script.post(sinks, { data: { name: 'By script', type: 'knot-websocket', url: 'ws://receiver:9000' } })
  expect(added.status()).toBe(201)
  await page.reload()
  await expect(page.getByText('By script')).toBeVisible()
  await expect(page.getByText(token)).toBeHidden()
  expect((await script.delete(`${sinks}/${(await added.json()).id}`)).status()).toBe(204)
  expect((await script.delete(sinks.replace(/\/sinks$/, ''))).status()).toBe(403)

  await page.getByRole('button', { name: 'Revoke', exact: true }).click()
  await page.getByRole('button', { name: 'Revoke CI' }).click()
  await expect(page.getByText('Created by')).toBeHidden()
  expect((await script.get(sinks)).status()).toBe(401)
  await script.dispose()

  await page.getByRole('button', { name: 'Delete tenant' }).click()
  await page.getByRole('button', { name: 'Delete Script users' }).click()
  await expect(page.getByRole('heading', { name: 'Your tenants' })).toBeVisible()
})
