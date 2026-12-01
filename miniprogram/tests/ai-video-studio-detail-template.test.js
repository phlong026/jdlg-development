'use strict';

const assert = require('node:assert/strict');
const { execFileSync } = require('node:child_process');
const fs = require('node:fs');
const path = require('node:path');
const { test } = require('node:test');
const vm = require('node:vm');

const root = path.join(__dirname, '..');
const template = 'miniprogram/pages/aivideostudio/detail.wxml';
const compiler = process.env.WXML_COMPILER ||
  '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';

const snapshot = { name: '庭院漫游', mode_label: '首帧图生', resolution: '768p', duration: 5, quantity: 1, prompt: '走过水景' };
const charge = { quoted_stones: 14, settled_stones: 7, released_stones: 7 };

function fixture(t) {
  if (!fs.existsSync(compiler)) {
    t.skip('需要微信 WXML 编译器');
    return null;
  }
  const compiled = execFileSync(compiler, [template], { cwd: root, encoding: 'utf8' });
  const context = { window: {}, console };
  vm.runInNewContext(compiled, context);
  return state => JSON.stringify(context.$gwx(template)({
    __profileAccessMounted: true, loading: false, snapshot, results: [],
    batch: { status: 'completed', batch_id: 'test-batch-27', charge }, statusLabel: '已完成',
    ...state,
  }));
}

test('原生详情先渲染生成画布，再渲染任务设置与真实费用', t => {
  const render = fixture(t);
  if (!render) return;
  const page = render({ results: [{ result_id: 'done-1', status: 'completed', status_label: '已完成' }] });
  assert.ok(page.indexOf('生成结果') >= 0 && page.indexOf('生成结果') < page.indexOf('任务信息'));
  for (const text of ['庭院漫游', '播放视频', '任务信息', 'test-batch-27', '首帧图生', '预计费用', '14 灵石', '已结算', '已退回', '走过水景']) {
    assert.ok(page.includes(text), text);
  }
  assert.doesNotMatch(page, /保存相册|用于内容创作|fullscreen-video/);
  assert.match(page, /"bindtap":"openVideoShare"/);
});

test('原生详情区分排队和失败，不把缺失成片写成成功', t => {
  const render = fixture(t);
  if (!render) return;
  const queued = render({ statusLabel: '等待处理', batch: { status: 'queued', can_cancel: true, charge: { quoted_stones: 14, reserved_stones: 14, settled_stones: 0, released_stones: 0 } } });
  assert.match(queued, /等待处理/);
  assert.match(queued, /取消排队任务/);
  assert.match(queued, /0 灵石/);
  assert.doesNotMatch(queued, /播放视频|保存相册|分享视频/);
  const failed = render({ statusLabel: '失败', batch: { status: 'failed', charge: {}, error_message: '素材处理失败' } });
  assert.match(failed, /素材处理失败/);
  assert.doesNotMatch(failed, /等待生成结果|取消排队任务|播放视频|undefined 灵石/);
});

test('详情保留真实视频的回看、采用和全屏入口，登录前不渲染私有任务', t => {
  const render = fixture(t);
  if (!render) return;
  const state = {
    previewURL: 'https://example.test/signed.mp4',
    results: [{ result_id: 'done-1', status: 'completed', retained: true, status_label: '已完成', playback_url: 'https://example.test/signed.mp4' }],
    noteAdoptionOpen: true, adoptionStep: 'project', adoptionProjects: [{ project_id: 'p1', name: '测试院落项目' }],
  };
  const page = render(state);
  for (const text of ['fullscreen-video', 'signed.mp4', '保存相册', '用于内容创作', '插入项目笔记', '测试院落项目']) assert.ok(page.includes(text), text);
  assert.doesNotMatch(page, /wx-video|保存到创作素材/);
  assert.doesNotMatch(render({ ...state, __profileAccessMounted: false }), /庭院漫游|signed.mp4/);
});
