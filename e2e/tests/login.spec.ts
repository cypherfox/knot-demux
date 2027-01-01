import { expect, test } from '@playwright/test'
import { logIn } from './users'

test('a user logs in, sees their name and logs out', async ({ page }) => {
  await logIn(page, 'alice')
  await expect(page).toHaveURL('http://demux/')
  await expect(page.getByText('Alice Example')).toBeVisible()
  await page.reload()
  await expect(page.getByText('Alice Example')).toBeVisible()

  await page.getByRole('button', { name: 'Log out' }).click()
  await expect(page).toHaveURL('http://demux/')
  await expect(page.getByRole('link', { name: 'Log in' })).toBeVisible()
  await expect(page.getByText('Alice Example')).toBeHidden()

  // The session at Zitadel has ended too, so it asks who is logging in.
  await page.getByRole('link', { name: 'Log in' }).click()
  await expect(page).toHaveURL(/^http:\/\/zitadel:8080\//)
})

test('a user without the required role learns why and can switch accounts', async ({ page }) => {
  await logIn(page, 'bob')
  await expect(page.getByRole('alert')).toContainText('Your account is not allowed to use knot-demux')
  expect((await page.request.get('/api/session')).status()).toBe(401)

  await page.getByRole('link', { name: 'Use another account' }).click()
  await expect(page).toHaveURL(/^http:\/\/zitadel:8080\//)
})
