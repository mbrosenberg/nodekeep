/// <reference types="node" />
import { expect, type Page, test } from '@playwright/test'
import * as node from '../node'

test('the first administrator adds a passkey, signs in, makes a change, opens an app, signs in to it, renews its access to OpenBao, restores another one, runs a playbook, uses the terminal of the node, patches a package, hardens the node, turns the firewall on, limits an app, updates Nodekeep, and restarts the node with it', async ({ page, context }) => {
  const devtools = await context.newCDPSession(page)
  await devtools.send('WebAuthn.enable')
  await devtools.send('WebAuthn.addVirtualAuthenticator', {
    options: { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true },
  })

  await page.goto(process.env.NODEKEEP_TEST_LINK ?? '')
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await page.getByRole('button', { name: 'Don’t stay signed in' }).click()
  await expect(page.getByRole('button', { name: 'Add passkey' })).toBeVisible()

  // The code opens the account in Pocket ID, but Nodekeep wants a passkey each time.
  await page.goto('https://home.example.test/auth/login')
  await expect(page.getByRole('button', { name: 'Continue with passkey' })).toBeVisible()

  await page.goto('https://id.home.example.test/signup/add-passkey')
  await page.getByRole('button', { name: 'Add passkey' }).click()
  await expect(page).toHaveURL(/settings\/account/)
  await context.clearCookies()

  await page.goto('https://home.example.test/nodes/platform')
  await page.getByRole('link', { name: 'Sign in with passkey' }).click()
  await page.getByRole('button', { name: 'Sign in with passkey' }).click()
  await expect(page.getByRole('link', { name: 'Platform', exact: true })).toHaveAttribute('aria-current', 'page')

  await page.getByRole('button', { name: 'Restart CoreDNS' }).click()
  await ended(page, 'Restart CoreDNS')

  // The app shows the headers of each request.
  await page.goto('https://home.example.test/add-app')
  await page.getByRole('radio', { name: /^An image/ }).check()
  await page.getByRole('textbox', { name: 'Image' }).fill('traefik/whoami:v1.11.0')
  await page.getByRole('button', { name: 'Continue' }).click()
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Add Whoami')
  await page.goto('https://whoami.home.example.test/hello?name=Alex')
  await page.getByRole('button', { name: 'Sign in with passkey' }).click()
  await expect(page.getByText('Remote-User: alex-example')).toBeVisible()
  await expect(page).toHaveURL('https://whoami.home.example.test/hello?name=Alex')
  // Neither a visitor nor a stranger can pretend to be somebody.
  expect(await page.evaluate(async () => (await fetch('/', { headers: { Remote_User: 'somebody' } })).text())).not.toContain('somebody')
  const visit = await context.cookies('https://whoami.home.example.test')
  await context.clearCookies({ domain: 'whoami.home.example.test' })
  const stranger = await page.evaluate(async () => (await fetch('/', { headers: { 'Remote-User': 'alex-example' } })).status)
  expect(stranger).toBe(401)
  await context.addCookies(visit)

  await signOnToApp(page)
  await renewAccess(page)
  await restoreApp(page)
  await runPlaybook(page)
  await useTerminal(page)
  if (process.env.NODEKEEP_TEST_DISK) await takeDisk(page, process.env.NODEKEEP_TEST_DISK)

  // The scanner downloads its lists first.
  await page.goto('https://home.example.test/security')
  await page.getByRole('button', { name: 'Scan everything' }).click()
  await expect(page.getByRole('main').getByText('succeeded', { exact: true })).toBeVisible({ timeout: 600_000 })
  await page.goto('https://home.example.test/security/cves')
  await expect(page.getByRole('row', { name: /openssl/ }).first()).toBeVisible()

  await page.goto('https://home.example.test/security/patches')
  await page.getByRole('button', { name: 'Apply patch openssl' }).click()
  await ended(page, 'Apply patch to openssl')
  await expect(page.getByRole('list', { name: 'Log' })).toContainText('It closes CVE-')
  await page.goto('https://home.example.test/security/patches')
  await expect(page.getByRole('table', { name: 'Patches' }).or(page.getByText('Everything is up to date.'))).toBeVisible()
  await expect(page.getByRole('button', { name: 'Apply patch openssl' })).toHaveCount(0)

  await page.goBack()
  await page.getByRole('button', { name: 'Undo' }).click()
  await ended(page, 'Undo: Apply patch to openssl')

  // What locks nobody out stays after Keep. The rest of the test needs SSH and sudo.
  await page.goto('https://home.example.test/security/hardening')
  await page.getByRole('button', { name: 'Check the hardening' }).click()
  await expect(page.getByRole('main').getByText('succeeded', { exact: true })).toBeVisible({ timeout: 120_000 })
  await page.goto('https://home.example.test/security/hardening')
  await page.getByRole('button', { name: 'Fix all' }).click()
  await node.keep(page, /^Fix \d+ rules$/, 300_000)
  await expect(page.getByText('This is still open')).toHaveCount(0)

  await page.goto('https://home.example.test/network/firewall')
  await page.getByRole('button', { name: 'Turn on the firewall' }).click()
  await node.keep(page, 'Turn the firewall on', 300_000)

  await limitNotes(page)

  // The node is made again from these later.
  await backUp(page)
  await updateNodekeep(page)

  await page.goto('https://home.example.test/nodes/system')
  await page.getByRole('textbox', { name: 'Name', exact: true }).fill('cellar')
  // It is not night there, so no job begins in the middle of the test.
  await page.getByRole('combobox', { name: 'Time zone' }).selectOption(new Date().getUTCHours() < 12 ? 'Asia/Tokyo' : 'Europe/Lisbon')
  await page.getByRole('button', { name: 'Save name and time' }).click()
  await ended(page, 'Change the node')
  await page.goto('https://home.example.test/nodes/system')
  await expect(page.getByRole('textbox', { name: 'Name', exact: true })).toHaveValue('cellar')
  // The test in a container cannot change its network.
  const address = page.getByRole('combobox', { name: 'Address' })
  if (await address.isVisible()) {
    await address.selectOption('Fixed')
    await page.getByRole('button', { name: 'Save network' }).click()
    await ended(page, 'Change the address of the node')
  }
  await page.goto('https://home.example.test/nodes')
  await page.getByRole('button', { name: 'Restart the node' }).click()
  await ended(page, 'Restart the node')
  await expect(page.getByText('The node has restarted, and everything runs again.')).toBeVisible()
})

/** Signs in to an app at the real Pocket ID, as the app itself would do it. */
async function signOnToApp(page: Page) {
  const configuration = 'https://home.example.test/apps/whoami/configuration'
  await page.goto(configuration)
  await page.getByRole('textbox', { name: 'Callbacks' }).fill('/callback')
  await page.getByRole('button', { name: 'Turn on the single sign-on' }).click()
  await ended(page, 'Turn on the single sign-on of Whoami')
  const secret = async () => {
    await page.goto(configuration)
    await page.getByRole('button', { name: 'Show value of OIDC_CLIENT_SECRET' }).click()
    await ended(page, 'Show OIDC_CLIENT_SECRET of Whoami')
    return page.getByRole('main').locator('code').innerText()
  }
  // The name that the app learns, or why Pocket ID refuses it.
  const signInWith = async (secret: string) => {
    const callback = 'https://whoami.home.example.test/callback'
    const query = new URLSearchParams({ response_type: 'code', client_id: 'app-whoami', redirect_uri: callback, scope: 'openid profile groups', state: 'a-state-of-the-app' })
    await page.goto(`https://id.home.example.test/authorize?${query.toString()}`)
    // This browser does not stay signed in, so Pocket ID wants the passkey for each app.
    await page.getByRole('button', { name: 'Sign in with passkey' }).click()
    await page.waitForURL(/whoami\.home\.example\.test\/callback/)
    const code = new URL(page.url()).searchParams.get('code') ?? ''
    // An app reads there where to ask for the tokens and the person, and reaches only public addresses.
    await page.goto('https://id.home.example.test/.well-known/openid-configuration')
    return page.evaluate(
      async ([code, secret, callback]) => {
        const addresses = (await (await fetch(location.href)).json()) as { token_endpoint: string; userinfo_endpoint: string }
        const body = new URLSearchParams({ grant_type: 'authorization_code', code, redirect_uri: callback, client_id: 'app-whoami', client_secret: secret })
        const tokens = (await (await fetch(addresses.token_endpoint, { method: 'POST', body })).json()) as { access_token?: string; error?: string }
        if (!tokens.access_token) return tokens.error
        const answer = await fetch(addresses.userinfo_endpoint, { headers: { Authorization: `Bearer ${tokens.access_token}` } })
        return ((await answer.json()) as { preferred_username: string }).preferred_username
      },
      [code, secret, callback] as const,
    )
  }
  const first = await secret()
  expect(await signInWith(first)).toBe('alex-example')
  await page.goto(configuration)
  await page.getByRole('button', { name: 'Renew the secret of Whoami' }).click()
  await ended(page, 'Renew the secret of the single sign-on of Whoami')
  expect(await signInWith(first)).toBe('invalid_client')
  expect(await signInWith(await secret())).toBe('alex-example')
}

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
  await page.goto('https://home.example.test/add-app')
  await page.getByRole('radio', { name: /compose/i }).check()
  await page.getByRole('textbox', { name: 'compose.yaml' }).fill(notes)
  await page.getByRole('button', { name: 'Continue' }).click()
  await page.getByRole('textbox', { name: 'Name' }).fill('Notes')
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Add Notes')

  await page.goto('https://home.example.test/backups')
  await page.getByRole('radio', { name: /^A server/ }).check()
  const key = await page.getByText(/^ssh-ed25519 /).innerText()
  await page.goto('https://home.example.test/nodes/add-key')
  await page.getByRole('combobox', { name: 'User' }).selectOption('alex')
  await page.getByRole('textbox', { name: 'Public key' }).fill(key)
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Add a key for alex')
  await page.goto('https://home.example.test/backups')
  await page.getByRole('radio', { name: /^A server/ }).check()
  await page.getByRole('textbox', { name: 'Server' }).fill('127.0.0.1')
  await page.getByRole('textbox', { name: 'User' }).fill('alex')
  await page.getByRole('textbox', { name: 'Folder' }).fill('backups')
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Set up backups')
  await backUp(page)

  await page.goto('https://notes.home.example.test')
  await page.getByRole('button', { name: 'Sign in with passkey' }).click()
  await expect(page).toHaveURL('https://notes.home.example.test/')
  const lines = async () => {
    await page.goto('https://notes.home.example.test')
    return (await page.locator('body').innerText()).trim().split(/\s+/)
  }
  const [first] = await lines()
  await page.goto('https://home.example.test/apps')
  await page.getByRole('button', { name: 'Restart Notes' }).click()
  await ended(page, 'Restart Notes')
  const second = await lines()
  expect(second).toEqual([first, expect.anything()])

  await page.goto('https://home.example.test/backups/notes')
  await page.getByRole('button', { name: 'Test this backup' }).click()
  await expect(page.getByRole('main').getByText('succeeded', { exact: true })).toBeVisible({ timeout: 60_000 })
  await page.goto('https://home.example.test/backups/notes')
  await page.getByRole('radio', { name: /^Replace/ }).check()
  await page.getByRole('button', { name: /^Restore Notes/ }).click()
  await ended(page, /^Restore Notes from/)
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
  await page.goto('https://home.example.test/containers/openbao')
  await page.getByRole('button', { name: 'Renew the access of Nodekeep' }).click()
  await ended(page, 'Renew the access of Nodekeep to OpenBao')
  await page.goto('https://home.example.test/apps/whoami/configuration')
  await page.getByRole('region', { name: 'Access to OpenBao' }).getByRole('checkbox', { name: /^whoami asks/ }).check()
  await page.getByRole('button', { name: 'Save the access of Whoami' }).click()
  await ended(page, 'Let Whoami read OpenBao')
  await page.goto('https://home.example.test/apps/whoami/configuration')
  await page.getByRole('button', { name: 'Renew the access of Whoami' }).click()
  await ended(page, 'Renew the access of Whoami to OpenBao')
}

/** Runs a playbook with the Ansible of Debian. */
async function runPlaybook(page: Page) {
  await page.goto('https://home.example.test/automation/playbook')
  await page.getByRole('textbox', { name: 'Name' }).fill('restart-notes')
  await page.getByRole('textbox', { name: 'Playbook' }).fill(playbook)
  await expect(page.getByText('The playbook can run.')).toBeVisible()
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Save the playbook restart-notes')
  await page.goto('https://home.example.test/automation/playbooks')
  await page.getByRole('button', { name: 'Check restart-notes' }).click()
  await ended(page, 'Check the playbook restart-notes')
  await page.goto('https://home.example.test/automation/playbooks')
  await page.getByRole('button', { name: 'Run restart-notes' }).click()
  await ended(page, 'Run the playbook restart-notes')
}

/** Uses the shell of root on the node, and looks for what it leaves behind. */
async function useTerminal(page: Page) {
  const shell = page.getByRole('group', { name: 'Terminal' })
  const enter = async (command: string, answer: string) => {
    await page.keyboard.type(`${command}\n`)
    await expect(shell.getByText(answer, { exact: true })).toBeVisible()
  }
  const left = 'pgrep --count --full "sleep 98765[4]"'
  await page.goto('https://home.example.test/nodes/terminal')
  await page.getByRole('button', { name: 'Turn on' }).click()
  await expect(shell.getByText(/^root@/)).toBeVisible()
  await enter('id --user --name', 'root')
  await enter('(trap "" HUP TERM; setsid nohup sleep 987654 >/dev/null 2>&1 &); sleep 1; echo it runs', 'it runs')
  await enter(left, '1')
  await page.keyboard.type('exit\n')
  await page.getByRole('button', { name: 'Open terminal' }).click()
  await expect(shell.getByText(/^root@/)).toBeVisible()
  await enter(left, '0')

  // The shell ends with the agent, and the next agent does not turn the terminal on again.
  await page.keyboard.type('systemctl restart nodekeep-agent\n')
  await expect(page.getByRole('button', { name: 'Turn on' })).toBeVisible({ timeout: 120_000 })
  const recordings = page.getByRole('table', { name: 'Recordings' }).getByRole('row')
  await expect(recordings).toHaveCount(3)
  await recordings.nth(1).getByRole('link', { name: /^Show/ }).click()
  await expect(page.getByRole('group', { name: 'Recording' }).getByText('systemctl restart nodekeep-agent')).toBeVisible()
  await expect(page.getByText('Do not rely on this recording')).toHaveCount(0)
}

const films = `services:
  films:
    image: busybox:1.37
    init: true
    mem_limit: 32m
    command: sh -c 'date +%s.%N >> /data/lines; exec sleep infinity'
    volumes: [/srv/media/films:/data]
`

/** Erases the second disk, takes it out of use, uses it again as it is, and gives it to an app. guest.sh pulls it later. */
async function takeDisk(page: Page, serial: string) {
  const storage = 'https://home.example.test/storage'
  const take = async (what: RegExp) => {
    await page.goto(storage)
    await page.getByRole('link', { name: /^Use disk .*2\.0 GB$/ }).click()
    await page.getByRole('textbox', { name: 'Name' }).fill('media')
    await page.getByRole('radio', { name: what }).check()
    await page.getByRole('button', { name: 'Use disk' }).click()
  }
  await take(/^Erase it/)
  await expect(page.getByRole('dialog')).toContainText(serial)
  await node.agree(page, /^Erase the .* and use it as media/)
  await ended(page, /^Erase the .* and use it as media$/)
  await page.goto(storage)
  await page.getByRole('button', { name: 'Remove Media' }).click()
  await ended(page, 'Remove the disk media')
  await take(/^Keep what is on it.*“media”.*ext4/)
  await ended(page, /^Use the .* as media$/)

  await page.goto('https://home.example.test/add-app')
  await page.getByRole('radio', { name: /compose/i }).check()
  await page.getByRole('textbox', { name: 'compose.yaml' }).fill(films)
  await page.getByRole('button', { name: 'Continue' }).click()
  await page.getByRole('textbox', { name: 'Name' }).fill('Films')
  await page.getByRole('checkbox', { name: /^People open it in the browser/ }).uncheck()
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Add Films')
  await page.goto(storage)
  await expect(page.getByRole('row', { name: /^Media/ })).toContainText('Films')
}

/** Lets an app connect to one name only. guest.sh tests what it reaches. */
async function limitNotes(page: Page) {
  await page.goto('https://home.example.test/apps/notes/connections')
  await page.getByRole('radio', { name: /^Only these/ }).check()
  await page.getByRole('textbox', { name: 'Destinations' }).fill('deb.debian.org 80')
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Limit what Notes connects to')
}

/** Updates Nodekeep. The first release does not start, so the old version has to come back. */
async function updateNodekeep(page: Page) {
  const update = async (status: string) => {
    await page.goto('https://home.example.test/nodes/platform')
    await page.getByRole('button', { name: 'Update Nodekeep' }).click()
    await ended(page, /^Update Nodekeep to/, status)
  }
  const version = page.getByRole('region', { name: 'Nodekeep' }).getByText(/^Version [^ ]+$/)
  await page.goto('https://home.example.test/nodes/platform')
  const old = await version.innerText()
  await update('failed')
  await expect(page.getByText(/does not work on this node, so version .* is back/).first()).toBeVisible()
  await page.goto('https://home.example.test/nodes/platform')
  await expect(version).toHaveText(old)
  await update('succeeded')
  await page.goto('https://home.example.test/nodes/platform')
  await expect(version).not.toHaveText(old)
}

async function backUp(page: Page) {
  await page.goto('https://home.example.test/backups')
  await page.getByRole('button', { name: 'Back up everything' }).click()
  await expect(page.getByRole('main').getByText('succeeded', { exact: true })).toBeVisible({ timeout: 120_000 })
}

/** Waits until the run of a change has ended. */
const ended = (page: Page, title: string | RegExp, status = 'succeeded') => node.ended(page, title, { status, timeout: 420_000 })
