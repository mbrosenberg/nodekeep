import { expect, test } from '@playwright/test'
import { agree, ended, keep, signIn } from './node'

test('signs the node in to the VPN, shows what is missing, and removes it', async ({ page }) => {
  await signIn(page, '/network/vpn')
  await expect(page.getByText('Your router needs no open port.')).toBeVisible()
  await page.getByRole('button', { name: 'Turn on the VPN' }).click()
  await expect(page.getByRole('link', { name: 'Open the link' })).toHaveAttribute('href', /^https:\/\/login\.tailscale\.com\/a\//)
  await expect(page.getByRole('img', { name: 'The link for the camera of a phone' })).toBeVisible()
  // The page of the VPN leads back to the run, and offers nothing else until then.
  const run = page.url()
  await page.goto('/network/vpn')
  await page.getByRole('link', { name: 'Show the run' }).click()
  await expect(page).toHaveURL(run)
  await ended(page, 'Turn the VPN on')
  // Nobody needs the link any more.
  await expect(page.getByRole('link', { name: 'Open the link' })).toHaveCount(0)

  await page.goto('/network/vpn')
  await expect(page.getByRole('region', { name: 'This node' })).toContainText('alex@example.com')
  const devices = page.getByRole('table', { name: 'Devices' })
  await expect(devices.getByRole('row', { name: /^phone/ })).toContainText('online')
  await expect(devices.getByRole('row', { name: /^tablet/ })).toContainText(/offline|last online/)
  await expect(page.getByRole('link', { name: /Allow the route to the apps/ })).toHaveAttribute('href', 'https://login.tailscale.com/admin/machines')
  await expect(page.getByRole('link', { name: /Let your devices find the names/ })).toHaveAttribute('href', 'https://login.tailscale.com/admin/dns')
  await expect(page.getByRole('button', { name: 'Copy Nameserver' })).toBeVisible()

  await page.goto('/network')
  const exposure = page.getByRole('region', { name: 'Exposure' })
  await exposure.getByRole('link', { name: 'VPN 3 devices' }).click()

  await page.getByRole('button', { name: 'Turn off the VPN' }).click()
  await keep(page, 'Turn the VPN off')
  await page.goto('/network/vpn')
  await expect(page.getByRole('button', { name: 'Turn on the VPN' })).toBeVisible()
  await page.goto('/network')
  await expect(exposure.getByRole('link', { name: /Traefik/ })).toBeVisible()
  await expect(exposure.getByRole('link', { name: /^VPN/ })).toHaveCount(0)

  // The next test begins without Tailscale.
  await page.goto('/network/vpn')
  await page.getByRole('button', { name: 'Remove the VPN' }).click()
  await agree(page, 'Remove the VPN?')
  await ended(page, 'Remove the VPN')
  await page.goto('/network/vpn')
  await expect(page.getByText('Your router needs no open port.')).toBeVisible()
})
