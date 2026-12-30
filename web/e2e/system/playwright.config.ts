/// <reference types="node" />
import { defineConfig, devices } from '@playwright/test'

// Uses a node on which Nodekeep was really installed. test/system/run.sh starts it.
export default defineConfig({
  testDir: '.',
  outputDir: '../../../dist/e2e-system',
  forbidOnly: true,
  workers: 1,
  // The first scan downloads all lists.
  timeout: 900_000,
  expect: { timeout: 15_000 },
  reporter: 'list',
  use: {
    // A page that lacks a button must not use up the time for the whole test.
    actionTimeout: 60_000,
    ...devices['Desktop Chrome'],
    // The certificate comes from an authority of the node. Chromium offers no passkeys on
    // a page with an error, so the setting of Playwright is not enough.
    launchOptions: {
      args: ['--ignore-certificate-errors', `--host-resolver-rules=${['', '*.'].map((below) => `MAP ${below}home.example.test ${process.env.NODEKEEP_TEST_ADDRESS}`).join(', ')}`],
      // The test needs nothing but the node.
      proxy: { server: 'http://proxy.invalid', bypass: 'home.example.test,*.home.example.test' },
    },
  },
})
