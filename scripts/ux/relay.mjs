// Render the repository's management page using synthetic relay status only.
// Every browser request is fulfilled in memory or blocked, including all writes.
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { join, relative } from 'node:path';
import { chromium } from 'playwright-core';
import { Checks } from './checks.mjs';
import { newReport, options, reservePort, root } from './lab.mjs';

const version = readFileSync(join(root, 'VERSION'), 'utf8').trim();
const upstream = JSON.parse(readFileSync(join(root, 'internal/upstream/syncthing.json'), 'utf8'));
const assets = new Map();
const digest = createHash('sha256');
for (const [name, type] of Object.entries({
  'index.html': 'text/html', 'app.js': 'text/javascript', 'app.css': 'text/css', 'mark.svg': 'image/svg+xml'
})) {
  const body = readFileSync(join(root, 'internal/app/web', name));
  digest.update(name).update(body);
  assets.set(name === 'index.html' ? '/' : '/' + name, {body, contentType: type + '; charset=utf-8'});
}
const lab = {
  output: newReport(), issues: [], manifest: {version, packageSHA256: {}},
  simulation: {type: 'relay-status', webSHA256: digest.digest('hex')}
};
const qa = new Checks(lab);
const headers = {
  'Cache-Control': 'no-store',
  'Content-Security-Policy': "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
};
const archive = 'C:\\SFA-QA\\Archive';
const receiver = {
  role: 'server', mode: 'relay', platform: 'windows', runtime: 'desktop', engine: 'ready',
  version, syncthing: upstream.version, id: 'DEMO-RECEIVER', invite: 'SFA3/relay/DEMO-RECEIVER',
  path: archive, free: 2 ** 35, total: 2 ** 37, relay: false, devices: [], activity: []
};
const peer = {
  id: 'DEMO-SENDER', name: '模拟设备', path: archive + '\\模拟设备', pending: 0,
  paused: false, connected: true, connection: 'relay-client', state: 'idle'
};
const ago = minutes => new Date(Date.now() - minutes * 60000).toISOString();
const disconnected = minutes => ({
  ...peer, connected: false, connection: '', offlineSince: ago(minutes)
});

async function run(origin) {
  const page = await lab.browser.newPage({
    locale: 'zh-CN', serviceWorkers: 'block', viewport: options.viewport,
    colorScheme: options.colorScheme, hasTouch: options.hasTouch
  });
  page.setDefaultTimeout(12000);
  page.on('pageerror', e => lab.issues.push('浏览器脚本异常 ' + e.name));
  let stage = 'initial';
  let status = {...receiver, startedAt: ago(15)};
  await page.context().route('**/*', async route => {
    const request = route.request();
    const url = new URL(request.url());
    if (url.origin === origin && request.method() === 'GET') {
      if (url.pathname === '/api/status') {
        return route.fulfill({json: status, headers: {...headers, 'X-QA-State': stage}});
      }
      const asset = assets.get(url.pathname);
      if (asset) return route.fulfill({...asset, headers});
    }
    lab.issues.push('已阻止模拟页面请求 ' + request.method() + ' ' + url.pathname);
    return route.abort();
  });

  // Supply each state on the next normal UI poll. Keep the same page open to
  // catch stale waiting or reconnect instructions after a peer comes online.
  async function transition(name, patch) {
    status = {...status, ...patch};
    stage = name;
    const result = await page.waitForResponse(r =>
      r.url() === origin + '/api/status' && r.headers()['x-qa-state'] === name);
    await result.finished();
    await page.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))));
  }
  const text = selector => page.locator(selector).innerText();
  const click = selector => options.hasTouch ? page.tap(selector) : page.click(selector);
  await page.goto(origin + '/#relay-fixture');
  await page.locator('#dashboard').waitFor({state: 'visible'});
  assert.match(await text('#network'), /等待.*中继/);
  assert.equal(await text('#pairTitle'), '等待本机加入公共中继');
  assert(await page.locator('#pairHelp').isVisible());
  assert.match(await text('#pairHelp'), /请先等本机显示「已加入公共中继」，再把配对信息发给客户端/);
  assert.doesNotMatch(await text('#dashboard'), /重新连接|手动重连/);
  await qa.inspect(page, 'relay-initial');
  qa.pass('首次等待中继时提醒就绪后再发送配对信息，不催促重连');

  await transition('listener', {relay: true});
  assert.match(await text('#network'), /已加入.*中继/);
  assert.equal(await text('#pairTitle'), '将配对信息发给可信客户端');
  assert.doesNotMatch(await text('#pairHelp'), /请先等/);
  assert.equal(await text('#connected'), '0 / 0');
  assert.doesNotMatch(await text('#dashboard'), /重新连接|手动重连|设备已通过中继连接/);
  await qa.inspect(page, 'relay-listener');
  qa.pass('仅本机加入中继时，在线设备仍为零，等待和重连提示已收起');

  const second = {...disconnected(5), id: 'DEMO-SECOND', name: '另一台设备', path: archive + '\\另一台设备'};
  await transition('early', {devices: [disconnected(2), {...second, paused: true}]});
  assert.equal(await text('#connected'), '0 / 2');
  assert.doesNotMatch(await text('#dashboard'), /重新连接|手动重连/);
  await transition('mixed', {devices: [peer, second]});
  assert.equal(await text('#connected'), '1 / 2');
  assert.equal(await text('#network'), '设备已通过中继连接');
  assert.doesNotMatch(await text('#dashboard'), /重新连接|手动重连/);
  qa.pass('等待不足三分钟、设备暂停或已有设备在线时不提示重新连接');

  await transition('slow', {devices: [disconnected(5)]});
  assert(await page.locator('#nextText').isVisible());
  assert.match(await text('#nextText'), /设备 ID.*暂停.*客户端.*一次.*更多操作 → 重新连接所有设备.*原件.*保留/);
  await qa.inspect(page, 'relay-slow');
  qa.pass('本机加入中继后设备长时间未连通，先核对 ID 和暂停状态，再提示客户端手动重连一次');

  await transition('no-listener', {relay: false});
  assert.doesNotMatch(await text('#dashboard'), /重新连接|手动重连/);
  await transition('peer', {relay: false, devices: [peer]});
  assert.match(await text('#network'), /设备已通过中继连接/);
  assert.equal(await text('#connected'), '1 / 1');
  assert.equal(await text('#devices .state'), '已连接');
  assert.equal(await text('#devices .connection'), '中继');
  assert.doesNotMatch(await text('#dashboard'), /等待.*中继|重新连接|手动重连/);
  await click('#togglePair');
  assert.equal(await text('#pairTitle'), '将配对信息发给可信客户端');
  assert.doesNotMatch(await text('#pairHelp'), /请先等/);
  await click('#togglePair');
  await qa.inspect(page, 'relay-peer');
  qa.pass('设备已通过 relay-client 在线时，页头与设备行一致，即使本机仍未加入监听中继');

  // Open the client role separately to verify the precise menu path. Never
  // confirm the action. The route above rejects even a simulated POST.
  stage = 'client';
  status = {
    ...status, role: 'client', id: peer.id, invite: '', path: 'C:\\SFA-QA\\Drop', relay: true,
    devices: [{...disconnected(5), id: receiver.id, name: '服务端', path: ''}]
  };
  await page.reload();
  await page.locator('#dashboard').waitFor({state: 'visible'});
  assert.equal(await text('#role'), '客户端');
  assert.match(await text('#dashboard'), /更多操作 → 重新连接所有设备/);
  await qa.inspect(page, 'relay-client');
  assert.equal(await text('#settingsBtn'), '更多操作');
  await click('#settingsBtn');
  assert.equal(await text('#restartBtn'), '重新连接所有设备');
  await click('#restartBtn');
  assert.equal(await text('#confirmBtn'), '重新连接');
  await page.keyboard.press('Escape');
  await page.locator('#modal').waitFor({state: 'hidden'});
  qa.pass('客户端能从更多操作找到重新连接所有设备，取消确认后无写请求');
}

console.log('中继状态模拟报告', relative(root, lab.output));
const port = await reservePort();
try {
  lab.browser = await chromium.launch({channel: options.channel, headless: true});
  await run('http://' + port.address);
  assert.equal(lab.issues.length, 0, '请检查 report.json 的布局、无障碍或请求问题');
  console.log('模拟视图检查', qa.views.length);
} catch (err) {
  process.exitCode = 1;
  console.error(err);
} finally {
  try {
    await lab.browser?.close();
  } finally {
    await port.close();
    qa.save(process.exitCode ? 'failed' : 'passed');
  }
}
