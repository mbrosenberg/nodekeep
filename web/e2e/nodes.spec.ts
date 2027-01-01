import { expect, test } from '@playwright/test'
import { ended, ok, panelOf, signIn, undo } from './node'

test('changes the name of the node, and takes it back', async ({ page }) => {
  await signIn(page, '/nodes/system')
  const name = page.getByRole('textbox', { name: 'Name', exact: true })
  await expect(name).toHaveValue('nodekeep')
  await name.fill('cellar')
  await page.getByRole('button', { name: 'Save name and time' }).click()
  await ended(page, 'Change the node')
  await undo(page)
  await ended(page, 'Undo: Change the node')
  await ok(page)
  await expect(name).toHaveValue('nodekeep')
})

test('gives the node a fixed address, and goes back before it restarts', async ({ page }) => {
  await signIn(page, '/nodes/system')
  await page.getByRole('combobox', { name: 'Address' }).selectOption('Fixed')
  await page.getByRole('textbox', { name: 'IPv4 address' }).fill('192.168.1.25/24')
  await page.getByRole('button', { name: 'Save network' }).click()
  await expect(page.getByText('it has to tell all devices the DNS server 192.168.1.25')).toBeVisible()
  await ended(page, 'Change the address of the node')
  await page.goto('/nodes/system')
  await expect(page.getByText('The address after the next restart is 192.168.1.25/24')).toBeVisible()
  await page.getByRole('button', { name: 'Go back' }).click()
  await ended(page, 'Keep the address of the node')
  await page.goto('/nodes/system')
  await expect(page.getByText('192.168.1.20/24 today, over end0')).toBeVisible()
})

test('adds a key for SSH, and removes it', async ({ page }) => {
  await signIn(page, '/nodes/system')
  await expect(page.getByRole('row', { name: /alex@laptop/ })).toBeVisible()
  await page.getByRole('link', { name: 'Add key' }).click()
  await page.getByRole('combobox', { name: 'User' }).selectOption('root')
  await page.getByRole('textbox', { name: 'Public key' }).fill('ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8g sam@tablet')
  await panelOf(page).getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Add a key for root')
  await ok(page)
  await page.getByRole('button', { name: 'Remove the key sam@tablet of root' }).click()
  await ended(page, 'Remove a key of root')
})

test('looks why a service has failed, and restarts it', async ({ page }) => {
  await signIn(page)
  // Another service can have failed as well.
  const note = page.getByText(/^(The service fancontrol has failed|fancontrol and smbd\. Their logs say why\.)$/)
  await expect(note).toBeVisible()
  await page.goto('/nodes/services')
  await expect(page.getByRole('menuitem', { name: 'Stop docker', includeHidden: true })).toHaveCount(0)
  await page.getByRole('searchbox', { name: 'Find a service' }).fill('fan speed')
  await page.getByRole('link', { name: 'fancontrol' }).click()
  await expect(page.getByText('There is no fan.')).toBeVisible()
  await page.goBack()
  // Its row has the button that helps, and not only its menu.
  await page.getByRole('button', { name: 'Restart fancontrol' }).click()
  await ended(page, 'Restart fancontrol')
  await ok(page)
  await expect(page.getByRole('searchbox', { name: 'Find a service' })).toHaveValue('fan speed')
  await expect(page.getByRole('row', { name: /fancontrol/ })).toContainText('Runs')
  await page.goto('/')
  await expect(page.getByRole('link', { name: /^Hardware/ })).toContainText(/Good|1 service fails/)
  await expect(note).toHaveCount(0)
})

test('restarts a service that has failed on the overview', async ({ page }) => {
  const problems = [{ kind: 'HEALTH_PROBLEM_KIND_SERVICES', title: 'The service fancontrol has failed', text: 'Its log says why.', subjects: ['fancontrol'] }]
  await page.route('**/GetHealth', (route) => route.fulfill({ json: { problems } }))
  await signIn(page)
  const main = page.getByRole('main')
  await expect(main.getByRole('link', { name: 'Show fancontrol' })).toHaveAttribute('href', '/nodes/services/fancontrol')
  await main.getByRole('button', { name: 'Restart fancontrol', exact: true }).click()
  await ended(page, 'Restart fancontrol')
})

test('shows the disks, and cleans up', async ({ page }) => {
  await signIn(page, '/storage')
  await expect(page.getByRole('row', { name: /NVMe disk/ })).toContainText('Good')
  await expect(page.getByRole('region', { name: 'What uses the space' })).toContainText(/Recipes.*System/)
  await expect(page.getByRole('img', { name: /^System: .* After Clean up / })).toBeVisible()
  await expect(page.getByRole('row', { name: /^What remains of builds/ })).toContainText('310 MB')
  await page.getByRole('button', { name: 'Clean up the node' }).click()
  await ended(page, 'Clean up the node')
  await page.goto('/storage')
  await expect(page.getByText('There is nothing to clean up.')).toBeVisible()
})

test('scans only the node', async ({ page }) => {
  await signIn(page, '/nodes/security')
  await page.getByRole('button', { name: 'Scan the node' }).click()
  await ended(page, /^Scan /)
})
