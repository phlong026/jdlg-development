const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { test } = require('node:test');
const ts = require('./report-runtime')('typescript');

for (const ext of ['ts', 'js']) {
  test(`${ext}: 充值中心展示有效、过期、已停用和历史下载权益`, async () => {
    let page;
    let status;
    const file = path.join(__dirname, '../miniprogram/pages/topupcenter', 'topupcenter.' + ext);
    const source = fs.readFileSync(file, 'utf8');
    const code = ext === 'ts' ? ts.transpileModule(source, {compilerOptions: {module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020}}).outputText : source;
    vm.runInNewContext(code, {
      exports: {}, Page: value => { page = value; },
      require: () => ({ resolveAssetPath: x => x, getCachedDeviceFingerprint: () => '', generateRequestParams: () => ({}), paramsToHeaders: () => ({}) }),
      wx: { getStorageSync: () => 'fixture', request: request => request.success({statusCode: 200, data: {code: 0, data: status}}) }
    });
    page.setData = patch => Object.assign(page.data, patch);
    for (const [input, expectedTag] of [
      [{status: 'active', plan_title: '月卡', template_download_enabled: true, remaining_days: 3}, '剩余3天'],
      [{status: 'active', plan_title: '永久会员', template_download_enabled: true, lifetime_membership: true}, '已开通'],
      [{status: 'legacy_active', legacy_recharge_member: true, template_download_enabled: true}, '已开通'],
      [{status: 'expired', plan_title: '月卡', template_download_enabled: false}, '已过期'],
      [{status: 'active', plan_title: '月卡', template_download_enabled: false}, '下载已停用'],
      [{status: 'revoked', plan_title: '月卡', template_download_enabled: false}, '已撤销'],
    ]) {
      status = input;
      await page.loadMembershipStatus();
      assert.equal(page.data.membershipSummaryTag, expectedTag, JSON.stringify(input));
    }
  });
}
