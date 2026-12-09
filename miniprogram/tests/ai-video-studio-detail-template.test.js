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

test('原生详情先显示成片，再显示生成参数和真实费用，完成后可直接保存', t => {
  const render = fixture(t);
  if (!render) return;
  const page = render({
    snapshot: { ...snapshot, ratio: '16:9' },
    frames: [
      { id: 'first', label: '首帧图片', url: 'https://example.test/first.jpg' },
      { id: 'last', label: '尾帧图片', url: 'https://example.test/last.jpg' },
    ],
    results: [{ result_id: 'done-1', status: 'completed', status_label: '已完成', duration_label: '00:05', poster_url: 'https://example.test/poster.jpg' }],
  });
  assert.ok(page.indexOf('poster.jpg') >= 0 && page.indexOf('poster.jpg') < page.indexOf('生成参数'));
  for (const value of ['庭院漫游', '00:05', '任务信息', 'test-batch-27', '首帧图生', '16:9', '预计费用', '14 灵石', '已结算', '已退回', '走过水景', 'first.jpg', 'last.jpg']) {
    assert.ok(page.includes(value), value);
  }
  assert.doesNotMatch(page, /首帧参考|用于内容创作|fullscreen-video/);
  assert.match(page, /"bindtap":"openVideoShare"/);
  assert.match(page, /"bindtap":"download"/);
});

test('缺少成片封面时明确标注首帧参考，文生视频仍可播放', t => {
  const render = fixture(t);
  if (!render) return;
  const results = [{ result_id: 'done-1', status: 'completed' }];
  const withFrame = render({ results, frames: [{ id: 'first', label: '首帧图片', url: 'https://example.test/first.jpg' }] });
  assert.match(withFrame, /首帧参考/);
  const withoutFrame = render({ results });
  assert.match(withoutFrame, /"bindtap":"play"/);
  assert.match(withoutFrame, /播放视频/);
  assert.doesNotMatch(withoutFrame, /首帧参考/);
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

test('详情仅在选中的结果原位播放，仍显示采用和下载，登录前不渲染私有任务', t => {
  const render = fixture(t);
  if (!render) return;
  const state = {
    players: [{ key: 2, resultID: 'done-2', src: 'https://example.test/signed.mp4' }],
    results: [
      { result_id: 'done-1', status: 'completed', retained: true },
      { result_id: 'done-2', status: 'completed', retained: true },
    ],
    noteAdoptionOpen: true, adoptionStep: 'project', adoptionProjects: [{ project_id: 'p1', name: '测试院落项目' }],
  };
  const page = render(state);
  for (const text of ['wx-video', 'signed.mp4', '返回封面', '保存相册', '用于内容创作', '插入项目笔记', '测试院落项目']) assert.ok(page.includes(text), text);
  assert.equal((page.match(/"tag":"wx-video"/g) || []).length, 1);
  assert.match(page, /"showFullscreenBtn":true/);
  assert.match(page, /"autoplay":true,"controls":true/);
  assert.match(page, /"objectFit":"contain"/);
  assert.ok(page.indexOf('第 2 条视频') < page.indexOf('signed.mp4') && page.indexOf('signed.mp4') < page.indexOf('生成参数'));
  assert.doesNotMatch(page, /fullscreen-video|"bindtap":"retain"/);
  assert.doesNotMatch(render({ ...state, __profileAccessMounted: false }), /庭院漫游|signed.mp4/);
});
