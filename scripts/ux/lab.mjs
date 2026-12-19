// Exercise only a verified, newly extracted local copy. No access to installed profiles.
import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import { once } from 'node:events';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:net';
import { basename, dirname, join, resolve } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import { fileURLToPath } from 'node:url';
import { chromium } from 'playwright-core';

export const root = fileURLToPath(new URL('../..', import.meta.url));
const json = file => JSON.parse(readFileSync(file, 'utf8'));
const sha = data => createHash('sha256').update(data).digest('hex');
const platform = 'windows-amd64';
export const foreground = process.argv.includes('--foreground');
export const options = {
  channel: process.env.SFA_BROWSER || 'chrome',
  colorScheme: process.argv.includes('--dark') ? 'dark' : 'light',
  viewport: process.argv.includes('--narrow') ? {width: 320, height: 640} : {width: 1280, height: 800},
  hasTouch: process.argv.includes('--touch')
};

export async function until(label, condition, timeout = 70000) {
  const deadline = Date.now() + timeout;
  while (Date.now() < deadline) {
    const result = await condition();
    if (result) return result;
    await delay(250);
  }
  throw new Error('等待超时 · ' + label);
}

export async function reservePort() {
  const listener = createServer().listen(0, '127.0.0.1');
  await once(listener, 'listening');
  return {
    address: '127.0.0.1:' + listener.address().port,
    close: () => new Promise(resolve => listener.close(resolve))
  };
}

class Instance {
  constructor(role, work, packages, manifest) {
    const dir = 'sfa-' + role + '-' + platform;
    const zip = dir + '-v' + manifest.version + '.zip';
    const file = join(packages, zip);
    assert.equal(sha(readFileSync(file)), manifest.packageSHA256[zip], '运行包摘要不符');
    this.role = role;
    this.dir = join(work, '试用 ' + role);
    this.exe = join(this.dir, role + '.exe');
    this.session = join(this.dir, 'state/session.json');
    mkdirSync(join(this.dir, 'vendor'), {recursive: true});
    const tar = join(process.env.SystemRoot, 'System32/tar.exe');
    const extract = (entry, expected) => {
      const data = execFileSync(tar, ['-xOf', file, dir + '/' + entry],
        {windowsHide: true, maxBuffer: 64 << 20});
      assert.equal(sha(data), expected, '程序摘要不符');
      writeFileSync(join(this.dir, entry), data, {flag: 'wx'});
    };
    extract(role + '.exe', manifest.programSHA256[zip]);
    if (!foreground) extract('SFA.exe', manifest.desktopSHA256[zip]);
    extract('vendor/syncthing.exe', manifest.syncthing.platforms[platform].binarySHA256);
  }
  async start() {
    assert(!this.process || this.process.exitCode !== null, '启动前应先停止原测试实例');
    const program = foreground ? this.exe : join(this.dir, 'SFA.exe');
    this.process = spawn(program, [foreground ? '--headless' : '--background'], {cwd: this.dir, stdio: 'ignore', windowsHide: true});
    let startupError;
    this.process.on('error', e => startupError = e);
    await until(this.role + ' 本机界面启动', () => {
      if (startupError) throw startupError;
      assert.equal(this.process.exitCode, null, this.role + ' 提前退出');
      return existsSync(this.session);
    });
    const {url, token} = json(this.session);
    assert(/^http:\/\/127\.0\.0\.1:\d+$/.test(url) && /^[0-9a-f]{32}$/.test(token), '临时会话无效');
    this.url = url;
    this.link = url + '/#' + token;
  }
  async stop() {
    if (!this.process?.pid || this.process.exitCode !== null) return;
    try {
      execFileSync(this.exe, ['stop'], {stdio: 'ignore', windowsHide: true, timeout: 35000});
      await until('停止 ' + this.role, () => this.process.exitCode !== null, 35000);
    } catch {
      if (this.process.exitCode === null) {
        this.process.kill();
        await until('终止临时进程', () => this.process.signalCode || this.process.exitCode !== null, 10000);
      }
    }
  }
  checkSingleInstance() {
    const desktop = join(this.dir, 'SFA.exe');
    const session = readFileSync(this.session);
    assert.throws(() => execFileSync(desktop, ['--background'], {
      cwd: this.dir, stdio: 'pipe', windowsHide: true, timeout: 10000
    }), err => err.status > 0 && !err.signal && String(err.stderr).includes('已有实例'),
    '后台重复启动应被拒绝');
    assert(readFileSync(this.session).equals(session), '后台重复启动不应覆盖原会话');
  }
  events() {
    const path = join(this.dir, 'state/activity.log');
    if (!existsSync(path)) return [];
    return readFileSync(path, 'utf8').split('\n').slice(0, -1).map(line => JSON.parse(line));
  }
}

export function newReport() {
  const base = join(root, 'build/ux-qa');
  mkdirSync(base, {recursive: true});
  const realBase = realpathSync(base);
  assert.equal(realBase, join(realpathSync(root), 'build', 'ux-qa'), '测试目录指向仓库之外');
  return mkdtempSync(join(realBase, 'report-'));
}

export class Lab {
  constructor(packages) {
    assert.equal(process.platform, 'win32', '适用于 Windows x64 运行包');
    this.packages = resolve(root, packages);
    this.manifest = json(join(this.packages, 'manifest.json'));
    assert(/^\d+\.\d+\.\d+(-rc\.\d+)?$/.test(this.manifest.version));
    this.output = newReport();
    this.work = mkdtempSync(join(this.output, 'sandbox-'));
    this.issues = [];
  }
  async start() {
    this.server = new Instance('server', this.work, this.packages, this.manifest);
    this.client = new Instance('client', this.work, this.packages, this.manifest);
    this.browser = await chromium.launch({channel: options.channel, headless: true});
    await Promise.all([this.server.start(), this.client.start()]);
  }
  async page(inst, anonymous = false) {
    const page = await this.browser.newPage({
      locale: 'zh-CN', viewport: options.viewport,
      colorScheme: options.colorScheme, hasTouch: options.hasTouch
    });
    page.setDefaultTimeout(12000);
    page.on('pageerror', err => this.issues.push('浏览器脚本异常 ' + err.name));
    const origin = inst.url;
    await page.route('**/*', async route => {
      if (new URL(route.request().url()).origin === origin) return route.continue();
      this.issues.push('出现非本机请求');
      await route.abort();
    });
    await page.goto(anonymous ? inst.url : inst.link);
    await page.waitForFunction(() => !location.hash);
    return page;
  }
  async close() {
    try {
      await this.browser?.close();
    } finally {
      const statuses = await Promise.allSettled([this.server?.stop(), this.client?.stop()]);
      for (const status of statuses) {
        if (status.status === 'rejected') throw status.reason;
      }
      assert.equal(realpathSync(this.work), this.work);
      assert.equal(dirname(this.work), this.output);
      assert(/^sandbox-[a-zA-Z0-9]{6}$/.test(basename(this.work)));
      rmSync(this.work, {recursive: true, maxRetries: 15, retryDelay: 250});
    }
  }
}
