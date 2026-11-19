const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const stylePath = path.join(__dirname, '../miniprogram/pages/designerhome/designerhome.scss');

test('设计师主页拥有独立完整的页面布局样式', () => {
  const style = fs.readFileSync(stylePath, 'utf8');

  assert.doesNotMatch(style, /@import\s+['"]\.\.\/distribution\/distribution\.scss['"]/);
  for (const selector of [
    '.page-content',
    '.content',
    '.designer-panel-card',
    '.designer-panel-tabs',
    '.designer-work-card',
    '.designer-service-row',
    '.designer-review-item',
    '.designer-empty-tip',
  ]) {
    assert.match(style, new RegExp(selector.replace('.', '\\.')));
  }
});

test('设计师主页约束长文本和窄屏操作区', () => {
  const style = fs.readFileSync(stylePath, 'utf8');

  assert.match(style, /\.designer-profile-info\s*\{[^}]*min-width:\s*0/s);
  assert.match(style, /\.designer-service-value\s*\{[^}]*overflow-wrap:\s*anywhere/s);
  assert.match(style, /\.profile-action-button\s*\{[^}]*min-width:/s);
  assert.match(style, /\.designer-work-column\s*\{[^}]*min-width:\s*0/s);
});

test('首页按图片比例分列，展开后旧卡位置稳定，点击主页作品预览大图', async () => {
  const vm = require('node:vm');
  const source = fs.readFileSync(stylePath.replace('.scss', '.js'), 'utf8');
  const works = Array.from({ length: 27 }, (_, i) => ({
    id: i + 1, title: '作品', thumbnail: '/small/' + i, image: '/large/' + i,
    image_width: 480, image_height: i === 0 ? 2400 : 240, publish_scope: 'homepage',
  }));
  works[23].image_width = 0;
  let page, preview;
  const wx = {
    getStorageSync() { return ''; },
    request(options) { options.success({ statusCode: 200, data: { code: 0, data: { profile: { name: '甲' }, works } } }); },
    stopPullDownRefresh() {},
    previewImage(options) { preview = options.current; },
  };
  vm.runInNewContext(source, { exports: {}, Page: p => { page = p; }, wx, require: () => ({ normalizeCosUrl: v => v, resolveAssetPath: v => v }) });
  page.setData = patch => Object.assign(page.data, patch);
  page.data.userId = 9;
  await page.loadDesignerHomepage();
  const ids = () => Array.from(page.data.workColumns, col => Array.from(col.works, work => work.id));
  const before = ids();
  assert.equal(before.flat().length, 24);
  assert.deepEqual(before[1].slice(0, 3), [2, 3, 4]);
  const first = page.data.workColumns[0].works[0];
  assert.ok(first.thumbnail.endsWith('/small/0'));
  page.onWorkTap({ currentTarget: { dataset: first } });
  assert.ok(preview.endsWith('/large/0'));
  const col = before.findIndex(column => column.includes(24));
  const index = before[col].indexOf(24);
  const measuredKey = `workColumns[${col}].works[${index}].mediaHeight`;
  const load = id => page.onWorkImageLoad({
    currentTarget: { dataset: { col, index, id } }, detail: { width: 480, height: 260 },
  });
  load(1234);
  assert.equal(page.data[measuredKey], undefined);
  load(24);
  assert.equal(page.data[measuredKey], 188);
  page.onLoadMoreWorks();
  const after = ids();
  assert.deepEqual(after.map((col, i) => col.slice(0, before[i].length)), before);
  assert.equal(new Set(after.flat()).size, 27);
  assert.equal(page.data.worksRemaining, 0);
});
