/// <reference types="node" />
import { expect, type Page, test } from '@playwright/test'

test('the first administrator adds a passkey, signs in, confirms a change, opens an app, renews its access to OpenBao, restores another one, runs a playbook, patches a package, hardens the node, turns the firewall on, updates Nodekeep, and restarts the node with it', async ({ page, context }) => {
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

  await renewAccess(page)
  await restoreApp(page)
  await runPlaybook(page)

  // The scanner downloads its lists first.
  await page.goto('https://nodekeep.home.example.test/security')
  await page.getByRole('button', { name: 'Scan everything' }).click()
  await expect(page.getByRole('main').getByText('succeeded', { exact: true })).toBeVisible({ timeout: 600_000 })
  await page.goto('https://nodekeep.home.example.test/security/cves')
  await expect(page.getByRole('row', { name: /openssl/ }).first()).toBeVisible()

  await page.goto('https://nodekeep.home.example.test/security')
  await page.getByRole('button', { name: 'Apply patch openssl' }).click()
  await expect(page.getByRole('region', { name: 'What it closes' })).toContainText('CVE-')
  await confirm(page, 'Apply patch to openssl')
  await page.goto('https://nodekeep.home.example.test/security')
  await expect(page.getByRole('table', { name: 'Patches' }).or(page.getByText('Everything is up to date.'))).toBeVisible()
  await expect(page.getByRole('button', { name: 'Apply patch openssl' })).toHaveCount(0)

  await page.goBack()
  await page.getByRole('button', { name: 'Undo' }).click()
  await confirm(page, 'Undo: Apply patch to openssl')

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

  // The node is made again from these later.
  await backUp(page)
  await updateNodekeep(page)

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

const notes = `services:
  notes:
    image: busybox:1.37
    init: true
    mem_limit: 32m
    command: sh -c 'date +%s.%N >> /data/index.html; exec httpd -f -p 8080 -h /data'
    expose: [8080]
    volumes: [data:/data]
volumes:
  data:
`

/** Backs up an app that writes a line on each start, and brings it back. The node is its own server for backups. */
async function restoreApp(page: Page) {
  await page.goto('https://nodekeep.home.example.test/add-app')
  await page.getByRole('radio', { name: /compose/i }).check()
  await page.getByRole('textbox', { name: 'compose.yaml' }).fill(notes)
  await page.getByRole('button', { name: 'Continue' }).click()
  await page.getByRole('textbox', { name: 'Name' }).fill('Notes')
  await page.getByRole('button', { name: 'Save' }).click()
  await confirm(page, 'Add Notes')

  await page.goto('https://nodekeep.home.example.test/backups')
  await page.getByRole('radio', { name: /^A server/ }).check()
  const key = await page.getByText(/^ssh-ed25519 /).innerText()
  await page.goto('https://nodekeep.home.example.test/nodes/add-key')
  await page.getByRole('combobox', { name: 'User' }).selectOption('alex')
  await page.getByRole('textbox', { name: 'Public key' }).fill(key)
  await page.getByRole('button', { name: 'Save' }).click()
  await confirm(page, 'Add a key for alex')
  await page.goto('https://nodekeep.home.example.test/backups')
  await page.getByRole('radio', { name: /^A server/ }).check()
  await page.getByRole('textbox', { name: 'Server' }).fill('127.0.0.1')
  await page.getByRole('textbox', { name: 'User' }).fill('alex')
  await page.getByRole('textbox', { name: 'Folder' }).fill('backups')
  await page.getByRole('button', { name: 'Save' }).click()
  await confirm(page, 'Set up backups')
  await backUp(page)

  await page.goto('https://notes.home.example.test')
  await page.getByRole('button', { name: 'Sign in with passkey' }).click()
  await expect(page).toHaveURL('https://notes.home.example.test/')
  const lines = async () => {
    await page.goto('https://notes.home.example.test')
    return (await page.locator('body').innerText()).trim().split(/\s+/)
  }
  const [first] = await lines()
  await page.goto('https://nodekeep.home.example.test/apps')
  await page.getByRole('button', { name: 'Restart Notes' }).click()
  await confirm(page, 'Restart Notes')
  const second = await lines()
  expect(second).toEqual([first, expect.anything()])

  await page.goto('https://nodekeep.home.example.test/backups/notes')
  await page.getByRole('button', { name: 'Test this backup' }).click()
  await expect(page.getByRole('main').getByText('succeeded', { exact: true })).toBeVisible({ timeout: 60_000 })
  await page.goto('https://nodekeep.home.example.test/backups/notes')
  await page.getByRole('radio', { name: /^Replace/ }).check()
  await page.getByRole('button', { name: /^Restore Notes/ }).click()
  await confirm(page, /^Restore Notes from/)
  const restored = await lines()
  expect(restored).toEqual([first, expect.anything()])
  expect(restored).not.toEqual(second)
}

const playbook = `- name: Restart the notes
  hosts: localhost
  tasks:
    - name: Write a file
      ansible.builtin.copy:
        dest: /etc/nodekeep-test.conf
        content: "{{ ansible_facts.distribution }}"
        mode: "0644"
    - name: Restart the notes
      nodekeep.core.app:
        name: notes
        state: restarted
    - name: Wait until they answer
      ansible.builtin.command: docker exec notes wget -qO- http://127.0.0.1:8080
      register: answer
      until: answer.rc == 0
      retries: 20
      delay: 1
`

/** Replaces the credentials of Nodekeep and of an app in the real OpenBao. */
async function renewAccess(page: Page) {
  await page.goto('https://nodekeep.home.example.test/secrets/vault')
  await page.getByRole('button', { name: 'Renew the access of Nodekeep' }).click()
  await confirm(page, 'Renew the access of Nodekeep to OpenBao')
  await page.goto('https://nodekeep.home.example.test/secrets/access')
  await page.getByRole('region', { name: 'Whoami' }).getByRole('checkbox', { name: /^whoami asks/ }).check()
  await page.getByRole('button', { name: 'Save the access of Whoami' }).click()
  await confirm(page, 'Let Whoami read OpenBao')
  await page.goto('https://nodekeep.home.example.test/secrets/access')
  await page.getByRole('button', { name: 'Renew the access of Whoami' }).click()
  await confirm(page, 'Renew the access of Whoami to OpenBao')
}

/** Runs a playbook with the Ansible of Debian. */
async function runPlaybook(page: Page) {
  await page.goto('https://nodekeep.home.example.test/automation/playbook')
  await page.getByRole('textbox', { name: 'Name' }).fill('restart-notes')
  await page.getByRole('textbox', { name: 'Playbook' }).fill(playbook)
  await expect(page.getByText('The playbook can run.')).toBeVisible()
  await page.getByRole('button', { name: 'Save' }).click()
  await confirm(page, 'Save the playbook restart-notes')
  await page.goto('https://nodekeep.home.example.test/automation/playbooks')
  await page.getByRole('button', { name: 'Check restart-notes' }).click()
  await confirm(page, 'Check the playbook restart-notes')
  await page.goto('https://nodekeep.home.example.test/automation/playbooks')
  await page.getByRole('button', { name: 'Run restart-notes' }).click()
  await confirm(page, 'Run the playbook restart-notes')
}

/** Updates Nodekeep. The first release does not start, so the old version has to come back. */
async function updateNodekeep(page: Page) {
  const update = async (status: string) => {
    await page.goto('https://nodekeep.home.example.test/settings')
    await page.getByRole('button', { name: 'Update Nodekeep' }).click()
    await confirm(page, /^Update Nodekeep to/, status)
  }
  const version = page.getByRole('region', { name: 'Nodekeep' }).getByText(/^Version [^ ]+$/)
  await page.goto('https://nodekeep.home.example.test/settings')
  const old = await version.innerText()
  await update('failed')
  await expect(page.getByText(/does not work on this node, so version .* is back/).first()).toBeVisible()
  await page.goto('https://nodekeep.home.example.test/settings')
  await expect(version).toHaveText(old)
  await update('succeeded')
  await page.goto('https://nodekeep.home.example.test/settings')
  await expect(version).not.toHaveText(old)
}

async function backUp(page: Page) {
  await page.goto('https://nodekeep.home.example.test/backups')
  await page.getByRole('button', { name: 'Back up everything' }).click()
  await expect(page.getByRole('main').getByText('succeeded', { exact: true })).toBeVisible({ timeout: 120_000 })
}

/** Uses the passkey. After several times in a row, Pocket ID wants a pause of a few seconds. */
async function confirmWithPasskey(page: Page) {
  await page.getByRole('link', { name: 'Confirm with passkey' }).click()
  await page.getByRole('button', { name: 'Sign in with passkey' }).click()
  const again = page.getByRole('button', { name: 'Try again' })
  await expect(async () => {
    if (await again.isVisible()) await again.click()
    await page.waitForURL('https://nodekeep.home.example.test/**', { timeout: 5_000 })
  }).toPass({ timeout: 60_000 })
}

async function keep(page: Page) {
  await confirmWithPasskey(page)
  await page.getByRole('button', { name: 'Keep' }).click({ timeout: 300_000 })
  await expect(page.getByRole('main').getByText('succeeded', { exact: true })).toBeVisible({ timeout: 120_000 })
}

async function confirm(page: Page, title: string | RegExp, status = 'succeeded') {
  await confirmWithPasskey(page)
  await expect(page.getByRole('heading', { name: title, level: 1 })).toBeVisible()
  await expect(page.getByRole('main').getByText(status, { exact: true })).toBeVisible({ timeout: 420_000 })
}
