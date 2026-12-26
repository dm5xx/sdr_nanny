const { test, expect } = require('../fixtures');

test('the FlexRadio in the browser: says what is missing, shows, sounds and follows', async ({ page, bridge }) => {
  const errors = [];
  page.on('pageerror', (e) => errors.push(e.message));
  page.on('console', (m) => { if (m.type() === 'error') errors.push(m.text()); });
  const got = { rows: 0, audio: 0 };
  page.on('websocket', (w) => w.on('framereceived', ({ payload }) => {
    if (typeof payload !== 'string') got[payload[0] === 1 ? 'rows' : 'audio']++;
  }));
  await page.goto(bridge.url);
  await expect(page.locator('#name')).toHaveText('SDR-Nanny FlexRadio');
  await expect(page.locator('#msg')).toContainText('AetherSDR ist nicht');
  await expect(page.locator('#khz')).toBeDisabled();

  const aether = await bridge.aether();
  await expect(page.locator('#khz')).toHaveValue('7100,000');
  await expect(page.locator('#msg')).toBeHidden();
  await expect(page.locator('#who')).toHaveText('1 Hörer');
  await expect.poll(() => got.rows).toBeGreaterThan(20);
  expect(got.audio).toBe(0); // nobody has asked for it yet
  // The carrier is the brightest column, 10 kHz above the middle.
  const place = await page.evaluate(() => {
    const c = document.getElementById('wf');
    const sum = new Array(c.width).fill(0);
    const d = c.getContext('2d').getImageData(0, 0, c.width, 10).data;
    d.forEach((v, i) => { if (i % 4 < 3) sum[(i >> 2) % c.width] += v; });
    return sum.indexOf(Math.max(...sum)) / c.width;
  });
  expect(Math.abs(place - (0.5 + 10 / 192))).toBeLessThan(0.005);

  await page.getByRole('button', { name: 'Ton an' }).click();
  await expect(page.getByRole('button', { name: 'LSB' })).toHaveAttribute('aria-pressed', 'true'); // 40 m
  await page.getByRole('button', { name: 'USB' }).click();
  await page.locator('#khz').fill('7109');
  await page.locator('#khz').press('Enter');
  await expect(page.locator('#db')).toHaveText('-40 dBFS');
  await expect.poll(() => got.audio).toBeGreaterThan(20);
  await page.getByRole('button', { name: 'LSB' }).click(); // the carrier is on the other side
  await expect(page.getByRole('button', { name: 'LSB' })).toHaveAttribute('aria-pressed', 'true');
  await expect.poll(async () => parseInt(await page.locator('#db').textContent(), 10)).toBeLessThan(-60);
  await page.getByRole('button', { name: 'CW' }).click();
  await expect(page.locator('#khz')).toHaveValue('7109,000'); // the same place on the dial

  aether.move(7.05);
  await expect(page.locator('#khz')).toHaveValue('7059,000');
  aether.leave();
  await expect(page.locator('#msg')).toContainText('AetherSDR ist nicht');
  expect(errors).toEqual([]);
});
