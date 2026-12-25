const path = require('path');

module.exports = path.join(__dirname, '.bin', process.platform === 'win32' ? 'sdr-nanny.exe' : 'sdr-nanny');
