// Real browser sessions, direct loopback transport, synthetic samples only.
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { existsSync, linkSync, mkdirSync, readFileSync, readdirSync, renameSync, writeFileSync } from 'node:fs';
import { join, relative } from 'node:path';
import { Lab, reservePort, root, until, foreground, options } from './lab.mjs';
import { Checks } from './checks.mjs';

const lab = new Lab(process.argv.slice(2).find(v => !v.startsWith('--')) || 'build/preview');
const qa = new Checks(lab);
const visible = (p, selector) => p.locator(selector).waitFor({state: 'visible'});
const hidden = (p, selector) => p.locator(selector).waitFor({state: 'hidden'});
const click = (p, selector) => options.hasTouch ? p.locator(selector).tap() : p.locator(selector).click();
const entry = (p, selector) => p.locator(selector).innerText();
const submit = form => form + ' button[type=submit]';
const small = {widths: [1280, 375]};
const station = '北坡监测站-第九区_边缘设备-01';
const panel = '#modal';
const sampleRE = /^SFA-test-[a-f0-9]{12}\.txt$/;

async function perform(p, selector, kind, success = true) {
  const [response] = await Promise.all([
    p.waitForResponse(r => r.url().endsWith('/api/action') && r.request().method() === 'POST' &&
      r.request().postDataJSON()?.kind === kind, {timeout: 50000}),
    click(p, selector)
  ]);
  assert.equal(response.ok(), success, kind + ' 返回状态 ' + response.status());
  await response.finished();
  if (!success) {
    const result = await response.json();
    await p.getByText(result.message, {exact: false}).first().waitFor({state: 'visible'});
  }
}

async function customPath(p, selector, path) {
  const input = p.locator(selector);
  if (!(await input.isVisible())) await click(p, selector + 'Options summary');
  await input.fill(path);
}

async function waitForEvent(inst, stage, file) {
  return until(stage, () => inst.events().find(e => e.stage === stage && e.file === file));
}

async function makeSample(page, source) {
  const old = new Set(readdirSync(source));
  await perform(page, '#mainBtn', 'probe');
  const name = await until('生成测试文件', () => readdirSync(source).find(f => sampleRE.test(f) && !old.has(f)));
  await visible(page, '#trial');
  await until('本次测试标题更新', async () => await entry(page, '#trialFile') === name, 10000);
  return {name, content: readFileSync(join(source, name))};
}

async function checkProbeReview(page, archive, source) {
  // The Windows worker refuses to delete a file with another hard link.
  // Create both paths in this test's temporary directory before registration.
  const sample = await makeSample(page, source);
  const original = join(source, sample.name);
  const alias = join(lab.work, 'probe-hardlink.txt');
  linkSync(original, alias);
  const ack = await waitForEvent(lab.client, 'ACK', sample.name);
  const kept = await waitForEvent(lab.client, 'KEEP', sample.name);
  assert.equal(ack.id, kept.id);
  assert.match(kept.detail, /硬链接/);
  await visible(page, '#trial.attention');
  assert.equal(await entry(page, '#trialArchive'), '已归档');
  assert.equal(await entry(page, '#trialOutcome'), '核对原件');
  assert.match(await entry(page, '#trialMessage'), /原件需核对.*硬链接/);
  assert.equal(await page.locator('#trialSteps .done').count(), 3);
  const row = page.locator('#activity .record').filter({hasText: sample.name});
  assert.equal(await row.locator('.tag.warn').innerText(), '原件待核对');
  assert.match(await row.locator('.recordHint').innerText(), /已收到归档回执.*硬链接/);
  assert.match(await entry(page, '#nextText'), /最近异常.*硬链接/);
  for (const path of [original, alias, join(archive, station, sample.name)]) {
    assert.deepEqual(readFileSync(path), sample.content);
  }
  await qa.inspect(page, 'probe-review', small);
  qa.pass('清理开启后，硬链接导致的异常 KEEP 明示待核对，原件和独立归档保持完整');
}

async function checkProbeBeyondHistory(page, archive, source) {
  // Keep the page from seeing the terminal event until it has left the
  // 32-entry activity window. Only this browser context goes offline.
  const sample = await makeSample(page, source);
  assert.doesNotMatch(await entry(page, '#trialMessage'), /硬链接/);
  await page.context().setOffline(true);
  let deleted;
  try {
    await visible(page, '#retryBtn');
    deleted = await waitForEvent(lab.client, 'DELETED', sample.name);
    // Twelve successful files produce 36 QUEUED / ACK / DELETED events.
    const batch = Array.from({length: 12}, (_, i) => '批次-' + i + '.txt');
    for (const file of batch) writeFileSync(join(source, file), file, {flag: 'wx'});
    await until('批量归档并清理', () => {
      const done = new Set(lab.client.events().filter(e => e.stage === 'DELETED').map(e => e.file));
      return batch.every(file => done.has(file));
    }, 180000);
    for (const file of batch) assert.equal(readFileSync(join(archive, station, file), 'utf8'), file);
  } finally {
    await page.context().setOffline(false);
  }
  await visible(page, '#trial');
  const response = await page.waitForResponse(r => r.url().endsWith('/api/status') && r.ok());
  const {probes, activity} = await response.json();
  assert.equal(activity.length, 32);
  assert(!activity.some(e => e.file === sample.name));
  const probe = probes.find(p => p.file === sample.name);
  assert(probe?.receipt && probe.id === deleted.id && probe.stage === 'DELETED');
  assert.equal(await entry(page, '#trialFile'), sample.name);
  assert.equal(await entry(page, '#trialOutcome'), '已删原件');
  assert.equal(await page.locator('#trialSteps .done').count(), 4);
  assert(!existsSync(join(source, sample.name)));
  assert.deepEqual(readFileSync(join(archive, station, sample.name)), sample.content);
  await qa.inspect(page, 'probe-after-burst', small);
  qa.pass('浏览器断开期间批量投递挤出试传记录，恢复后仍按本次投递 ID 展示正确回执和清理结果');
}

async function checkCleanupOff(page, archive, source) {
  // Occupy the profile file's path in the isolated client. No real disk
  // permissions or volumes are changed, and no user profile is involved.
  const profile = join(lab.client.dir, 'state/profile.json');
  const backup = join(lab.work, 'profile-backup');
  const file = '暂停清理期间生成.txt';
  renameSync(profile, backup);
  try {
    mkdirSync(profile);
    await perform(page, '#cleanupBtn', 'cleanup', false);
    await page.locator('#cleanupBtn').filter({hasText: '重试关闭'}).waitFor();
    assert.equal(await entry(page, '#cleanupState'), '已暂停');
    assert.match(await entry(page, '#cleanupHelp'), /未保存.*重启/);
    await visible(page, '#notice');
    assert.match(await entry(page, '#notice'), /已暂停.*未保存/);
    assert(!await page.locator('#toast').isVisible(), '顶部显示保存失败后不应再弹出同一条错误');
    writeFileSync(join(source, file), file, {flag: 'wx'});
    await qa.inspect(page, 'cleanup-blocked', small);
    assert.equal(readFileSync(join(source, file), 'utf8'), file);
    assert(!lab.client.events().some(e => e.file === file));
  } finally {
    if (existsSync(profile)) renameSync(profile, join(lab.work, 'profile-obstruction'));
    renameSync(backup, profile);
  }
  await page.locator('#cleanupBtn').filter({hasText: '设置清理'}).waitFor({timeout: 65000});
  assert.equal(await entry(page, '#cleanupState'), '已关闭');
  await waitForEvent(lab.client, 'KEEP', file);
  assert.equal(readFileSync(join(archive, station, file), 'utf8'), file);
  assert.equal(readFileSync(join(source, file), 'utf8'), file);
  qa.pass('关闭清理时保存失败会提示暂停，恢复写入后自动关闭，期间的新文件归档后保留');
}

// Occupy both archive candidates with other files. The receiver must not overwrite
// either, and the sender must retain the pending file until the conflict is resolved.
async function checkConflict(r, s, archive, source) {
  const dest = join(archive, station);
  const body = 'synthetic incoming content';
  const stem = '同名不覆盖';
  const name = stem + '.txt';
  const suffix = createHash('sha256').update(body).digest('hex').slice(0, 16);
  const alternate = stem + '__' + suffix + '.txt';
  const primary = join(dest, name);
  const secondary = join(dest, alternate);
  const original = join(source, name);
  for (const path of [primary, secondary]) writeFileSync(path, 'pre-existing data', {flag: 'wx'});
  writeFileSync(original, body, {flag: 'wx'});
  await waitForEvent(lab.server, 'RETRY', name);
  await until('归档冲突反馈', async () => (await entry(r, '#activity')).includes(name) &&
    /重试|冲突/.test(await entry(r, '#activity')));
  await until('客户端待确认', async () => (await entry(s, '#activity')).includes(name));
  assert.equal(readFileSync(original, 'utf8'), body);
  assert(!lab.client.events().some(e => e.stage === 'ACK' && e.file === name));
  assert.equal(readFileSync(secondary, 'utf8'), 'pre-existing data');
  await visible(r, '#locateIssue');
  await click(r, '#locateIssue');
  assert(await r.locator('#devices .identity').evaluate(el => document.activeElement === el));
  await qa.inspect(r, 'server-retry', small);
  assert.equal(readFileSync(primary, 'utf8'), 'pre-existing data');
  assert.equal(readFileSync(original, 'utf8'), body);
  renameSync(secondary, join(lab.work, 'collision-sample.bak'));
  await waitForEvent(lab.client, 'DELETED', name);
  await hidden(r, '#locateIssue');
  assert.equal(readFileSync(primary, 'utf8'), 'pre-existing data');
  assert.equal(readFileSync(secondary, 'utf8'), body);
  assert(!existsSync(original));
  qa.pass('冲突未覆盖归档且未误删原件，解除冲突后自动重试确认并清理');
}

async function checkMissingMarker(r, s, archive, source) {
  const marker = join(archive, '.sfa-archive');
  const backup = join(lab.work, 'marker-backup');
  renameSync(marker, backup);
  await visible(r, '#diskNotice');
  assert.match(await entry(r, '#diskNotice'), /归档/);
  const pending = await makeSample(s, source);
  await waitForEvent(lab.server, 'RETRY', pending.name);
  await until('尚未发回执', async () => /已登记|等待/.test(await entry(s, '#trialMessage')));
  assert.equal(await entry(s, '#trialArchive'), '等待归档');
  assert(!lab.client.events().some(e => e.stage === 'ACK' && e.file === pending.name));
  assert.deepEqual(readFileSync(join(source, pending.name)), pending.content);
  assert(!existsSync(join(archive, station, pending.name)));
  await qa.inspect(r, 'marker-missing', small);
  await qa.inspect(s, 'await-ack', small);
  renameSync(backup, marker);
  await r.locator('#diskNotice').waitFor({state: 'hidden', timeout: 45000});
  await waitForEvent(lab.client, 'DELETED', pending.name);
  await until('自动恢复后清理结果', async () => /已删|已清理/.test(await entry(s, '#trialOutcome')));
  assert.deepEqual(readFileSync(join(archive, station, pending.name)), pending.content);
  assert(!existsSync(join(source, pending.name)));
  qa.pass('临时移开归档标记时显示告警、保留原件，恢复标记后自动归档、确认并清理');
}

async function scenario() {
  const {server, client} = lab;
  const source = join(lab.work, '现场 成品');
  const dataDisk = join(lab.work, '数据盘');
  const archive = join(dataDisk, '公司 归档');
  const nonempty = join(lab.work, '已有数据');
  mkdirSync(source);
  mkdirSync(nonempty);
  writeFileSync(join(nonempty, 'untouched.txt'), 'original', {flag: 'wx'});
  mkdirSync(archive, {recursive: true});
  const unauth = await lab.page(server, true);
  await unauth.waitForFunction(() => /无法|失效|重新打开|会话/.test(document.body.innerText));
  assert(!await unauth.locator('#serverSetup').isVisible());
  assert(!await unauth.locator('#dashboard').isVisible());
  await qa.inspect(unauth, 'anonymous', small);
  await unauth.close();
  qa.pass('未带本机会话打开时看不到设置、文件或配对数据');

  let r = await lab.page(server);
  let s = await lab.page(client);
  await visible(r, '#serverSetup');
  await visible(s, '#clientSetup');
  if (!foreground) {
    server.checkSingleInstance();
    client.checkSingleInstance();
    qa.pass('再次启动同一后台实例会被拒绝，原会话保持可用');
  }
  await qa.inspect(r, 'server-start');
  await qa.inspect(s, 'client-start');
  await r.reload();
  await visible(r, '#serverSetup');
  await r.context().setOffline(true);
  try {
    await visible(r, '#retryBtn');
    await hidden(r, '#serverSetup');
    assert.match(await entry(r, '#offlineTitle'), /无法连接本机/);
    await qa.inspect(r, 'unavailable', small);
  } finally {
    await r.context().setOffline(false);
  }
  await visible(r, '#serverSetup');
  await hidden(r, '#offline');
  qa.pass('刷新后保留会话，浏览器断开时收起操作入口，连接恢复后自动返回设置页');
  await click(r, '#settingsBtn');
  await visible(r, '#runtime');
  assert.match(await entry(r, '#runtime'), foreground ? /前台/ : /后台/);
  assert.match(await entry(r, '#runHelp'), foreground ? /保留启动终端/ : /退出托盘不会停止传输.*注销 Windows 后会停止/);
  await qa.inspect(r, 'runtime', small);
  await r.keyboard.press('Escape');
  await hidden(r, panel);
  assert(await r.locator('#settingsBtn').evaluate(el => document.activeElement === el));
  qa.pass('当前运行方式可查看，关闭弹窗后键盘焦点返回原操作');
  await r.locator('input[name=mode][value=direct]').check();
  await click(r, '#loopback');
  assert.match(await r.inputValue('#address'), /^127\.0\.0\.1:\d+$/);
  const busy = await reservePort();
  try {
    await r.fill('#address', busy.address);
    await customPath(r, '#archive', archive);
    assert.equal(await entry(r, '#archivePath'), archive);
    await perform(r, submit('#serverSetup'), 'configure', false);
    assert.equal(await r.inputValue('#address'), busy.address);
    await visible(r, '#serverSetup');
  } finally {
    await busy.close();
  }
  await r.fill('#archive', nonempty);
  await perform(r, submit('#serverSetup'), 'configure', false);
  assert.equal(readFileSync(join(nonempty, 'untouched.txt'), 'utf8'), 'original');
  assert(!existsSync(join(nonempty, '.sfa-archive')));
  await r.fill('#archive', archive);
  await perform(r, submit('#serverSetup'), 'configure');
  await visible(r, '#dashboard');
  const invite = (await entry(r, '#pairValue')).trim();
  assert(invite.startsWith('SFA3/' + busy.address + '/'), '应仅使用回环配对');
  assert.equal((await entry(r, '#path')).trim(), archive);
  await qa.inspect(r, 'server-invite', small);
  qa.pass('占用端口或非空归档目录可修正，无额外写入，修复后生成本机配对信息');

  await s.fill('#inviteInput', invite.replace(/.$/, '!'));
  await customPath(s, '#source', archive);
  await click(s, submit('#clientSetup'));
  await visible(s, '#clientError');
  assert.equal(await s.inputValue('#source'), archive);
  await s.fill('#inviteInput', invite);
  const nested = join(archive, '子目录');
  mkdirSync(nested);
  for (const path of [server.dir, dataDisk, nested, archive]) {
    await s.fill('#source', path);
    await perform(s, submit('#clientSetup'), 'join', false);
    await visible(s, '#clientSetup');
    assert.match(await entry(s, '#clientError'), /归档|独立|应用/);
    assert(!existsSync(join(path, '.stignore')));
  }
  await qa.inspect(s, 'refused-overlap', small);
  qa.pass('拒绝应用目录、归档目录和双向嵌套路径，未写入同步标记');
  await s.fill('#source', source);
  assert.equal(await entry(s, '#sourcePath'), source);
  await perform(s, submit('#clientSetup'), 'join');
  await visible(s, '#dashboard');
  assert.equal((await entry(s, '#path')).trim(), source);
  const deviceID = (await entry(s, '#pairValue')).trim();
  assert(/^([A-Z2-7]{7}-){7}[A-Z2-7]{7}$/.test(deviceID), '可见设备 ID 格式');
  assert(await s.locator('#cleanupBtn').isDisabled(), '首份回执前不能开启自动清理');
  await qa.inspect(s, 'client-wait', small);
  qa.pass('错误配对未改变设置，修正后中文含空格的专用目录正确回显，清理保持禁用');

  await click(r, '#mainBtn');
  await visible(r, '#addForm');
  await r.fill('#deviceName', station);
  await r.fill('#deviceID', deviceID);
  await r.waitForResponse(response => response.url().endsWith('/api/status'));
  assert.equal(await r.inputValue('#deviceName'), station);
  assert.equal(await r.inputValue('#deviceID'), deviceID);
  assert(await r.locator('#deviceID').evaluate(el => document.activeElement === el), '轮询后输入焦点丢失');
  await qa.inspect(r, 'add-device', small);
  await r.keyboard.press('Escape');
  await hidden(r, panel);
  await click(r, '#mainBtn');
  await r.fill('#deviceName', station);
  await r.fill('#deviceID', deviceID);
  await perform(r, submit('#addForm'), 'add');
  await hidden(r, panel);
  const connected = p => until('已连接', async () => (await entry(p, '#devices')).includes('已连接'));
  await Promise.all([connected(r), connected(s)]);
  qa.pass('添加设备弹窗经后台刷新后保留输入与焦点，可按 Esc 退出并重开，双端已连接');

  const pause = '#devices [data-button=state0]';
  await click(r, pause);
  await perform(r, '#confirmBtn', 'pause');
  await r.locator(pause).filter({hasText: '恢复'}).waitFor();
  await perform(r, pause, 'resume');
  await r.locator(pause).filter({hasText: '暂停'}).waitFor();
  await Promise.all([connected(r), connected(s)]);
  qa.pass('暂停需确认，恢复后双端重新上线');

  const first = await makeSample(s, source);
  await hidden(s, '#nextStep');
  assert.doesNotMatch(await entry(s, '#activity'), /请先发送测试文件/);
  await waitForEvent(client, 'ACK', first.name);
  await waitForEvent(client, 'KEEP', first.name);
  await waitForEvent(server, 'ARCHIVED', first.name);
  assert.deepEqual(readFileSync(join(source, first.name)), first.content);
  assert.deepEqual(readFileSync(join(archive, station, first.name)), first.content);
  await until('首份回执显示', async () => (await entry(s, '#activity')).includes(first.name) &&
    !(await s.locator('#cleanupBtn').isDisabled()));
  await until('服务端显示归档记录', async () => (await entry(r, '#activity')).includes(first.name));
  assert.match(await entry(s, '#trialOutcome'), /保留/);
  assert.equal(await entry(s, '#trialArchive'), '已归档');
  await click(r, '#devices .identity');
  await visible(r, '#devices .peerDetails');
  assert.equal(await entry(r, '#devices .archivePath code'), join(archive, station));
  assert.equal(await entry(r, '#devices .peerID'), deviceID);
  await click(r, '#activity .record summary');
  assert.match(await entry(r, '#activity .timeline'), /归档|SHA-256/);
  await qa.inspect(s, 'client-keep');
  await qa.inspect(r, 'server-archive');
  qa.pass('页面投放第一份样例，服务器归档和客户端原件逐字节一致，收到回执后保留原件');

  await click(s, '#cleanupBtn');
  await visible(s, '#deleteForm');
  assert.equal(await entry(s, '#deletePath'), source);
  assert.match(await entry(s, '#deleteForm'), /已经放入发送目录.*还没登记.*永久删除.*不经过回收站/);
  await s.check('#reviewed');
  await s.fill('#confirm', 'delete');
  const button = s.locator(submit('#deleteForm'));
  assert(await button.isDisabled(), '小写确认词不能启用清理按钮');
  await visible(s, '#deleteForm');
  await s.keyboard.press('Escape');
  await hidden(s, panel);
  await click(s, '#cleanupBtn');
  assert.equal(await s.inputValue('#confirm'), '', '重开确认框需清空 DELETE');
  await s.fill('#confirm', 'DELETE');
  assert(!await s.isChecked('#reviewed'));
  assert(await button.isDisabled() || !(await s.locator('#deleteForm').evaluate(f => f.checkValidity())));
  await s.check('#reviewed');
  await qa.inspect(s, 'cleanup-confirm', small);
  await perform(s, submit('#deleteForm'), 'cleanup');
  await hidden(s, panel);
  await s.locator('#cleanupBtn').filter({hasText: /关闭|停用/}).waitFor();
  qa.pass('确认词大小写错误、未核对归档与中途取消均未打开清理，复核后显式开启');

  const second = await makeSample(s, source);
  await waitForEvent(client, 'DELETED', second.name);
  const events = client.events().filter(e => e.file === second.name).map(e => e.stage);
  assert(events.indexOf('ACK') >= 0 && events.indexOf('ACK') < events.indexOf('DELETED'));
  assert(!existsSync(join(source, second.name)));
  assert.deepEqual(readFileSync(join(archive, station, second.name)), second.content);
  assert.deepEqual(readFileSync(join(source, first.name)), first.content);
  await until('显示清理结果', async () => (await entry(s, '#activity')).includes(second.name) &&
    /删除|已删|已清理/.test(await entry(s, '#activity')));
  assert.match(await entry(s, '#trialOutcome'), /已删|已清理/);
  assert.equal(await entry(s, '#trialArchive'), '已归档');
  await qa.inspect(s, 'client-deleted', small);
  qa.pass('第二份样例先 ACK 再 DELETED，仅删除本次原件，归档与首份原件内容不变');

  await click(s, '#dismissTrial');
  await hidden(s, '#trial');
  await checkConflict(r, s, archive, source);
  await checkMissingMarker(r, s, archive, source);
  await checkProbeReview(s, archive, source);
  await checkProbeBeyondHistory(s, archive, source);
  await checkCleanupOff(s, archive, source);
  assert.deepEqual(readFileSync(join(source, first.name)), first.content);
  await click(r, '#settingsBtn');
  await click(r, '#stopBtn');
  assert(await r.locator('#closeBtn').evaluate(el => document.activeElement === el), '停止确认默认焦点要落在取消按钮');
  await r.keyboard.press('Escape');
  await hidden(r, panel);
  assert.equal(server.process.exitCode, null);
  await click(r, '#settingsBtn');
  await click(r, '#stopBtn');
  await perform(r, '#confirmBtn', 'stop');
  await hidden(r, '#dashboard');
  await until('服务端正常停止', () => server.process.exitCode === 0);
  await qa.inspect(r, 'stopped', small);
  await r.close();
  await until('客户端显示断开', async () => !(await entry(s, '#devices')).includes('已连接'));
  const filename = '设备离线期间采集-中文 & 空格-批次001.txt';
  const payload = 'SFA local UX · only test content';
  writeFileSync(join(source, filename), payload, {flag: 'wx'});
  await waitForEvent(client, 'QUEUED', filename);
  assert.equal(readFileSync(join(source, filename), 'utf8'), payload);
  await qa.inspect(s, 'offline', small);
  await s.close();
  await server.start();
  r = await lab.page(server);
  await visible(r, '#dashboard');
  await waitForEvent(client, 'KEEP', filename);
  assert.equal(readFileSync(join(archive, station, filename), 'utf8'), payload);
  assert.equal(readFileSync(join(source, filename), 'utf8'), payload);
  s = await lab.page(client);
  await visible(s, '#dashboard');
  await until('重新打开页面后历史可见', async () => (await entry(s, '#activity')).includes(filename));
  await qa.inspect(s, 'recovered', small);
  qa.pass('停止接收端后积压，关闭客户端页面后仍可自动补传，重开页面仍保留历史');
}

console.log('验证输出', relative(root, lab.output));
try {
  try {
    await lab.start();
    await scenario();
  } finally {
    await lab.close();
  }
  console.log('视图检查', qa.views.length);
  for (const issue of lab.issues) console.error(issue);
  assert.equal(lab.issues.length, 0, '请检查 report.json 中的布局与无障碍问题');
} catch (err) {
  process.exitCode = 1;
  console.error(String(err.stack).replace(/#[a-f0-9]{32}|(?:[A-Z2-7]{7}-){7}[A-Z2-7]{7}/g, '[redacted]'));
} finally {
  qa.save(process.exitCode ? 'failed' : 'passed');
}
