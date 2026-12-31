'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { execFileSync } = require('node:child_process');

const root = path.resolve(__dirname, '../miniprogram');
const file = './pages/agentdetail/agentdetail.wxml';
const wcc = process.env.WXML_COMPILER || (process.env.PATH || '').split(path.delimiter)
  .map(dir => path.join(dir, process.platform === 'win32' ? 'wcc.exe' : 'wcc'))
  .concat('/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc')
  .find(candidate => fs.existsSync(candidate));
const native = { skip: !wcc && '本机无 WCC，可设置 WXML_COMPILER 运行原生渲染测试' };
let render;
function sheet(close, patch) {
  if (!render) {
    const context = vm.createContext({ window: {}, console });
    vm.runInContext(execFileSync(wcc, [file], { cwd: root, encoding: 'utf8', timeout: 10000 }), context);
    render = context.$gwx(file);
  }
  const rootNode = render({ __profileAccessMounted: true, canContinue: true, voiceStage: 'idle', ...patch });
  function descend(node) {
    return [node, ...(node.children || []).flatMap(descend)];
  }
  const overlay = descend(rootNode).find(node => node.attr?.catchtap === close);
  assert.ok(overlay, close);
  const nodes = descend(overlay);
  const controls = action => nodes.filter(node => node.attr?.bindtap === action).map(node => node.attr);
  return { controls, text: nodes.filter(node => typeof node === 'string').join(''),
    images: nodes.filter(node => node.tag === 'wx-image').map(node => node.attr),
    attrs: nodes.map(node => node.attr).filter(Boolean) };
}

test('07–08 分批按真实顺序计价，整套展示逐层范围，待确认状态隐藏付款动作', native, () => {
  const picks = [{ id: 'b', label: '衣帽间' }, { id: 'a', label: '主卫' }];
  const batch = { picks, unit: 17, cost: 34, failedCount: 1, estimate: '余额不足',
    full: { count: 5, cost: 85, groups: [{ floor: '三层', label: '主卧、起居室等', count: 5 }] } };
  const draw = (designBatch, patch) => sheet('closeDesignList', {
    designListOpen: true, designView: { total: 5, imageTotal: 5, completed: 0 }, designBatch, ...patch });
  const one = draw(batch);
  assert.match(one.text, /衣帽间.*主卫.*生成这 2 张 · 34 灵石/);
  assert.doesNotMatch(one.text, /上移|移除|试一张|分批确认|整套授权/);
  assert.equal(one.controls('toggleBatchEditor').length, 1);
  const editing = draw(batch, { batchEditing:true });
  assert.equal(editing.controls('moveDesignUp')[0]['data-id'], 'a');
  assert.equal(editing.controls('selectDesignFailures').length, 1);
  assert.equal(editing.controls('selectBatchMode').length, 2);
  assert.ok(draw({ ...batch, picks: [] }).controls('confirmDesignBatch')[0].disabled);
  const whole = draw({ ...batch, whole: true });
  assert.match(whole.text, /三层.*主卧、起居室等.*5 张.*85 灵石.*授权生成剩余 5 张/);
  assert.match(whole.text, /余额不足/);
  assert.equal(whole.controls('moveDesignUp').length, 0);
  assert.equal(whole.controls('selectBatchMode').length, 0);
  assert.equal(whole.controls('toggleBatchEditor').length, 1);
  const plan = { artifact_id:'floor', task_no:'run', thumbnail_url:'verified-plan' };
  assert.equal(draw({ ...batch, whole:true }, { batchPlans:[0], artifacts:[plan] }).images[0].src, 'verified-plan');
  assert.equal(draw({ ...batch, whole:true }, { batchPlans:[-1], artifacts:[plan] }).images.length, 0);
  assert.equal(draw(batch, { pendingBlocked: true }).controls('confirmDesignBatch').length, 0);
});

test('09–10 图集整幅展示彩平，定位大图与房间框沿用各自的真实图片', native, () => {
  const feature = { label: '二层 · 书房', planURL: 'plan', planID: 'p', planTask: 't', boxStyle: 'left:11%;',
    artifact: { artifact_id: 'img', task_no: 't', preview_url: 'room' } };
  const designView = { feature, completed: 3, available: 2, total: 3, imageTotal: 3 };
  const gallery = sheet('closeDesignList', { designListOpen: true, galleryOpen: true, designView,
    galleryRows: [{ id: 'a', url: 'plan', plan: true }, { id: 'b', url: 'room' }], galleryPage: 0, galleryPages: 2 });
  assert.match(gallery.text, /全部图片 · 2 张/);
  assert.doesNotMatch(gallery.text, /出图清单/);
  assert.equal(gallery.controls('toggleGallery').length, 1);
  assert.deepEqual(gallery.images.map(image => image.mode), ['aspectFit', 'aspectFill']);
  assert.ok(gallery.images.every(image => image['data-gallery'] && image.binderror === 'previewFailed'));
  assert.equal(gallery.controls('pageGallery').length, 2);
  const locate = sheet('closeLocator', { locatorOpen: true, designView });
  assert.deepEqual(locate.images.map(image => image.src), ['room', 'plan']);
  assert.equal(locate.images[1].mode, 'widthFix');
  assert.equal(locate.images[1].binderror, 'planFailed');
  assert.equal(locate.controls('saveOriginal')[0]['data-id'], 'img');
  assert.ok(locate.attrs.some(attr => attr.style === feature.boxStyle));
  assert.ok(locate.controls('previewLocatorPlan').length);
});

test('11–12 默认只检查，按所选上限列重绘费，问题对应原空间', native, () => {
  const review = { title: '空间一致性检查', status: 'ready', total: 9, canStart: true, unit: 16, limits: [0,1,2],
    issues: [], zeroAction: '仅检查', zeroHint: '不重绘，不更改现有方案册。' };
  const check = (patch = {}) => sheet('closeSpatialReview', { spatialOpen: true, repairLimit: 0, spatialReview: review, ...patch });
  assert.match(check().text, /仅检查，不改图.*不收重绘费.*检查 9 张效果图/);
  assert.equal(check().controls('selectRepairLimit').length, 1);
  assert.equal(check().controls('toggleRepairOptions').length, 1);
  assert.equal(check({repairOptions:true}).controls('selectRepairLimit').length, 3);
  assert.match(check({ repairLimit: 2 }).text, /32 灵石/);
  assert.equal(check({ pendingSubmission: true }).controls('confirmSpatialReview').length, 0);
  const issue = check({ spatialReview: { ...review, status: 'needs_review', checked: 9, repaired: 0,
    issues: [{ id: 'r1', label: '厨房', available: true, reason: '窗位待核实', state: '待核实' }] } });
  assert.match(issue.text, /核对了 9 张效果图.*厨房.*窗位待核实/);
  const stale = check({ spatialReview: { ...review, status: 'needs_review', checked: 0, limits: [0] } });
  assert.match(stale.text, /当前版本需要重新核对.*再次检查/);
  assert.doesNotMatch(stale.text, /核对了 0|0 处|完成复核/);
  const twoViews = check({ spatialReview: { ...review, status: 'checking', checked: 1, total: 2, repaired: 0 } });
  assert.match(twoViews.text, /已核对 1 \/ 2 张效果图/);
  assert.match(issue.text, /查看重绘报价/);
  assert.equal(issue.controls('confirmSpatialReview').length, 0);
  assert.equal(issue.controls('chooseDesignItem')[0]['data-id'], 'r1');
});

test('13–15 效果图可选原版或修订版，文档授权展示实际选择的原件', native, () => {
  const revisionPair = [1,2].map(n => ({ version_no: n, artifact_id: 'art' + n, preview_url: 'preview' + n }));
  const pair = sheet('closeVersions', { revisionPair, pendingBlocked: true });
  assert.match(pair.text, /第 1 版 · 修改前.*第 2 版 · 修改后.*基于第 2 版继续修改/);
  assert.deepEqual(pair.controls('useRevision').map(attr => attr['data-id']), ['art1', 'art2']);
  assert.ok(pair.controls('useRevision').every(attr => attr.disabled));
  const documents = [2,1].map(n => ({ version_no: n, document_no: 'doc' + n, title: '方案' + n, cover_url: 'cover' + n }));
  const compare = sheet('closeVersions', { versionsOpen: true, compareNo: 'doc2', compareParent: 'doc1', documents });
  assert.match(compare.text, /第 2 版 · 修订版.*第 1 版 · 原版/);
  assert.deepEqual(compare.controls('openDocument').map(attr => attr['data-id']), ['doc2', 'doc1']);
  const auth = sheet('closeDocumentAuth', { documentAuthOpen: true, authDocument: documents[1], documents, documentBusy: true });
  assert.match(auth.text, /打开原文件.*方案1.*第 1 版.*授权手机号并打开.*暂不打开/);
  assert.equal(auth.images[0].src, 'cover1');
  assert.ok(auth.attrs.some(attr => attr.bindgetphonenumber === 'authorizeDocument' && attr.openType === 'getPhoneNumber' && attr.disabled));
});

test('16–17 预览须经核对，保存仍按权限显示，来源待核的版本不可打开', native, () => {
  const slots = [{ id: 's1', selected: 1, name: '平面', type: 'floor_plan', note: '说明' },
    { id: 's2', selected: 2, name: '卧室', type: 'room' }];
  const materials = patch => sheet('closeMaterials', { materialOpen: true, materialSlots: slots, materialNames: ['', '图一', '图二'], ...patch });
  assert.equal(materials().controls('previewMaterials').length, 0);
  assert.equal(materials().controls('checkMaterials').length, 1);
  const ready = materials({ materialCanPreview: true, versionRows: [] });
  assert.match(ready.text, /一起预览 2 张图/);
  assert.equal(ready.controls('removeMaterial').length, 0);
  assert.equal(materials({ materialCanPreview:true, materialEditing:true }).controls('removeMaterial').length, 2);
  assert.equal(ready.controls('saveReviewedMaterialVersion').length, 0);
  assert.ok(ready.attrs.some(attr => attr.bindchange === 'changeMaterialNotes'));
  const history = sheet('closeMaterialVersions', { versionOpen: true, versionCanSave: true,
    versionRows: [{ version: 3, date: '2026-12-30' }, { version: 1, sourceHeld: true }] });
  assert.match(history.text, /第 3 版 · 最新.*第 1 版 · 原版.*来源待核/);
  assert.deepEqual(history.controls('readMaterialVersion').map(attr => attr['data-version']), [3]);
  assert.equal(history.controls('editLatestMaterialVersion').length, 1);
  const photo = { room: '卧室', label: '二层 · 卧室', artifact:{artifact_id:'r',task_no:'t',preview_url:'p'} };
  const version = sourceHeld => sheet('closeMaterialVersions', { versionOpen:true, versionRows:[{version:2,sourceHeld}],designView:{feature:photo} });
  assert.equal(version(false).images[0].src, 'p');
  assert.equal(version(true).images.length, 0);
  const wrongSource = materials({materialCanPreview:true, materialSlots:[{id:'s1', selected:1, source:'original', imageIndex:0, name:'平面'}],
    artifacts:[{artifact_id:'other', thumbnail_url:'wrong', version_no:4}] });
  assert.equal(wrongSource.images.length, 0);
  assert.doesNotMatch(wrongSource.text, /第 4 版/);
});

test('44–45 待补资料优先于楼层清单，数量分开，不能选入本批', native, () => {
  const view = sheet('closeDesignList', { designListOpen: true, designFloor: '二层', designFloors: ['一层','二层'],
    designView: { completed: 1, imageTotal: 2, total: 3, imageCount: '1/2 张', questionId: 'hold' },
    designRows: [{ id: 'hold', floor: '二层', label: '二层 · 书房', question: '门洞在哪里？', state: '待补资料' },
      { id: 'ready', floor: '二层', room: '次卧', label: '镜头 2/3 · 二层 · 次卧',
        visual: { grade: 'B · 基本符合', metrics: '证据覆盖 78%' } }] });
  assert.match(view.text, /已完成 1 \/ 2 张.*另有 1 间待补资料.*门洞在哪里？.*全部.*次卧/);
  assert.equal(view.controls('focusMissingRoom')[0]['data-id'], 'hold');
  assert.match(view.text, /镜头 2\/3 · 二层 · 次卧.*B · 基本符合.*证据覆盖 78%/);
  assert.equal(view.controls('confirmDesignBatch').length, 0);
  assert.ok(!view.controls('chooseDesignItem').some(attr => attr['data-id'] === 'hold'));
  assert.ok(view.controls('chooseDesignItem').every(attr => !attr.disabled));
});

test('弹层样式源码和运行文件同步', () => {
  const style = ext => fs.readFileSync(path.join(root, 'pages/agentdetail/review-sheets.' + ext), 'utf8');
  assert.equal(style('scss'), style('wxss'));
});

test('展开设置不改变计费选择，返回提问不提交草稿，放弃图片清单需确认', () => {
  const dir = path.join(root, 'pages/agentdetail');
  let page, modal;
  const actions = [];
  vm.runInNewContext(fs.readFileSync(path.join(dir,'agentdetail.js'),'utf8'), {
    Page(value) { page = value; },
    require(name) {
      return name.endsWith('agent-references') || name.endsWith('agent-material-version-panel')
        ? require(path.join(dir, name + '.js')) : {};
    },
    wx: { showModal(options) { modal = options; } },
  });
  Object.assign(page, {
    current: () => true, setData(patch) { Object.assign(this.data, patch); },
    resumeComposer(action) { actions.push(action); },
    _design: { batch: {}, review: { offer: {} } },
  });
  const tap = action => page.resumeReviewChat({currentTarget:{dataset:{action}}});
  const batch = { whole:false, picks:[{id:'abc'}] };
  page.setData({canContinue:true, designListOpen:true, designBatch:batch, draft:'我有一个问题'});
  page.toggleBatchEditor();
  assert.equal(page.data.batchEditing, true);
  assert.equal(page.data.designBatch, batch);
  tap('focus');
  assert.equal(page.data.designListOpen, false);
  assert.equal(page.data.draft, '我有一个问题');
  page.setData({spatialReview:{canStart:true,limits:[0,1]}});
  page.openSpatialReview();
  page.toggleRepairOptions();
  assert.equal(page.data.repairOptions, true);
  assert.equal(page.data.repairLimit, 0);
  page.selectRepairLimit({currentTarget:{dataset:{count:1}}});
  assert.equal(page.data.repairLimit, 1);
  tap('voice');
  assert.equal(page.data.spatialOpen, false);
  assert.equal(page.data.repairLimit, 0);
  page.setData({materialOpen:true, materialSlots:[{id:'s1'}]});
  tap('attach');
  assert.equal(modal.confirmColor, '#744125');
  modal.success({confirm:false});
  assert.equal(page.data.materialSlots.length, 1);
  tap('attach');
  modal.success({confirm:true});
  assert.equal(page.data.materialOpen, false);
  assert.deepEqual(actions, ['focus','voice','attach']);
});

test('对照稿中的全屏图集和复核页返回原会话，只有缺资料清单使用半屏弹层', native, () => {
  const state = { userPrompt:'请核对这份方案。', designView:{available:2,imageTotal:3,total:3} };
  const draw = (close,patch) => sheet(close,{...state,...patch});
  for (const [close,patch] of [
    ['closeDesignList',{designListOpen:true,galleryOpen:true}],
    ['closeDesignList',{designListOpen:true,designBatch:{picks:[]}}],
    ['closeSpatialReview',{spatialOpen:true,spatialReview:{status:'ready',total:3}}],
    ['closeVersions',{revisionPair:[{},{}]}],
    ['closeVersions',{versionsOpen:true,documents:[{document_no:'doc'}]}],
    ['closeMaterials',{materialOpen:true,materialSlots:[]}],
    ['closeMaterialVersions',{versionOpen:true,versionRows:[]}],
  ]) {
    const page=draw(close,patch);
    assert.ok(page.attrs.some(attr=>String(attr.class).includes('rs-screen')),close);
    assert.ok(page.controls(close).some(control=>control.ariaLabel==='返回对话'),close);
    if(patch.spatialOpen || patch.materialOpen || patch.designBatch) {
      assert.match(page.text,/请核对这份方案/);
      assert.deepEqual(page.controls('resumeReviewChat').map(item => item['data-action']), ['attach','focus','voice']);
    }
  }
  assert.ok(!draw('closeDesignList',{designListOpen:true}).attrs.some(attr=>String(attr.class).includes('rs-screen')));
});
