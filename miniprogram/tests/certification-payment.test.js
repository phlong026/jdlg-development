const assert = require('node:assert/strict');
const { test } = require('node:test');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const payment = {
  need_payment: true, pay_channel: 'virtualpay', application_id: 9, order_id: 12, order_no: 'VPCERT120',
  amount_fen: 375, cert_type: 'enterprise', product_id: 'cert_enterprise',
};
const pending = {
  status: 'pending_payment', cert_type: payment.cert_type, application_id: payment.application_id,
  pending_amount_fen: payment.amount_fen, pending_order_id: payment.order_id, pending_order_no: payment.order_no,
  pending_order_status: 'pending', pending_pay_channel: 'virtualpay', can_continue_pay: true,
};
const order = {id:12, type:'certification', order_category:'certification', status:'pending',
  can_continue_pay:true, order_no:payment.order_no, amount_fen:375, amount_stones:37.5, pay_channel:'virtualpay'};
const signed = {offerId:'fixture', env:0, currencyType:'CNY', productId:payment.product_id,
  goodsPrice:375, outTradeNo:payment.order_no, buyQuantity:1};
const ok = data => ({statusCode:200, data:{code:0, data}});
const review = {statusCode:409, data:{code:409, data:{state:'REVIEW'}}};

function fixture(name='real', options={}) {
  let definition;
  const e = { requests:[], modals:[], wxPayments:[], toasts:[], token:'session-a', status:pending };
  const signData = JSON.stringify({...signed,...options.sign},null,2);
  e.signData = signData;
  const wx = {
    getStorageSync(key){return key==='token' ? e.token : ''},
    showToast(o){e.toasts.push(o)},
    navigateTo(o){(e.navigations ||= []).push(o.url)},
    showLoading(){}, hideLoading(){}, stopPullDownRefresh(){},
    getDeviceInfo(){return {platform:options.platform || 'ios'}},
    getSystemInfoSync(){return {version:options.version || '8.0.68'}},
    canIUse(){return options.supported!==false},
    login(o){if (options.onLogin) options.onLogin(e);o.success({code:'login-code'})},
    showModal(o){e.modals.push(o);if(options.onModal)options.onModal(e);o.success?.({confirm:options.confirm!==false})},
    requestPayment(){assert.fail('must not fall back to JSAPI')},
    requestVirtualPayment(o){e.wxPayments.push(o);if(options.onPayment)options.onPayment(e);if(options.payError)o.fail(options.payError);else o.success({})},
    request(o){
      const route=o.url.split('/miniprogram/')[1];
      e.requests.push({route,body:o.data,header:o.header,timeout:o.timeout});
      const responses={
        'certification/status':ok(e.status),
        'certification/reverify':options.reverify || ok({application_id:9,status:'approved'}),
        'certification/apply':options.apply || ok(payment),
        'certification/continue-pay':options.continue || ok(payment),
        'virtualpay/prepare':options.prepare || ok({signData,signature:'signature',paySig:'paySig',order_no:payment.order_no,mode:'short_series_goods'}),
        'virtualpay/confirm':options.receipt || ok({state:'PAID'}),
        'user/stones':ok({stones:10}),
        'user/orders':ok({list:[options.order || order],total:1}),
        'user/orders/12':ok(options.order || order), 'user/orders/summary':ok({}),
      };
      if(options.intercept?.(e,route,o))return;
      assert.ok(responses[route],route);
      o.success(responses[route]);
    }
  };
  const modules = {};
  function load(file){
    if(file.endsWith('/asset'))return { resolveAssetPath:value=>value };
    if(file.endsWith('/avatar-review') || file.endsWith('/phase3-api'))return {};
    if(file.endsWith('/tracking/materials'))return {data:{},methods:{}};
    if(file.endsWith('/parameter') && options.officialSigner)return require(file);
    if(file.endsWith('/parameter'))return {generateRequestParams:(token,data,apiPath)=>({token,body:JSON.stringify(data),apiPath}),paramsToHeaders:h=>h};
    if(file.endsWith('/deviceFingerprint'))return {getCachedDeviceFingerprint:()=> 'fixture'};
    if(modules[file])return modules[file];
    const exports=modules[file]={};
    const module={exports};
    vm.runInNewContext(fs.readFileSync(file+'.js','utf8'),{
      Page(page){definition=page},wx,module,exports,console,require(id){return load(path.resolve(path.dirname(file),id))},
    }, {filename:file});
    return modules[file]=module.exports;
  }
  const root=path.join(__dirname,'../miniprogram');
  e.util=load(path.join(root,'utils/virtualpay'));
  load(path.join(root,'pages',name,name));
  e.page={...definition,data:{...definition.data,token:e.token},setData(v){Object.assign(this.data,v)}};
  e.request=route=>e.requests.find(r=>r.route===route);
  return e;
}

async function apply(options={}) {
  const e=fixture('real',options);
  e.status={status:''};
  e.page.onLoad({tab:'enterprise'});
  Object.assign(e.page.data,{realName:'示例',idCardNo:'sample',companyName:'示例企业',creditCode:'subject',legalPerson:'负责人'});
  await e.page.submit();
  await new Promise(resolve=>setImmediate(resolve));
  return e;
}

test('initial certification confirms frozen fee, signs channel constraint and forwards untouched matching signData',async()=>{
  const e=await apply();
  assert.equal(e.modals.length,1);
  assert.match(e.modals[0].content,/企业.*3\.75/);
  assert.equal(e.wxPayments.length,1);
  assert.equal(e.wxPayments[0].signData,e.signData);
  assert.equal(e.request('certification/apply').body.virtual_only,true);
  assert.equal(e.request('virtualpay/prepare').body.amount_fen,375);
  for (const req of e.requests.filter(r=>r.body))assert.equal(req.header.body,JSON.stringify(req.body));
  assert.equal(e.toasts.at(-1).icon,'success');
  assert.equal(e.page.data.loading,false);
});

test('confirmation cancelled, legacy JSAPI and inconsistent products never launch payment',async()=>{
  for (const options of [
    {confirm:false}, {apply:ok({...payment,pay_channel:'wechatpay'})},
    {apply:ok({...payment,product_id:'cert_designer'})}, {apply:ok({...payment,amount_fen:0})},
    {apply:ok({...payment,cert_type:'designer',product_id:'cert_designer'})},
    {version:'8.0.67'}, {supported:false},
  ]){
    const e=await apply(options);
    assert.equal(e.wxPayments.length,0,JSON.stringify(options));
    assert.equal(e.page.data.loading,false);
  }
});

test('certification signData mismatch, discounts, quantities, sandbox on iOS and foreign receipt are blocked', async()=>{
  for(const sign of [
    {goodsPrice:376},{activitySellingPrice:374},{buyQuantity:2},{outTradeNo:'foreign'},
    {productId:'cert_designer'},{currencyType:'USD'},{env:1},
  ]){
    const e=await apply({sign});
    assert.equal(e.wxPayments.length,0,JSON.stringify(sign));
    assert.ok(!e.request('virtualpay/confirm'));
  }
});

test('account changes during login, modal, prepare or payment never continue old authorization', async()=>{
  const change=e=>{e.token='session-b'};
  for (const [options,forbidden] of [
    [{onLogin:change},'certification/apply'],[{onModal:change},'virtualpay/prepare'],
    [{intercept(e,r){if(r==='virtualpay/prepare')change(e)}},'virtualpay/confirm'],
    [{onPayment:change},'virtualpay/confirm'],
  ]) {
    const e=await apply(options);
    assert.ok(!e.request(forbidden),forbidden);
    assert.equal(e.wxPayments.length,options.onPayment?1:0);
    assert.ok(!e.toasts.some(t=>t.icon==='success'));
  }
});

test('pending enterprise request restored from server, continued once and never resubmitted',async()=>{
  const e=fixture();
  e.page.onLoad({tab:'designer'});
  assert.equal(e.page.data.tab,'enterprise');
  assert.equal(e.page.data.pendingAmountText,'3.75');
  e.page.switchTab({currentTarget:{dataset:{tab:'designer'}}});
  await Promise.all([e.page.continuePay(),e.page.submit()]);
  assert.equal(e.requests.filter(r=>r.route==='certification/continue-pay').length,1);
  assert.equal(e.request('certification/continue-pay').body.virtual_only,true);
  assert.equal(e.request('virtualpay/prepare').body.product_id,'cert_enterprise');
  assert.equal(e.wxPayments.length,1);
  assert.ok(!e.request('certification/apply'));
});

test('payment review blocks new submissions and repeated continuation, even when a stale flag is true',async()=>{
  for(const changes of [{pending_order_status:'payment_review'},{status:'payment_review'},{pending_order_status:'delivering'},{pending_order_status:'success'}]){
    const e=fixture();
    e.status={...pending,...changes};
    e.page.onLoad({});
    assert.equal(e.page.data.canContinuePay,false);
    await e.page.continuePay();
    await e.page.submit();
    assert.equal(e.requests.length,1);
  }
});

test('confirm errors, manual review and unconfirmed states cannot be displayed as successful or trigger another checkout',async()=>{
  for(const receipt of [review,ok({state:'REVIEW'}),ok({state:'PAYING'}),ok({state:'NOTPAY'}),{statusCode:503,data:{}}]){
    const e=await apply({receipt});
    assert.equal(e.wxPayments.length,1);
    assert.equal(e.page.data.canContinuePay,false);
    assert.ok(!e.toasts.some(t=>t.icon==='success'));
    assert.match(e.toasts.at(-1).title,/核对|确认/);
    if (receipt.data.data?.state==='REVIEW') assert.match(e.page.data.stage,/人工核对/);
    await e.page.continuePay();
    assert.equal(e.wxPayments.length,1);
  }
});

test('resume accepts already paid evidence without opening the cashier and refuses mismatched or legacy channel',async()=>{
  for (const [response,paid] of [
    [ok({...payment,need_payment:false,state:'PAID'}),true],
    [ok({...payment,application_id:19}),false],
    [ok({...payment,order_no:'different'}),false],
    [ok({...payment,amount_fen:376}),false],
    [ok({...payment,pay_channel:'wechatpay'}),false],
    [review,false],
  ]){
    const e=fixture('real',{continue:response});
    e.page.onLoad({});
    await e.page.continuePay();
    assert.equal(e.wxPayments.length,0);
    assert.equal(e.toasts.some(t=>t.icon==='success'),paid);
    if(response===review)assert.match(e.page.data.stage,/人工核对/);
  }
});

test('certification orders display the frozen fee independently of their equivalent stones and disallow payment_review',async()=>{
  for(const name of ['orderdetail','ordermanagement']){
    const input={...order,status:'payment_review'};
    const e=fixture(name,{order:input});
    if(name==='orderdetail')await e.page.loadOrderDetail(12);
    else await e.page.loadOrders(true);
    const row=e.page.data.order || e.page.data.orders[0];
    assert.equal(row.amountText,'37.5');
    assert.equal(row.certificationFee,'3.75');
    assert.equal(row.canContinuePay,false);
    assert.match(row.statusText,/人工核对/);
    if(name==='orderdetail') await e.page.continuePay();
    else await e.page.onContinueCertificationPay({currentTarget:{dataset:{id:12,orderNo:payment.order_no}}});
    assert.ok(!e.request('certification/continue-pay'));
  }
});

test('both order entry points only accept an explicit resumable order from this account',async()=>{
  for(const name of ['orderdetail','ordermanagement']){
    for(const mode of ['allow','stale','forbid','review']){
      const e=fixture(name,{order:{...order,can_continue_pay:mode!=='forbid'},continue:mode==='review'?review:undefined});
      if(name==='orderdetail'){e.page.data.orderId=12;await e.page.loadOrderDetail(12)}
      else await e.page.loadOrders(true);
      if(mode==='stale')e.token='other';
      const act=()=>name==='orderdetail'?e.page.continuePay():e.page.onContinueCertificationPay({currentTarget:{dataset:{id:12,orderNo:payment.order_no}}});
      await act();
      if(mode==='review'){
        const row=e.page.data.order || e.page.data.orders[0];
        assert.equal(row.canContinuePay,false);
        assert.match(row.statusText,/人工核对/);
        await act();
      }
      assert.equal(e.wxPayments.length,mode==='allow'?1:0,mode);
      assert.equal(e.requests.filter(r=>r.route==='certification/continue-pay').length,['allow','review'].includes(mode)?1:0);
    }
  }
});

test('report and recharge retain previous asynchronous confirmation contract',async()=>{
  for(const planType of ['recharge','report']){
    const e=fixture('real',{receipt:{statusCode:503}});
    const result=await e.util.requestVirtualPay({planType,amountFen:375,reportId:'report'});
    assert.equal(e.wxPayments.length,1);
    assert.equal(result.success,true);
    assert.equal(result.state,'PENDING');
    assert.equal(e.modals.length,0);
  }
});

test('restored orders send every frozen identifier and permit only a documented closed-order replacement',async()=>{
  const replacement={...payment,replaced_order_id:12,replaced_order_no:payment.order_no,order_id:13,order_no:'VPCERT130'};
  const offer=JSON.stringify({...signed,outTradeNo:replacement.order_no});
  const e=fixture('real',{continue:ok(replacement),prepare:ok({
    order_no:replacement.order_no,signData:offer,signature:'signature',paySig:'paySig',mode:'short_series_goods',
  })});
  e.page.onLoad({});
  await e.page.continuePay();
  const body=e.request('certification/continue-pay').body;
  assert.equal(body.application_id,9);
  assert.equal(body.order_id,12);
  assert.equal(body.order_no,payment.order_no);
  assert.equal(e.request('virtualpay/prepare').body.order_no,replacement.order_no);
  assert.equal(e.wxPayments[0].signData,offer);
  assert.equal(e.request('virtualpay/confirm').body.order_no,replacement.order_no);
  assert.ok(e.requests.every(r=>r.timeout>0));
});

test('real client signer covers each request and closed, duplicate or malformed payments stay blocked',async()=>{
  const e=await apply({officialSigner:true});
  assert.equal(e.wxPayments.length,1);
  for(const req of e.requests){
    for(const key of ['token-signature','pass','sin','tm','md5-signature']){
      assert.equal(typeof req.header[key],'string',key);
    }
  }
  const duplicate=await apply({payError:{errCode:-15002,errMsg:'outTradeNo重复使用'}});
  assert.equal(duplicate.page.data.paymentBlocked,true);
  assert.match(duplicate.toasts.at(-1).title,/核对/);
  for(const status of ['payment_closed','cancelled','refunded','unrecognized']){
    const page=fixture();
    page.status={...pending,pending_order_status:status};
    page.page.onLoad({});
    await page.page.continuePay();
    assert.equal(page.wxPayments.length,0);
  }
});

test('historical application without an order resumes, while a delayed response from the old account is discarded',async()=>{
  let release;
  const e=fixture('real',{intercept(e,route,o){
    if(route==='certification/status' && !release){release=()=>o.success(ok(pending));return true}
  }});
  e.page.onLoad({});
  e.page.data.realName='sample';
  e.token='other-session';
  e.status={...pending,application_id:28,pending_order_id:0,pending_order_no:''};
  e.page.onShow();
  release();
  assert.equal(e.page.data.applicationId,28);
  assert.equal(e.page.data.realName,'');
  const pendingOnly=fixture();
  pendingOnly.status={...pending,pending_order_id:0,pending_order_no:''};
  pendingOnly.page.onLoad({});
  await pendingOnly.page.continuePay();
  assert.equal(pendingOnly.request('certification/continue-pay').body.application_id,9);
  assert.equal(pendingOnly.wxPayments.length,1);
});

test('an already submitted application does not use stale pending state while the cashier is open',async()=>{
  let release;
  const e=await apply({intercept(e,route,o){
    if(route==='virtualpay/prepare'){release=()=>o.success(review);return true}
  }});
  e.page.onShow();
  e.page.submit();
  release();
  await new Promise(resolve=>setImmediate(resolve));
  assert.equal(e.wxPayments.length,0);
  assert.equal(e.requests.filter(r=>r.route==='certification/apply').length,1);
  assert.equal(e.page.data.paymentBlocked,true);
});

test('a certification snapshot cannot authorize pay or block a fresh detail read',async()=>{
  const e=fixture('orderdetail',{order:{...order,status:'payment_review'}});
  e.page.getOpenerEventChannel=()=>({on(){}});
  e.page.getStoredOrderSnapshot=()=>({...order,id:12,canContinuePay:true});
  await e.page.onLoad({order_no:payment.order_no});
  assert.equal(e.page.data.loading,false);
  assert.ok(e.request('user/orders/12'));
  assert.equal(e.page.data.order.canContinuePay,false);
});

test('a late order response cannot restore account A or its payment controls under account B',async()=>{
  for(const name of ['orderdetail','ordermanagement']){
    let release;
    const e=fixture(name,{intercept(e,route,o){
      if(route==='user/orders' && e.token==='session-b'){o.success(ok({list:[],total:0}));return true}
      if(route.startsWith('user/orders') && e.token==='session-a'){
        release=()=>o.success(ok(route==='user/orders'?{list:[order],total:1}:order));
        return true;
      }
    }});
    const wait=name==='orderdetail'?e.page.loadOrderDetail(12):e.page.loadOrders(true);
    e.token='session-b';
    if(e.page.onShow)e.page.onShow();
    release();
    await wait;
    assert.equal(e.page.data.token,'session-b');
    assert.ok(!(e.page.data.order?.canContinuePay || e.page.data.orders?.length));
  }
});

test('callers cannot accept a success not bound to the original application and order',async()=>{
  for(const bad of [
    {...payment,order_no:'foreign',replaced_order_no:'another',need_payment:false,state:'PAID'},
    {...payment,application_id:77,need_payment:false,state:'PAID'},
    {...payment,order_no:'',need_payment:false,state:'PAID'},
    {...payment,order_no:payment.order_no,need_payment:false,state:'PENDING'},
  ]){
    const e=fixture('real',{continue:ok(bad)});
    e.page.onLoad({});
    await e.page.continuePay();
    assert.equal(e.wxPayments.length,0);
    assert.ok(!e.toasts.some(t=>t.icon==='success'));
  }
});

test('certification views show the actual frozen amount and never offer checkout for a manual review', t=>{
  const compiler=process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
  if(!fs.existsSync(compiler))return t.skip('需要微信 WXML 编译器');
  for(const name of ['real','orderdetail','ordermanagement']){
    const template='miniprogram/pages/'+name+'/'+name+'.wxml';
    const compiled=require('node:child_process').execFileSync(compiler,[template],{cwd:path.join(__dirname,'..'),encoding:'utf8'});
    const context={window:{},console};
    vm.runInNewContext(compiled,context);
    const row={...order,status:'payment_review',statusText:'支付待人工核对',certificationFee:'3.75',canContinuePay:false,canAction:true};
    const review=JSON.stringify(context.$gwx(template)({
      __profileAccessMounted:true,loading:false,order:row,orders:[row],paymentBlocked:true,
      applicationId:9,pendingAmountText:'3.75',stage:row.statusText,status:'pending_payment',
    }));
    assert.match(review,/3[.]75/);
    assert.match(review,/待人工核对/);
    assert.doesNotMatch(review,/继续支付|提交并支付|个人认证 2 元|企业认证 5 元/);
  }
});

test('a switched account cannot leave old identity fields or a locked submission on screen',async()=>{
  for(const hook of ['onLogin','onModal','onPayment']){
    const e=await apply({[hook](state){state.token='new-session'}});
    assert.equal(e.page.data.loading,false,hook);
    assert.equal(e.page.data.realName,'');
    assert.equal(e.page.data.idCardNo,'');
    assert.equal(e.page.data.canContinuePay,false);
    assert.ok(!e.request('virtualpay/confirm'));
  }
});

test('release JS for all certification entry points is compiled from the reviewed TypeScript',()=>{
  const ts=require('./report-runtime')('typescript');
  for(const name of ['pages/real/real','pages/ordermanagement/ordermanagement','pages/orderdetail/orderdetail','pages/Identityauthen/Identityauthen','pages/withdrawcenter/withdrawcenter','pages/my/my','utils/virtualpay']){
    const file=path.join(__dirname,'../miniprogram',name);
    const output=ts.transpileModule(fs.readFileSync(file+'.ts','utf8'),{compilerOptions:{
      target:ts.ScriptTarget.ES2020,module:ts.ModuleKind.CommonJS,alwaysStrict:true,esModuleInterop:true,experimentalDecorators:true,
    }}).outputText;
    assert.equal(fs.readFileSync(file+'.js','utf8').replaceAll('\r\n','\n'),output.replaceAll('\r\n','\n'),name);
  }
});

test('first quote and every resume wait for confirmation before preparing the signed order and fee',async()=>{
  const verifyModal=e=>{
    assert.equal(e.request('virtualpay/prepare'),undefined);
    assert.match(e.modals.at(-1).content,/企业认证费 3\.75 元/);
    assert.equal(e.modals.at(-1).confirmText,'确认支付');
  };
  const {order_id,...firstQuote}=payment;
  const first=await apply({apply:ok(firstQuote),onModal:verifyModal});
  const restored=fixture('real',{onModal:verifyModal});
  restored.page.onLoad({});
  await restored.page.continuePay();
  for(const e of [first,restored]){
    const prepared=e.request('virtualpay/prepare');
    assert.equal(prepared.body.order_no,payment.order_no);
    assert.equal(prepared.body.amount_fen,payment.amount_fen);
    assert.equal(prepared.body.product_id,payment.product_id);
    assert.equal(prepared.body.application_id,payment.application_id);
    assert.equal(prepared.body.code,'login-code');
    assert.equal(e.modals.length,1);
    assert.equal(e.wxPayments.length,1);
  }
  const cancelled=await apply({confirm:false,intercept(e,r){if(r==='certification/apply')e.status=pending}});
  assert.equal(cancelled.request('virtualpay/prepare'),undefined);
  assert.equal(cancelled.page.data.canContinuePay,true);
  await cancelled.page.continuePay();
  assert.equal(cancelled.request('certification/continue-pay').body.order_no,payment.order_no);
  assert.equal(cancelled.requests.filter(r=>r.route==='certification/apply').length,1);
  assert.equal(cancelled.wxPayments.length,0);
});

test('unverified historical approvals require customer service, never a new application or checkout',async()=>{
  for(const stage of ['历史认证资料需联系客服核对','']){
    const e=fixture();
    e.status={status:'verification_required',application_id:9,stage,can_withdraw:false};
    e.page.onLoad({});
    assert.equal(e.page.data.paymentBlocked,true);
    assert.match(e.page.data.stage,/客服/);
    assert.equal(e.page.data.canWithdraw,false);
    Object.assign(e.page.data,{realName:'示例',idCardNo:'sample'});
    await e.page.submit();
    assert.equal(e.requests.length,1);
    assert.equal(e.wxPayments.length,0);
  }
});

test('payer conflicts and ambiguous old orders require explicit support instructions and no further checkout',async()=>{
  for(const outcome of [await apply({prepare:review}),await apply({receipt:review}),await apply({apply:review})]){
    assert.match(outcome.page.data.stage,/客服/);
    assert.match(outcome.toasts.at(-1).title,/客服/);
    assert.equal(outcome.page.data.paymentBlocked,true);
    const calls=outcome.requests.length;
    await outcome.page.continuePay();
    await outcome.page.submit();
    assert.equal(outcome.requests.length,calls);
  }
  for(const name of ['orderdetail','ordermanagement']){
    const e=fixture(name,{continue:review});
    if(name==='orderdetail'){
      await e.page.loadOrderDetail(12);
      await e.page.continuePay();
    }else{
      await e.page.loadOrders(true);
      await e.page.onContinueCertificationPay({currentTarget:{dataset:{id:12,orderNo:payment.order_no}}});
    }
    assert.match(e.toasts.at(-1).title,/客服/);
    assert.equal(e.wxPayments.length,0);
  }
});

test('unknown checkout callbacks and nonterminal server states cannot authorize a second payment',async()=>{
  for(const payError of [{errCode:-5},{errMsg:'requestVirtualPayment:fail timeout'},{errCode:-15003}]){
    const e=await apply({payError,intercept(e,r){if(r==='certification/apply')e.status=pending}});
    assert.equal(e.page.data.paymentBlocked,true);
    assert.match(e.page.data.stage,/待确认/);
    await e.page.continuePay();
    assert.equal(e.wxPayments.length,1);
    assert.equal(e.request('certification/continue-pay'),undefined);
  }
  for(const state of ['PAYING','PENDING','UNKNOWN','PAID']){
    const e=fixture('real',{continue:ok({...payment,state})});
    e.page.onLoad({});
    await e.page.continuePay();
    assert.equal(e.wxPayments.length,0,state);
    assert.equal(e.request('virtualpay/prepare'),undefined);
    assert.ok(!e.toasts.some(t=>t.icon==='success'));
  }
});

test('a paid response cannot silently substitute a different amount, product, or previous order',async()=>{
  for(const changed of [{amount_fen:376},{product_id:'cert_designer'},{order_id:undefined},
    {order_no:'new',replaced_order_no:payment.order_no}]){
    const e=fixture('real',{continue:ok({...payment,...changed,state:'PAID',need_payment:false})});
    e.page.onLoad({});
    await e.page.continuePay();
    assert.equal(e.wxPayments.length,0);
    assert.ok(!e.toasts.some(t=>t.icon==='success'));
  }
});

const frozen = {
  status:'refund_review', application_id:9, cert_type:'enterprise', identity_type:'企业主',
  has_refund_review:true, refund_application_id:9, refund_cert_type:'enterprise', refund_identity_type:'企业主',
  stage:'退款待复核', can_withdraw:false,
};
const eligible = {
  ...frozen, status:'approved', application_id:23, cert_type:'designer', identity_type:'设计师',
  stage:'已通过', can_withdraw:true,
};

test('a refunded certification never returns to checkout, while another approval retains eligibility',async()=>{
  for(const status of [frozen,eligible]){
    const e=fixture();
    e.status={...status,can_continue_pay:true};
    e.page.onLoad({});
    assert.equal(e.page.data.canWithdraw,status.can_withdraw);
    assert.equal(e.page.data.canContinuePay,false);
    assert.match(e.page.data.reviewNotice,/退款.*资格.*冻结.*人工复核.*客服/);
    assert.match(e.page.data.reviewNotice,/9/);
    Object.assign(e.page.data,{realName:'示例',idCardNo:'sample'});
    await e.page.submit();
    await e.page.continuePay();
    assert.equal(e.requests.length,1);
    assert.equal(e.wxPayments.length,0);
  }
  const independent=fixture();
  independent.status={...frozen,...pending,refund_application_id:42,refund_cert_type:'designer'};
  independent.page.onLoad({});
  assert.equal(independent.page.data.canContinuePay,true);
  await independent.page.continuePay();
  assert.equal(independent.wxPayments.length,1);
});

test('identity and profile distinguish a refunded role from another approved one, including contractors',async()=>{
  for(const status of [frozen,eligible]){
    const e=fixture('Identityauthen');
    e.status=status;
    e.page.loadCertificationStatus();
    assert.equal(e.page.data.canWithdraw,status.can_withdraw);
    assert.equal(e.page.data.companyStatusText,'退款待复核');
    assert.equal(e.page.data.designerStatusText,status.can_withdraw?'已认证':'未认证');
    assert.match(e.page.data.reviewNotice,/退款.*客服/);
    const my=fixture('my');
    my.status=status;
    await my.page.loadCertificationStatus(true);
    assert.equal(my.page.data.isApprovedDesigner,status.can_withdraw);
    assert.equal(my.page.data.serviceMenuItems.find(x=>x.action==='identity').meta,status.can_withdraw?'已通过':'退款待复核');
  }
  const contractor=fixture('Identityauthen');
  contractor.status={...eligible,refund_cert_type:'designer',refund_identity_type:'施工队'};
  contractor.page.loadCertificationStatus();
  assert.equal(contractor.page.data.designerStatusText,'已认证');
  assert.equal(contractor.page.data.contractorStatusText,'退款待复核');
});

test('withdrawal uses the actual surviving eligibility without reopening the retired payment path',async()=>{
  for(const status of [frozen,eligible,{status:'verification_required',can_withdraw:false}]){
    const e=fixture('withdrawcenter');
    e.status=status;
    await e.page.initIdentityStatus();
    assert.equal(e.page.data.canWithdraw,status.can_withdraw);
    assert.match(e.page.data.reviewNotice,/客服/);
    e.page.onWithdraw();
    assert.match(e.modals.at(-1).title,/维护/);
    assert.equal(e.requests.length,1);
  }
});

test('identity and withdrawal discard a delayed approval that predates a refund decision',async()=>{
  for(const name of ['Identityauthen','withdrawcenter']){
    let release;
    const e=fixture(name,{intercept(e,r,o){
      if(r==='certification/status'&&!release){
        release=()=>o.success(ok({...eligible,has_refund_review:false}));return true;
      }
    }});
    const reload=()=>name==='Identityauthen'?e.page.loadCertificationStatus():e.page.initIdentityStatus();
    const first=reload();
    e.status=frozen;
    await reload();
    release();
    await first;
    assert.equal(e.page.data.canWithdraw,false,name);
    assert.match(e.page.data.reviewNotice,/退款/);
  }
});

test('refunded order rows show the refund result without treating the entire account as frozen',async()=>{
  for(const name of ['orderdetail','ordermanagement']){
    const e=fixture(name,{order:{...order,status:'refunded'}});
    if(name==='orderdetail')await e.page.loadOrderDetail(12);
    else await e.page.loadOrders(true);
    const row=e.page.data.order || e.page.data.orders[0];
    assert.equal(row.canContinuePay,false);
    assert.match(row.statusText,/已退款/);
  }
});

test('expired consent keeps the refresh and upgrade instructions without treating it as a paid order',async()=>{
  const consent={statusCode:409,data:{code:409,msg:'请刷新或升级小程序后重新确认费用',data:{state:'REVIEW',reason:'consent_required'}}};
  const e=await apply({prepare:consent});
  assert.equal(e.wxPayments.length,0);
  assert.match(e.page.data.stage,/刷新.*升级.*确认/);
  assert.ok(!e.toasts.some(t=>t.icon==='success'));
  assert.equal(e.page.data.canContinuePay,false);
});

test('rendered refunded and unverified records provide support without allowing another charge', t=>{
  const compiler=process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
  if(!fs.existsSync(compiler))return t.skip('需要微信 WXML 编译器');
  for(const name of ['real','Identityauthen','withdrawcenter']){
    const template='miniprogram/pages/'+name+'/'+name+'.wxml';
    const compiled=require('node:child_process').execFileSync(compiler,[template],{cwd:path.join(__dirname,'..'),encoding:'utf8'});
    const context={window:{},console};
    vm.runInNewContext(compiled,context);
    const review=JSON.stringify(context.$gwx(template)({
      __profileAccessMounted:true,loading:false,reviewNotice:'退款记录需联系客服',paymentBlocked:true,
      canWithdraw:false,applicationId:9,status:'refund_review',canContinuePay:false,stage:'退款待复核',
    }));
    assert.match(review,/退款记录需联系客服/);
    assert.doesNotMatch(review,/继续支付|提交核验并确认费用|立即提现|提现资格已开通/);
    if(name==='real') {
      assert.match(review,/联系客服/);
      assert.match(readWxml('miniprogram/pages/real/real.wxml'),/bindtap="onContactService"/);
      assert.doesNotMatch(readWxml('miniprogram/pages/real/real.wxml'),/open-type="contact"/);
    }
  }
});

function readWxml(relativePath) {
  return fs.readFileSync(path.join(__dirname, '..', relativePath), 'utf8');
}

const unverified = {status:'verification_required',application_id:9,cert_type:'designer',can_withdraw:false};
const resolved = {...frozen,status:'refund_resolved',stage:'退款复核已结案',has_refund_review:false};
test('reverification sends only signed application ID and affirmative consent, then rereads the original qualification',async()=>{
  let release;
  const e=fixture('real',{officialSigner:true,intercept(e,r,o){
    if(r==='certification/reverify'){
      release=()=>o.success(ok({application_id:9,status:'approved'}));
      return true;
    }
  }});
  e.status=unverified;
  e.page.onLoad({});
  Object.assign(e.page.data,{realName:'应忽略修改姓名',idCardNo:'should-not-be-sent',companyName:'忽略新主体'});
  assert.equal(e.page.data.canReverify,true);
  e.page.reverify();
  e.page.reverify();
  await new Promise(resolve=>setImmediate(resolve));
  assert.equal(e.modals.length,1);
  assert.match(e.modals[0].content,/原.*材料/);
  assert.match(e.modals[0].content,/无需.*付|不.*收.*费/);
  assert.equal(e.modals[0].confirmText,'同意核验');
  const request=e.request('certification/reverify');
  assert.deepEqual({...request.body},{application_id:9,consent:true});
  assert.ok(request.timeout>0);
  for(const key of ['token-signature','pass','sin','tm','md5-signature'])assert.equal(typeof request.header[key],'string');
  assert.equal(e.page.data.loading,true);
  e.status={...unverified,status:'approved',can_withdraw:true};
  release();
  await new Promise(resolve=>setImmediate(resolve));
  assert.deepEqual(e.requests.map(x=>x.route),['certification/status','certification/reverify','certification/status']);
  assert.equal(e.page.data.status,'approved');
  assert.equal(e.page.data.canReverify,false);
  assert.equal(e.page.data.canWithdraw,true);
  assert.equal(e.page.data.loading,false);
  assert.equal(e.wxPayments.length,0);
});

test('cancel, an account switch, refund and unrelated status cannot authorize historical verification',async()=>{
  for(const [status,options] of [
    [unverified,{confirm:false}],[unverified,{onModal(e){e.token='another';e.status={status:''}}}],
    [frozen,{}],[resolved,{}],[eligible,{}],[pending,{}],
    [{...unverified,application_id:0},{}],[{...unverified,has_refund_review:true,refund_application_id:9},{}],
  ]){
    const e=fixture('real',options);
    e.status=status;
    e.page.onLoad({});
    await e.page.reverify();
    assert.equal(e.request('certification/reverify'),undefined);
    assert.equal(e.page.data.loading,false);
    assert.equal(e.wxPayments.length,0);
  }
});

test('a failed or late reverification never claims success, unlocks eligibility or requests payment',async()=>{
  for(const mode of ['network','conflict','switch']){
    const e=fixture('real',{intercept(e,r,o){
      if(r!=='certification/reverify')return;
      if(mode==='switch'){
        e.token='another';e.status={status:''};
        o.success(ok({application_id:9,status:'approved'}));
      }else if(mode==='network')o.fail({errMsg:'timeout'});
      else {e.status=frozen;o.success(review)}
      return true;
    }});
    e.status=unverified;
    e.page.onLoad({});
    await e.page.reverify();
    await new Promise(resolve=>setImmediate(resolve));
    assert.equal(e.page.data.canWithdraw,false);
    assert.equal(e.page.data.loading,false);
    assert.equal(e.wxPayments.length,0);
    assert.ok(!e.toasts.some(x=>x.icon==='success'));
    assert.ok(e.requests.every(r=>['certification/status','certification/reverify'].includes(r.route)));
    if(mode==='conflict')assert.equal(e.page.data.status,'refund_review');
  }
});

test('resolved refund keeps the old role frozen and only a deliberate new application can initiate another order',async()=>{
  const e=fixture('real',{confirm:false,apply:ok({...payment,application_id:96,order_no:'fresh'})});
  e.status=resolved;
  e.page.onLoad({tab:'enterprise'});
  assert.match(e.page.data.reviewNotice,/结案.*资格.*冻结.*新申请/);
  assert.equal(e.page.data.canReverify,false);
  assert.equal(e.page.data.paymentBlocked,false);
  assert.equal(e.page.data.canContinuePay,false);
  assert.equal(e.page.data.canWithdraw,false);
  assert.equal(e.requests.length,1);
  Object.assign(e.page.data,{realName:'示例',idCardNo:'sample',companyName:'示例企业',creditCode:'subject',legalPerson:'负责人'});
  await e.page.submit();
  await new Promise(resolve=>setImmediate(resolve));
  assert.equal(e.request('certification/apply').body.application_id,undefined);
  assert.equal(e.request('certification/continue-pay'),undefined);
  assert.equal(e.wxPayments.length,0);
  for(const name of ['Identityauthen','my','withdrawcenter']){
    const page=fixture(name);
    page.status=resolved;
    if(name==='withdrawcenter')await page.page.initIdentityStatus();
    else await page.page.loadCertificationStatus(true);
    if(name==='my'){
      assert.equal(page.page.data.isApprovedDesigner,false);
      assert.equal(page.page.data.serviceMenuItems.find(x=>x.action==='identity').meta,'退款已结案');
    }else{
      assert.match(page.page.data.reviewNotice,/结案.*资格.*冻结/);
      assert.equal(page.page.data.canWithdraw,false);
      if(name==='Identityauthen')assert.equal(page.page.data.companyStatusText,'退款已结案');
    }
  }
});

test('the live WXML offers a distinct no-charge recheck only for the eligible historical application',t=>{
  const compiler=process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
  if(!fs.existsSync(compiler))return t.skip('需要微信 WXML 编译器');
  const template='miniprogram/pages/real/real.wxml';
  const compiled=require('node:child_process').execFileSync(compiler,[template],{cwd:path.join(__dirname,'..'),encoding:'utf8'});
  const context={window:{},console};
  vm.runInNewContext(compiled,context);
  for(const status of [unverified,frozen,resolved]){
    const e=fixture();
    e.status=status;
    e.page.onLoad({});
    const tree=JSON.stringify(context.$gwx(template)({...e.page.data,__profileAccessMounted:true}));
    if(status===unverified){
      assert.match(tree,/重新核验/);
      assert.match(tree,/无需.*付|不.*收.*费/);
      assert.doesNotMatch(tree,/提交核验并确认费用|继续支付/);
    }else{
      assert.doesNotMatch(tree,/重新核验|继续支付/);
      if(status===resolved)assert.match(tree,/提交核验并确认费用/);
      else assert.doesNotMatch(tree,/提交核验并确认费用/);
    }
  }
});


test('designer access survives newer enterprise approval and still requires a separate grant for publishing',async()=>{
  const e=fixture('my');
  const tap=action=>e.page.onWorkbenchMenuTap({currentTarget:{dataset:{action}}});
  e.page.data.hasLoginToken=true;
  e.status={status:'approved',cert_type:'enterprise',identity_type:'企业主',can_use_designer:true};
  await e.page.loadCertificationStatus(true);
  e.page.refreshWorkbenchMenuItems();
  assert.equal(e.page.data.certType,'enterprise');
  assert.equal(e.page.data.isApprovedDesigner,true);
  tap('aiVideoStudio');
  tap('publish');
  assert.deepEqual(e.navigations,['/pages/aivideostudio/index']);
  assert.equal(e.toasts.at(-1).title,'当前账号无内容创作权限');
  e.page.refreshWorkbenchMenuItems({hasContentWorkbenchAccess:true});
  tap('publish');
  assert.deepEqual(e.navigations,['/pages/aivideostudio/index','/pages/release/release']);
  for(const flag of [false,'false',1,null]){
    e.status={...eligible,can_use_designer:flag};
    await e.page.loadCertificationStatus(true);
    e.page.refreshWorkbenchMenuItems();
    assert.equal(e.page.data.isApprovedDesigner,false);
    tap('aiVideoStudio');
    tap('publish');
    assert.equal(e.navigations.length,2);
  }
  e.status=eligible; // legacy server response without the extra capability
  await e.page.loadCertificationStatus(true);
  assert.equal(e.page.data.isApprovedDesigner,true);
  e.status={...frozen,can_use_designer:true};
  await e.page.loadCertificationStatus(true);
  assert.equal(e.page.data.isApprovedDesigner,false);
});

test('企业为主证时单独显示仍然有效的设计师资格，不能用字符串或提现权限补资格', () => {
  for (const flag of [true, false, 'true', 1, undefined]) {
    const e = fixture('Identityauthen');
    e.status = { status: 'approved', cert_type: 'enterprise', identity_type: '企业主',
      can_use_designer: flag, can_withdraw: true };
    e.page.loadCertificationStatus();
    assert.equal(e.page.data.companyStatusText, '已认证');
    assert.equal(e.page.data.designerStatusText, flag === true ? '已认证' : '未认证');
    assert.equal(e.page.data.contractorStatusText, '未认证');
  }
});

test('个人其他身份明确无设计师权限时不能显示已认证，旧响应仍兼容', () => {
  for (const capability of [false, null, 'true', 1]) {
    const e = fixture('Identityauthen');
    e.status = { status: 'approved', cert_type: 'designer', identity_type: '其他',
      can_use_designer: capability, can_withdraw: true };
    e.page.loadCertificationStatus();
    assert.equal(e.page.data.designerStatusText, '未认证');
  }
  const e = fixture('Identityauthen');
  e.status = { ...frozen, can_use_designer: true };
  e.page.loadCertificationStatus();
  assert.notEqual(e.page.data.designerStatusText, '已认证');
  e.status = { status: 'approved', cert_type: 'designer', identity_type: '设计师' };
  e.page.loadCertificationStatus();
  assert.equal(e.page.data.designerStatusText, '已认证');
});
