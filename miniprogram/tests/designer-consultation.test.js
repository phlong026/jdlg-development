const {test} = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const {compileReader} = require('../scripts/compile-content-reader');
const src = path.resolve(__dirname, '../miniprogram/pages/designerhome/designerhome');
const source = fs.readFileSync(src + '.js','utf8');
function fixture() {
  const modals = [], posts = [], toasts = [];
  let page;
  const session = {token:'actor', userInfo:{id:41}};
  const wx = {getStorageSync:k=>session[k],showModal:m=>modals.push(m),showToast:t=>toasts.push(t.title)};
  const api = {request:(url,method,body)=>new Promise((resolve,reject)=>posts.push({url,method,body,resolve,reject}))};
  vm.runInNewContext(source, {Page:p=>{page=p},wx,console,exports:{},require:id=> id.endsWith('phase3-api') ? api : {tryOpenCustomerServiceDirect: async()=>true}});
  page.data = {...page.data, userId:71, contentReady:true, profile:{name:'甲'}};
  page.setData = d=>Object.assign(page.data,d);
  page.loadEnterpriseWechatServiceConfig = ()=>{};
  return {page,session,modals,posts,toasts};
}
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
test('只传已确认的设计师 ID，不代传账号电话；A、B 不能串，迟到响应不覆盖当前页面',async()=>{
  const {page,modals,posts,toasts}=fixture();
  const confirm=()=>{page.onConsultDesigner();return modals.shift().success({confirm:true})};
  const a=confirm();
  page.onConsultDesigner();assert.equal(modals.length,0);assert.equal(posts.length,1);
  assert.equal(posts[0].method,'POST');
  assert.equal(posts[0].url,'/api/v1/miniprogram/customer-service/consultation-requests/designer');
  assert.equal(JSON.stringify(posts[0].body),'{"designer_id":71}');
  page.data.userId=72;page.data.profile.name='乙';
  posts[0].resolve({id:402,designer_id:71});await a;
  assert.equal(page.data.contactPopupVisible,false);
  const b=confirm();assert.equal(posts[1].body.designer_id,72);
  posts[1].resolve({id:402,designer_id:71});await b;
  assert.equal(page.data.contactPopupVisible,false);
  const c=confirm();posts[2].resolve({id:403,designer_id:72,existed:true});await c;
  assert.equal(page.data.contactPopupVisible,true);assert.match(toasts.at(-1),/已受理|已提交/);
});
test('失败后能重试；匿名可联系平台但不提交；本人不能自助派单',async()=>{
  const {page,modals,posts,session}=fixture();
  page.onConsultDesigner();const p=modals.shift().success({confirm:true});posts[0].reject(new Error('失败'));await p;
  assert.equal(page.data.contactPopupVisible,false);
  page.onConsultDesigner();modals.shift().fail();
  page.data.isSelfHomepage=true;page.onConsultDesigner();assert.equal(modals.length,0);
  page.data.isSelfHomepage=false;session.token='';page.onConsultDesigner();
  assert.equal(page.data.contactPopupVisible,true);assert.equal(posts.length,1);
});
