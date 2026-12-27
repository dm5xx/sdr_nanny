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
  await expect(page.locator('#name')).toHaveText('SDR-Nanny');
  await expect(page.locator('#msg')).toContainText('AetherSDR ist nicht');
  await expect(page.locator('#khz')).toBeDisabled();

  const aether = await bridge.aether();
  await expect(page.locator('#khz')).toHaveValue('7100,000');
  await expect(page.locator('#msg')).toBeHidden();
  await expect(page.locator('#name')).toHaveText('SDR-Nanny FlexRadio');
  await expect(page.locator('#band-choice')).toBeHidden();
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

test('a receiver of our own without AetherSDR: the listener chooses the band', async ({ page, tuner }) => {
  const errors = [];
  page.on('pageerror', (e) => errors.push(e.message));
  await page.goto(tuner.url);
  await expect(page.locator('#name')).toContainText('AIRSPYHF', { timeout: 15000 });
  await page.getByRole('button', { name: 'Ton an' }).click();
  await page.getByLabel('Band').selectOption({ label: 'AIRSPYHF 40 m' });
  await expect(page.locator('#khz')).toHaveValue('7100,000');
  await page.getByRole('button', { name: 'USB' }).click();
  await page.locator('#khz').fill('7073');
  await page.locator('#khz').press('Enter');
  await expect(page.locator('#db')).toHaveText(/^-7[4-6] dBm$/);
  expect(errors).toEqual([]);
});

test('a transceiver: the page takes its dial over before it speaks', async ({ page, tuner }) => {
  const said = [];
  let server;
  await page.routeWebSocket(/\/ws\/$/, (ws) => {
    server = ws;
    ws.onMessage((m) => { if (m.startsWith('{')) said.push(JSON.parse(m)); });
  });
  await page.goto(tuner.url);
  await expect.poll(() => said.length).toBeGreaterThan(0);
  const tell = (type, value) => server.send(JSON.stringify({ type, value }));
  const mode = (modulation, low_cut, high_cut) => ({ modulation, name: modulation.toUpperCase(), bandpass: { low_cut, high_cut } });
  const start = (start_mod, start_offset_freq) => tell('config', { samp_rate: 190000, center_freq: 7100000, level_unit: 'dBm', start_mod, start_offset_freq, move: true });
  tell('modes', [mode('usb', 300, 3000), mode('lsb', -3000, -300)]);
  start('lsb', 0);
  await page.getByRole('button', { name: 'Ton an' }).click();
  await expect(page.locator('#khz')).toHaveValue('7100,000');
  tell('sdr_error', 'weg');
  await expect(page.locator('#msg')).toHaveText('weg');
  said.length = 0;
  start('usb', 30000);
  await expect(page.locator('#khz')).toHaveValue('7130,000');
  await expect(page.locator('#msg')).toBeHidden();
  await expect.poll(() => said.length).toBeGreaterThan(1);
  expect(said[0].params).toMatchObject({ mod: 'usb', offset_freq: 30000 });
  said.length = 0;
  tell('config', { start_mod: 'lsb', start_offset_freq: 5000, move: true }); // somebody turns the knob
  await expect(page.locator('#khz')).toHaveValue('7105,000');
  await page.locator('#sql').fill('-90');
  await expect.poll(() => said.map((m) => m.params)).toEqual([{ squelch_level: -90 }]); // and not his place on the dial
});
