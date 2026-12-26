// A FlexRadio as far as the OpenWebRX port needs one: a panadapter for whoever is a GUI client, and DAX IQ with a carrier
// 10 kHz above its middle.
const net = require('net');
const dgram = require('dgram');

module.exports = async function fakeFlex() {
  const udp = dgram.createSocket('udp4');
  await new Promise((r) => udp.bind(0, '127.0.0.1', r));
  const sockets = new Set();
  let handles = 0x5a000000;
  let pan = null; // { handle, center, channel }
  let stream = null; // { port, seq }
  const status = (s) => sockets.forEach((c) => c.write(`S0|${s}\n`));
  const server = net.createServer((c) => {
    const handle = (++handles).toString(16).toUpperCase();
    let port = 0;
    let rest = '';
    sockets.add(c);
    c.on('error', () => {});
    c.on('close', () => {
      sockets.delete(c);
      if (pan?.handle === handle) pan = null;
      if (stream?.handle === handle) stream = null;
    });
    c.write(`V1.4.0.0\nH${handle}\n`);
    c.on('data', (d) => {
      const lines = (rest + d).split('\n');
      rest = lines.pop();
      for (const l of lines) {
        const [, seq, cmd] = l.match(/^CD?(\d+)\|(.*)$/) || [];
        let answer = '';
        let m;
        if (cmd === 'info') answer = 'model="FLEX-6600",chassis_serial="1",name="Shack",callsign="N0CALL",num_slice=4,software_ver=4.3.19.1';
        else if (cmd === 'version') answer = 'SmartSDR-MB=4.3.19.1';
        else if ((m = cmd?.match(/^client udpport (\d+)/))) port = Number(m[1]);
        else if (cmd === 'client gui') pan = { handle, center: 7.1, channel: 0 };
        else if (cmd === 'sub pan all' && pan) c.write(`S0|display pan 0x40000000 client_handle=0x${pan.handle} center=${pan.center} daxiq_channel=0\n`);
        else if ((m = cmd?.match(/^display pan set \S+ (center|daxiq_channel)=(\S+)/)) && pan) status(`display pan 0x40000000 ${m[1]}=${m[2]}`);
        else if (/^stream create type=dax_iq/.test(cmd)) { stream = { handle, port, seq: 0 }; answer = '20000001'; }
        else if (/^stream remove/.test(cmd)) stream = null;
        if (seq) c.write(`R${seq}|0|${answer}\n`);
      }
    });
  });
  await new Promise((r) => server.listen(0, '127.0.0.1', r));

  const start = Date.now();
  let made = 0;
  const timer = setInterval(() => {
    const due = Math.floor((Date.now() - start) * 192 / 512);
    for (; made < due; made++) {
      if (!stream?.port) continue;
      const b = Buffer.alloc(28 + 4096 + 4);
      const n = stream.seq++;
      [0x1c500000 + (n & 15) * 65536 + b.length / 4, 0x20000001, 0x1c2d, 0x534c02e6].forEach((v, i) => b.writeUInt32BE(v >>> 0, 4 * i));
      for (let i = 0; i < 512; i++) {
        const ph = 2 * Math.PI * (((n * 512 + i) * 10) / 192 % 1);
        b.writeFloatLE(327 * Math.cos(ph) + Math.random() - 0.5, 28 + 8 * i);
        b.writeFloatLE(327 * Math.sin(ph) + Math.random() - 0.5, 32 + 8 * i);
      }
      udp.send(b, stream.port, '127.0.0.1');
    }
  }, 5);

  return {
    port: server.address().port,
    // aether connects as AetherSDR would, through the relay on the given port.
    aether: (relay) => new Promise((resolve) => {
      const c = net.connect(relay, '127.0.0.1', () => c.write('C1|client udpport 9\nC2|client gui\n'));
      c.on('error', () => {});
      c.on('data', (d) => { if (/^R2\|/m.test(d)) resolve({ move: (mhz) => c.write(`C3|display pan set 0x40000000 center=${mhz}\n`), leave: () => c.destroy() }); });
    }),
    stop: () => { clearInterval(timer); sockets.forEach((c) => c.destroy()); server.close(); udp.close(); },
  };
};
