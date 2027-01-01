import { expect, test } from '@playwright/test'
import { ended, keep, ok, signIn } from './node'

test('limits what an app connects to', async ({ page }) => {
  await signIn(page, '/apps/photos/connections')
  await page.getByRole('button', { name: 'Turn on the firewall' }).click()
  await keep(page, 'Turn the firewall on')
  await ok(page)

  const connections = page.getByRole('table', { name: 'Connections' })
  await expect(connections.getByRole('row', { name: /maps\.example\.com/ })).toContainText('allowed')
  await page.getByRole('radio', { name: /Only these/ }).check()
  const destinations = page.getByRole('textbox', { name: 'Destinations' })
  await expect(destinations).toHaveValue(/^maps\.example\.com 443 TCP$/m)
  await destinations.fill('*.example.com 443')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Photos does not reach 192.168.1.20 port 445 TCP any more.')).toBeVisible()
  await ended(page, 'Limit what Photos connects to')
  await ok(page)

  await expect(destinations).toHaveValue('*.example.com 443')
  await expect(connections.getByRole('row', { name: /192\.168\.1\.20/ })).toContainText('closed')
  await connections.getByRole('button', { name: 'Allow 192.168.1.20 445 TCP' }).click()
  await ended(page, 'Limit what Photos connects to')
  await ok(page)
  await expect(connections.getByRole('row', { name: /192\.168\.1\.20/ })).toContainText('allowed')
  await expect(destinations).toHaveValue('*.example.com 443\n192.168.1.20 445 TCP')

  // The next test begins without a limit and a firewall.
  await page.getByRole('radio', { name: /Everything/ }).check()
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Let Photos connect to everything')
  await page.goto('/network/firewall')
  await page.getByRole('button', { name: 'Turn off the firewall' }).click()
  await ended(page, 'Turn the firewall off')
})
