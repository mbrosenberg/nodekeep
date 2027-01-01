import { defineConfig, devices } from '@playwright/test'

const address = '127.0.0.1:8099'

// The tests use the real server and agent, with stand-ins for everything around them.
export default defineConfig({
  testDir: 'e2e',
  outputDir: '../dist/e2e',
  forbidOnly: true,
  // All tests share one node, and change it.
  workers: 1,
  reporter: 'list',
  // The first call of a program such as Docker Compose loads it from the disk, which takes seconds on a new machine.
  expect: { timeout: 10_000 },
  // A row that is still opening moves what a test is about to click. Nobody else clicks that fast.
  use: { contextOptions: { reducedMotion: 'reduce' }, baseURL: `http://${address}`, trace: 'retain-on-failure', actionTimeout: 10_000 },
  webServer: {
    command: `go run ./test/dev -listen ${address}`,
    cwd: '..',
    url: `http://${address}/healthz`,
    timeout: 120_000,
    gracefulShutdown: { signal: 'SIGTERM', timeout: 5000 },
  },
  projects: [
    { name: 'desktop', use: devices['Desktop Chrome'], testIgnore: ['phone.spec.ts', 'system/**'] },
    { name: 'phone', use: devices['Pixel 7'], testMatch: 'phone.spec.ts' },
  ],
})
