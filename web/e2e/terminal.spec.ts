import { expect, test } from '@playwright/test'
import { signIn } from './node'

test.describe('at home', () => {
  test.use({ extraHTTPHeaders: { 'X-Forwarded-For': '192.168.1.9' } })

  test('opens a terminal of the node, and shows its recording', async ({ page }) => {
    await signIn(page, '/nodes/terminal')
    await expect(page.getByText('It makes you root on this node for 30 min.')).toBeVisible()
    await page.getByRole('button', { name: 'Turn on' }).click()
    const shell = page.getByRole('group', { name: 'Terminal' })
    await expect(shell.getByText('root@node:~#')).toBeVisible()
    await expect(page.getByText('On, ends in 30 min')).toBeVisible()
    await page.keyboard.type('echo hello\n')
    await expect(shell.getByText('hello', { exact: true })).toBeVisible()
    await page.keyboard.type('passwd\n')
    await expect(shell.getByText('New password:')).toBeVisible()
    await page.keyboard.type('open-sesame\n')
    await expect(shell.getByText('root@node:~#')).toHaveCount(3)

    // The same shell is there again after the page was loaded again.
    await page.reload()
    await expect(shell.getByText('hello', { exact: true })).toBeVisible()
    await shell.getByRole('textbox').focus()
    await page.keyboard.type('exit\n')
    await page.getByRole('button', { name: 'Open terminal' }).click()
    await expect(shell.getByText('root@node:~#')).toHaveCount(1)
    await page.getByRole('button', { name: 'Turn off' }).click()
    await expect(page.getByRole('button', { name: 'Turn on' })).toBeVisible()
    await expect(shell).toHaveCount(0)

    const recordings = page.getByRole('table', { name: 'Recordings' }).getByRole('row')
    await expect(recordings).toHaveCount(3)
    await expect(recordings.nth(2)).toContainText('Alex Example')
    await recordings.nth(2).getByRole('link', { name: /^Show/ }).click()
    await expect(page.getByText(/^Alex Example, today .*, 3 commands$/)).toBeVisible()
    const recording = page.getByRole('group', { name: 'Recording' })
    await expect(recording.getByText('hello', { exact: true })).toBeVisible()
    await expect(recording).not.toContainText('open-sesame')
    await page.getByRole('button', { name: 'Play' }).click()
    await expect(recording.getByText('hello', { exact: true })).toHaveCount(0)
    await expect(recording.getByText('hello', { exact: true })).toBeVisible()
    await expect(page.getByRole('button', { name: 'Play' })).toBeVisible({ timeout: 20_000 })
  })

  test('has the recording in the history', async ({ page }) => {
    await signIn(page, '/nodes/terminal')
    await page.getByRole('button', { name: 'Turn on' }).click()
    await expect(page.getByRole('group', { name: 'Terminal' }).getByText('root@node:~#')).toBeVisible()
    await page.getByRole('button', { name: 'Turn off' }).click()
    await expect(page.getByRole('button', { name: 'Turn on' })).toBeVisible()
    await page.goto('/history')
    await page.getByRole('link', { name: 'Open the terminal of the node' }).first().click()
    await expect(page.getByText(/^Somebody has turned the terminal off\. 0 commands in .* The checksum of the recording is [0-9a-f]{64}\.$/)).toBeVisible()
    await page.getByRole('link', { name: 'Show the recording' }).click()
    await expect(page.getByRole('group', { name: 'Recording' }).getByText('root@node:~#')).toBeVisible()
  })
})

test('says why the terminal cannot be opened from elsewhere', async ({ page }) => {
  await page.setExtraHTTPHeaders({ 'X-Forwarded-For': '203.0.113.24' })
  await signIn(page, '/nodes/terminal')
  await expect(page.getByText('The terminal opens only at home or in the VPN.')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Turn on' })).toHaveCount(0)
})
