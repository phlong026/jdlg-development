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
