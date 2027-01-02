import { expect, test } from '@playwright/test'
import { logIn } from './users'

test('a tenant from its creation through an invitation to its deletion', async ({ browser }) => {
  const alice = await (await browser.newContext()).newPage()
  const carol = await (await browser.newContext()).newPage()
  await Promise.all([logIn(alice, 'alice'), logIn(carol, 'carol')])

  await alice.getByLabel('Tenant name').fill('Docs team')
  await alice.getByRole('button', { name: 'Create tenant' }).click()
  await expect(alice.getByRole('heading', { name: 'Docs team' })).toBeVisible()
  const url = alice.url()

  // Carol can't see it, not even with the address.
  await carol.goto(url)
  await expect(carol.getByText('There is no such tenant')).toBeVisible()

  await alice.getByLabel('Email address').fill('carol@example.com')
  await alice.getByRole('button', { name: 'Invite' }).click()
  await expect(alice.getByText('carol@example.com can now accept')).toBeVisible()

  await carol.goto('/')
  await expect(carol.getByText('You are invited to Docs team')).toBeVisible()
  await carol.getByRole('button', { name: 'Accept' }).click()
  await expect(carol).toHaveURL(url)
  await expect(carol.getByText('Alice Example')).toBeVisible()
  await expect(carol.getByRole('button', { name: 'Delete tenant' })).toBeHidden()

  await alice.reload()
  await alice.getByLabel('Role of Carol Example').selectOption('admin')
  await carol.reload()
  await carol.getByRole('button', { name: 'Delete tenant' }).click()
  await carol.getByRole('button', { name: 'Delete Docs team' }).click()
  await expect(carol.getByRole('heading', { name: 'Your tenants' })).toBeVisible()
  // She may belong to a tenant of another test.
  await expect(carol.getByText('Docs team')).toHaveCount(0)

  await alice.reload()
  await expect(alice.getByText('There is no such tenant')).toBeVisible()
})
