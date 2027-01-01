import { expect, test } from '@playwright/test'
import { logIn } from './users'

test('a sink is checked, added, changed and deleted', async ({ page }) => {
  await logIn(page, 'alice')
  await page.getByLabel('Tenant name').fill('Sink owners')
  await page.getByRole('button', { name: 'Create tenant' }).click()
  await page.getByRole('button', { name: 'Add sink' }).click()
  await page.getByLabel('Name', { exact: true }).fill('Search index')
  await page.getByLabel('Token', { exact: true }).fill('s3cret')

  // Resolved by the cluster's own DNS: only the first name exists.
  for (const host of ['kubernetes.default.svc.cluster.local', 'missing.default.svc.cluster.local', 'postgres']) {
    await page.getByLabel('URL').fill(`wss://${host}`)
    await page.getByRole('button', { name: 'Create sink' }).click()
    await expect(page.getByRole('alert')).toHaveText('The host must have a public address.')
  }

  // e2e/values/demux.yaml allows this one.
  await page.getByLabel('URL').fill('ws://receiver:9000')
  await page.getByRole('button', { name: 'Create sink' }).click()
  await expect(page.getByText('ws://receiver:9000/ (token stored)')).toBeVisible()

  await page.getByRole('button', { name: 'Edit' }).click()
  await page.getByLabel('URL').fill('wss://1.1.1.1/events')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('alert')).toContainText('A new URL needs the token again')
  await page.getByLabel('Remove the stored token').check()
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('wss://1.1.1.1/events')).toBeVisible()
  await expect(page.getByText('token stored')).toBeHidden()

  await page.getByRole('button', { name: 'Delete', exact: true }).click()
  await page.getByRole('button', { name: 'Delete Search index' }).click()
  await expect(page.getByText('A sink is a receiver')).toBeVisible()
  await page.getByRole('button', { name: 'Delete tenant' }).click()
  await page.getByRole('button', { name: 'Delete Sink owners' }).click()
  await expect(page.getByRole('heading', { name: 'Your tenants' })).toBeVisible()
})
