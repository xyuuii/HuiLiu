'use strict';
const { chromium } = require('playwright');
const fs = require('node:fs');
const path = require('node:path');
const os = require('node:os');

async function run() {
  const output = process.env.HUILIU_QA_OUTPUT
    ? path.resolve(process.env.HUILIU_QA_OUTPUT)
    : fs.mkdtempSync(path.join(os.tmpdir(), 'huiliu-ui-'));
  const relative = path.relative(path.resolve(__dirname, '../..'), output);
  if (!relative.startsWith('..' + path.sep) && !path.isAbsolute(relative)) {
    throw new Error('Choose a test output directory outside the source tree.');
  }
  fs.mkdirSync(output, { recursive: true });
  const executablePath = process.env.HUILIU_CHROME;
  const browser = await chromium.launch({
    ...(executablePath ? { executablePath } : { channel: 'chrome' }),
    args: ['--disable-background-networking', '--disable-component-update'],
  });
  try {
    console.log('Browser', browser.version(), 'Screenshots', output);
    await require('./desktop.cjs')(browser, output);
    if (!process.argv.includes('--desktop-only')) {
      await require('./logs.cjs')(browser, output);
      await require('./firewall.cjs')(browser, output);
    }
    if (process.argv.includes('--live')) await require('./live.cjs')(browser, output);
  } finally {
    await browser.close();
  }
}
run().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
