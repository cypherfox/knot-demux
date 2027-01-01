import { expect, test, type Page } from '@playwright/test'
import { KnotUser } from './knot'
import { logIn } from './users'

async function saveKey(page: Page, key: string) {
  await page.getByRole('link', { name: 'Knot key', exact: true }).click()
  await page.getByLabel('Key', { exact: true }).fill(key)
  await page.getByLabel('The key never expires').check()
  await page.getByRole('button', { name: /^(Save|Replace) key$/ }).click()
}

test('members follow the pages that they can see in Knot', async ({ page, browser }) => {
  const owner = await KnotUser.owner('owner@example.com')
  const member = await owner.addMember('member@example.com')
  const handbook = await owner.createPage('Handbook')
  await owner.createPage('Guide', handbook)
  const secret = await owner.createPage('Secret area')
  await owner.restrict(secret)

  // Alice uses the key of Knot's owner. Knot refuses wrong keys.
  await logIn(page, 'alice')
  await page.getByLabel('Tenant name').fill('Page followers')
  await page.getByRole('button', { name: 'Create tenant' }).click()
  await page.getByRole('button', { name: 'Add sink' }).click()
  await page.getByLabel('Name', { exact: true }).fill('Search index')
  await page.getByLabel('URL').fill('ws://receiver:9000')
  await page.getByRole('button', { name: 'Create sink' }).click()
  await page.getByRole('link', { name: 'Pages' }).click()
  const sink = page.url()
  await expect(page.getByText('to see titles and choose pages')).toBeVisible()
  await saveKey(page, 'knot_' + 'x'.repeat(43))
  await expect(page.getByRole('alert')).toHaveText('Knot does not accept this key.')
  await saveKey(page, await owner.createKey('create'))
  await expect(page.getByRole('alert')).toContainText('read scope')
  await saveKey(page, await owner.createKey('read'))
  await expect(page.getByText('A key is stored.')).toBeVisible()

  await page.goto(sink)
  await page.getByLabel('Follow Handbook').selectOption('Page and subpages')
  await expect(page.getByRole('button', { name: 'Remove Handbook' })).toBeVisible()
  await page.getByRole('button', { name: 'Show pages below Handbook' }).click()
  await expect(page.getByText('Included through Handbook')).toBeVisible()
  await page.getByLabel('Follow Secret area').selectOption('This page')
  await expect(page.getByRole('button', { name: 'Remove Secret area' })).toBeVisible()
  await page.getByRole('link', { name: 'Back to the tenant' }).click()
  await page.getByLabel('Email address').fill('carol@example.com')
  await page.getByRole('button', { name: 'Invite' }).click()
  await expect(page.getByRole('status')).toContainText('carol@example.com')

  // Carol uses the key of a member, who cannot see the secret area.
  const other = await (await browser.newContext()).newPage()
  await logIn(other, 'carol')
  await other.getByRole('button', { name: 'Accept' }).click()
  await expect(other.getByRole('heading', { name: 'Page followers' })).toBeVisible()
  await saveKey(other, await member.createKey('read'))
  await expect(other.getByText('A key is stored.')).toBeVisible()
  await other.goto(sink)
  await expect(other.getByLabel('Follow Handbook')).toHaveValue('subtree')
  await expect(other.getByText("A page you can't see in Knot")).toBeVisible()
  await expect(other.getByText(secret)).toBeVisible()
  await expect(other.getByText('Secret area')).toHaveCount(0)
  await other.getByRole('button', { name: `Remove ${secret}` }).click()
  await expect(other.getByText(secret)).toBeHidden()
  await other.context().close()

  await page.getByRole('button', { name: 'Delete tenant' }).click()
  await page.getByRole('button', { name: 'Delete Page followers' }).click()
  await expect(page.getByRole('heading', { name: 'Your tenants' })).toBeVisible()
})
