const fs = require('node:fs');
const path = require('node:path');
const assert = require('node:assert/strict');

const root = path.resolve(__dirname, '..', 'miniprogram');
const read = (file) => fs.readFileSync(path.join(root, file), 'utf8');

const page = read('pages/customerservice/customerservice.wxml');
const styles = read('pages/customerservice/customerservice.scss');
const nav = read('components/navigation-bar/navigation-bar.wxml');
const navConfig = JSON.parse(read('components/navigation-bar/navigation-bar.json'));

const inputStart = page.indexOf('<textarea');
const inputEnd = page.indexOf('/>', inputStart);
const toolbarStart = page.indexOf('<view class="composer-toolbar">', inputEnd);
assert.ok(inputStart > 0 && inputEnd > inputStart && toolbarStart > inputEnd);
assert.match(page.slice(inputEnd, toolbarStart), /<scroll-view[^>]*class="consult-attachment-grid"[^>]*scroll-x/);
const gridStyle = styles.split('.consult-attachment-grid {')[1].split('}')[0];
assert.ok(gridStyle.includes('height: 132rpx;'), '横向附件栏需与缩略图等高，避免撑出屏幕');
assert.ok(gridStyle.includes('flex-shrink: 0;'), '附件栏不能被压扁');
assert.match(styles, /\.service-input\s*\{[^}]*font-size:\s*32rpx/);
assert.match(styles, /\.service-input\s*\{[^}]*max-height:\s*240rpx/);
assert.match(nav, /class="uni-nav-chevron"/);
assert.doesNotMatch(nav, /<t-icon/);
assert.equal(navConfig.usingComponents?.['t-icon'], undefined);
