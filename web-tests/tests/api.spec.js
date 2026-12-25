const { test, expect } = require('../fixtures');

const gain = (request, url, options) => request.post(url + '/api/gain', options);

test('the page is served with a content security policy', async ({ request, nanny }) => {
  const response = await request.get(nanny.url + '/');
  expect(response.headers()['content-security-policy']).toContain("default-src 'none'");
});

test('/api/gain refuses foreign or malformed requests', async ({ request, nanny }) => {
  const json = { 'Content-Type': 'application/json' };
  const body = JSON.stringify({ Name: 'RX888', Gain: 0 });
  const before = (await nanny.info()).Sources[0];
  const status = async (options) => (await gain(request, nanny.url, options)).status();

  expect(await status({ headers: { ...json, Origin: 'http://evil.example' }, data: body })).toBe(403);
  expect(await status({ headers: { 'Content-Type': 'text/plain' }, data: body })).toBe(415);
  expect(await status({ headers: json, data: '{' })).toBe(400);
  expect(await status({ headers: json, data: JSON.stringify({ Name: 'x'.repeat(2000) }) })).toBe(400);
  expect(await status({ headers: json, data: JSON.stringify({ Name: 'nope', Gain: 0 }) })).toBe(404);
  expect((await nanny.info()).Sources[0].AutoGain).toBe(before.AutoGain);
  expect(await status({ headers: json, data: body })).toBe(204);
});
