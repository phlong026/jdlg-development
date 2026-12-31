const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const stylePath = path.join(__dirname, '../miniprogram/pages/designerhome/designerhome.scss');

test('主页资料使用职业经验行和纯文本简介，排序和风格筛选共用一行', () => {
  const wxml = fs.readFileSync(stylePath.replace('.scss', '.wxml'), 'utf8');
  const style = fs.readFileSync(stylePath, 'utf8');
  assert.ok(wxml.includes('class="designer-profile-meta"'));
  assert.ok(wxml.includes("' · ' + profile.experienceText"));
  assert.ok(wxml.includes('class="designer-profile-bio"'));
  assert.ok(!wxml.includes('designer-profile-chip'));
  assert.match(style, /\.designer-work-filters\s*\{[^}]*display:\s*flex[^}]*justify-content:\s*space-between/s);
  const stylePicker = wxml.split('\n').find(line => line.includes('class="designer-work-style-picker"'));
  assert.ok(stylePicker?.includes('bindchange="onWorkStyleChange"'));
});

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
    request(options) { options.success({ statusCode: 200, data: { code: 0, data: { profile: { name: '甲', experience_text: '设计经验：18年', bio_text: '个人信息：乡墅宅全案设计。' }, works } } }); },
    stopPullDownRefresh() {},
    previewImage(options) { preview = options.current; },
  };
  vm.runInNewContext(source, { exports: {}, Page: p => { page = p; }, wx, require: () => ({ normalizeCosUrl: v => v, resolveAssetPath: v => v }) });
  page.setData = patch => Object.assign(page.data, patch);
  page.data.userId = 9;
  await page.loadDesignerHomepage();
  assert.equal(page.data.profile.experienceText, '从业 18 年');
  assert.equal(page.data.profile.bioText, '乡墅宅全案设计。');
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


test('作品按原始点赞和时间稳定排序，风格筛选只匹配已登记的分类', async () => {
  const vm = require('node:vm');
  const source = fs.readFileSync(stylePath.replace('.scss', '.js'), 'utf8');
  const works = [
    { id: 3, likes: 1099, created_at: '2026-11-18T00:00:00Z', main_tab: 'style', sub_tab: 'modern' },
    { id: 2, likes: 1099, created_at: '2026-11-18T00:00:00Z', category: 'modern' },
    { id: 1, likes: 1100, created_at: '2026-11-17T00:00:00Z', main_tab: 'style', sub_tab: 'new_minnan' },
    { id: 4, likes: 0, created_at: '2026-11-19T00:00:00Z', title: '新闽派仅在标题' },
  ];
  let page;
  let requests = 0;
  const wx = {
    getStorageSync() { return ''; },
    request(options) {
      requests++;
      options.success({ statusCode: 200, data: { code: 0, data: { profile: { name: '甲' }, works } } });
    },
    stopPullDownRefresh() {},
  };
  vm.runInNewContext(source, { exports: {}, Page: p => { page = p; }, wx, require: () => ({ normalizeCosUrl: v => v, resolveAssetPath: v => v }) });
  page.setData = patch => Object.assign(page.data, patch);
  page.data.userId = 9;
  await page.loadDesignerHomepage();
  const columns = () => Array.from(page.data.workColumns, col => Array.from(col.works, work => work.id));
  assert.deepEqual(columns(), [[4, 2], [3, 1]]);
  page.onWorkSortChange({ currentTarget: { dataset: { sort: 'popular' } } });
  assert.deepEqual(columns(), [[1, 2], [3, 4]]);
  const styleIndex = String(page.data.workStyles.findIndex(style => style.value === 'new_minnan'));
  page.onWorkStyleChange({ detail: { value: styleIndex } });
  assert.deepEqual(columns(), [[1], []]);
  page.onWorkStyleChange({ detail: { value: '0' } });
  assert.deepEqual(columns(), [[1, 2], [3, 4]]);
  assert.equal(requests, 1);
});

test('在线客服进入站内咨询，返回后仍可继续选备用电话', () => {
  const wxml = fs.readFileSync(stylePath.replace('.scss', '.wxml'), 'utf8');
  const source = fs.readFileSync(stylePath.replace('.scss', '.ts'), 'utf8');
  const contactCard = wxml.match(/<view class="supplier-option supplier-option-contact">([\s\S]*?)<!-- 电话咨询 -->/);
  assert.ok(contactCard);
  assert.match(contactCard[1], /<text[^>]*>立即咨询<\/text>/);
  assert.match(contactCard[1], /<button class="supplier-option-contact-btn" bindtap="onSmartServiceTap"[^>]*><\/button>/);
  assert.doesNotMatch(contactCard[1], /bindcontact=/);
  assert.doesNotMatch(contactCard[1], /open-type="contact"/);
  assert.match(source, /source=designer_home&kind=design_consultation' \+ designer/);
  assert.match(source, /'&designer_user_id=' \+ id/);
  const style = fs.readFileSync(stylePath, 'utf8');
  assert.match(style, /\.supplier-option-contact-btn\s*\{[^}]*position:\s*absolute[^}]*width:\s*100%[^}]*height:\s*100%[^}]*opacity:\s*0/);
  assert.match(wxml, /bindtap="onCallSupplier"/);
});

test('原生模板仅在服务标签展示评价，作品双列仍可见', t => {
  const vm = require('node:vm');
  const { execFileSync } = require('node:child_process');
  const compiler = process.env.WXML_COMPILER ||
    '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
  if (!fs.existsSync(compiler)) return t.skip('需要微信 WXML 编译器');
  const template = 'miniprogram/pages/designerhome/designerhome.wxml';
  const compiled = execFileSync(compiler, [template], { cwd: path.join(__dirname, '..'), encoding: 'utf8' });
  const context = { window: {}, console };
  vm.runInNewContext(compiled, context);
  const render = currentTopTab => JSON.stringify(context.$gwx(template)({
    __profileAccessMounted: true, currentTopTab, profile: {}, hasWorks: true,
    workColumns: [{ side: 'left', works: [{ id: 1, title: '测试作品' }] }, { side: 'right', works: [] }],
    filteredReviews: [{ id: 2, name: '匿名用户', content: '测试评价' }], reviewSummary: {},
  }));
  assert.ok(render('works').includes('测试作品'));
  assert.ok(!render('works').includes('用户评价'));
  assert.ok(render('service').includes('测试评价'));
  assert.ok(!render('service').includes('测试作品'));
});

test('服务标签分批加载全部评价，切换评价类型保留已加载的记录', async () => {
  const vm = require('node:vm');
  const source = fs.readFileSync(stylePath.replace('.scss', '.js'), 'utf8');
  const review = (id, sentiment = 'positive') => ({ id, sentiment, content: '评价 ' + id });
  const first = [review(5), review(4), review(3)];
  const requests = [];
  let page;
  const wx = {
    getStorageSync() { return ''; },
    stopPullDownRefresh() {},
    request(options) {
      requests.push(options.url);
      const offset = new URL(options.url).searchParams.get('review_offset');
      const data = offset === null
        ? { profile: { name: '甲' }, review_summary: { positive_count: 3, negative_count: 2 }, reviews: first }
        : offset === '0'
          ? { reviews: [...first, review(2, 'negative')], has_more: true }
          : { reviews: [review(2, 'negative'), review(1, 'negative')], has_more: false };
      options.success({ statusCode: 200, data: { code: 0, data } });
    },
  };
  vm.runInNewContext(source, { exports: {}, Page: p => { page = p; }, wx, require: () => ({}) });
  page.setData = patch => Object.assign(page.data, patch);
  page.data.userId = 7;
  await page.loadDesignerHomepage();
  assert.equal(requests.length, 1);
  page.onTopTabTap({ currentTarget: { dataset: { tab: 'service' } } });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page.data.allReviews.length, 4);
  await page.onLoadMoreReviews();
  assert.deepEqual(requests.map(url => new URL(url).searchParams.get('review_offset')), [null, '0', '4']);
  assert.equal(page.data.reviewsHasMore, false);
  page.onReviewTabTap({ currentTarget: { dataset: { tab: 'negative' } } });
  assert.deepEqual(Array.from(page.data.filteredReviews, item => item.id), [2, 1]);
});

test('旧接口忽略评价分页参数时保留原有评价预览与双列作品', async () => {
  const vm = require('node:vm');
  const source = fs.readFileSync(stylePath.replace('.scss', '.js'), 'utf8');
  const response = {
    profile: { name: '测试设计师' },
    works: [{ id: 1, title: '测试作品' }],
    review_summary: { positive_count: 4 },
    reviews: [{ id: 3 }, { id: 2 }, { id: 1 }],
  };
  const offsets = [];
  let page;
  const wx = {
    getStorageSync() { return ''; },
    stopPullDownRefresh() {},
    request(options) {
      offsets.push(new URL(options.url).searchParams.get('review_offset'));
      options.success({ statusCode: 200, data: { code: 0, data: response } });
    },
  };
  vm.runInNewContext(source, { exports: {}, Page: config => { page = config; }, wx, require: () => ({}) });
  page.setData = patch => Object.assign(page.data, patch);
  page.data.userId = 7;
  await page.loadDesignerHomepage();
  page.onViewServiceTab();
  await new Promise(resolve => setImmediate(resolve));
  await page.onLoadMoreReviews();

  assert.deepEqual(offsets, [null, '0']);
  assert.deepEqual(Array.from(page.data.filteredReviews, review => review.id), [3, 2, 1]);
  assert.equal(page.data.reviewsHasMore, false);
  assert.equal(page.data.reviewsUnavailable, true);
  assert.equal(page.data.reviewsLoading, false);
  page.onViewWorksTab();
  assert.equal(page.data.workColumns[0].works[0].id, 1);
});
