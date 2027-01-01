import { expect, test } from '@playwright/test'
import { ended, keep, ok, signIn } from './node'

test('turns the firewall on, opens a port for a while, and blocks somebody', async ({ page }) => {
  await signIn(page, '/network/firewall')
  const ports = page.getByRole('table', { name: 'Open ports' })
  await expect(ports.getByRole('row', { name: /smbd/ })).toContainText('open for everyone')
  await page.getByRole('button', { name: 'Turn on the firewall' }).click()
  await expect(page.getByText('Nobody reaches port 445 of smbd any more, unless you allow it.')).toBeVisible()
  await keep(page, 'Turn the firewall on')

  await page.goto('/network/firewall')
  await expect(ports.getByRole('row', { name: /smbd/ })).toContainText('closed')
  await expect(page.getByRole('table', { name: 'Rules' }).getByRole('row', { name: /SSH/ })).toContainText('Nodekeep needs it')
  await page.getByRole('link', { name: 'Allow port 445' }).click()
  await expect(page.getByRole('textbox', { name: 'Ports' })).toHaveValue('445')
  await page.getByRole('combobox', { name: 'End' }).selectOption('After an hour')
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Add the rule smbd')
  await page.goto('/network/firewall')
  await expect(ports.getByRole('row', { name: /^445/ })).toContainText('smbd')
  await expect(ports.getByRole('row', { name: /^445/ })).not.toContainText('closed')

  await page.getByRole('link', { name: 'Block 203.0.113.7' }).click()
  await page.getByRole('button', { name: 'Save' }).click()
  await page.getByRole('button', { name: 'Cancel' }).click()
  await ended(page, 'Add the rule Block 203.0.113.7', { status: 'canceled' })
  await ok(page)
  await expect(page.getByRole('textbox', { name: 'Address' })).toHaveValue('203.0.113.7')
  await page.getByRole('button', { name: 'Save' }).click()
  await keep(page, 'Add the rule Block 203.0.113.7')
  await ok(page)
  await expect(page.getByRole('table', { name: 'Closed ports' })).toBeVisible()

  const attacker = page.getByRole('table', { name: 'Attackers' }).getByRole('row', { name: /203\.0\.113\.50/ })
  await expect(attacker).toContainText('Looked for gaps at photos.home.example.dev')
  await attacker.getByRole('button', { name: 'Unblock 203.0.113.50' }).click()
  await ended(page, 'Unblock 203.0.113.50')
  await ok(page)
  await expect(page.getByText('Nobody is blocked.')).toBeVisible()

  // The next test begins without a firewall.
  await page.goto('/network/firewall')
  await page.getByRole('button', { name: 'Remove Block 203.0.113.7' }).click()
  await ended(page, 'Remove the rule Block 203.0.113.7')
  await page.goto('/network/firewall')
  await page.getByRole('button', { name: 'Turn off the firewall' }).click()
  await ended(page, 'Turn the firewall off')
})
