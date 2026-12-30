/// <reference types="node" />
import { expect, type Page, test } from '@playwright/test'

test('the first administrator adds a passkey, signs in, confirms a change, opens an app, patches a package, hardens the node, turns the firewall on, and restarts the node with it', async ({ page, context }) => {
  const devtools = await context.newCDPSession(page)
  await devtools.send('WebAuthn.enable')
  await devtools.send('WebAuthn.addVirtualAuthenticator', {
    options: { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true },
  })

  await page.goto(process.env.NODEKEEP_TEST_LINK ?? '')
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await page.getByRole('button', { name: 'Don’t stay signed in' }).click()
  await expect(page.getByRole('button', { name: 'Add passkey' })).toBeVisible()

  // The code opens the account in Pocket ID, but not Nodekeep, which wants a passkey.
  await page.goto('https://nodekeep.home.example.test/auth/login')
  await expect(page).toHaveURL('https://nodekeep.home.example.test/sign-in?problem=denied')

  await page.goto('https://id.home.example.test/signup/add-passkey')
  await page.getByRole('button', { name: 'Add passkey' }).click()
  await expect(page).toHaveURL(/settings\/account/)
  await context.clearCookies()

  await page.goto('https://nodekeep.home.example.test/platform')
  await page.getByRole('link', { name: 'Sign in with passkey' }).click()
  await page.getByRole('button', { name: 'Sign in with passkey' }).click()
  await expect(page.getByRole('heading', { name: 'Platform', level: 1 })).toBeVisible()

  await page.getByRole('button', { name: 'Restart CoreDNS' }).click()
  await confirm(page, 'Restart CoreDNS')

  // The app shows the headers of each request.
  await page.goto('https://nodekeep.home.example.test/add-app')
  await page.getByRole('radio', { name: /^An image/ }).check()
  await page.getByRole('textbox', { name: 'Image' }).fill('traefik/whoami:v1.11.0')
  await page.getByRole('button', { name: 'Continue' }).click()
  await page.getByRole('button', { name: 'Save' }).click()
  await confirm(page, 'Add Whoami')
  await page.goto('https://whoami.home.example.test/hello?name=Alex')
  await page.getByRole('button', { name: 'Sign in with passkey' }).click()
  await expect(page.getByText('Remote-User: alex-example')).toBeVisible()
  await expect(page).toHaveURL('https://whoami.home.example.test/hello?name=Alex')
  // Neither a visitor nor a stranger can pretend to be somebody.
  expect(await page.evaluate(async () => (await fetch('/', { headers: { Remote_User: 'somebody' } })).text())).not.toContain('somebody')
  await context.clearCookies({ domain: 'whoami.home.example.test' })
  const stranger = await page.evaluate(async () => (await fetch('/', { headers: { 'Remote-User': 'alex-example' } })).status)
  expect(stranger).toBe(401)

  // The scanner downloads its lists first.
  await page.goto('https://nodekeep.home.example.test/security')
  await page.getByRole('button', { name: 'Scan everything' }).click()
  await expect(page.getByRole('main').getByText('succeeded', { exact: true })).toBeVisible({ timeout: 600_000 })
  await page.goto('https://nodekeep.home.example.test/security/cves')
  await expect(page.getByRole('row', { name: /openssl/ }).first()).toBeVisible()

  await page.goto('https://nodekeep.home.example.test/security')
  await page.getByRole('button', { name: 'Apply patch openssl' }).click()
  await expect(page.getByRole('region', { name: 'What it closes' })).toContainText('CVE-')
  await confirm(page, 'Patch openssl')
  await page.goto('https://nodekeep.home.example.test/security')
  await expect(page.getByRole('table', { name: 'Patches' }).or(page.getByText('Everything is up to date.'))).toBeVisible()
  await expect(page.getByRole('button', { name: 'Apply patch openssl' })).toHaveCount(0)

  await page.goBack()
  await page.getByRole('button', { name: 'Undo' }).click()
  await confirm(page, 'Undo: Patch openssl')

  // What locks nobody out stays after Keep. The rest of the test needs SSH and sudo.
  await page.goto('https://nodekeep.home.example.test/security/hardening')
  await page.getByRole('button', { name: 'Check the hardening' }).click()
  await expect(page.getByRole('main').getByText('succeeded', { exact: true })).toBeVisible({ timeout: 120_000 })
  await page.goto('https://nodekeep.home.example.test/security/hardening')
  await page.getByRole('button', { name: 'Fix all' }).click()
  await keep(page)
  await expect(page.getByText('This is still open')).toHaveCount(0)

  await page.goto('https://nodekeep.home.example.test/firewall')
  await page.getByRole('button', { name: 'Turn on the firewall' }).click()
  await keep(page)

  await page.goto('https://nodekeep.home.example.test/nodes/system')
  await page.getByRole('textbox', { name: 'Name', exact: true }).fill('cellar')
  await page.getByRole('combobox', { name: 'Time zone' }).selectOption('Europe/Lisbon')
  await page.getByRole('button', { name: 'Save name and time' }).click()
  await confirm(page, 'Change the node')
  await page.goto('https://nodekeep.home.example.test/nodes/system')
  await expect(page.getByRole('textbox', { name: 'Name', exact: true })).toHaveValue('cellar')
  // The test in a container cannot change its network.
  const address = page.getByRole('combobox', { name: 'Address' })
  if (await address.isVisible()) {
    await address.selectOption('Fixed')
    await page.getByRole('button', { name: 'Save network' }).click()
    await confirm(page, 'Change the address of the node')
  }
  await page.goto('https://nodekeep.home.example.test/nodes')
  await page.getByRole('button', { name: 'Restart the node' }).click()
  await confirm(page, 'Restart the node')
  await expect(page.getByText('The node has restarted, and everything runs again.')).toBeVisible()
})

async function keep(page: Page) {
  await page.getByRole('link', { name: 'Confirm with passkey' }).click()
  await page.getByRole('button', { name: 'Sign in with passkey' }).click()
  await page.getByRole('button', { name: 'Keep' }).click({ timeout: 300_000 })
  await expect(page.getByRole('main').getByText('succeeded', { exact: true })).toBeVisible({ timeout: 120_000 })
}

async function confirm(page: Page, title: string) {
  await page.getByRole('link', { name: 'Confirm with passkey' }).click()
  await page.getByRole('button', { name: 'Sign in with passkey' }).click()
  await expect(page.getByRole('heading', { name: title, level: 1 })).toBeVisible()
  await expect(page.getByRole('main').getByText('succeeded', { exact: true })).toBeVisible({ timeout: 420_000 })
}
