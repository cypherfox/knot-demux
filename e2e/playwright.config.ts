import { defineConfig, devices } from '@playwright/test'

// The tests run in a pod next to the services, so service names resolve the
// same way for the browser as for the services themselves.
export default defineConfig({
  testDir: 'tests',
  outputDir: '/tmp/results',
  forbidOnly: true,
  reporter: 'list',
  timeout: 30_000,
  use: { ...devices['Desktop Chrome'], baseURL: 'http://demux' },
})
