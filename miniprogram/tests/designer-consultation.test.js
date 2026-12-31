const {test} = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const {compileReader} = require('../scripts/compile-content-reader');
const src = path.resolve(__dirname, '../miniprogram/pages/designerhome/designerhome');
const source = fs.readFileSync(src + '.js','utf8');
function fixture() {
  const modals = [], posts = [], toasts = [], navigations = [];
  let page;
  const session = {token:'actor', userInfo:{id:41}};
  const wx = {
    getStorageSync:k=>session[k],
    showModal:m=>modals.push(m),
    showToast:t=>toasts.push(t.title),
    navigateTo:o=>navigations.push(o.url),
  };
  const api = {
    BASE: '/api/v1/miniprogram/customer-service/requests',
    consultationKey: prefix => prefix + '_stable_test_key',
    createConsultationRequest: body => new Promise((resolve,reject)=>posts.push({body,resolve,reject})),
  };
  vm.runInNewContext(source, {
    Page:p=>{page=p}, wx, console, exports:{},
    require:id => id.endsWith('/customer-service-requests') ? api : {tryOpenCustomerServiceDirect: async()=>true},
  });
  page.data = {...page.data, userId:71, contentReady:true, profile:{name:'甲'}};
  page.setData = d=>Object.assign(page.data,d);
  page.loadEnterpriseWechatServiceConfig = ()=>{};
  return {page,session,modals,posts,toasts,navigations};
}
const receipt = (id, designer, existed=false) => ({id, consultation_no:'CS-' + id, designer_user_id:designer, existed});

test('设计师主页脚本与 TS 一致，文案明确是平台对接',()=>{
  assert.equal(compileReader(fs.readFileSync(src+'.ts','utf8'),'designerhome.ts')===source,true);
  assert.match(fs.readFileSync(src+'.wxml','utf8'),/请平台对接/);
});
test('指定设计师必须先确认；取消、重复点击、换账号、换人及退出不产生额外请求',async()=>{
  const {page,modals,session,posts}=fixture();
  const start=()=>{page.onConsultDesigner();page.onConsultDesigner();assert.equal(modals.length,1);return modals.shift()};
  start().success({cancel:true});
  const a=start();assert.match(a.content,/甲/);page.data.userId=72;page.data.profile.name='乙';a.success({confirm:true});
  const b=start();session.token='other';b.success({confirm:true});
  const c=start();page.onUnload();c.success({confirm:true});
  assert.equal(posts.length,0);
});
test('只传已确认的设计师 ID 和幂等键，不代传账号电话；A、B 不能串',async()=>{
  const {page,modals,posts,navigations}=fixture();
  const confirm=()=>{page.onConsultDesigner();return modals.shift().success({confirm:true})};
  const a=confirm();
  page.onConsultDesigner();assert.equal(modals.length,0);assert.equal(posts.length,1);
  assert.equal(posts[0].body.kind,'design_consultation');
  assert.equal(posts[0].body.source,'designer_home');
  assert.equal(posts[0].body.context.designer_user_id,71);
  assert.equal(posts[0].body.contact_method,'online');
  assert.equal(posts[0].body.phone,undefined);
  assert.match(posts[0].body.idempotency_key,/^designer_/);
  page.data.userId=72;page.data.profile.name='乙';
  posts[0].resolve(receipt(402,71));await a;
  assert.equal(navigations.length,0);
  const b=confirm();assert.equal(posts[1].body.context.designer_user_id,72);
  posts[1].resolve(receipt(402,71));await b;
  assert.equal(navigations.length,0);
  const c=confirm();posts[2].resolve(receipt(403,72,true));await c;
  assert.match(modals.at(-1).title,/已提交/);
  assert.match(modals.at(-1).content,/CS-403/);
});
test('失败后能重试；匿名进入站内客服但不提交；本人不能自助派单',async()=>{
  const {page,modals,posts,session,navigations}=fixture();
  page.onConsultDesigner();const pending=modals.shift().success({confirm:true});posts[0].reject(new Error('失败'));await pending;
  assert.equal(navigations.length,0);
  page.onConsultDesigner();modals.shift().fail();
  page.data.isSelfHomepage=true;page.onConsultDesigner();assert.equal(modals.length,0);
  page.data.isSelfHomepage=false;session.token='';page.onConsultDesigner();
  assert.equal(posts.length,1);
  assert.match(navigations[0],/source=designer_home/);
  assert.match(navigations[0],/designer_user_id=71/);
});
