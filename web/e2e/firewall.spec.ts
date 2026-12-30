import { expect, test } from '@playwright/test'
import { ended, keep, ok, signIn } from './node'

test('turns the firewall on, opens a port for a while, and blocks somebody', async ({ page }) => {
  await signIn(page, '/firewall')
  const ports = page.getByRole('table', { name: 'Open ports' })
  await expect(ports.getByRole('row', { name: /smbd/ })).toContainText('open for everyone')
  await page.getByRole('button', { name: 'Turn on the firewall' }).click()
  await expect(page.getByText('Nobody reaches port 445 of smbd any more, unless you allow it.')).toBeVisible()
  await keep(page, 'Turn the firewall on')

  await page.goto('/firewall')
  await expect(ports.getByRole('row', { name: /smbd/ })).toContainText('closed')
  await expect(page.getByRole('table', { name: 'Rules' }).getByRole('row', { name: /SSH/ })).toContainText('Nodekeep needs it')
  await page.getByRole('link', { name: 'Allow port 445' }).click()
  await expect(page.getByRole('textbox', { name: 'Ports' })).toHaveValue('445')
  await page.getByRole('combobox', { name: 'End' }).selectOption('After an hour')
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Add the rule smbd')
  await page.goto('/firewall')
  await expect(ports.getByRole('row', { name: /^445/ })).toContainText('smbd')
  await expect(ports.getByRole('row', { name: /^445/ })).not.toContainText('closed')

  await page.getByRole('link', { name: 'Blocked' }).click()
  await page.getByRole('link', { name: 'Block 203.0.113.7' }).click()
  await page.getByRole('button', { name: 'Save' }).click()
  await page.getByRole('button', { name: 'Cancel' }).click()
  await ended(page, 'Add the rule Block 203.0.113.7', { status: 'canceled' })
  await ok(page)
  await expect(page.getByRole('textbox', { name: 'Address' })).toHaveValue('203.0.113.7')
  await page.getByRole('button', { name: 'Save' }).click()
  await keep(page, 'Add the rule Block 203.0.113.7')
  await ok(page)
  await expect(page.getByRole('table', { name: 'Blocked' })).toBeVisible()

  // The next test begins without a firewall.
  await page.goto('/firewall')
  await page.getByRole('button', { name: 'Remove Block 203.0.113.7' }).click()
  await ended(page, 'Remove the rule Block 203.0.113.7')
  await page.goto('/firewall')
  await page.getByRole('button', { name: 'Turn off the firewall' }).click()
  await ended(page, 'Turn the firewall off')
})
