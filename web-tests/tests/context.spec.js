const { execFileSync } = require('child_process');
const path = require('path');
const { test } = require('@playwright/test');

test('code index is current', () => {
  execFileSync('python', [path.join(__dirname, '..', '..', 'tools', 'gen_context.py'), '--check'], { stdio: 'pipe' });
});
