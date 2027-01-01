import { expect, test } from '@playwright/test'

test('demux shows its start page', async ({ page }) => {
  await page.goto('/')
  await expect(page.getByRole('heading', { name: 'knot-demux' })).toBeVisible()
})
