import { expect, test } from '@playwright/test'
import { confirm, keep, signIn } from './node'

test('turns the firewall on, opens a port for a while, and blocks somebody', async ({ page }) => {
  await signIn(page, '/firewall')
  const ports = page.getByRole('table', { name: 'Open ports' })
  await expect(ports.getByRole('row', { name: /wiki/ })).toContainText('open for everyone')
  await page.getByRole('button', { name: 'Turn on the firewall' }).click()
  await expect(page.getByText('Nobody reaches port 8088 of wiki any more, unless you allow it.')).toBeVisible()
  await keep(page, 'Turn the firewall on')

  await page.goto('/firewall')
  await expect(ports.getByRole('row', { name: /wiki/ })).toContainText('closed')
  await expect(page.getByRole('table', { name: 'Rules' }).getByRole('row', { name: /SSH/ })).toContainText('Nodekeep needs it')
  await page.getByRole('link', { name: 'Allow port 8088' }).click()
  await expect(page.getByRole('textbox', { name: 'Ports' })).toHaveValue('8088')
  await page.getByRole('combobox', { name: 'End' }).selectOption('After an hour')
  await page.getByRole('button', { name: 'Save' }).click()
  await confirm(page, 'Add the rule wiki')
  await page.goto('/firewall')
  await expect(ports.getByRole('row', { name: /8088/ })).toContainText('wiki')
  await expect(ports.getByRole('row', { name: /8088/ })).not.toContainText('closed')

  await page.getByRole('link', { name: 'Blocked' }).click()
  await page.getByRole('link', { name: 'Block 203.0.113.7' }).click()
  await page.getByRole('button', { name: 'Save' }).click()
  await keep(page, 'Add the rule Block 203.0.113.7')

  // The next test begins without a firewall.
  await page.goto('/firewall')
  await page.getByRole('button', { name: 'Remove Block 203.0.113.7' }).click()
  await confirm(page, 'Remove the rule Block 203.0.113.7')
  await page.goto('/firewall')
  await page.getByRole('button', { name: 'Turn off the firewall' }).click()
  await confirm(page, 'Turn the firewall off')
})
