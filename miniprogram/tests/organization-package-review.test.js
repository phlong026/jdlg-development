const test = require('node:test');
const assert = require('node:assert/strict');
const {review, inspectPackages} = require('../scripts/organization-package-review');
const config = require('../miniprogram/app.json');
const candidate = 'a'.repeat(40);
const report = {source:'wechat-official', candidate, limitBytes:2097152, usedBytes:1867776, subpackagesChecked:true};
for (const [label,patch,expected] of [
  ['无报告',null,'pending'],['源码目录估算',{source:'local'},'pending'],
  ['旧版报告',{candidate:'b'.repeat(40)},'pending'],['无版本',{candidate:undefined},'pending'],
  ['未核对分包',{subpackagesChecked:undefined},'pending'],['负值',{usedBytes:-1},'pending'],
  ['小数',{usedBytes:0.25},'pending'],['单位缺失',{usedBytes:'1823 KiB'},'pending'],
  ['不足一字节',{usedBytes:1867777},'retest'],['超限',{usedBytes:2097153},'retest'],
  ['刚好 224 KiB 仍须复核原件',{},'verify-original'],
]) test('V091 · '+label,()=>{
  const result=review(candidate,patch&&{...report,...patch});
  assert.equal(result.status,expected);
  assert.equal(result.signed,false);
  if(expected==='verify-original')assert.equal(result.remainingBytes,229376);
  if(label==='不足一字节')assert.equal(result.shortfallBytes,1);
});
test('V091 · 机构、CRM、顾问和生成页分包，A01 素材及静态依赖可核查',()=>{
  const check=inspectPackages(config);
  assert.deepEqual(check.errors,[]);
  assert.equal(check.pages.length,9);
  assert.equal(check.art.length,7);
  assert.ok(check.shared.includes('utils/phase3-api.js'));
  const changed=structuredClone(config);
  changed.pages.push('pages/organization/manage');
  assert.ok(inspectPackages(changed).errors.some(e=>e.includes('pages/organization/manage')));
  changed.pages.pop();
  changed.subPackages=changed.subPackages.filter(p=>p.root!=='pages/customerservice');
  assert.ok(inspectPackages(changed).errors.some(e=>e.includes('pages/customerservice')));
});
