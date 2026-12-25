const { defineConfig, devices } = require('@playwright/test');

module.exports = defineConfig({
  testDir: './tests',
  globalSetup: './global-setup.js',
  fullyParallel: true,
  workers: 2, // every test runs its own simulated receiver, which costs real CPU
  retries: 0,
  reporter: 'dot',
  use: { trace: 'retain-on-failure' },
  projects: [{ name: 'chromium', use: { ...devices['Desktop Chrome'] } }],
});
