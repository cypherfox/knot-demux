import type { Page } from '@playwright/test'

/** Users that e2e/run.sh creates. Only bob lacks the role that demux requires. */
export type User = 'alice' | 'bob' | 'carol' | 'dave'

export async function logIn(page: Page, user: User) {
  await page.goto('/')
  await page.getByRole('link', { name: 'Log in' }).click()
  await page.locator('#loginName').fill(user)
  await page.locator('#submit-button').click()
  await page.locator('#password').fill('Password1!')
  await page.locator('#submit-button').click()
}

/** Stores a Knot key for the user who is logged in. */
export async function saveKey(page: Page, key: string) {
  await page.getByRole('link', { name: 'Knot key', exact: true }).click()
  await page.getByLabel('Key', { exact: true }).fill(key)
  await page.getByLabel('The key never expires').check()
  await page.getByRole('button', { name: /^(Save|Replace) key$/ }).click()
}
