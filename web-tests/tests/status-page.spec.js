const net = require('net');
const { test, expect } = require('../fixtures');

// patchInfo lets the real program answer and changes only what the simulator cannot produce.
async function patchInfo(page, change) {
  await page.route('**/api/info', async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    change(json);
    await route.fulfill({ response, json });
  });
}

const card = (page) => page.locator('#src section', { hasText: 'RX888' });

test('shows the radio, the simulated receiver and empty lists', async ({ page, nanny }) => {
  const errors = [];
  page.on('pageerror', (e) => errors.push(e.message));
  await page.goto(nanny.url);
  await expect(page.locator('h1')).toHaveText('SDR-Nanny');
  await expect(page.locator('#state')).toContainText('Bereit');
  await expect(card(page).locator('.pk')).toContainText('dBFS');
  await expect(card(page).locator('.we')).toHaveText(`Am echten FlexRadio: Web-888, dieser Rechner, Port ${new URL(nanny.url).port}`);
  await expect(card(page).locator('.ga')).toHaveAttribute('min', '-30');
  await expect(card(page).locator('.ga')).toHaveAttribute('max', '34');
  await expect(page.locator('#trxs')).toBeHidden();
  await expect(page.locator('#sl')).toHaveText('Keine');
  await expect(page.locator('#cl')).toHaveText('Noch keine');
  expect(errors).toEqual([]);
});

test('gain slider and automatic gain reach the program', async ({ page, nanny }) => {
  await page.goto(nanny.url);
  const gain = card(page).locator('.ga');
  const auto = card(page).getByLabel('Verstärkung automatisch');
  await expect(auto).toBeChecked();
  await gain.fill('-7');
  await expect(card(page).locator('.gv')).toHaveText('-7 dB');
  await expect(auto).not.toBeChecked();
  await expect.poll(async () => (await nanny.info()).Sources[0]).toMatchObject({ Gain: -7, AutoGain: false });
  await auto.check();
  await expect.poll(async () => (await nanny.info()).Sources[0].AutoGain).toBe(true);
});

test('a connected program is listed', async ({ page, nanny }) => {
  const client = net.connect(nanny.flexPort, '127.0.0.1');
  client.resume();
  await page.goto(nanny.url);
  await expect(page.locator('#cl li')).toContainText('127.0.0.1');
  client.destroy();
  await expect(page.locator('#cl')).toHaveText('Noch keine');
});

test('a real FlexRadio is named with its entry in AetherSDR', async ({ page, nanny }) => {
  await page.goto(nanny.url);
  await expect(page.locator('#state')).toContainText('Bereit');
  await expect(page.locator('#fx')).toBeHidden();
  await patchInfo(page, (i) => { i.Flex = { Name: 'Shack', Entry: 'Shack_via_SDR-Nanny', State: 'FLEX-6600 bereit.', Online: true, Clients: 0 }; });
  await expect(page.locator('#fx')).toContainText('Shack_via_SDR-Nanny');
  await expect(page.locator('#fx')).not.toContainText('OpenWebRX');
  await page.unroute('**/api/info');
  await patchInfo(page, (i) => { i.Flex = { Entry: 'x', State: 'da.', Online: true, Bridge: { Port: 8063, State: 'in Betrieb', Online: true, Listeners: 1 } }; });
  await expect(page.locator('#fx')).toContainText('OpenWebRX, Port 8063: in Betrieb.');
});

test('warns when the converter overloads', async ({ page, nanny }) => {
  await patchInfo(page, (i) => { i.Sources[0].PeakDBFS = -0.5; });
  await page.goto(nanny.url);
  await expect(card(page).locator('.hi')).toContainText('übersteuert');
});

test('a transceiver used as receiver has no converter and no gain', async ({ page, nanny }) => {
  await patchInfo(page, (i) => {
    i.Sources.push({ Name: 'IC7300', State: '7.100 kHz LSB', Online: true, Direct: true, Gain: 0, Lo: 0, Hi: 0, AutoGain: false, PeakDBFS: 0, Blocks: 0, Lost: 0 });
  });
  await page.goto(nanny.url);
  const icom = page.locator('#src section', { hasText: 'IC7300' });
  await expect(icom.locator('.st')).toHaveText('7.100 kHz LSB');
  await expect(icom.locator('.hi')).toContainText('am Gerät einstellen');
  await expect(icom.locator('.ga')).toBeHidden();
  await expect(icom.locator('.pk')).toBeHidden();
  await expect(card(page).locator('.ga')).toBeVisible();
});

test('a receiver on the internet is not adjusted at the device', async ({ page, nanny }) => {
  await patchInfo(page, (i) => {
    i.Sources.push({ Name: 'WIEN', State: 'KiwiSDR <b>x</b>', Online: true, Direct: true, Remote: true, Gain: 0, Lo: 0, Hi: 0, AutoGain: false, PeakDBFS: 0, Blocks: 0, Lost: 0 });
  });
  await page.goto(nanny.url);
  const kiwi = page.locator('#src section', { hasText: 'WIEN' });
  await expect(kiwi.locator('.st')).toHaveText('KiwiSDR <b>x</b>');
  await expect(kiwi.locator('.hi')).toContainText('nur beim Zuhören belegt');
  await expect(kiwi.locator('.ga')).toBeHidden();
});

test('transceivers show their state, the lock and hints as text', async ({ page, nanny }) => {
  await patchInfo(page, (i) => {
    i.TRX = [{ Name: 'FTDX10', State: '14.074 MHz <b>x</b>', Mic: 'Mikrofon bereit', TX: false, Online: true, Hints: ['Menü prüfen'] }];
  });
  await page.goto(nanny.url);
  await expect(page.locator('#trxs')).toBeVisible();
  await expect(page.locator('#tx li')).toHaveText([
    'FTDX10: 14.074 MHz <b>x</b> (Senden gesperrt)', 'Mikrofon bereit', '⚠ Menü prüfen']);
});

test('says when the program does not answer and recovers', async ({ page, nanny }) => {
  await page.goto(nanny.url);
  await expect(page.locator('#state')).toContainText('Bereit');
  await page.route('**/api/info', (route) => route.abort());
  await expect(page.locator('#state')).toHaveText('Programm antwortet nicht');
  await page.unroute('**/api/info');
  await expect(page.locator('#state')).toContainText('Bereit');
});
