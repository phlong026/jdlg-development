const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { test } = require('node:test');
const vm = require('node:vm');

const root = path.resolve(__dirname, '..');
const wxml = fs.readFileSync(path.join(root, 'miniprogram/pages/templatesquaredetails/templatesquaredetails.wxml'), 'utf8');

// 契约测试：详情页最强的两个转化动作（收藏、手机号授权）必须接入可确认的链路。
for (const extension of ['ts', 'js']) {
  const source = fs.readFileSync(path.join(root, `miniprogram/pages/templatesquaredetails/templatesquaredetails.${extension}`), 'utf8');
  const onLike = source.slice(source.indexOf('onLike()'), source.indexOf('onDesignerTap()'));

  test(`${extension}: 收藏走 /favorites（会产生服务端收藏回执），不再调用 /like`, () => {
    assert.ok(onLike.length > 0, '找到 onLike');
    assert.match(onLike, /toggleFavorite\)?\(\s*['"]template['"]/);
    assert.doesNotMatch(onLike, /\/like/);
  });

  test(`${extension}: 手机号授权按钮绑定的方法在页面中有定义`, () => {
    const bound = /bindgetphonenumber="(\w+)"/.exec(wxml);
    assert.ok(bound, 'wxml 里有手机号授权按钮');
    assert.match(source, new RegExp(`\\b${bound[1]}\\s*\\(`));
    assert.match(source, /verifyEnterpriseWechatPhoneCode\s*\(/);
    assert.match(source, /\/user\/ai\/wecom\/verify-phone/);
  });
}

function mountTemplate() {
  const writes = [], reads = [], toasts = [];
  const favoriteApi = {
    toggleFavorite(...args) {
      return new Promise((resolve, reject) => writes.push({ args, resolve, reject }));
    },
    fetchFavoriteStatus(...args) {
      return new Promise((resolve, reject) => reads.push({ args, resolve, reject }));
    },
  };
  const modules = {
    '../../utils/asset': { resolveAssetPath: value => value },
    '../../utils/favoriteApi': favoriteApi,
  };
  let page;
  const source = fs.readFileSync(path.join(root, 'miniprogram/pages/templatesquaredetails/templatesquaredetails.js'), 'utf8');
  vm.runInNewContext(source, {
    exports: {},
    require: name => modules[name] || {},
    Page: options => { page = options; },
    wx: { getStorageSync: () => 'session-a', showToast: opts => toasts.push(opts.title) },
  });
  Object.assign(page.data, { templateId: 15, token: 'session-a', likeCount: 2, template: { like_count: 2 } });
  page.setData = patch => Object.assign(page.data, patch);
  return { page, writes, reads, toasts };
}

test('template favorite flips immediately, suppresses repeated taps and restores state on an unsuccessful write', async () => {
  const { page, writes, reads, toasts } = mountTemplate();
  const pending = page.onLike();
  assert.equal(page.data.isLiked, true);
  assert.equal(page.data.likeCount, 3);
  assert.equal(page.data.favoriteLoading, true);
  await page.onLike();
  assert.equal(writes.length, 1);
  writes[0].reject(new Error('写入超时'));
  await new Promise(setImmediate);
  assert.equal(page.data.isLiked, false);
  reads[0].resolve({ favorited: false });
  await pending;
  assert.equal(page.data.likeCount, 2);
  assert.equal(page.data.favoriteLoading, false);
  assert.deepEqual(toasts, ['写入超时']);
});

test('stale template favorite status cannot replace the latest write', async () => {
  const { page, writes, reads } = mountTemplate();
  const reading = page.loadLikedState();
  assert.deepEqual(reads[0].args, ['template', 15]);
  const writing = page.onLike();
  writes[0].resolve({ favorited: true });
  await writing;
  reads[0].resolve({ favorited: false });
  await reading;
  assert.equal(page.data.isLiked, true);
  assert.equal(page.data.likeCount, 3);
});
