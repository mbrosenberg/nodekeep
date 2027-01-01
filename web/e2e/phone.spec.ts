import { expect, type Locator, type Page, test } from '@playwright/test'
import { choose, ended, ok, receipt, scan, signIn } from './node'

test('restarts an app on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 500 })
  await signIn(page, '/apps')
  const more = page.getByRole('button', { name: 'More for Recipes' })
  await choose(page, 'Recipes', 'Restart Recipes')
  await receipt(page, 'Restarted')
  // The list is where it was.
  await expect(more).toBeInViewport()
  expect(await page.evaluate(() => window.scrollY)).toBeGreaterThan(0)
  await page.getByRole('button', { name: 'Menu' }).click()
  await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'History' }).click()
  await expect(page.getByRole('heading', { name: 'History' })).toBeVisible()
})

test('has one row of buttons for an app, with the others behind one more', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await scan(page)
  await page.goto('/apps/photos')
  const header = page.getByRole('main').locator('header')
  const more = header.getByRole('button', { name: 'More for Photos' })
  const stop = header.getByRole('menuitem', { name: 'Stop Photos' })
  const tops = async () => new Set(await header.locator('button:visible, a:visible').evaluateAll((buttons) => buttons.filter((button) => !button.closest('[data-notices]')).map((button) => button.getBoundingClientRect().top)))
  await expect(header.getByRole('button', { name: 'Update Photos' })).toBeVisible()
  expect((await tops()).size).toBe(1)
  await expect(stop).toBeHidden()

  await more.press('Enter')
  await expect(more).toHaveAttribute('aria-expanded', 'true')
  await expect(header.getByRole('menuitem', { name: 'Restart Photos' })).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(more).toBeFocused()
  await expect(stop).toBeHidden()
  await more.tap()
  await expect(stop).toBeInViewport({ ratio: 1 })
  await page.getByRole('heading', { name: 'Photos', level: 1 }).tap()
  await expect(stop).toBeHidden()
})

test('shows an app as a few lines, with its state at its name and its buttons in one row', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await scan(page)
  await page.goto('/apps')
  const row = page.getByRole('row', { name: /^Photos/ })
  const middleOf = async (part: Locator) => {
    await expect(part).toBeVisible()
    const box = await part.boundingBox()
    return box ? box.y + box.height / 2 : 0
  }
  expect(Math.abs((await middleOf(row.getByRole('link', { name: 'Photos', exact: true }))) - (await middleOf(row.getByText('Runs'))))).toBeLessThan(5)
  expect(Math.abs((await middleOf(row.getByRole('button', { name: 'Update Photos' }))) - (await middleOf(row.getByRole('button', { name: 'More for Photos' }))))).toBeLessThan(5)
  await expect(row.getByRole('link', { name: 'Vulnerabilities of Photos' })).toBeVisible()
  await expect(row).toContainText(/\d\.\d\.\d is there/)
})

test('wraps the lines of a log on a phone', async ({ page }) => {
  // Here, each of the lines is too long.
  await page.setViewportSize({ width: 300, height: 844 })
  await signIn(page, '/apps/photos/logs')
  const log = page.getByRole('list', { name: 'Log' })
  await expect(log.getByText('Listening on port 8080').first()).toBeVisible()
  expect(await log.evaluate((list) => list.scrollWidth - list.clientWidth)).toBeLessThanOrEqual(0)
})

test('the form for a disk opens where a thumb can reach it', async ({ page }) => {
  await signIn(page, '/storage')
  await page.getByRole('link', { name: 'Use disk Example Films' }).click()
  const form = page.getByRole('form', { name: /^Use USB disk/ })
  await expect(form.getByRole('button', { name: 'Use disk' })).toBeInViewport()
  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0)
})

/** What is too small for a finger. A link in the middle of a sentence is as high as its line. */
const small = (page: Page) =>
  page.evaluate(() =>
    [...document.querySelectorAll<HTMLElement>('main :is(button, a, input, select, textarea), [role=dialog] :is(button, a, input, select, textarea)')]
      .filter((control) => {
        const { width, height } = control.getBoundingClientRect()
        if (width < 2 || height < 2 || control.closest('[inert]')) return false
        const isInSentence = control.matches('a, button') && [...(control.parentElement?.childNodes ?? [])].some((node) => node.nodeType === Node.TEXT_NODE && node.textContent?.trim())
        const label = control.closest('label')
        const heights = [control, ...(label ? [label] : [])].flatMap((box) => [box.getBoundingClientRect().height, ...['::before', '::after'].map((part) => getComputedStyle(box, part)).map(({ content, position, height }) => (content !== 'none' && position === 'absolute' ? Number.parseFloat(height) || 0 : 0))])
        return !isInSentence && Math.max(...heights) < 39.5
      })
      .map((control) => `${control.tagName} ${control.getAttribute('aria-label') ?? control.textContent?.trim().slice(0, 40)}`),
  )

/** What a finger opens that presses the words of something else. */
const covered = (page: Page) =>
  page.evaluate(() =>
    [...document.querySelectorAll<HTMLElement>('main :is(a, button)')]
      .filter((control) => !control.closest('[inert]'))
      .flatMap((control) => {
        control.scrollIntoView({ block: 'center' })
        const words: Node[] = []
        for (const texts = document.createTreeWalker(control, NodeFilter.SHOW_TEXT); texts.nextNode(); ) if (!texts.currentNode.parentElement?.closest('.sr-only')) words.push(texts.currentNode)
        const lines = words.flatMap((text) => {
          const range = document.createRange()
          range.selectNodeContents(text)
          return [...range.getClientRects()]
        })
        // A little inside of each line of the text.
        return lines.filter(({ width, height }) => width > 4 && height > 8).flatMap(({ left, top, width, height }) =>
          [0.25, 0.75].flatMap((share) => {
            const other = document.elementFromPoint(left + width / 2, top + height * share)?.closest('a, button')
            return other && !control.contains(other) && !other.contains(control) ? [`${control.textContent?.trim().slice(0, 40)} under ${other.getAttribute('aria-label') ?? other.textContent?.trim().slice(0, 40)}`] : []
          }),
        )
      }),
  )

test('no page is wider than a phone, and a finger finds everything on it', async ({ page }) => {
  await scan(page)
  for (const path of [
    '/', '/apps', '/apps/photos', '/apps/photos/security', '/apps/photos/network', '/apps/photos/data', '/apps/photos/settings', '/apps/photos/settings/values', '/apps/photos/settings/source', '/apps/photos/settings/add-secret', '/apps/photos/settings/change-secret?name=DB_PASSWORD', '/apps/photos/logs', '/apps/photos/history', '/containers/photos-web/version', '/apps/photos/compose', '/apps/photos/database?container=photos-db', '/add-app',
    '/containers/photos-web', '/containers/photos-web/logs', '/containers/photos-web/terminal', '/nodes/platform', '/storage/images', '/storage/volumes', '/storage/files', '/storage/files?folder=/srv&path=library/films', '/storage/files?app=photos', '/storage/files?volume=photos_data', '/storage/files/text?volume=recipes_data', '/add-app?container=wiki',
    '/secrets', '/containers/openbao', '/secrets/add', '/secrets?open=apps/photos/DB_PASSWORD', '/secrets/change?path=apps/photos&name=DB_PASSWORD', '/people/groups/add', '/people/groups/change?group=family', '/people', '/people/groups', '/people/user-sam', '/people/add', '/start', '/network', '/network/addresses', '/network/address', '/network/address?host=photos.home.example.dev', '/network/address?host=doorbell.home.example.dev', '/network/domain', '/network/names', '/network/firewall', '/network/firewall/rule', '/network/vpn', '/security', '/security?map=true', '/security/patches', '/security/place?id=photos', '/nodes/security', '/security/cves', '/security/cves?open=CVE-2099-0101', '/security/patches?open=node/openssl', '/security/cves/accept?ids=["CVE-2099-0101","CVE-2099-0801"]', '/security/cves?only=accepted', '/security/hardening', '/security/hardening?state=all&unfolded=["SSH and logins","Docker"]&open=docker-power', '/security/hardening?state=accepted', '/backups', '/backups/target', '/backups/photos', '/backups/photos/files', '/backups/photos/files?part=photos_data&path=albums', '/automation', '/automation/add-job', '/automation/add-job?template=update-app', '/automation/job?name=release-recipes', '/automation/job/change?name=release-recipes', '/automation/playbooks', '/automation/add-playbook', '/automation/add-playbook?from=here', '/automation/playbook?name=release-recipes', '/automation/playbook/values?name=release-recipes', '/nodes', '/nodes/system', '/nodes/system/name', '/nodes/system/address', '/nodes/system/add-key', '/nodes?days=30', '/nodes/services', '/nodes/services?open=smbd', '/storage', '/storage/move', '/nodes/terminal', '/nodes/log', '/history', '/history?show=secrets', '/settings', '/settings/github', '/settings/sign-of-life', '/settings/messages', '/settings/email', '/settings/mail-server',
  ]) {
    await page.goto(path)
    await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
    await page.waitForLoadState('load')
    await expect(page.getByText(/^Asking /)).toHaveCount(0)
    expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth), path).toBeLessThanOrEqual(0)
    expect.soft(await small(page), path).toEqual([])
    expect.soft(await covered(page), path).toEqual([])
  }
})

test('a row that somebody opens stays under their finger while another one closes', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await scan(page)
  await page.goto('/security/cves')
  const openers = page.getByRole('table').first().locator('[data-opens]')
  const topOf = (at: number) => openers.nth(at).evaluate((button) => button.getBoundingClientRect().top)
  await openers.nth(0).tap()
  await expect(openers.nth(0)).toHaveAttribute('aria-expanded', 'true')
  await expect(page.locator('[data-detail]')).toBeVisible()
  await openers.nth(1).evaluate((button) => button.scrollIntoView({ block: 'center' }))
  const before = await topOf(1)
  await openers.nth(1).tap()
  await expect(openers.nth(1)).toHaveAttribute('aria-expanded', 'true')
  await expect(page.locator('[data-detail]')).toHaveCount(1)
  expect(Math.abs((await topOf(1)) - before)).toBeLessThanOrEqual(1)
})

test('a playbook has lines that are wider than a phone', async ({ page }) => {
  await signIn(page, '/automation/add-playbook?from=here')
  await expect(page.getByRole('textbox', { name: 'Playbook' })).toBeVisible()
  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0)
})

test('shows all parts of a page on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await signIn(page, '/security/hardening')
  const tabs = page.getByRole('navigation', { name: 'Security' }).getByRole('link')
  await expect(tabs).toHaveCount(4)
  for (const tab of await tabs.all()) await expect(tab).toBeInViewport({ ratio: 1 })
})

test('has space for both numbers of the risk', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await scan(page)
  await page.goto('/security')
  const risk = page.getByRole('region', { name: 'Risk' })
  const patched = risk.getByRole('paragraph').filter({ hasText: /^With all patches\d+/ })
  await expect(patched).toBeVisible()
  const [number, card] = [await patched.boundingBox(), await risk.boundingBox()]
  if (!number || !card) throw new Error('The risk is not there')
  expect(number.x).toBeGreaterThan(card.x)
  expect(number.x + number.width).toBeLessThan(card.x + card.width)
})

test('shows the groups of the hardening on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  // Whether a container breaks the rule depends on what other tests have changed.
  await page.route('**/ListHardening', async (route) => {
    const response = await route.fetch()
    const hardening = await response.json()
    for (const rule of hardening.rules ?? []) if (rule.id === 'docker-power') Object.assign(rule, { state: 'HARDENING_STATE_OPEN', problems: ['wiki: It can do everything that root can. Change its compose.yaml.'] })
    await route.fulfill({ response, json: hardening })
  })
  await signIn(page, '/security/hardening')
  await page.getByRole('button', { name: 'Check the hardening' }).click()
  await ended(page, 'Check the hardening')
  await ok(page)
  await page.getByRole('button', { name: /^All \d+$/ }).click()
  await expect(page.getByRole('table', { name: 'Rules' }).getByRole('rowheader')).toHaveCount(7)
  expect(await page.evaluate(() => document.documentElement.scrollHeight)).toBeLessThan(1500)
  await page.getByRole('main').getByRole('button', { name: /^Docker/ }).click()
  await page.getByRole('button', { name: /^No container can harm the node/ }).click()
  await expect(page.getByText('Change its compose.yaml.').first()).toBeVisible()
  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0)
})
