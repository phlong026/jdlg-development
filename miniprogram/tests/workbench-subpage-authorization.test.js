'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const sourceRoot = path.join(__dirname, '../miniprogram');
const tick = () => new Promise(resolve => setImmediate(resolve));
const denied = (statusCode = 403) => Object.assign(new Error(statusCode === 401 ? '请重新登录' : '机构授权已失效'), { statusCode });
const event = dataset => ({ currentTarget: { dataset } });
const deferred = () => { let resolve, reject; const promise = new Promise((yes, no) => { resolve = yes; reject = no; }); return { promise, resolve, reject }; };
const selected = { content_id: 'content-0001', content_version: 1, title: '已选作品' };

function runtime(name, overrides = {}, options = {}) {
  let definition;
  const storage = { token: 'account-a' };
  const calls = [], emitted = [];
  const api = Object.assign({
    listNativeReferences: async () => ({ items: [{ reference_id: 'reference-0001' }], next_cursor: 'more-references' }),
    listNativeReferenceCandidates: async () => ({ items: [selected], next_cursor: 'more-candidates' }),
    workbenchContext: async () => ({ owners: ['owner-a'], owner_choices: [{ owner_id: 'owner-a', display_name: '内容归属' }] }),
    listCollections: async () => ({ items: [] }),
    listCandidates: async () => ({ items: [selected] }),
    getCollection: async id => ({ collection_id: id, owner_id: 'owner-a', title: '服务端原稿', items: [selected], revision: 1 }),
    mutationKey: prefix => prefix + '-attempt',
    mediaURL: value => value || '',
  }, overrides);
  vm.runInNewContext(fs.readFileSync(path.join(sourceRoot, 'pages', name, name + '.js'), 'utf8'), {
    Page(value) { definition = value; },
    // 目录与拖拽的纯函数模块按真实实现加载；接口调用全部走同一个桩，便于让其中任意一个被拒。
    require: name => name.includes('collection-work-preview') ? require(path.join(sourceRoot, 'utils/collection-work-preview'))
      : name.includes('collection-touch-drag') ? require(path.join(sourceRoot, 'utils/collection-touch-drag'))
      : name.includes('protected-media') ? { resolveProtectedMediaURL: async value => value } : api,
    wx: {
      getStorageSync: key => storage[key] || '', hideShareMenu() {}, navigateBack() {},
      navigateTo: value => calls.push(value.url), showToast() {},
      showModal: value => value.success && value.success({ confirm: true }), showActionSheet() {},
    },
    Promise, Object, String, Number, Array, Set, Map, Date, Math, Error, encodeURIComponent,
  });
  const page = Object.assign({}, definition, {
    data: JSON.parse(JSON.stringify(definition.data)),
    setData(value) { Object.assign(this.data, value); },
    getOpenerEventChannel: () => ({ emit: (...args) => emitted.push(args) }),
  });
  page.onLoad(options);
  return { page, storage, api, calls, emitted };
}

async function mount(name, api = {}, options = {}) {
  const result = runtime(name, api, options);
  result.page.onShow(); await tick(); await tick();
  return result;
}

function editDraft(page, dirty = true) {
  page.setData({
    editing: true, dirty, current: { collection_id: 'collection-0001', owner_id: 'owner-a', revision: 1, version: 1, status: 'published' },
    title: '尚未保存的名称', description: '尚未保存的说明', selectedItems: [selected],
    preview: { preview_token: 'old-preview' }, candidates: [selected],
  });
  page._previewSignature = JSON.stringify(page.draftInput());
}

test('library pagination revocation hides cached content and a failed recheck keeps its gate', async () => {
  const { page, api } = await mount('nativereferences');
  api.listNativeReferences = async () => { throw denied(); };
  await page.loadMore(event({ kind: 'references' }));
  assert.equal(page.data.denied, true);
  assert.equal(page.data.references.length, 0);
  assert.equal(page.data.candidates.length, 0);
  api.listNativeReferences = async () => { throw new Error('网络中断'); };
  await page.load();
  assert.equal(page.data.denied, true);
  api.listNativeReferences = async () => ({ items: [{ reference_id: 'restored-reference' }] });
  await page.load();
  assert.equal(page.data.denied, false);
  assert.equal(page.data.references[0].reference_id, 'restored-reference');
});

for (const action of ['save', 'open', 'remove']) {
  test('library ' + action + ' rejection returns to the gate and stops repeat writes', async () => {
    let requests = 0;
    const statusCode = action === 'save' ? 401 : 403;
    const fail = async () => { requests += 1; throw denied(statusCode); };
    const { page } = await mount('nativereferences', { saveNativeReference: fail, getNativeReferenceTarget: fail, deleteNativeReference: fail });
    const epoch = page._epoch;
    const run = () => action === 'save' ? page.saveReference(event({ id: selected.content_id, version: 1 }))
      : action === 'open' ? page.openReference(event({ id: 'reference-0001' }))
        : page.performRemoveReference('reference-0001', epoch);
    await run(); await run();
    assert.equal(page.data.loginRequired, statusCode === 401);
    assert.equal(page.data.denied, statusCode === 403);
    assert.equal(page.data.busy, false);
    assert.equal(page.data.references.length + page.data.candidates.length, 0);
    assert.equal(requests, 1);
  });
}

test('a denied thumbnail invalidates other pending previews and picker results', async () => {
  const first = deferred(), second = deferred();
  const { page, emitted } = runtime('nativereferences', {
    listWorkbenchMedia: async () => ({ items: [{ media_id: 'media-0001', kind: 'image' }, { media_id: 'media-0002', kind: 'image' }] }),
    downloadWorkbenchCover: id => id === 'media-0001' ? first.promise : second.promise,
  }, { picker: 'media' });
  page.onShow(); await tick();
  first.reject(denied()); await tick();
  assert.equal(page.data.denied, true);
  second.resolve('wxfile://late-private-image'); await tick();
  page.selectMedia(event({ id: 'media-0002' }));
  assert.equal(page.data.media.length, 0);
  assert.equal(emitted.length, 0);
});

test('a late library denial cannot replace another account data', async () => {
  const pending = deferred();
  const { page, storage, api } = await mount('nativereferences', { saveNativeReference: () => pending.promise });
  const saving = page.saveReference(event({ id: selected.content_id, version: 1 }));
  storage.token = 'account-b';
  api.listNativeReferences = async () => ({ items: [{ reference_id: 'account-b-reference' }] });
  page.onShow(); await tick();
  pending.reject(denied()); await saving;
  assert.equal(page.data.denied, false);
  assert.equal(page.data.references[0].reference_id, 'account-b-reference');
});

test('collection save revocation hides and retains an unsaved draft until its original access is verified', async () => {
  let saveCalls = 0, checks = 0;
  const { page, api } = await mount('projectcollections', {
    saveCollection: async () => { saveCalls += 1; throw denied(); },
    getCollection: async id => { checks += 1; assert.equal(id, 'collection-0001'); return { title: '旧服务端内容' }; },
  });
  editDraft(page);
  await page.saveDraft();
  assert.equal(page.data.denied, true);
  assert.equal(page.data.title, '尚未保存的名称');
  assert.equal(page.data.selectedItems[0].content_id, selected.content_id);
  assert.equal(page.data.preview, null);
  assert.equal(page.data.candidates.length + page.data.collections.length, 0);
  await page.saveDraft();
  assert.equal(saveCalls, 1);
  api.listCollections = async () => { throw new Error('网络中断'); };
  await page.loadHome(page.epoch);
  assert.equal(page.data.denied, true);
  assert.equal(page.data.dirty, true);
  api.listCollections = async () => ({ items: [] });
  await page.loadHome(page.epoch);
  assert.equal(checks, 1);
  assert.equal(page.data.denied, false);
  assert.equal(page.authorizationRecheck, false);
  assert.equal(page.data.title, '尚未保存的名称');
  assert.equal(page.data.dirty, true);
  assert.equal(page.data.candidates[0].content_id, selected.content_id);
  assert.equal(page.data.candidates[0].selected, true);
});

test('restoring another content space cannot reveal a retained collection draft', async () => {
  let resourceChecks = 0;
  const { page, api } = await mount('projectcollections', {
    saveCollection: async () => { throw denied(); },
    getCollection: async () => { resourceChecks += 1; return {}; },
  });
  editDraft(page); await page.saveDraft();
  api.workbenchContext = async () => ({ owners: ['owner-b'], owner_choices: [{ owner_id: 'owner-b' }] });
  await page.loadHome(page.epoch);
  assert.equal(page.data.denied, true);
  assert.equal(resourceChecks, 0);
  assert.match(page.data.error, /原内容空间/);
});

test('collection recovery keeps the draft hidden if its original record is no longer accessible', async () => {
  const { page } = await mount('projectcollections', {
    saveCollection: async () => { throw denied(); }, getCollection: async () => { throw denied(); },
  });
  editDraft(page); await page.saveDraft();
  await page.loadHome(page.epoch);
  assert.equal(page.data.denied, true);
  assert.equal(page.data.title, '尚未保存的名称');
});

for (const action of ['preview', 'publish', 'delete', 'revoke', 'refresh']) {
  test('collection ' + action + ' live rejection returns to the gate', async () => {
    const { page, api } = await mount('projectcollections');
    const statusCode = action === 'delete' ? 401 : 403;
    const fail = async () => { throw denied(statusCode); };
    Object.assign(api, { previewCollection: fail, publishCollection: fail, deleteCollection: fail, dissolveCollection: fail, listCollections: fail });
    editDraft(page, false);
    const current = page.data.current;
    if (action === 'preview') await page.previewCurrent();
    if (action === 'publish') await page.publishCurrent();
    if (action === 'delete') await page.performDelete(current);
    if (action === 'revoke') await page.performDissolve(current);
    if (action === 'refresh') await page.refreshList(page.epoch);
    assert.equal(page.data.loginRequired, statusCode === 401);
    assert.equal(page.data.denied, statusCode === 403);
    assert.equal(page.data.preview, null);
    assert.equal(page.data.current, null, '已保存的私有记录无需为草稿恢复保留');
    assert.equal(page.data.busy, false);
  });
}

test('a revoked collection rejects late candidates and clears retained drafts on account change', async () => {
  const candidates = deferred();
  const { page, api, storage } = await mount('projectcollections', { saveCollection: async () => { throw denied(); } });
  editDraft(page);
  api.listCandidates = () => candidates.promise;
  const reading = page.loadCandidates(false);
  await page.saveDraft();
  candidates.resolve({ items: [{ content_id: 'late-private-content', content_version: 1 }] }); await reading;
  assert.equal(page.data.candidates.length, 0);
  assert.equal(page.data.denied, true);
  storage.token = 'account-b'; page.onShow(); await tick(); await tick();
  assert.equal(page.data.denied, false);
  assert.equal(page.data.current, null);
  assert.equal(page.data.title, '');
  assert.equal(page.data.editing, false);
});

test('an ordinary collection save error keeps the editor available for retry', async () => {
  const { page } = await mount('projectcollections', { saveCollection: async () => { throw new Error('网络中断'); } });
  editDraft(page); await page.saveDraft();
  assert.equal(page.data.denied, false);
  assert.equal(page.data.loginRequired, false);
  assert.equal(page.data.title, '尚未保存的名称');
  assert.equal(page.data.busy, false);
  assert.match(page.data.error, /网络中断/);
});

test('collection unavailable-source repair survives an authorization pause and scope-verified renewal', async () => {
  const survivor = { content_id: 'content-0002', content_version: 2, title: '保留作品' };
  let saves = 0, finishFirst;
  const { page, api } = await mount('projectcollections', {
    listCandidates: async () => ({ items: [survivor] }),
    saveCollection: async input => {
      saves += 1;
      if (saves === 1) {
        await new Promise(resolve => { finishFirst = resolve; });
        throw Object.assign(new Error('来源已失效'), { statusCode: 404,
          data: { reason: 'project_collection_sources_unavailable', unavailable_items: [selected] } });
      }
      return { collection_id: 'collection-0001', owner_id: 'owner-a', revision: 2, title: input.title, items: input.items };
    },
  });
  editDraft(page);
  page.setData({ selectedItems: [selected, survivor], coverItemIndex: 1 });
  // 这条线只在草稿原样未动时自动移除失效作品并重试；保存途中继续编辑，失效作品就留在草稿里等下次操作。
  const saving = page.saveDraft();
  await tick();
  page.setData({ description: '保存途中补充的说明' });
  finishFirst();
  await saving;
  assert.equal(page.data.denied, false);
  assert.equal(page.data.unavailableCount, 1);
  api.listCollections = async () => { throw denied(); };
  await page.refreshList(page.epoch);
  assert.equal(page.data.denied, true);
  assert.equal(page.data.selectedItems.length, 2);
  assert.equal(page.data.unavailableCount, 1);
  api.listCollections = async () => ({ items: [] });
  await page.loadHome(page.epoch);
  assert.equal(page.data.denied, false);
  assert.equal(page.data.title, '尚未保存的名称');
  assert.equal(page.data.description, '保存途中补充的说明');
  assert.equal(page.data.selectedItems[0].available, false);
  assert.equal(page.data.coverItemIndex, 1);
  // 恢复授权不会把失效作品存进去：下次保存按这条线的规则自动移除它并说明，其余内容照常保存。
  await page.saveDraft();
  assert.equal(saves, 2);
  assert.equal(page.data.selectedItems.map(item => item.content_id).join(','), survivor.content_id);
  assert.equal(page.data.unavailableCount, 0);
  assert.equal(page.data.current.revision, 2);
  assert.equal(page.data.current.items[0].content_id, survivor.content_id);
  assert.match(page.data.notice, /自动移除 1 个失效作品/);
});
