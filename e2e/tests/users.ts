import type { Page } from '@playwright/test'

/** Users that e2e/run.sh creates. Only bob lacks the role that demux requires. */
export type User = 'alice' | 'bob' | 'carol'

export async function logIn(page: Page, user: User) {
  await page.goto('/')
  await page.getByRole('link', { name: 'Log in' }).click()
  await page.locator('#loginName').fill(user)
  await page.locator('#submit-button').click()
  await page.locator('#password').fill('Password1!')
  await page.locator('#submit-button').click()
}
