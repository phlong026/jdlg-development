const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');

const root = path.resolve(__dirname, '..');
const read = (file) => fs.readFileSync(path.join(root, file), 'utf8');
const exists = (file) => fs.existsSync(path.join(root, file));

test('微信身份实现与行为回归已移植', () => {
  assert.ok(exists('service/tracking/wechat_identity.go'), '缺少服务端微信身份实现');
  assert.ok(exists('service/tracking/wechat_identity_test.go'), '缺少服务端微信身份测试');
  assert.ok(exists('service/route/share_tracking_identity_test.go'), '缺少身份入口与登录归并路由测试');
  assert.ok(exists('miniprogram/tests/tracking-wechat-identity.test.js'), '缺少小程序冷启动与账号切换回归');

  const config = read('service/tracking/config.go');
  assert.match(config, /TRACKING_WECHAT_IDENTITY_ENABLED/, '缺少默认关闭的身份开关');
  assert.match(config, /TRACKING_WECHAT_IDENTITY_KEY/, '缺少独立身份签名密钥');

  const tracking = read('miniprogram/miniprogram/utils/tracking/index.ts');
  assert.match(tracking, /wechat_identity/, '小程序入口未携带服务端身份句柄');
  assert.match(tracking, /businessLoginPending/, '静默身份未让用户登录让路');
  assert.match(read('miniprogram/package.json'), /tracking-wechat-identity\.test\.js/, '测试脚本未纳入身份回归');
});

test('方案版本查看提醒实现与去重回归已移植', () => {
  const notes = read('service/tracking/project_notes.go');
  assert.match(notes, /projectNoteOpenNoticeIn/, '查看登记未写入分享人提醒');
  assert.match(notes, /ProjectNoteNoticeEligible/, '发送前未重新核验分享与授权');

  const route = read('service/route/notice_template.go');
  assert.match(route, /projectNoticeKind/, '未区分私人项目提醒的收件范围');
  assert.match(read('service/notification/browse_merge.go'), /project_note_open/, '方案查看提醒未参与合并去重');

  const tests = `${read('service/tracking/project_notes_test.go')}\n${read('service/tracking/project_packages_test.go')}\n${read('service/route/notice_template_test.go')}\n${read('service/notification/browse_merge_test.go')}`;
  for (const required of [
    'TestProjectNoteViewNoticeIsAtomicAndEligibilityRechecksShare',
    'TestProjectPackageVersionViewNotifiesSenderAndNotDirectory',
    'TestProjectOpenNoticeFollowsVisitorTemplateAndOtherProjectKindsStayPrivate',
    'TestProjectOpenNoticesMergeWithinWindow',
  ]) {
    assert.ok(tests.includes(required), `缺少回归 ${required}`);
  }
});
