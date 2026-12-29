'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const root = path.join(__dirname,'../miniprogram');
const file = path.join(root,'pages/withdrawcenter/withdrawcenter');
const route = '/api/v1/miniprogram/wechatpay/withdraw';
const flush = () => new Promise(resolve=>setImmediate(resolve));
const reply = (statusCode,data) => ({statusCode,data:{code:statusCode===200?0:statusCode,data}});
const receipt = (body,state='SUCCESS',override={}) => reply(
  state==='REVIEW'?409:['FAIL','CANCELLED'].includes(state)?502:200,
  {...body,state,order_no:'WD123',transfer_bill_no:'BILL123',...override});
const missing=reply(404);
function fixture(options={}) {
  let definition;
  const e={user:11,token:'session-a',random:0,stored:new Map(),posts:[],gets:[],modals:[],toasts:[],logs:[],
    balance:10000,eligible:true,confirm:true,randomSupported:true,
    transfers:[],appId:'wx-fixture',canTransfer:true};
  const wx={
    canIUse(name){return e.canTransfer && name==='requestMerchantTransfer'},
    getAccountInfoSync(){return {miniProgram:{appId:e.appId}}},
    requestMerchantTransfer(o){
      e.transfers.push(o);
      if(e.transfer)return e.transfer(o);
      o.success({errMsg:'requestMerchantTransfer:ok'});
    },
    getStorageSync(key) {
      if(e.storageReadFailure)throw new Error('storage temporarily inaccessible');
      if(key==='token')return e.token;
      if(key==='userInfo')return {id:e.user};
      return e.stored.has(key)?structuredClone(e.stored.get(key)):'';
    },
    setStorageSync(key,value) {
      if(e.storageFailure)throw new Error('no space');
      if(!e.storageSilent)e.stored.set(key,structuredClone(value));
    },
    removeStorageSync(key){e.stored.delete(key)},
    getRandomValues(o){
      if(!e.randomSupported)return o.fail({errMsg:'unavailable'});
      o.success({randomValues:Uint8Array.from({length:o.length},()=>++e.random).buffer});
    },
    showModal(o){e.modals.push(o);e.onModal?.();o.success?.({confirm:e.confirm})},
    showLoading(o){e.logs.push(o)},hideLoading(){e.logs.push(null)},
    showToast(o){e.toasts.push(o)},
    request(o){
      const p=o.url.replace(/^https:\/\/[^/]+/,'');
      if(p.endsWith('/certification/status'))return o.success(reply(200,{user_id:e.owner??e.user,can_withdraw:e.eligible,status:'approved'}));
      if(p.endsWith('/user/stones'))return o.success(reply(200,{stones:e.balance}));
      const meta={method:o.method,path:p,body:o.data,headers:o.header,timeout:o.timeout,stored:structuredClone([...e.stored])};
      if(p===route){
        e.posts.push(meta);
        if(e.post)return e.post(o);
        return o.success(receipt(o.data));
      }
      if(p.startsWith(route+'/status?request_id=')){
        e.gets.push(meta);
        if(e.get)return e.get(o);
        return o.success(missing);
      }
      assert.fail(p);
    },
  };
  vm.runInNewContext(fs.readFileSync(file+'.js','utf8'),{
    wx,setTimeout,clearTimeout,Page(value){definition=value},exports:{},console,
    require(id){
      if(id.endsWith('/parameter')){
        if(options.officialSigner)return require('../miniprogram/utils/parameter');
        return {generateRequestParams:(token,body,apiPath)=>({token,body:JSON.stringify(body),apiPath}),paramsToHeaders:p=>p};
      }
      if(id.endsWith('/deviceFingerprint'))return { getCachedDeviceFingerprint:()=> 'fixture' };
      if(id.endsWith('/virtualpay'))return { certificationReviewNotice:()=>'' };
      throw new Error(id);
    },
  },{filename:file});
  e.enter=async()=>{
    e.page={...definition,data:{...definition.data},setData(p){Object.assign(this.data,p)}};
    await e.page.onLoad();
  };
  e.withdraw=()=>e.page.onWithdrawLegacy();
  return e;
}

test('the public action stays in maintenance, the legacy action retains identity, balance and hourly gates',async()=>{
  const e=fixture();await e.enter();
  e.page.onWithdraw();
  assert.match(e.modals[0].title,/维护/);
  assert.match(fs.readFileSync(file+'.wxml','utf8'),/bindtap="onWithdraw"/);
  assert.doesNotMatch(fs.readFileSync(file+'.wxml','utf8'),/onWithdrawLegacy/);
  assert.equal(e.posts.length,0);
  e.page.data.canWithdraw=false;await e.withdraw();
  e.page.data.canWithdraw=true;e.page.data.rmbAmount='9.99';await e.withdraw();
  e.page.data.rmbAmount='1000.00';e.stored.set('withdraw_history',[{ts:Date.now(),amount:901}]);await e.withdraw();
  assert.equal(e.posts.length,0);
  assert.match(e.toasts.at(-1).title,/1000/);
});

test('the signed frozen request is durably saved before a single confirmed transfer, even on duplicate taps',async()=>{
  const e=fixture();await e.enter();
  let finish;
  e.post=o=>{finish=()=>o.success(receipt(o.data))};
  const first=e.withdraw();const repeat=e.withdraw();
  await flush();
  assert.equal(e.posts.length,1);
  const request=e.posts[0];
  assert.equal(request.method,'POST');
  assert.ok(request.timeout>0);
  assert.equal(request.headers.apiPath,route);
  assert.equal(request.headers.body,JSON.stringify(request.body));
  assert.match(request.body.request_id,/^[0-9a-zA-Z_-]{16,64}$/);
  assert.deepEqual({...request.body},{request_id:request.body.request_id,amount_fen:10000,expected_stones:1000});
  assert.match(JSON.stringify(request.stored),new RegExp(request.body.request_id));
  assert.doesNotMatch(JSON.stringify(request.stored),/session-a/);
  assert.match(e.modals[0].content,/100.*元.*1000.*灵石/);
  finish();
  await Promise.all([first,repeat]);
  assert.match(e.toasts.at(-1).title,/成功/);
});

test('lost acknowledgment reuses the exact request only after a signed status query, 404 and fresh consent',async()=>{
  const e=fixture();await e.enter();
  e.post=o=>o.fail({errMsg:'timeout'});
  await e.withdraw();
  const prior=e.posts[0];
  e.token='rotated-token';await e.enter();
  e.confirm=false;await e.withdraw();
  assert.equal(e.posts.length,1);
  assert.equal(e.gets[0].path,route+'/status?request_id='+prior.body.request_id);
  assert.equal(e.gets[0].headers.apiPath,e.gets[0].path);
  assert.equal(e.gets[0].headers.body,'{}');
  assert.equal(e.gets[0].method,'GET');
  e.confirm=true;e.post=null;await e.withdraw();
  assert.equal(e.posts.length,2);
  assert.deepEqual({...e.posts[1].body},{...prior.body});
  assert.equal(e.posts[1].headers.token,e.token);
});

test('read-only reconciliation survives deducted balance, frozen eligibility and ambiguous transfer states',async()=>{
  for(const state of ['REVIEW','WAIT_USER_CONFIRM','ACCEPTED','PROCESSING','TRANSFERING']){
    const e=fixture();await e.enter();
    e.post=o=>o.success(receipt(o.data,state));await e.withdraw();
    assert.ok(!e.toasts.some(t=>/提现成功/.test(t.title)));
    const prior=e.posts[0];
    e.balance=0;e.eligible=false;await e.enter();
    e.get=o=>o.success(receipt(prior.body,'SUCCESS'));
    await e.withdraw();
    assert.equal(e.posts.length,1);
    assert.equal(e.gets.length,1);
    assert.match(e.toasts.at(-1).title,/成功/);
    await e.withdraw();
    assert.equal(e.posts.length,1);
    assert.equal(e.gets.length,1);
  }
});

test('uncertain or conflicting receipts never create a replacement or silently change a frozen quote',async()=>{
  for(const override of [{request_id:'foreign-id'}, {amount_fen:100},{expected_stones:33},{order_no:''},{state:'UNKNOWN'}]){
    const e=fixture();await e.enter();
    e.post=o=>o.success(receipt(o.data,'SUCCESS',override));
    await e.withdraw();
    assert.ok(!e.toasts.some(t=>t.icon==='success'));
    e.page.data.selectedWithdrawAmount=20;
    await e.withdraw();
    assert.equal(e.posts.length,1);
    assert.equal(e.gets.length,1);
  }
  for(const response of [reply(409,{state:'REVIEW',reason:'request_conflict'}),reply(409,{state:'REVIEW'}),reply(503),reply(401),reply(403)]){
    const e=fixture();await e.enter();
    e.post=o=>o.success(response);
    await e.withdraw();
    e.get=o=>o.fail({errMsg:'offline'});
    await e.withdraw();
    assert.equal(e.posts.length,1);
    assert.equal(e.gets.length,1);
  }
});

test('a changed price requires a new confirmation, terminal provider failures never appear as success',async()=>{
  for(const kind of ['consent_required','FAIL','CANCELLED']){
    const e=fixture();await e.enter();
    e.post=o=>o.success(kind==='consent_required'?reply(409,{state:'REVIEW',reason:kind}):receipt(o.data,kind));
    await e.withdraw();
    assert.equal(e.posts.length,1);
    assert.ok(!e.toasts.some(t=>t.icon==='success'));
    if(kind==='consent_required')assert.match(e.toasts.at(-1).title,/刷新|重新确认/);
    e.confirm=false;await e.withdraw();
    assert.equal(e.posts.length,1);
    e.confirm=true;e.post=null;await e.withdraw();
    assert.equal(e.posts.length,2);
    assert.notEqual(e.posts[1].body.request_id,e.posts[0].body.request_id);
  }
});

test('invalid identity, unavailable persistence or entropy, cancellation and a login change fail before submission',async()=>{
  for(const mode of ['owner','lost-storage','silent-storage','no-random','cancel','token-change','foreign-user','tamper']){
    const e=fixture();
    if(mode==='owner')e.owner=0;
    await e.enter();
    if(mode==='lost-storage')e.storageFailure=true;
    if(mode==='silent-storage')e.storageSilent=true;
    if(mode==='no-random')e.randomSupported=false;
    if(mode==='cancel')e.confirm=false;
    if(mode==='token-change')e.onModal=()=>{e.token='other'};
    if(mode==='foreign-user')e.user=43;
    if(mode==='tamper')e.onModal=()=>{e.page.data.selectedWithdrawAmount=500};
    await e.withdraw();
    assert.equal(e.posts.length,0,mode);
  }
});

test('a late callback from a previous account does not consume a different account’s identity or history',async()=>{
  const e=fixture();await e.enter();
  let release;
  e.post=o=>{release=()=>o.success(receipt(o.data))};
  const first=e.withdraw();await flush();
  const original=e.posts[0];
  e.user=52;e.token='different-account';e.post=null;await e.enter();
  await e.withdraw();
  assert.equal(e.posts.length,2);
  assert.notEqual(original.body.request_id,e.posts[1].body.request_id);
  const after=e.toasts.length;release();await first;
  assert.equal(e.toasts.length,after);
  e.user=11;e.token='session-a2';await e.enter();
  e.get=o=>o.success(receipt(original.body));await e.withdraw();
  assert.equal(e.posts.length,2);
  assert.equal(e.gets[0].path,route+'/status?request_id='+original.body.request_id);
});

test('the real local signer covers withdrawal and status and accepted receipts count only once towards the cap',async()=>{
  const e=fixture({officialSigner:true});await e.enter();
  e.page.data.selectedWithdrawAmount=500;
  e.post=o=>o.success(receipt(o.data,'PROCESSING'));
  await e.withdraw();
  e.get=o=>o.success(receipt(e.posts[0].body,'SUCCESS'));
  await e.withdraw();
  e.post=null;await e.withdraw();await e.withdraw();
  assert.equal(e.posts.length,2);
  assert.equal(e.gets.length,1);
  assert.match(e.toasts.at(-1).title,/1000/);
  for(const req of [...e.posts,...e.gets]){
    for(const name of ['token-signature','pass','sin','tm','md5-signature'])assert.equal(typeof req.headers[name],'string');
  }
});

test('unreadable account storage stops the withdrawal before signing or issuing a request', async () => {
  const e = fixture();
  await e.enter();
  e.storageReadFailure = true;
  await e.withdraw();
  assert.equal(e.posts.length, 0);
  assert.equal(e.gets.length, 0);
  assert.equal(e.modals.length, 0);
  assert.match(e.toasts.at(-1).title, /登录|核对/);
});

test('a matched review displays the reference and a later unrelated order cannot clear it', async () => {
  const e = fixture();
  await e.enter();
  e.post = o => o.success(receipt(o.data, 'REVIEW'));
  await e.withdraw();
  const prior = e.posts[0].body;
  assert.match(e.modals.at(-1).content, /WD123.*客服/);
  assert.equal(e.modals.at(-1).showCancel, false);
  e.get = o => o.success(receipt(prior, 'SUCCESS', { order_no: 'OTHER' }));
  await e.withdraw();
  e.get = o => o.success(missing);
  await e.withdraw();
  assert.equal(e.posts.length, 1);
  assert.equal(e.gets.length, 2);
  assert.ok(!e.toasts.some(t => /提现成功/.test(t.title)));
});

test('the original loading mask closes after a network error and before a retry confirmation', async () => {
  const e = fixture();
  await e.enter();
  e.post = o => o.fail({ errMsg: 'timeout' });
  await e.withdraw();
  assert.equal(e.logs[0]?.mask, true);
  assert.equal(e.logs[1], null);
  e.confirm = false;
  await e.withdraw();
  assert.equal(e.logs[2]?.mask, true);
  assert.equal(e.logs[3], null);
  assert.equal(e.posts.length, 1);
});

const confirmation = { mch_id:'1230000000', app_id:'wx-fixture', package_info:'opaque-user-package==' };
const waiting = (body,override={}) => receipt(body,'WAIT_USER_CONFIRM',{...confirmation,...override});

test('a matched WAIT_USER_CONFIRM launches WeChat once, never treats the bridge callback as settlement', async () => {
  const e=fixture(); await e.enter();
  e.post=o=>o.success(waiting(o.data));
  let finish;
  e.transfer=o=>{finish=()=>o.success({errMsg:'requestMerchantTransfer:ok'})};
  const first=e.withdraw(); await flush();
  assert.equal(e.transfers.length,1);
  const {mchId,appId,package:pkg}=e.transfers[0];
  assert.deepEqual({mchId,appId,pkg},{mchId:confirmation.mch_id,appId:confirmation.app_id,pkg:confirmation.package_info});
  assert.ok(!JSON.stringify([...e.stored]).includes(confirmation.package_info));
  await e.withdraw();
  assert.equal(e.posts.length,1);
  assert.equal(e.gets.length,0);
  assert.equal(e.transfers.length,1);
  finish(); await first;
  assert.ok(!e.toasts.some(t=>/提现成功|已到账/.test(t.title)));
  const prior=e.posts[0].body;
  e.get=o=>o.success(receipt(prior,'SUCCESS'));
  await e.withdraw();
  assert.equal(e.gets.length,1);
  assert.equal(e.transfers.length,1);
  assert.equal(e.posts.length,1);
  assert.match(e.toasts.at(-1).title,/提现成功/);
});

test('lost first acknowledgment can reopen the original confirmation after cancellation without redelivery', async () => {
  const e=fixture();await e.enter();
  e.post=o=>o.fail({errMsg:'timeout'});
  await e.withdraw();
  const prior=e.posts[0].body;
  e.token='renewed';e.balance=0;e.eligible=false;await e.enter();
  e.get=o=>o.success(waiting(prior));
  e.transfer=o=>o.fail({errMsg:'requestMerchantTransfer:cancel'});
  await e.withdraw();
  assert.equal(e.transfers.length,1);
  assert.match(e.toasts.at(-1).title,/确认|核对/);
  assert.equal(e.toasts.some(t=>/已退回|提现成功/.test(t.title)),false);
  await e.enter();
  e.transfer=null;
  await e.withdraw();
  assert.equal(e.transfers.length,2);
  assert.equal(e.transfers[1].package,confirmation.package_info);
  assert.equal(e.gets[1].headers.token,'renewed');
  assert.equal(e.gets[1].headers.apiPath,route+'/status?request_id='+prior.request_id);
  assert.equal(e.posts.length,1);
  e.get=o=>o.success(receipt(prior,'CANCELLED'));
  await e.withdraw();
  assert.match(e.toasts.at(-1).title,/已退回/);
  assert.equal(e.transfers.length,2);
  assert.equal(e.posts.length,1);
});

test('unsupported client or unavailable app identity cannot start a new transfer, existing receipts are still readable',async()=>{
  for(const mode of ['canTransfer','appId']){
    const e=fixture();await e.enter();
    e[mode]=mode==='appId'?'':false;
    await e.withdraw();
    assert.equal(e.posts.length,0);
    assert.equal(e.transfers.length,0);
    assert.match(e.toasts.at(-1).title,/更新|升级|确认/);
  }
  const e=fixture();await e.enter();
  e.post=o=>o.fail({errMsg:'timeout'});
  await e.withdraw();
  e.canTransfer=false;
  e.get=o=>o.success(waiting(e.posts[0].body));
  await e.withdraw();
  assert.equal(e.transfers.length,0);
  e.get=o=>o.success(receipt(e.posts[0].body,'SUCCESS'));
  await e.withdraw();
  assert.equal(e.posts.length,1);
  assert.equal(e.gets.length,2);
  assert.match(e.toasts.at(-1).title,/提现成功/);
});

test('missing or conflicting confirmation evidence never launches the bridge and cannot replace the order',async()=>{
  for(const override of [{mch_id:''},{mch_id:123},{app_id:'other'},{app_id:''},{package_info:' '},{package_info:null},
    {transfer_bill_no:''},{order_no:'other'},{transfer_bill_no:'different'},{mch_id:'999'},{request_id:'other'}]){
    const e=fixture();await e.enter();
    e.post=o=>o.success(waiting(o.data));
    await e.withdraw();
    assert.equal(e.transfers.length,1);
    const prior=e.posts[0].body;
    e.get=o=>o.success(waiting(prior,override));
    await e.withdraw();
    assert.equal(e.transfers.length,1,JSON.stringify(override));
    e.get=o=>o.success(missing);
    await e.withdraw();
    assert.equal(e.posts.length,1);
    assert.equal(e.gets.length,2);
    assert.ok(!e.toasts.some(t=>/提现成功/.test(t.title)));
  }
});

test('switching accounts while WeChat displays the confirmation cannot consume or acknowledge the old request', async () => {
  const e=fixture();await e.enter();
  e.post=o=>o.success(waiting(o.data));
  let complete;
  e.transfer=o=>{complete=o.success};
  const original=e.withdraw();await flush();
  assert.equal(e.transfers.length,1);
  const issued=e.posts[0].body;
  e.user=12;e.token='new-owner';await e.enter();
  const before=e.toasts.length;
  complete({errMsg:'requestMerchantTransfer:ok'});await original;
  assert.equal(e.toasts.length,before);
  assert.equal(e.gets.length,0);
  e.user=11;e.token='restored';await e.enter();
  e.get=o=>o.success(receipt(issued,'SUCCESS'));
  await e.withdraw();
  assert.equal(e.posts.length,1);
  assert.match(e.toasts.at(-1).title,/提现成功/);
});
