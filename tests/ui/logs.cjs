'use strict';
// All network requests are fulfilled by Playwright fixtures. No devices are contacted.
const fs = require('fs'),
  path = require('path'),
  assert = require('node:assert/strict');
const run = async (browser, output) => {
  const page = await browser.newPage({
    viewport: { width: 1366, height: 768 },
    permissions: ['clipboard-write', 'clipboard-read'],
  });
  page.setDefaultTimeout(4500);
  const fail = [];
  page.on('pageerror', (e) => fail.push(e.message));
  const snap = (name) => page.screenshot({ path: path.join(output, name + '.png'), fullPage: false });
  const ready = {
    port: 18554,
    nvr: '10.247.90.20',
    host: '10.247.90.10',
    nvrAuth: true,
    nvrUser: 'nvr',
    ffmpeg: true,
    hosts: ['127.0.0.1', '10.247.90.10'],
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
    guard: { online: true, paused: false, restarts: 1, at: '10:32:27', state: '守护中 · 等待读者连接' },
    service: true,
    engine: '运行中',
  };
  const list = [
    [
      '10:32:27',
      'recorder',
      'error',
      'cam01',
      '10.247.90.20',
      '取流认证失败，请核对录像机的取流账号和密码',
    ],
    ['10:31:12', 'recorder', 'info', 'cam01', '10.247.90.20', '录像机断开连接'],
    ['10:27:02', 'recorder', 'info', 'cam01', '10.247.90.20', '录像机已开始取流'],
    ['10:27:01', 'camera', 'info', 'cam01', '192.0.2.30', '已连接，RTSP 已就绪'],
    ['10:26:40', 'camera', 'warn', 'cam01', '192.0.2.30', '连接超时，正在重试'],
    ['10:25:18', 'system', 'info', '', '', '汇流主程序启动'],
  ].map(([time, kind, level, channel, ip, message]) => ({
    time: '2026-12-29 ' + time,
    kind,
    level,
    channel,
    ip,
    message,
  }));
  let lastQuery;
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
    if (url.pathname === '/api/guard') {
      ready.guard.paused = req.postDataJSON().paused;
      return route.fulfill({ json: ready });
    }
    if (url.pathname === '/api/logs') {
      const { kind, q, level, date, offset, limit } = (lastQuery = req.postDataJSON());
      if (q === '模拟异常') return route.fulfill({ status: 400, json: { error: '模拟读取失败' } });
      if (q === '空记录') return route.fulfill({ json: { items: null, more: false } });
      if (q === '特殊字符')
        return route.fulfill({
          json: {
            items: [
              {
                ...list[0],
                message:
                  '<img id="hostile" src="x" onerror="alert(1)"> rtsp://person:secret@server/path password=secret token=secret',
                ip: '<ip>',
                channel: '<name>',
                level: '<script>',
              },
            ],
            more: false,
            warning: '日志已轮换',
          },
        });
      const filtered = list.filter(
        (row) =>
          (!date || row.time.startsWith(date)) &&
          (!kind || row.kind === kind) &&
          (!level || level === row.level) &&
          (!q || Object.values(row).some((val) => val.includes(q)))
      );
      if (!offset)
        return route.fulfill({ json: { items: filtered, more: filtered.length === list.length } });
      return route.fulfill({
        json: { items: [{ ...list[5], message: '上一条启动记录' }], more: false },
      });
    }
    return route.abort();
  });
  try {
    await page.goto('http://127.0.0.1:18779/');
    await page.locator('#save:enabled').waitFor();
    assert.equal(await page.innerText('#runMode'), '开机服务');
    await page.click('#showGuard');
    assert.match(await page.innerText('#modeGuide'), /无需登录/);
    await snap('service');
    await page.click('#guardToggle');
    await page.locator('#guardHint', { hasText: '守护将自动恢复' }).waitFor();
    await page.click('#guardToggle');
    await page.locator('#guardStatus', { hasText: '在线' }).waitFor();
    await page.keyboard.press('Escape');
    await page.click('#showLogs');
    await page.locator('#logList tr').first().waitFor();
    assert.equal(await page.locator('#logList tr').count(), 6);
    assert.equal(lastQuery.limit, 100);
    assert.equal(lastQuery.offset, 0);
    await snap('history');
    await page.click('#logNext');
    await page.locator('#logPage', { hasText: '第 2 页' }).waitFor();
    assert.equal(lastQuery.offset, 100);
    await page.click('#logPrev');
    await page.locator('#logPage', { hasText: '第 1 页' }).waitFor();
    await page.click('[data-kind=recorder]');
    await page.locator('#logStatus', { hasText: '本页 3 条' }).waitFor();
    await page.selectOption('#logLevel', 'error');
    await page.locator('#logStatus', { hasText: '本页 1 条' }).waitFor();
    await page.fill('#logDate', '2026-12-29');
    await page.locator('#logList tr').first().waitFor();
    await page.fill('#logQuery', '10.247.90.20');
    await page.click('#refreshLogs');
    await page.locator('#logTable:visible').waitFor();
    assert.deepEqual(lastQuery, {
      kind: 'recorder',
      level: 'error',
      date: '2026-12-29',
      q: '10.247.90.20',
      offset: 0,
      limit: 100,
    });
    await page.click('#copyLog');
    assert.match(await page.evaluate(async () => navigator.clipboard.readText()), /取流认证失败/);
    await page.fill('#logQuery', '特殊字符');
    await page.locator('#logError', { hasText: '日志已轮换' }).waitFor();
    assert(!(await page.locator('#hostile').count()));
    const masked = await page.innerText('#logList');
    assert.match(masked, /<img/);
    assert(!masked.includes('secret'));
    await page.click('#copyLog');
    assert(!(await page.evaluate(async () => navigator.clipboard.readText())).includes('secret'));
    await page.fill('#logQuery', '模拟异常');
    await page.locator('#logError', { hasText: '模拟读取失败' }).waitFor();
    await page.fill('#logQuery', '空记录');
    await page.locator('#logEmpty:visible').waitFor();
    assert.match(await page.innerText('#logEmpty'), /检查录像机连接\.cmd/);
    await page.click('#resetLogs');
    await page.locator('#logTable:visible').waitFor();
    await page.setViewportSize({ width: 390, height: 844 });
    await snap('history-small');
    assert(
      await page.evaluate(
        () => document.querySelector('#logs').scrollWidth <= document.querySelector('#logs').clientWidth
      )
    );
    await page.keyboard.press('Escape');
    ready.service = false;
    await page.reload();
    await page.locator('#runMode', { hasText: '桌面模式' }).waitFor();
    await page.click('#showGuard');
    assert.match(await page.innerText('#modeGuide'), /安装开机服务\.cmd/);
    await page.click('#guardToggle');
    await page.locator('#guardHint', { hasText: '下次登录仍会暂停' }).waitFor();
    await page.keyboard.press('Escape');
    assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
    assert.deepEqual(fail, []);
    console.log(
      'Mock UI PASS – service/desktop modes, pause, messages, log filters, pagination, escaped and masked copy, error handling and mobile'
    );
  } finally {
    await page.close();
  }
};
module.exports = run;
