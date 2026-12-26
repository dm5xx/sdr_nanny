// Draws app/logo.png and app/sdr-nanny.ico from app/logo.svg and app/icon.svg: node tools/gen_logo.js
const fs = require("fs"), path = require("path");
const { chromium } = require("../web-tests/node_modules/playwright");
const app = path.join(__dirname, "..", "app");

(async () => {
  const browser = await chromium.launch();
  const page = await browser.newPage();
  const draw = async (file, width, height) => {
    await page.setViewportSize({ width, height });
    await page.setContent(`<style>body{margin:0}svg{display:block;width:${width}px;height:${height}px}</style>` + fs.readFileSync(path.join(app, file), "utf8"));
    return page.screenshot({ omitBackground: true });
  };
  fs.writeFileSync(path.join(app, "logo.png"), await draw("logo.svg", 968, 216));

  const sizes = [16, 20, 24, 32, 40, 48, 64, 128, 256], pictures = [];
  for (const s of sizes) pictures.push(await draw("icon.svg", s, s));
  const head = Buffer.alloc(6 + 16 * sizes.length);
  head.writeUInt16LE(1, 2);
  head.writeUInt16LE(sizes.length, 4);
  let at = head.length;
  sizes.forEach((s, i) => {
    const e = 6 + 16 * i;
    head[e] = head[e + 1] = s % 256; // 0 stands for 256
    head.writeUInt16LE(1, e + 4);
    head.writeUInt16LE(32, e + 6);
    head.writeUInt32LE(pictures[i].length, e + 8);
    head.writeUInt32LE(at, e + 12);
    at += pictures[i].length;
  });
  fs.writeFileSync(path.join(app, "sdr-nanny.ico"), Buffer.concat([head, ...pictures]));
  await browser.close();
})();
