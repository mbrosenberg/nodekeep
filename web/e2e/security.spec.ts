import { expect, type Page, test } from '@playwright/test'
import { ended, logOf, ok, panelOf, receipt, scan, undo } from './node'

/** What opens the row of a CVE in the list. */
const cve = (page: Page, id: string) => page.getByRole('table', { name: 'CVEs' }).getByRole('button', { name: id, exact: true })

test('shows what needs somebody first, and where it is', async ({ page }) => {
  await scan(page)
  await page.goto('/security')
  const main = page.getByRole('main')
  await expect(main.getByText('78', { exact: true }).first()).toBeVisible()
  await expect(main.getByRole('link', { name: 'CVE-2099-0101' })).toBeVisible()
  await expect(main.getByRole('button', { name: /^Apply all patches/ }).first()).toBeVisible()

  await main.getByRole('button', { name: 'Map' }).click()
  await expect(page).toHaveURL(/map=true/)
  await main.getByRole('list', { name: 'Where they are' }).getByRole('link', { name: /^Traefik/ }).click()
  await expect(page.getByRole('heading', { name: 'Traefik', level: 1 })).toBeVisible()
  const first = main.getByRole('table', { name: 'Packages' }).locator('[aria-expanded]').first()
  await first.click()
  await expect(first).toHaveAttribute('aria-expanded', 'true')
  await expect(main.getByRole('list', { name: /^CVEs of / })).toBeVisible()
})

test('patches a package on the page of the node', async ({ page }) => {
  await scan(page)
  await page.goto('/nodes/security')
  const packages = page.getByRole('table', { name: 'Packages' })
  await packages.getByRole('button', { name: 'Apply patch sudo' }).click()
  await ended(page, 'Apply patch to sudo')
  await page.goto('/nodes/security')
  await expect(packages.getByRole('button', { name: /openssl/ }).first()).toBeVisible()
  await expect(packages.getByText('sudo', { exact: true })).toHaveCount(0)
  await page.goBack()
  await undo(page)
  await ended(page, 'Undo: Apply patch to sudo')
})

test('shows one place only, and patches just that', async ({ page }) => {
  await scan(page)
  await page.goto('/security/patches')
  const where = page.getByRole('combobox', { name: 'Where' })
  await where.selectOption('Photos')
  await expect(page.getByRole('checkbox', { name: 'Choose sudo' })).toHaveCount(0)
  await expect(page.getByRole('checkbox', { name: 'Choose Photos', exact: true })).toBeVisible()

  await page.getByRole('link', { name: /^CVEs/ }).click()
  await expect(page).toHaveURL(/\/security\/cves\?where=app/)
  await expect(cve(page, 'CVE-2099-0101')).toBeVisible()
  await expect(cve(page, 'CVE-2099-0201')).toHaveCount(0)
  await page.reload()
  await expect(where.locator('option:checked')).toHaveText('Photos')
  await where.selectOption({ index: 1 })
  await expect(cve(page, 'CVE-2099-0201')).toBeVisible()
  await expect(cve(page, 'CVE-2099-0101')).toHaveCount(0)
  await page.getByRole('searchbox').fill('no such thing')
  await expect(page.getByText('Nothing fits what you have chosen.')).toBeVisible()
  await page.getByRole('link', { name: 'Show all' }).first().click()
  await expect(cve(page, 'CVE-2099-0101')).toBeVisible()

  await page.goto('/security/place?id=ghcr.io%2Fexample%2Fphotos%3A2.4.0')
  await expect(page.getByRole('main').getByText('release@example.com (accounts.example.com)')).toBeVisible()

  // A newer image comes in place of the patches for packages in the older one, and the button counts that.
  await page.goto('/security/patches?where=app/photos')
  await page.getByRole('checkbox', { name: 'Choose Photos', exact: true }).check()
  await page.getByRole('checkbox', { name: 'Choose zlib' }).check()
  await expect(page.getByText('2 chosen')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Apply 1 patch of your choice' })).toBeVisible()

  // Everything that the list shows can be chosen at once.
  await page.goto('/security/patches?where=node')
  await page.getByRole('checkbox', { name: 'Choose all', exact: true }).check()
  await page.getByRole('button', { name: /^Apply \d+ patches of your choice$/ }).click()
  await ended(page, /^Apply \d+ patches$/)
  await page.goto('/security/patches')
  await expect(page.getByRole('checkbox', { name: 'Choose sudo' })).toHaveCount(0)
  await expect(page.getByRole('checkbox', { name: 'Choose Photos', exact: true })).toBeVisible()
  await page.goBack()
  await undo(page)
  await ended(page, /^Undo: Apply \d+ patches$/)
})

test('patches one package of the node, and goes back', async ({ page }) => {
  await scan(page)
  await page.goto('/security/patches')
  await page.getByRole('button', { name: 'Apply patch openssl' }).click()
  await ended(page, 'Apply patch to openssl')
  await expect(await logOf(page)).toContainText('It closes CVE-2099-0201')
  await page.goto('/security/cves')
  await expect(cve(page, 'CVE-2099-0301')).toBeVisible()
  await expect(cve(page, 'CVE-2099-0201')).toHaveCount(0)
  await page.goBack()
  await undo(page)
  await ended(page, 'Undo: Apply patch to openssl')
  await page.goto('/security/cves')
  await expect(cve(page, 'CVE-2099-0201')).toBeVisible()
})

test('installs a version that may be from somebody else only on the page that says so', async ({ page }) => {
  await scan(page)
  const doubt = 'release@example.com has signed the version that runs, but nobody this one.'
  // What the agent says about it, without the packages in the image that have patches of their own.
  await page.route(/\/(ListVulnerabilities|GetSecuritySummary|GetVulnerability)$/, async (route) => {
    const response = await route.fetch()
    const text = (await response.text()).replaceAll(/("(?:id|patchId)":\s*"image\/ghcr\.io\/example\/photos:2\.4\.0)"/g, `$1@sha256:1"`)
    const answer = JSON.parse(text, (_, value) => (value?.id?.endsWith?.('@sha256:1') ? { ...value, harmless: false, doubt } : value))
    await route.fulfill({ response, json: answer })
  })
  await page.goto('/security/patches')
  const row = page.getByRole('row', { name: /Photos/ }).filter({ hasText: 'It may be from somebody else' })
  await expect(row).toHaveCount(1)
  await expect(row.locator('.fill-red')).toBeVisible()
  await expect(row.getByRole('checkbox')).toHaveCount(0)
  await expect(row.getByRole('button', { name: /^(Apply patch|Update)/ })).toHaveCount(0)

  await page.goto('/apps')
  await expect(page.getByRole('link', { name: 'It may be from somebody else' }).first()).toBeVisible()

  await page.goto('/security/patches')
  await row.getByRole('link', { name: 'Show Photos' }).click()
  await expect(page.getByText(doubt)).toBeVisible()
  await expect(page.getByRole('button', { name: 'Apply patch Photos' })).toBeVisible()

  await page.goto('/security/cves/CVE-2099-0101')
  await expect(page.getByText(doubt)).toBeVisible()
  await expect(page.getByRole('link', { name: 'Show Photos' }).first()).toBeVisible()
  await expect(page.getByRole('button', { name: 'Apply patch Photos' })).toHaveCount(0)
})

test('leads from a vulnerability to its patch', async ({ page }) => {
  await scan(page)
  await page.goto('/apps/photos')
  await page.getByRole('link', { name: 'Vulnerabilities of photos-web' }).click()
  await page.getByRole('region', { name: 'Risk' }).getByRole('link', { name: 'CVE-2099-0101' }).click()
  await expect(page.getByRole('region', { name: 'Risk in Photos' })).toContainText('Known already')
  await expect(page.getByText('Counts 80 %')).toBeVisible()
  await expect(page.getByText(/The rights of photos-web: no root/)).toBeVisible()
  await page.getByRole('row', { name: /CVE-2099-0101/ }).first().getByRole('button', { name: /^Apply patch/ }).click()
  await ended(page, 'Apply patch to Photos')
  // The list stays, and says why the row is gone.
  await ok(page)
  await expect(page).toHaveURL(/\/security\/cves\?open=CVE-2099-0101$/)
  await expect(cve(page, 'CVE-2099-0101')).toHaveCount(0)
  await page.goto('/security/cves/CVE-2099-0101')
  await expect(page.getByText('This node does not have CVE-2099-0101')).toBeVisible()
})

test('applies the patches that somebody has chosen', async ({ page }) => {
  await scan(page)
  await page.goto('/security/patches')
  await expect(page.getByRole('button', { name: 'Apply all patches everywhere' })).toBeVisible()
  await page.getByRole('checkbox', { name: 'Choose sudo' }).check()
  await page.getByRole('checkbox', { name: 'Choose Traefik' }).check()
  await page.getByRole('button', { name: 'Apply 2 patches of your choice' }).click()
  await ended(page, 'Apply 2 patches')
  await page.goto('/security/patches')
  await expect(page.getByRole('checkbox', { name: 'Choose glibc' })).toBeVisible()
  await expect(page.getByRole('checkbox', { name: 'Choose sudo' })).toHaveCount(0)
})

test('accepts a vulnerability without a patch for a while', async ({ page }) => {
  await scan(page)
  await page.goto('/security/cves')
  await page.getByRole('combobox', { name: 'Only' }).selectOption('No patch yet')
  await page.getByRole('link', { name: 'Accept CVE-2099-0801' }).click()
  await page.getByRole('textbox', { name: 'Reason' }).fill('Nobody sorts files of others here.')
  await panelOf(page).getByRole('button', { name: 'Accept' }).click()
  await ended(page, 'Accept CVE-2099-0801')
  await page.goto('/security/cves?only=accepted')
  await expect(page.getByRole('row', { name: /CVE-2099-0801/ })).toContainText('Nobody sorts files of others here.')
  await page.getByRole('button', { name: 'End the acceptance of CVE-2099-0801' }).click()
  await ended(page, 'End the acceptance of CVE-2099-0801')
})

test('accepts several vulnerabilities at once, and takes it back', async ({ page }) => {
  await scan(page)
  await page.goto('/security/cves')
  await page.getByRole('checkbox', { name: 'Choose CVE-2099-0801' }).check()
  await page.getByRole('checkbox', { name: 'Choose CVE-2099-0201' }).check()
  await expect(page.getByText('2 chosen')).toBeVisible()
  // Only one of them has a patch.
  await expect(page.getByRole('button', { name: 'Apply 1 patch for the chosen CVEs' })).toBeVisible()
  await page.getByRole('link', { name: 'Accept the chosen CVEs' }).click()
  await panelOf(page).getByRole('textbox', { name: 'Reason' }).fill('Nobody reaches it from outside.')
  await panelOf(page).getByRole('button', { name: 'Accept' }).click()
  await receipt(page, 'Accepted')
  await ended(page, 'Accept 2 CVEs')
  await expect(cve(page, 'CVE-2099-0201')).toHaveCount(0)
  const run = page.url()

  // A link to one of them says where it is now.
  await page.goto('/security/cves/CVE-2099-0201')
  await page.getByRole('link', { name: 'Show CVE-2099-0201' }).click()
  await expect(page.getByRole('row', { name: /Nobody reaches it from outside/ })).toHaveCount(2)
  await expect(page.getByText('What an attacker gets')).toBeVisible()
  await page.goto(run)
  await undo(page)
  await ended(page, 'Undo: Accept 2 CVEs')
  await expect(cve(page, 'CVE-2099-0201')).toBeVisible()
})

test('accepts only in the places that the list shows', async ({ page }) => {
  await scan(page)
  // Two of the node are in Recipes too.
  const recipes = 'ghcr.io/example/recipes:1.9.2'
  await page.route(/\/ListVulnerabilities$/, async (route) => {
    const response = await route.fetch()
    const answer = await response.json()
    const others = answer.vulnerabilities.filter(({ id }: { id: string }) => ['CVE-2099-0801', 'CVE-2099-0202'].includes(id))
    await route.fulfill({ response, json: { ...answer, vulnerabilities: [...answer.vulnerabilities, ...others.map((item: object) => ({ ...item, target: recipes, patchId: '' }))] } })
  })
  await page.goto('/security/cves?where=app/recipes')
  const where = panelOf(page).getByRole('combobox', { name: 'Where' })
  await page.getByRole('link', { name: 'Accept CVE-2099-0801' }).click()
  await expect(where.locator('option:checked')).toHaveText('Recipes')
  await panelOf(page).getByRole('button', { name: 'Cancel' }).click()

  await page.getByRole('checkbox', { name: 'Choose CVE-2099-0801' }).check()
  await page.getByRole('checkbox', { name: 'Choose CVE-2099-0202' }).check()
  await page.getByRole('link', { name: 'Accept the chosen CVEs' }).click()
  await expect(where.locator('option:checked')).toHaveText('Recipes')
  await expect(panelOf(page).getByText('In Recipes', { exact: true })).toHaveCount(2)
  await panelOf(page).getByRole('textbox', { name: 'Reason' }).fill('Only at home.')
  const request = page.waitForRequest((request) => request.postData()?.includes('acceptVulnerabilities') ?? false)
  await panelOf(page).getByRole('button', { name: 'Accept' }).click()
  const sent = (await request).postData() ?? ''
  expect(sent).toContain(recipes)
  expect(sent).not.toContain('@node')
})

test('offers a patch of each place that the button of the row leaves out', async ({ page }) => {
  await scan(page)
  const doubt = 'Nobody has signed this one.'
  await page.route(/\/GetVulnerability$/, async (route) => {
    const response = await route.fetch()
    const answer = await response.json()
    const [place] = answer.places
    const wiki = { ...place, target: { ...place.target, id: 'wiki', title: 'Wiki' }, patch: { ...place.patch, id: 'image/wiki', title: 'Wiki', target: 'wiki', harmless: false, doubt } }
    await route.fulfill({ response, json: { ...answer, places: [place, wiki] } })
  })
  await page.goto('/security/cves?open=CVE-2099-0104')
  await expect(page.getByText(doubt)).toBeVisible()
  await expect(page.getByRole('button', { name: 'Apply patch Wiki' })).toBeVisible()
  // That of the row does not stand there twice.
  await expect(page.getByRole('button', { name: 'Apply patch zlib' })).toHaveCount(1)
})

test('opens a vulnerability in the list with the keyboard, and keeps it in the address', async ({ page }) => {
  await scan(page)
  await page.goto('/security/cves')
  const opener = cve(page, 'CVE-2099-0201')
  await opener.focus()
  await page.keyboard.press('Enter')
  await expect(opener).toHaveAttribute('aria-expanded', 'true')
  await expect(page).toHaveURL(/open=CVE-2099-0201/)
  await expect(page.getByText('What an attacker gets')).toBeVisible()
  await page.reload()
  await expect(page.getByText('What an attacker gets')).toBeVisible()
})
