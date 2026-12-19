import { join } from 'node:path';
import { writeFileSync } from 'node:fs';
import axe from 'axe-core';
import { options, foreground } from './lab.mjs';

// Run on the rendered page with the application's normal CSP in place.
export class Checks {
  constructor(lab) {
    this.lab = lab;
    this.steps = [];
    this.views = [];
  }
  pass(label) {
    this.steps.push(label);
    console.log('✓', label);
  }
  async inspect(page, state, {widths = [1280, 768, 375, 320], screenshot = true} = {}) {
    const initial = page.viewportSize();
    if (!await page.evaluate(() => !!window.axe)) await page.evaluate(axe.source);
    for (const width of widths) {
      await page.setViewportSize({width, height: width === 320 ? 640 : 800});
      await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
      const defects = await page.evaluate(() => {
        const issues = [];
        const maxWidth = document.documentElement.clientWidth;
        if (document.documentElement.scrollWidth > maxWidth + 1) issues.push('页面横向溢出');
        // A single trailing Chinese character can wrap without causing overflow.
        const hint = document.getElementById('runtimeHint');
        if (hint?.offsetWidth && hint.textContent.endsWith('自启')) {
          const last = hint.lastChild;
          const range = document.createRange();
          range.setStart(last, last.length - 2);
          range.setEnd(last, last.length);
          if (range.getClientRects().length > 1) issues.push('页脚自启提示末字单独换行');
        }
        for (const el of document.querySelectorAll('button, input, textarea, select, h1, h2, summary, code, dialog, [role="alert"]')) {
          const box = el.getBoundingClientRect();
          if (!box.width || !box.height) continue;
          const name = el.id || el.parentElement.id + '/' + el.localName;
          if (box.left < -1 || box.right > maxWidth + 1) issues.push(name + ' 超出可视区域');
          if (el.matches('input,textarea')) continue;
          if (el.scrollWidth > el.clientWidth + 2 && el.clientWidth > 0) issues.push(name + ' 横向滚动或截断');
          if (el.matches('button,summary,h1,h2') && parseFloat(getComputedStyle(el).fontSize) < 12) {
            issues.push(name + ' 字号小于 12px');
          }
        }
        return [...new Set(issues)];
      });
      const {audit, checked, manual} = await page.evaluate(async () => {
        const result = await window.axe.run(document, {
          runOnly: {type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa']},
          resultTypes: ['violations']
        });
        const audit = result.violations.map(v => ({
          rule: v.id,
          severity: v.impact,
          targets: v.nodes.map(n => n.target.join(' ')),
          details: v.nodes[0].failureSummary
        }));
        return {audit, checked: result.passes.length, manual: result.incomplete.map(rule => rule.id)};
      });
      if (!checked) throw new Error(state + ' axe 未检查任何可用规则');
      const errors = [...defects, ...audit.map(v => v.rule + ' ' + v.targets.join(', '))];
      if (errors.length) this.lab.issues.push(state + '-' + width + ' ' + errors.join(' / '));
      this.views.push({state, width, checked, manual, defects, audit});
      if (screenshot && (width === 1280 || width === 375)) {
        await page.screenshot({path: join(this.lab.output, state + '-' + width + '.png'),
          fullPage: !await page.locator('dialog[open]').count(), animations: 'disabled'});
      }
    }
    await page.setViewportSize(initial);
    this.save();
  }
  save(status = 'running') {
    const {manifest, browser, output, issues} = this.lab;
    const packages = Object.fromEntries(Object.entries(manifest.packageSHA256)
      .filter(([name]) => name.includes('-windows-amd64-')));
    const report = {
      status, version: manifest.version, commit: manifest.commit, packages, browser: browser?.version(),
      simulation: this.lab.simulation,
      foreground, ...options, tasks: this.steps, views: this.views, issues
    };
    writeFileSync(join(output, 'report.json'), JSON.stringify(report, null, 2) + '\n');
  }
}
