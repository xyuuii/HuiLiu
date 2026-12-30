'use strict';
// All network requests are fulfilled by Playwright fixtures. No devices are contacted.
const fs = require('fs'),
  path = require('path'),
  assert = require('node:assert/strict');
const run = async (browser, output) => {
  const page = await browser.newPage({ viewport: { width: 1366, height: 768 } });
  page.setDefaultTimeout(5500);
  const fail = [],
    changes = [];
  const options = { channelIP: '10.247.90.10', nvr: '10.247.90.20' };
  const fw = (code) => ({
    state: code,
    message: {
      ok: '防火墙已为目标录像机放行 TCP 18554。',
      idle: '',
      checking: '正在更新防火墙规则…',
      error: '防火墙授权已取消，请重试并在 Windows 提示时选择「是」。',
      unsupported: '当前系统不支持 Windows 防火墙。',
    }[code],
  });
  const ready = {
    port: 18554,
    nvr: '',
    host: '127.0.0.1',
    nvrAuth: false,
    nvrUser: '',
    ffmpeg: true,
    hosts: ['127.0.0.1', options.channelIP],
    channels: [
      {
        name: '演示通道',
        id: 'cam01',
        enabled: true,
        target: 'rtsp',
        mode: 'copy',
        cameraIP: '192.0.2.30',
        transport: 'tcp',
        sourceSaved: true,
      },
    ],
    status: { cam01: { ready: true, input: '已连接', output: 'RTSP 已就绪', up: true } },
    guard: { online: true, paused: false, restarts: 0, at: '10:32:27', state: '守护中 · 等待读者连接' },
    service: false,
    engine: '运行中',
    firewall: fw('idle'),
  };
  page.on('pageerror', (e) => fail.push(e.message));
  const snap = (name) => page.screenshot({ path: path.join(output, name + '.png') });
  await page.route('**/*', async (route) => {
    const req = route.request();
    const url = new URL(req.url());
    if (url.hostname !== '127.0.0.1') return route.abort();
    if (url.pathname === '/')
      return route.fulfill({
        contentType: 'text/html; charset=utf-8',
        body: fs
          .readFileSync(path.join(__dirname, '../../src/index.html'), 'utf8')
          .replaceAll('__TOKEN__', '0123'),
      });
    if (url.pathname === '/api/state') return route.fulfill({ json: ready });
    if (url.pathname === '/api/settings') {
      const { port, nvr, host, nvrUser, nvrAuth, nvrPassword } = req.postDataJSON();
      changes.push(['settings', nvr, port]);
      Object.assign(ready, {
        port,
        nvr,
        host,
        nvrUser,
        nvrAuth,
        nvrPasswordSaved: !!nvrPassword || (nvrAuth && ready.nvrPasswordSaved),
        firewall: fw('checking'),
      });
      return route.fulfill({ json: ready });
    }
    if (url.pathname === '/api/firewall') {
      changes.push(['firewall', req.postDataJSON()]);
      ready.firewall = fw('checking');
      return route.fulfill({ json: ready });
    }
    return route.abort();
  });
  try {
    await page.goto('http://127.0.0.1:18779/');
    await page.waitForSelector('#save:enabled');
    assert.equal(await page.isVisible('#firewallBar'), false);
    await page.click('#showSettings');
    await page.fill('#nvr', options.nvr);
    await page.fill('#nvrUser', 'recorder');
    await page.fill('#nvrPassword', 'testOnlyA*B99');
    await page.click('#apply');
    const content = await page.innerText('#confirmText');
    for (const item of [options.channelIP, options.nvr, '18554', 'TCP', 'Windows', '防火墙'])
      assert(content.includes(item));
    assert(!content.includes('testOnly'));
    await snap('firewall-confirm');
    await page.click('#confirmAction');
    await page.waitForSelector('#firewallBar:visible');
    assert.equal(await page.isVisible('#firewallRetry'), false);
    assert.deepEqual(changes, [['settings', options.nvr, 18554]]);
    ready.firewall = fw('error');
    await page.locator('#firewallRetry:visible').waitFor();
    assert.match(await page.innerText('#firewallState'), /授权已取消/);
    await snap('firewall-error');
    await page.setViewportSize({ width: 390, height: 844 });
    assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
    await snap('firewall-error-small');
    await page.click('#firewallRetry');
    await page.locator('#firewallState', { hasText: '正在更新' }).waitFor();
    assert.deepEqual(changes[1], ['firewall', {}]);
    assert(!(await page.isVisible('#firewallRetry')));
    ready.firewall = fw('ok');
    await page.locator('#firewallState', { hasText: '已为目标录像机放行' }).waitFor();
    assert(!(await page.isVisible('#firewallRetry')));
    await page.setViewportSize({ width: 1366, height: 768 });
    await snap('firewall-ok');
    ready.service = true;
    await page.reload();
    await page.click('#showSettings');
    await page.fill('#port', '19554');
    await page.click('#apply');
    const serviceText = await page.innerText('#confirmText');
    assert(!serviceText.includes('Windows'));
    assert(serviceText.includes('19554'));
    await page.click('#confirmAction');
    await page.waitForSelector('#settings:not([open])', { state: 'attached' });
    assert.deepEqual(changes[2], ['settings', options.nvr, 19554]);
    ready.firewall = {
      state: 'error',
      message: '<img id="bad" src="z" onerror="alert(1)"> rtsp://name:secret@host/test',
    };
    await page.evaluate(() => poll());
    await page.locator('#firewallState', { hasText: '地址已隐藏' }).waitFor();
    assert(!(await page.locator('#bad').count()));
    assert(!/secret/.test(await page.innerText('#firewallState')));
    ready.firewall = { state: 'error', autoBlock: true, message: 'Windows 正在阻止汇流的视频连接。' };
    await page.evaluate(() => poll());
    const blocked = page.getByRole('button', { name: '处理自动阻止' });
    await blocked.click();
    assert.match(
      await page.innerText('#confirmText'),
      /暂时停用.*10\.247\.90\.20.*10\.247\.90\.10:19554/
    );
    assert.match(await page.innerText('#confirmText'), /恢复原阻止项/);
    assert.match(await page.innerText('#confirmText'), /单位策略/);
    await snap('firewall-auto-block');
    await page.keyboard.press('Escape');
    assert.equal(changes.length, 3);
    await blocked.click();
    ready.port = 21554;
    await page.evaluate(() => poll());
    await page.click('#confirmAction');
    assert.equal(changes.length, 3);
    await blocked.click();
    await page.click('#confirmAction');
    await page.locator('#firewallState', { hasText: '正在更新' }).waitFor();
    assert.deepEqual(changes[3], ['firewall', { resolveAutoBlock: true }]);
    await page.click('#showSettings');
    await page.click('#revoke');
    assert.match(await page.innerText('#confirmText'), /移除汇流/);
    await page.click('#confirmAction');
    await page.waitForSelector('#settings:not([open])', { state: 'attached' });
    ready.firewall = fw('error');
    await page.evaluate(() => poll());
    await page.locator('#firewallRetry:visible').waitFor();
    await page.click('#firewallRetry');
    ready.firewall = fw('idle');
    await page.locator('#firewallBar').waitFor({ state: 'hidden' });
    assert.deepEqual(fail, []);
    console.log(
      'Mock firewall UI PASS – single submit, IP and TCP scope, desktop UAC, service mode, async status, clean retry, revocation, escaped errors, mobile layout'
    );
  } finally {
    await page.close();
  }
};
module.exports = run;
