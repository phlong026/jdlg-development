'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const postcss = require('./report-runtime')('postcss');
const root = path.resolve(__dirname, '../miniprogram');
const read = file => fs.readFileSync(path.join(root, file), 'utf8');

test('custom component styles avoid tag, id and attribute selectors in both bundles', () => {
  const violations = [];
  const configs = fs.readdirSync(root, { recursive: true }).filter(file =>
    file.endsWith('.json') && JSON.parse(read(file)).component === true);
  for (const config of configs) {
    for (const ext of ['scss', 'wxss']) {
      const file = config.replace(/json$/, ext);
      if (!fs.existsSync(path.join(root, file))) continue;
      // Parse rules (including nested SCSS) rather than SVGs, colors or keyframe steps.
      const style = ext === 'scss' ? read(file).replace(/^\s*\/\/.*$/gm, '') : read(file);
      postcss.parse(style, { from: file }).walkRules(rule => {
        if (rule.parent.name?.endsWith('keyframes')) return;
        for (const selector of rule.selectors) {
          if (/[#\[]|(?:^|[\s>+~])[a-z][\w-]*(?=$|[.:\s>+~])/i.test(selector)) {
            violations.push(file + ' ' + selector);
          }
        }
      });
    }
  }
  assert.deepEqual(violations, []);
});

test('login dismiss labels and profile buttons keep their distinct style and action targets', () => {
  const login = read('components/login-guard/login-guard.wxml');
  const styles = read('components/login-guard/login-guard.scss');
  for (const action of ['lg-skip', 'lg-later']) {
    assert.ok(login.includes('class="' + action + '" catchtap="onDismiss"'));
    assert.ok(login.includes('<text class="' + action + '-text">'));
    assert.ok(styles.includes('.' + action + '-text {'));
  }
  const note = read('components/nickname-guard/nickname-guard.wxml').split('</form>')[0];
  const buttons = note.match(/<button\b[^>]*>/g);
  assert.equal(buttons.length, 3);
  for (const button of buttons) assert.match(button, /\bng-note-button\b/);
  assert.match(buttons[0], /bindtap="onNoteClose"/);
  assert.match(buttons[1], /open-type="chooseAvatar" bind:chooseavatar="onChooseAvatar"/);
  assert.match(buttons[2], /form-type="submit"/);
  assert.doesNotMatch(note, /<label\b[^>]*ng-note-button/);
  const scss = read('components/nickname-guard/nickname-guard.scss');
  assert.match(scss, /\.ng-note-button\s*\{[^}]*&::after\s*\{\s*border:\s*0/);
});

test('Agent 登录与资料表单编译后覆盖默认渐变、复选和禁用色，其他入口保留原渐变', () => {
  const sass = require('./report-runtime')('sass');
  function style(file) {
    const css = sass.compile(path.join(root, 'components', file, file + '.scss'), { logger: sass.Logger.silent }).css;
    const rules = new Map();
    postcss.parse(css).walkRules(rule => {
      for (const selector of rule.selectors) rules.set(selector, Object.fromEntries(rule.nodes.map(decl => [decl.prop, decl.value])));
    });
    return selector => rules.get(selector);
  }
  const login = style('login-guard');
  const nickname = style('nickname-guard');
  for (const [rule, base, themed, disabled] of [
    [login, '.login-guard .lg-login', '.lg-agent .login-guard .lg-login', '.lg-agent .login-guard .lg-login-disabled'],
    [nickname, '.nickname-guard-embedded .ng-confirm', '.ng-agent .nickname-guard .ng-confirm', '.ng-agent .nickname-guard .ng-confirm-disabled'],
  ]) {
    assert.ok(rule(base).background.startsWith('linear-gradient('));
    assert.equal(rule(themed)?.background, '#744125');
    assert.equal(rule(themed).color, '#fff');
    const primary = { ...rule(themed.slice(themed.indexOf(' ') + 1)), ...rule(base), ...rule(themed) };
    assert.equal(primary.width, '100%');
    assert.equal(primary['font-size'], '31rpx');
    assert.equal(primary['border-radius'], '52rpx');
    assert.ok(parseFloat(primary['min-height'] || primary.height) >= 92, themed);
    assert.equal(rule(disabled).background, '#e8ded1');
    assert.equal(rule(disabled).color, '#796754');
  }
  assert.equal(login('.lg-agent .lg-check-on').background, '#744125');
  assert.equal(login('.lg-agent .login-guard .lg-login-plain').color, '#744125');
  assert.equal(nickname('.ng-agent .ng-avatar-placeholder-icon').color, '#744125');
  assert.equal(nickname('.ng-agent .ng-input-placeholder').color, '#796754');
});

test('busy and unavailable buttons mirror native disabled conditions without removing the native guard', () => {
  const video = 'pages/aivideostudio/components/';
  for (const [component, selectors, count] of [
    ['components/note-organization/note-organization', ['primary'], 2],
    ['components/report-document/report-document', ['open-button'], 1],
    [video + 'inline-result/inline-result', ['result-button'], 3],
    [video + 'material-sheet/material-sheet', ['sheet-action', 'sheet-item', 'sheet-tab'], 5],
  ]) {
    const styles = read(component + (component.endsWith('report-document') ? '.scss' : '.wxss'));
    for (const name of selectors) assert.ok(styles.includes('.' + name + '.is-disabled'), component);
    const buttons = read(component + '.wxml').match(/<button\b[^>]*>/g);
    let checked = 0;
    for (const button of buttons) {
      const classes = button.match(/class="([^"]+)"/)[1];
      if (!selectors.includes(classes.split(' ')[0])) continue;
      const disabled = button.match(/disabled="{{([^}]+)}}"/)?.[1];
      if (!disabled) {
        assert.ok(!classes.includes('is-disabled'), button);
        continue;
      }
      assert.ok(classes.includes("{{" + disabled + " ? 'is-disabled' : ''}}"), button);
      checked++;
    }
    assert.equal(checked, count, component);
  }
});
