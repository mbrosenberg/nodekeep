import { expect, type Page, test } from '@playwright/test'
import { ended, find, panelOf, scan, signIn } from './node'

/** Goes on with the keyboard, and says where it is then. */
async function next(page: Page) {
  await page.keyboard.press('Tab')
  return page.evaluate(() => {
    const now = document.activeElement
    if (!now || now === document.body) return undefined
    const { width, height } = now.getBoundingClientRect()
    // A box around a field can show where the keyboard is, too.
    let isShown = false
    for (let box: Element | null = now, depth = 0; box && depth < 3; box = box.parentElement, depth++) {
      const { outlineStyle, outlineWidth } = getComputedStyle(box)
      if (outlineStyle !== 'none' && Number.parseFloat(outlineWidth) >= 2) isShown = true
    }
    const nav = now.closest('nav')?.getAttribute('aria-label')
    return {
      name: `${now.tagName} ${now.getAttribute('aria-label') ?? now.textContent?.trim().slice(0, 40)}`,
      isShown: isShown && width > 1 && height > 1,
      // Tabs are a part of the page.
      place: now.closest('main') ? 'page' : now.closest('header') ? 'bar' : nav === 'Main' ? 'menu' : 'start',
      // All tabs are one stop, and so are all choices next to each other.
      group: now.closest('main nav:not([aria-label=Path], [aria-label=Places]), [role=group]')?.getAttribute('aria-label') ?? undefined,
    }
  })
}

test('goes through each page in its order, and shows where it is', async ({ page }) => {
  test.slow()
  await scan(page)
  for (const path of [
    '/', '/apps', '/apps/photos', '/apps/photos/security', '/apps/photos/network', '/apps/photos/data', '/apps/photos/settings', '/apps/photos/logs', '/apps/photos/history', '/apps/photos/compose', '/add-app', '/containers/photos-web', '/network', '/network/addresses', '/network/address', '/network/names', '/network/firewall', '/network/vpn', '/people', '/people/groups', '/people/user-sam',
    '/secrets', '/security', '/security/patches', '/security/cves', '/security/hardening', '/backups', '/backups/target', '/automation', '/automation/add-job', '/automation/playbooks', '/automation/playbook?name=release-recipes', '/history', '/storage', '/storage/files', '/storage/images', '/storage/volumes', '/nodes', '/nodes/platform', '/nodes/services', '/nodes/system', '/nodes/log', '/settings', '/settings/messages',
  ]) {
    await page.goto(path)
    await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
    await expect(page.getByText(/^Asking /)).toHaveCount(0)
    const places: string[] = []
    const groups: string[] = []
    const first = await next(page)
    expect(first?.name, path).toBe('A Skip to the content')
    for (let now = await next(page); now; now = await next(page)) {
      expect.soft(now.isShown, `${path}: ${now.name}`).toBe(true)
      if (now.place !== places.at(-1)) places.push(now.place)
      if (now.group) groups.push(now.group)
    }
    expect.soft(places.join(), path).toBe('menu,bar,page')
    expect.soft(groups, path).toEqual([...new Set(groups)])
  }
})

test('opens tabs and choices with the arrows', async ({ page }) => {
  await scan(page)
  await page.goto('/security')
  const tab = (name: string) => page.getByRole('navigation', { name: 'Security' }).getByRole('link', { name: new RegExp(`^${name}`) })
  await tab('Overview').focus()
  for (const [key, name, path] of [['ArrowRight', 'Patches', 'patches'], ['ArrowRight', 'CVEs', 'cves'], ['ArrowLeft', 'Patches', 'patches']] as const) {
    await page.keyboard.press(key)
    await expect(page).toHaveURL(`/security/${path}`)
    await expect(tab(name)).toBeFocused()
  }

  await page.goto('/history')
  const choice = (name: string) => page.getByRole('group', { name: 'Show' }).getByRole('button', { name })
  await choice('All').focus()
  await page.keyboard.press('ArrowRight')
  await expect(choice('Changes')).toBeFocused()
  await expect(choice('Changes')).toHaveAttribute('aria-pressed', 'true')
  await expect(page).toHaveURL(/show=changes/)
  // After the last one comes the first one.
  await page.keyboard.press('ArrowLeft')
  await page.keyboard.press('ArrowLeft')
  await expect(choice('Terminal')).toBeFocused()
})

test('comes back to where somebody was after a form, the search, and a run', async ({ page }) => {
  await signIn(page, '/secrets')
  const add = page.getByRole('link', { name: 'Add secret' })
  await add.focus()
  await page.keyboard.press('Enter')
  const form = page.getByRole('form', { name: 'Add secret' })
  await expect(form.locator('input, select').first()).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(form).toBeHidden()
  await expect(add).toBeFocused()

  for (const key of ['Control+k', '/']) {
    await page.keyboard.press(key)
    await expect(page.getByRole('combobox')).toBeFocused()
    await page.keyboard.press('Escape')
    await expect(page.getByRole('dialog')).toBeHidden()
    await expect(add).toBeFocused()
  }

  // The panel of a run is no dialog, so the keyboard stays where it was.
  await page.goto('/security')
  const button = page.getByRole('main').getByRole('button', { name: /^Scan/ }).first()
  await button.focus()
  await page.keyboard.press('Enter')
  await ended(page, 'Scan everything')
  await expect(button).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(panelOf(page)).toBeHidden()
  await expect(button).toBeFocused()
})

test('opens the search again right after it has closed', async ({ page }) => {
  await signIn(page, '/secrets')
  await page.keyboard.press('/')
  await expect(page.getByRole('combobox')).toBeFocused()
  // Faster than any finger: as soon as the browser has closed it, and before it says so.
  await page.getByRole('dialog').evaluate((dialog) =>
    new MutationObserver((_, observer) => {
      observer.disconnect()
      document.body.dispatchEvent(new KeyboardEvent('keydown', { key: '/', bubbles: true }))
    }).observe(dialog, { attributeFilter: ['open'] }),
  )
  await page.keyboard.press('Escape')
  await expect(page.getByRole('combobox')).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(page.getByRole('combobox')).toHaveCount(0)
})

test('goes on in the first field of a form that could not be saved', async ({ page }) => {
  await signIn(page, '/settings/sign-of-life')
  const form = page.getByRole('form', { name: /sign of life/i })
  const field = form.getByLabel('Address of the service')
  await field.fill('https://health.example.test/abc')
  await form.getByRole('button', { name: 'Save' }).press('Enter')
  await expect(form).toContainText('This did not work', { timeout: 30_000 })
  await expect(field).toBeFocused()
})

test('keeps the keyboard at a button that waits for its answer', async ({ page }) => {
  await signIn(page, '/network/address?host=photos.home.example.dev')
  let answer = () => {}
  const asked = new Promise<void>((resolve) => (answer = resolve))
  await page.route('**/TestRoute', async (route) => {
    await asked
    await route.continue()
  })
  const button = page.getByRole('region', { name: 'How it works' }).getByRole('button', { name: 'Test' })
  await button.press('Enter')
  await expect(page.getByText('is being asked')).toBeVisible()
  await expect(button).toBeFocused()
  await expect(button).toBeDisabled()
  answer()
  await expect(button).toBeEnabled()
  await expect(button).toBeFocused()
})

test('moves nothing for somebody who does not want that', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await signIn(page, '/apps')
  await page.getByRole('button', { name: 'Activity' }).click()
  await expect(panelOf(page)).toBeVisible()
  const moving = () => page.evaluate(() => document.getAnimations().filter(({ playState, effect }) => playState === 'running' && Number(effect?.getComputedTiming().activeDuration) > 1).length)
  expect(await moving()).toBe(0)
  await page.goto('/security/cves')
  await find(page, 'photos')
  expect(await moving()).toBe(0)
})
