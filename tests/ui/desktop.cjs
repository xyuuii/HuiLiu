'use strict';
const fs = require('node:fs');
const path = require('node:path');
const assert = require('node:assert/strict');

module.exports = async function desktop(browser, output) {
  const html = fs.readFileSync(path.resolve(__dirname, '../../src/index.html'), 'utf8');
  assert(html.includes("const token='__TOKEN__';"));
  const page = await browser.newPage({ viewport: { width: 1366, height: 768 } });
  page.setDefaultTimeout(5000);
  const errors = [];
  page.on('pageerror', (e) => errors.push(e.message));
  await page.addInitScript(() => {
    window.testMessages = [];
    window.chrome ??= {};
    window.chrome.webview = { postMessage: (message) => window.testMessages.push(JSON.parse(message)) };
  });
  const channel = {
    id: 'cam01',
    name: '演示通道',
    cameraIP: '192.0.2.30',
    cameraType: 'dahua',
    sourceSaved: true,
    enabled: true,
    transport: 'tcp',
    mode: 'copy',
    target: 'rtsp',
  };
  const response = {
    channels: [],
    status: {},
    port: 18554,
    host: '127.0.0.1',
    hosts: ['127.0.0.1', '10.247.90.10'],
    engine: '等待启动',
    service: false,
    guard: { online: true, paused: false, state: '守护中', at: '13:24:18', restarts: 0 },
    nvr: '',
    ffmpeg: true,
    firewall: { state: 'idle' },
  };
  let mode = 'normal';
  const base = 'http://127.0.0.1:18779/';
  await page.route('**/*', async (route) => {
    const url = route.request().url();
    if (url === base)
      return route.fulfill({
        contentType: 'text/html; charset=utf-8',
        body: html.replaceAll('__TOKEN__', 'mock'),
      });
    if (url === base + 'api/state') {
      if (mode === 'expired') return route.fulfill({ status: 403, json: { error: 'expired' } });
      if (mode === 'offline') return route.abort();
      return route.fulfill({ json: response });
    }
    if (url === base + 'api/logs') return route.fulfill({ json: { items: [], more: false } });
    return route.abort();
  });
  const snap = (name) => page.screenshot({ path: path.join(output, name + '.png') });
  const status = () =>
    page.evaluate(() => window.testMessages.filter((m) => m.type === 'status').at(-1));
  const command = (target) => page.evaluate((arg) => window.huiLiuCommand(arg), target);
  async function checkBounds() {
    const metrics = await page.evaluate(() => {
      const pos = (id) => document.getElementById(id).getBoundingClientRect();
      return {
        visible: pos('save').bottom <= innerHeight && pos('showSettings').top >= 0,
        overrun: ['editorPanel', 'channelsPanel', 'editorFields'].filter((id) => {
          const el = document.getElementById(id);
          return el.scrollWidth > el.clientWidth + 2;
        }),
        pageWidth: document.documentElement.scrollWidth,
        viewWidth: innerWidth,
      };
    });
    assert(metrics.visible);
    assert.deepEqual(metrics.overrun, []);
    assert(metrics.pageWidth <= metrics.viewWidth);
  }
  try {
    await page.goto(base);
    await page.waitForSelector('#save:enabled');
    assert.deepEqual(await status(), {
      type: 'status',
      service: false,
      enabled: 0,
      ready: 0,
      guard: true,
      paused: false,
      online: true,
    });
    await checkBounds();
    await snap('desktop-empty');
    await page.setViewportSize({ width: 1100, height: 700 });
    await checkBounds();
    await snap('desktop-compact');
    assert.equal(await command('delete'), false);
    for (const action of ['settings', 'logs', 'guard']) {
      assert.equal(await command(action), true);
      assert.equal(await command(action), false);
      assert.equal(await command(action === 'guard' ? 'settings' : 'guard'), false);
      assert.equal(await page.locator('dialog[open]').count(), 1);
      assert(await page.isVisible('#' + action));
      await page.keyboard.press('Escape');
    }
    Object.assign(response, {
      channels: [
        channel,
        { ...channel, id: 'cam02', name: '演示通道二', cameraIP: '192.0.2.31', enabled: false },
      ],
      status: { cam01: { up: true, ready: true, input: '已连接', output: '已连接 1 个读者' } },
      service: true,
      engine: '运行中',
      nvr: '10.247.90.20',
      nvrAuth: true,
      nvrUser: 'recorder',
      host: '10.247.90.10',
      firewall: { state: 'ok', message: '已放行录像机的 TCP 18554 连接。' },
    });
    await page.evaluate(() => poll());
    await page.waitForSelector('#ch-cam01');
    assert.equal(await page.inputValue('#id'), 'cam03');
    assert.deepEqual(await status(), {
      type: 'status',
      service: true,
      enabled: 1,
      ready: 1,
      guard: true,
      paused: false,
      online: true,
    });
    await checkBounds();
    await snap('desktop-active-compact');
    await page.setViewportSize({ width: 1366, height: 768 });
    await page.click('#ch-cam01 [data-action=edit]');
    await checkBounds();
    await snap('desktop-active');
    await page.click('#cancelEdit');
    response.guard.paused = true;
    await page.evaluate(() => poll());
    assert((await status()).paused);
    mode = 'offline';
    await page.evaluate(() => poll());
    await page.waitForSelector('#offline:visible');
    assert.equal((await status()).online, false);
    assert.equal((await status()).ready, 0);
    mode = 'normal';
    await page.evaluate(() => poll());
    await page.waitForSelector('#save:enabled');
    await page.fill('#cameraPassword', 'mock-input');
    mode = 'expired';
    await page.evaluate(() => poll());
    await page.waitForSelector('#sessionExpired:visible');
    assert.equal(await page.evaluate(() => testMessages.some((m) => m.type === 'reauth')), false);
    await page.click('#reloadPage');
    await page.waitForSelector('#confirmation[open]');
    await page.keyboard.press('Escape');
    assert.equal(await page.inputValue('#cameraPassword'), 'mock-input');
    await page.click('#reloadPage');
    await page.click('#confirmAction');
    await page.waitForFunction(() => testMessages.at(-1)?.type === 'reauth');
    assert.deepEqual(await page.evaluate(() => testMessages.at(-1)), { type: 'reauth' });
    mode = 'normal';
    await page.reload();
    await page.waitForSelector('#save:enabled');
    mode = 'expired';
    await page.evaluate(() => poll());
    await page.waitForFunction(() => testMessages.at(-1)?.type === 'reauth');
    assert.deepEqual(errors, []);
    console.log(
      'Desktop UI PASS – WebView2 status and commands, offline and reauthentication, form protection and desktop bounds'
    );
  } finally {
    await page.close();
  }
};
