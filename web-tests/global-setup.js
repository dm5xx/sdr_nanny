// Builds the real program once; the tests run it with -sim.
const { execFileSync } = require('child_process');
const fs = require('fs');
const path = require('path');
const binary = require('./binary');

module.exports = () => {
  const standard = 'C:\\Program Files\\Go\\bin\\go.exe'; // PATH may predate the installation
  const go = process.platform === 'win32' && fs.existsSync(standard) ? standard : 'go';
  execFileSync(go, ['build', '-o', binary, '.'], {
    cwd: path.join(__dirname, '..'),
    env: { ...process.env, GOEXPERIMENT: 'simd' },
    stdio: 'inherit',
  });
};
