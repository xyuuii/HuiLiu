'use strict';
// The macOS-only test harness uses a temporary profile and disabled video channels.
const { spawn } = require('node:child_process');
const fs = require('node:fs');
const net = require('node:net');
const os = require('node:os');
const path = require('node:path');
const assert = require('node:assert/strict');
const delay = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
async function freePort() {
  return new Promise((resolve, reject) => {
    const s = net.createServer();
    s.once('error', reject);
    s.listen(0, '127.0.0.1', () => {
      const port = s.address().port;
      s.close(() => resolve(port));
    });
  });
}

module.exports = async function live(browser, evidence) {
  if (process.platform !== 'darwin') throw new Error('The local relay fixture requires macOS.');
  const dir = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'huiliu-live-')));
  const port = await freePort();
  const origin = 'http://127.0.0.1:' + port + '/';
  const launch = (name) =>
    spawn(path.join(dir, name), ['--no-browser'], {
      cwd: dir,
      env: { ...process.env, RELAY_TEST_PORT: String(port) },
      stdio: 'inherit',
    });
  let app, watcher;
  try {
    fs.mkdirSync(path.join(dir, 'bin'));
    for (const [exe, source] of [
      ['bin/mediamtx', process.env.RELAY_TEST_MTX],
      ['bin/ffmpeg', process.env.RELAY_TEST_FFMPEG],
      ['relay', process.env.HUILIU_QA_RELAY],
      ['HuiLiuGuard', process.env.HUILIU_QA_RELAY],
    ]) {
      if (!source || !path.isAbsolute(source))
        throw new Error('Set absolute test paths for the relay and media tools.');
      fs.copyFileSync(source, path.join(dir, exe));
    }
    app = launch('relay');
    const page = await browser.newPage({
      viewport: { width: 1366, height: 768 },
      permissions: ['clipboard-write', 'clipboard-read'],
    });
    page.setDefaultTimeout(5500);
    const fail = [];
    page.on('pageerror', (err) => fail.push(err.message));
    page.on('console', (msg) => {
      if (msg.type() === 'error') console.log('console error', msg.text().slice(0, 144));
    });
    await page.route('**/*', (r) => (r.request().url().startsWith(origin) ? r.continue() : r.abort()));
    await delay(1400);
    assert(app.exitCode === null, 'Local relay exited during startup');
    await page.goto(origin);
    await page.locator('#save:enabled').waitFor();
    const snap = (name) =>
      page.screenshot({ path: path.join(evidence, 'live-' + name + '.png'), fullPage: false });
    await snap('ui0');
    assert.equal(await page.innerText('#guardStatus'), '离线');
    await page.click('#showGuard');
    assert(await page.locator('#guardToggle').isHidden());
    await page.keyboard.press('Escape');
    watcher = launch('HuiLiuGuard');
    await page.locator('#guardStatus', { hasText: '在线' }).waitFor({ timeout: 12000 });
    await page.click('#showGuard');
    await page.click('#guardToggle');
    await page.locator('#guardStatus', { hasText: '已暂停' }).waitFor();
    assert(fs.existsSync(dir + '/data/guard.pause'));
    await snap('uiGuard');
    await page.click('#guardToggle');
    await page.locator('#guardStatus', { hasText: '在线' }).waitFor();
    assert(!fs.existsSync(dir + '/data/guard.pause'));
    await page.keyboard.press('Escape');
    console.log('guard interaction PASS');
    await snap('ready');
    assert.equal(await page.innerText('#runMode'), '桌面模式');
    await page.click('#showLogs');
    await page.locator('#logList tr').first().waitFor();
    assert.match(await page.innerText('#logList'), /启动/);
    await page.click('[data-kind=system]');
    await page.waitForSelector('#logList tr');
    await page.fill('#logQuery', '启动');
    await page.locator('#refreshLogs:enabled').waitFor();
    await page.locator('#logList tr').first().waitFor();
    await snap('journal-live');
    await page.click('#copyLog');
    assert.match(await page.evaluate(async () => navigator.clipboard.readText()), /启动/);
    await page.selectOption('#logLevel', 'error');
    await page.locator('#logEmpty:visible').waitFor();
    await page.keyboard.press('Escape');
    console.log('Live journal UI PASS');
    assert.equal(await page.isChecked('#overlaySwitch'), false);
    assert.equal(await page.isVisible('#title'), false);
    await page.click('#showSettings');
    await page.fill('#port', '18687');
    await page.click('#apply');
    await page.locator('#settingsError:visible').waitFor();
    await page.fill('#port', '19679');
    await page.click('#apply');
    await page.click('#confirmAction');
    await page.locator('#settings').waitFor({ state: 'hidden' });
    await page.selectOption('#cameraType', 'url');
    await page.click('#advanced summary');
    await page.fill('#path', 'stream/live');
    await page.fill('#name', '示例一');
    await page.fill('#source', 'rtsp://127.0.0.1:19699/test');
    await page.uncheck('#enabled');
    await page.check('#overlaySwitch');
    await page.click('#save');
    await page.locator('#formError:visible').waitFor();
    await page.fill('#title', '示例标题');
    await page.fill('#dataFile', 'x.csv');
    assert(await page.isVisible('#expiry'));
    await page.click('#save');
    await page.locator('#formError:visible').waitFor();
    await page.fill('#dataFile', '');
    assert(!(await page.isVisible('#expiry')));
    await page.click('#save');
    await page.waitForSelector('#ch-cam01');
    await page.click('#ch-cam01 [data-action=edit]');
    assert(await page.isChecked('#overlaySwitch'));
    assert.equal(await page.inputValue('#title'), '示例标题');
    await snap('overlay');
    await page.uncheck('#overlaySwitch');
    assert.equal(await page.inputValue('#mode'), 'copy');
    await page.click('#save');
    await page.locator('#ch-cam01', { hasText: '原画转发' }).waitFor();
    await page.reload();
    await page.click('#ch-cam01 [data-action=edit]');
    assert(!(await page.isChecked('#overlaySwitch')));
    await page.check('#overlaySwitch');
    assert.equal(await page.inputValue('#title'), '示例标题');
    await page.selectOption('#target', 'rtmp');
    await page.uncheck('#overlaySwitch');
    assert.equal(await page.inputValue('#mode'), 'h264');
    assert(await page.isVisible('#dest'));
    await page.setViewportSize({ width: 390, height: 844 });
    assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));

    await page.reload();
    await page.waitForSelector('#save:enabled');
    await page.setViewportSize({ width: 1366, height: 768 });
    const configured = () =>
      JSON.parse(fs.readFileSync(path.join(dir, 'data', 'channels-v11.dat'), 'utf8'));
    const checkNoSecret = async () => {
      const hidden = await page.evaluate(() => JSON.stringify(state) + document.body.innerText);
      assert(!/cam!ss|nvr!ss|tokenA123|rtsp:\/\/secret/.test(hidden));
    };
    assert.equal(await page.inputValue('#cameraType'), 'dahua');
    await page.fill('#cameraIP', '192.0.2.10:554:18554');
    await page.click('#save');
    assert.match(await page.innerText('#formError'), /IPv4/);
    await page.fill('#cameraIP', '192.0.2.10');
    assert.equal(
      await page.innerText('#cameraPreview'),
      'rtsp://192.0.2.10:554/cam/realmonitor?channel=1&subtype=0'
    );
    await page.fill('#cameraUser', 'tester');
    await page.click('#save');
    assert.match(await page.innerText('#formError'), /密码/);
    await page.fill('#cameraPassword', 'cam!ss @#%&/:');
    await page.fill('#name', '示例二');
    await page.uncheck('#enabled');
    await page.click('#save');
    await page.waitForSelector('#ch-cam02');
    let c = configured().channels[1];
    assert.equal(c.cameraPassword, 'cam!ss @#%&/:');
    assert.equal(new URL(c.source).pathname, '/cam/realmonitor');
    await checkNoSecret();
    await page.click('#ch-cam02 [data-action=edit]');
    assert.equal(await page.inputValue('#cameraPassword'), '');
    await page.fill('#cameraPort', '8554');
    await page.click('#save');
    assert.match(await page.innerText('#formError'), /密码/);
    await page.fill('#cameraPort', '554');
    await page.selectOption('#cameraType', 'hikvision');
    await page.fill('#cameraChannel', '2');
    await page.selectOption('#cameraStream', '1');
    assert.equal(
      await page.innerText('#cameraPreview'),
      'rtsp://192.0.2.10:554/Streaming/Channels/202'
    );
    await page.click('#save');
    await page.locator('#formTitle', { hasText: '添加摄像头' }).waitFor();
    c = configured().channels[1];
    assert.equal(c.cameraPassword, 'cam!ss @#%&/:');
    assert.equal(new URL(c.source).pathname, '/Streaming/Channels/202');
    await page.click('#showSettings');
    const hosts = await page.evaluate(() => state.hosts.filter((h) => h !== '127.0.0.1'));
    if (!hosts.length) {
      console.log('No private adapter. Recorder form covered by fixtures.');
      return;
    }
    const nvr = Array.from({ length: 250 }, (_, i) => '10.247.90.' + (i + 1)).find(
      (ip) => !hosts.includes(ip)
    );
    await page.fill('#nvr', nvr);
    if (!(await page.inputValue('#host'))) await page.selectOption('#host', hosts[0]);
    await page.fill('#nvrUser', 'any');
    await page.click('#apply');
    assert.match(await page.innerText('#settingsError'), /用户名/);
    await page.fill('#nvrUser', 'recorder');
    await page.click('#apply');
    assert.match(await page.innerText('#settingsError'), /密码/);
    await page.fill('#nvrPassword', 'nvr!ss @#%&/:');
    await page.click('#apply');
    assert.match(await page.innerText('#settingsError'), /取流密码/);
    await page.fill('#nvrPassword', 'nvr!ss@#&9');
    await page.fill('#port', '18554');

    await page.click('#apply');
    await page.click('#confirmAction');
    await page.locator('#settings').waitFor({ state: 'hidden' });
    assert.equal(configured().nvrPassword, 'nvr!ss@#&9');
    await page.click('#showSettings');
    assert.equal(await page.inputValue('#nvrPassword'), '');
    await page.fill('#nvrUser', 'other');
    await page.click('#apply');
    assert.match(await page.innerText('#settingsError'), /密码/);
    await page.keyboard.press('Escape');
    await page.reload();
    await page.waitForSelector('#ch-cam02 .streamPair');
    await checkNoSecret();
    for (const label of ['复制主码流', '复制辅码流']) {
      await page.locator('#ch-cam02').getByRole('button', { name: label }).click();
      const copied = await page.evaluate(async () => navigator.clipboard.readText());
      assert.equal(copied, 'rtsp://' + hosts[0] + ':18554/cam02');
    }
    await page.fill('#cameraIP', '192.0.2.12');
    await page.fill('#cameraUser', 'tester');
    await page.fill('#cameraPassword', 'cam!ss @#%&/:');
    // Avoid screenshotting the actual LAN interface address.
    await page.selectOption('#cameraType', 'custom');
    await page.fill('#cameraPath', '/live/stream?auth=tokenA123');
    await page.uncheck('#enabled');
    await checkNoSecret();
    await page.click('#save');
    await page.waitForSelector('#ch-cam03');
    await page.click('#ch-cam03 [data-action=edit]');
    assert.equal(await page.inputValue('#cameraPath'), '');
    await page.click('#save');
    await page.locator('#formTitle', { hasText: '添加摄像头' }).waitFor();
    assert.equal(configured().channels[2].cameraPath, '/live/stream?auth=tokenA123');
    await checkNoSecret();
    await page.setViewportSize({ width: 390, height: 844 });
    assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
    await page.click('#showSettings');
    assert(
      await page.evaluate(
        () =>
          document.querySelector('#settings').scrollWidth <=
          document.querySelector('#settings').clientWidth
      )
    );
    await page.uncheck('#nvrAuth');
    await page.click('#apply');
    await page.click('#confirmAction');
    await page.locator('#settings').waitFor({ state: 'hidden' });
    assert(!configured().nvrPassword);
    assert.match(await page.innerText('#routeInfo'), /仅 IP/);
    await page.click('#showSettings');
    await page.click('#revoke');
    await page.click('#confirmAction');
    await page.locator('#settings').waitFor({ state: 'hidden' });
    assert.equal(configured().host, '127.0.0.1');
    assert.deepEqual(fail, []);
    console.log(
      'UI PASS – guard, legacy, overlay, both brands, custom path, masked passwords, recording credentials, URL copy, mobile layout, revocation'
    );
  } finally {
    for (const child of [watcher, app]) {
      if (child && child.exitCode === null && child.signalCode === null) {
        child.kill('SIGTERM');
        await new Promise((resolve) => child.once('exit', resolve));
      }
    }
    fs.rmSync(dir, { recursive: true, force: true });
  }
};
