// One program per test: simulated RX888, loopback only, free ports, empty configuration.
const base = require('@playwright/test');
const { spawn } = require('child_process');
const fs = require('fs');
const net = require('net');
const os = require('os');
const path = require('path');
const binary = require('./binary');
const fakeFlex = require('./fake-flex');

function freePort() {
  return new Promise((resolve, reject) => {
    const s = net.createServer();
    s.on('error', reject);
    s.listen(0, '127.0.0.1', () => {
      const { port } = s.address();
      s.close(() => resolve(port));
    });
  });
}

async function start(more = []) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'sdr-nanny-'));
  const conf = path.join(dir, 'sdr-nanny.conf');
  fs.writeFileSync(conf, '');
  const flexPort = await freePort();
  const child = spawn(binary, ['-sim', '-config', conf, '-ip', '127.0.0.1',
    '-port', String(flexPort), '-web', '127.0.0.1:0', ...more], { stdio: ['ignore', 'pipe', 'pipe'] });
  let log = '';
  const exited = new Promise((resolve) => child.once('exit', resolve));
  const webPort = await new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('program did not start:\n' + log)), 20000);
    const read = (chunk) => {
      log += chunk;
      const m = log.match(/Statusseite: http:\/\/localhost:(\d+)/);
      if (m) { clearTimeout(timer); resolve(Number(m[1])); }
    };
    child.stdout.on('data', read);
    child.stderr.on('data', read);
    child.once('exit', () => { clearTimeout(timer); reject(new Error('program exited:\n' + log)); });
  });
  return {
    url: `http://127.0.0.1:${webPort}`,
    flexPort,
    stop: async () => {
      child.kill();
      await exited;
      fs.rmSync(dir, { recursive: true, force: true });
    },
  };
}

exports.test = base.test.extend({
  nanny: async ({ request }, use) => {
    const nanny = await start();
    nanny.info = async () => (await request.get(nanny.url + '/api/info')).json();
    // Settled state: the receiver delivers data.
    await base.expect.poll(async () => (await nanny.info()).Sources[0]?.Online, { timeout: 15000 }).toBe(true);
    await use(nanny);
    await nanny.stop();
  },
  // The program between a FlexRadio and AetherSDR, with the OpenWebRX port.
  bridge: async ({ request }, use) => {
    const flex = await fakeFlex();
    const [relay, port] = [await freePort(), await freePort()];
    const nanny = await start(['-flexradio', `127.0.0.1:${flex.port}`, '-flexradio-port', String(relay), '-openwebrx-server', '-openwebrx-server-port', String(port)]);
    const info = async () => (await request.get(nanny.url + '/api/info')).json();
    await base.expect.poll(async () => (await info()).Flex.Online && (await info()).Bridge.Port, { timeout: 15000 }).toBe(port);
    await use({ url: `http://127.0.0.1:${port}`, info, aether: () => flex.aether(relay) });
    await nanny.stop();
    flex.stop();
  },
  // A receiver of our own on the OpenWebRX port: an Airspy, which sees only a window.
  tuner: async ({}, use) => {
    const port = await freePort();
    const nanny = await start(['-rx888=false', '-airspyhf', '-openwebrx-server', '-openwebrx-server-port', String(port)]);
    await use({ url: `http://127.0.0.1:${port}` });
    await nanny.stop();
  },
});
exports.expect = base.expect;
