'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { compileReader } = require('../scripts/compile-content-reader');

const component = path.join(__dirname, '../miniprogram/components/nickname-guard');
const source = ext => fs.readFileSync(path.join(component, 'nickname-guard.' + ext), 'utf8');
const avatar = 'https://cdn.example/saved.jpg';
const select = { detail: { avatarUrl: 'wxfile://chosen' } };
const form = value => ({ detail: { value } });

function setup(profile = {}) {
  let definition;
  const storage = { token: 'first', userInfo: { id: 7 } };
  const saved = { id: 7, ...profile };
  const calls = [], events = [], notices = [];
  vm.runInNewContext(source('js'), {
    exports: {},
    Component: value => { definition = value; },
    require: name => name.endsWith('profile-validation') ? require(path.join(component, 'profile-validation.js')) : {
      blockUnsafeText: () => false,
      paramsToHeaders: () => ({}), generateRequestParams: () => ({}), getCachedDeviceFingerprint: () => '',
    },
    wx: {
      getStorageSync: key => storage[key], setStorageSync: (key, value) => { storage[key] = value; },
      removeStorageSync: key => { delete storage[key]; }, showToast: ({ title }) => notices.push(title),
      request({ method, data, success }) {
        if (method === 'PUT') { calls.push('nickname'); saved.nickname = data.nickname; }
        else calls.push('read');
        success({ statusCode: 200, data: { code: 0, data: saved } });
      },
    },
  });
  const guard = {
    ...definition.methods,
    data: { ...definition.data, noteMode: true, embedded: true },
    setData(patch) { Object.assign(this.data, patch); },
    triggerEvent(name) { events.push(name); },
    async uploadAvatarImage() { calls.push('upload'); return avatar; },
    async saveAvatar(url) { calls.push('avatar'); saved.avatar = url; },
  };
  guard.show({ ...profile, required: true, userID: 7 });
  return { guard, storage, calls, events, notices };
}

test('分享资料卡与普通资料表单隔离，确认按钮是卡片最后一项', () => {
  assert.equal(source('js'), compileReader(source('ts'), 'nickname-guard.ts'));
  const note = source('wxml').split('</form>')[0];
  assert.match(note, /visible && noteMode/);
  assert.match(note, /怎么称呼您？/);
  assert.match(note, /用微信里的头像和昵称就好，不用填真名。/);
  assert.match(note, /wx:if="{{missingAvatar}}"[^>]*open-type="chooseAvatar"/);
  assert.match(note, /wx:if="{{missingNickname}}"[\s\S]*name="nickname" type="nickname"/);
  assert.match(note, /form-type="submit"[^>]*>[^<]*<\/button>\s*$/);
  assert.doesNotMatch(note, /usageText|查看时间|ng-skip/);
});

test('只缺头像时不重复提交已有昵称，确认后按同一账号回读', async () => {
  const { guard, calls, storage, events } = setup({ nickname: '山间清风', avatar: 'wxfile://stale' });
  assert.equal(guard.data.missingAvatar, true);
  assert.equal(guard.data.missingNickname, false);
  guard.onChooseAvatar(select);
  assert.deepEqual(calls, []);
  await guard.onConfirm(form({}));
  assert.deepEqual(calls, ['upload', 'avatar', 'read']);
  assert.equal(storage.userInfo.nickname, '山间清风');
  assert.deepEqual(events, ['completed']);
});

test('只缺昵称时保留头像，表单空值不会误用输入事件里的旧值', async () => {
  const { guard, calls, events, notices, storage } = setup({ avatar });
  assert.equal(guard.data.missingAvatar, false);
  assert.equal(guard.data.missingNickname, true);
  guard.onNicknameInput({ detail: { value: '旧值' } });
  await guard.onConfirm(form({ nickname: '' }));
  assert.deepEqual(notices, ['请填写昵称']);
  assert.deepEqual(calls, []);
  await guard.onConfirm(form({ nickname: '点选的微信昵称' }));
  assert.deepEqual(calls, ['nickname', 'read']);
  assert.equal(storage.userInfo.avatar, avatar);
  assert.equal(storage.userInfo.nickname, '点选的微信昵称');
  assert.deepEqual(events, ['completed']);
});

test('两项都缺时，中途关闭不会保存或跳过校验，重开后清空选择', async () => {
  const { guard, calls, events } = setup();
  guard.onChooseAvatar(select);
  guard.onNicknameInput({ detail: { value: '草稿' } });
  guard.onNoteClose();
  assert.equal(guard.data.visible, false);
  assert.equal(guard.data.avatarTemp, '');
  assert.equal(guard.data.nickname, '');
  assert.deepEqual(events, ['close']);
  assert.deepEqual(calls, []);
  guard.show({ required: true, userID: 7 });
  assert.equal(guard.data.missingAvatar, true);
  assert.equal(guard.data.missingNickname, true);
  guard.onChooseAvatar(select);
  await guard.onConfirm(form({ nickname: '微信昵称' }));
  assert.deepEqual(calls, ['upload', 'nickname', 'avatar', 'read']);
  assert.deepEqual(events, ['close', 'completed']);
});

test('只补头像时换号不能提交，保存中不能闭合卡片', async () => {
  const { guard, calls, events, storage, notices } = setup({ nickname: '原昵称' });
  guard.data.saving = true;
  guard.onNoteClose();
  assert.equal(guard.data.visible, true);
  guard.data.saving = false;
  guard.onChooseAvatar(select);
  storage.token = 'second';
  await guard.onConfirm(form({}));
  assert.deepEqual(calls, []);
  assert.deepEqual(events, []);
  assert.deepEqual(notices, ['账号已变化，请重新确认资料']);
});
