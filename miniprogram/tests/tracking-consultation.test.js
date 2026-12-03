'use strict';
const test=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
const root=path.join(__dirname,'../miniprogram');
function loadHeaders({consent=true,enabled=true,context={entry_token:'opaque'},broken=false}={}) {
 const module={exports:{}};
 vm.runInNewContext(fs.readFileSync(path.join(root,'utils/tracking/consultation.js'),'utf8'),{module,require(){if(broken)throw Error('analytics');return {consented:()=>consent,getSDK:()=>({diagnostics:()=>({enabled}),context:()=>context,validReaderConsultationToken:token=>!!token&&token===context?.entry_token})};}});
 return module.exports;
}
test('consultation analytics header is limited to the explicit business command',()=>{
 const helper=loadHeaders(),original={Authorization:'signed'};
 const out=helper.optionalConsultationHeaders(helper.REQUEST_PATH,original);
 assert.equal(out['X-Tracking-Token'],'opaque');assert.equal(out.Authorization,'signed');assert.deepEqual(original,{Authorization:'signed'});
 for(const url of ['/api/v1/miniprogram/customer-service/leads','/api/v1/miniprogram/customer-service/events','/api/v1/miniprogram/customer-service/events/anonymous'])assert.equal(helper.optionalConsultationHeaders(url,original),original);
});
test('a reader consultation can use only the exact entry passed from the open work', () => {
 const h = loadHeaders({context:{entry_token:'entry-a'}});
 const headers = {signed:'ok'};
 for(const readerToken of ['', 'entry-b']) {
   assert.equal(h.optionalConsultationHeaders(h.REQUEST_PATH,headers,readerToken), headers);
 }
 assert.equal(h.optionalConsultationHeaders(h.REQUEST_PATH,headers,'entry-a')['X-Tracking-Token'], 'entry-a');
});
for(const options of [{consent:false},{enabled:false},{context:null},{broken:true}])test('missing or failed analytics leaves business headers untouched '+JSON.stringify(options),()=>{const h=loadHeaders(options),headers={signed:'ok'};assert.equal(h.optionalConsultationHeaders(h.REQUEST_PATH,headers),headers);});
function pageHarness(openChat=async()=>({opened:false})){
 let definition;const requests=[],toasts=[];const dependencies=new Proxy({generateRequestParams:()=>({sign:'ok'}),paramsToHeaders:()=>({signed:'ok'}),getCachedDeviceFingerprint:()=>'',blockUnsafeText:()=>false,openEnterpriseCustomerServiceChat:openChat},{get:(target,key)=>target[key]||(()=>{})});
 const helper=loadHeaders();const ctx={exports:{},require:n=>n.endsWith('tracking/consultation')?helper:dependencies,Page:d=>definition=d,wx:{getStorageSync:()=> 'signed-account',request:o=>{requests.push(o);o.success({statusCode:200,data:{code:0,data:{id:73}}});},showToast:o=>toasts.push(o.title)},console,Date,Math,Set,Promise,setTimeout,clearTimeout};
 vm.runInNewContext(fs.readFileSync(path.join(root,'pages/customerservice/customerservice.js'),'utf8'),ctx);
 const p={...definition,data:{...definition.data,demandForm:{},consultationPlan:{}},buildCompleteDemandText:()=> 'test',setData(v){Object.assign(this.data,v);}};
 return {p,requests,toasts,wx:ctx.wx};
}

test('published content consultation keeps only the stable content reference',async()=>{
 let readerDefinition,navigated='';
 vm.runInNewContext(fs.readFileSync(path.join(root,'pages/contentreader/contentreader.js'),'utf8'),{
  Page:d=>readerDefinition=d,
  require:n=>n.includes('tracking/index')?{emit(){}}:{},
  wx:{navigateTo:o=>{navigated=o.url;}},
  encodeURIComponent,
 });
 readerDefinition.openGuide.call({
  options:{content_id:'content-0001',content_version:'7',st:'share-secret',visitor_key:'visitor-secret'},
  data:{contentReady:true,content:{title:'public title',body:'private body'}},
 });
 assert.equal(navigated,'/pages/customerservice/customerservice?source=content_reader&content_id=content-0001&content_version=7');
 assert.doesNotMatch(navigated,/share|visitor|private|title|body|st=/);

 const h=pageHarness();
 h.p.recordEvent=()=>{};h.p.resetSilenceTimers=()=>{};
 h.p.onLoad({source:'content_reader',content_id:'content-0001',content_version:'7',st:'share-secret',visitor_key:'visitor-secret'});
 assert.equal(h.p.data.consultationPlan.contentRef.contentId,'content-0001');
 assert.equal(h.p.data.consultationPlan.contentRef.version,7);
 await h.p.createLead('handoff_human',{silent:true});
 const plan=h.requests[0].data.payload.consultation_plan;
 assert.deepEqual(JSON.parse(JSON.stringify(plan.contentRef)),{contentId:'content-0001',version:7});
 assert.equal(JSON.stringify(h.requests[0].data).includes('share-secret'),false);
 assert.equal(JSON.stringify(h.requests[0].data).includes('visitor-secret'),false);
});
test('actual page routes only explicit human request to consultation endpoint',async()=>{
 const h=pageHarness();for(const reason of ['structured_requirement','generate_click','handoff_human'])await h.p.createLead(reason,{silent:true});
 assert.equal(h.requests.length,3);
 for(const req of h.requests.slice(0,2)){assert.ok(req.url.endsWith('/customer-service/leads'));assert.equal(req.header['X-Tracking-Token'],undefined);}
 assert.ok(h.requests[2].url.endsWith('/customer-service/consultation-requests/with-contact-method'));assert.equal(h.requests[2].header['X-Tracking-Token'],'opaque');assert.equal(h.requests[2].header.signed,'ok');
 assert.equal(Object.keys(h.requests[2].header).sort().join(','),'Content-Type,X-Tracking-Token,signed');
});

test('human handoff asks before reusing the bound phone and exposes withdrawal',()=>{
 const source=fs.readFileSync(path.join(root,'pages/customerservice/customerservice.ts'),'utf8');
 const template=fs.readFileSync(path.join(root,'pages/customerservice/customerservice.wxml'),'utf8');
 assert.match(source,/ensureBusinessContactConsent/);
 assert.doesNotMatch(source,/contact_phone_consent:/);
 assert.match(source,/contact-consent/);
 assert.match(source,/withdrawBusinessContactConsent/);
 assert.match(source,/提交需求，仅在线咨询/);
 assert.match(template,/bindtap="withdrawBusinessContactConsent"/);
});

test('actual handoff does not claim request saved when business submit fails',async()=>{
 for(const saved of [true,false]){const h=pageHarness();h.wx.showActionSheet=o=>o.success({tapIndex:0});h.p.touchFlow=()=>{};h.p.recordEvent=()=>{};h.p.createLead=async()=>{if(!saved){const e=new Error('missing route');e.statusCode=404;throw e;}return{id:73};};await h.p.handoffHuman();assert.equal(h.toasts.length,1);assert.match(h.toasts[0],saved?/已为你记录需求/:/请求暂未保存/);}
});

test('cancelling a consultation creates no request even with a prior phone grant', async () => {
 const h = pageHarness();
 h.p.data.contactPhoneConsent = true;
 h.p.touchFlow = () => {};
 const events = [];
 h.p.recordEvent = name => events.push(name);
 h.wx.showActionSheet = options => options.fail({errMsg:'showActionSheet:fail cancel'});
 await h.p.handoffHuman();
 assert.deepEqual(h.requests, []);
 assert.deepEqual(events, []);
 assert.deepEqual(h.toasts, []);
});

test('online consultation is explicit and carries no guessed house requirements', async () => {
 const h = pageHarness();
 h.p.data.contactPhoneConsent = true;
 h.p.data.source = 'content_reader';
 h.p.data.consultationPlan = {contentRef:{contentId:'content-0001',version:7}};
 h.p.data.inputText = '';
 h.p.buildCompleteDemandText = () => '';
 h.p.touchFlow = h.p.recordEvent = () => {};
 h.wx.showActionSheet = o => o.success({tapIndex:0});
 await h.p.handoffHuman();
 assert.equal(h.requests.length, 1);
 const request = h.requests[0];
 assert.ok(request.url.endsWith('/consultation-requests/with-contact-method'));
 assert.equal(request.data.contact_method, 'online');
 assert.equal(request.data.demand_summary, '咨询当前作品');
 assert.equal(request.data.phone, undefined);
});

test('an old server without explicit contact choices cannot accidentally process an online request', async () => {
 const h=pageHarness();
 const legacyWrites=[];
 h.p.touchFlow=h.p.recordEvent=()=>{};
 h.wx.showActionSheet=o=>o.success({tapIndex:0});
 h.wx.request=o=>{
  if(o.url.endsWith('/consultation-requests') || o.url.endsWith('/leads')) {
   legacyWrites.push(o);
   o.success({statusCode:200,data:{code:0,data:{id:73}}});
  } else {
   o.success({statusCode:404,data:{}});
  }
 };
 await h.p.handoffHuman();
 assert.deepEqual(legacyWrites,[]);
 assert.match(h.toasts.join(' '),/请求暂未保存/);
});

test('switching account while choosing a consultation method abandons the old request', async () => {
 const h = pageHarness();
 h.p.touchFlow = h.p.recordEvent = () => {};
 let token = 'first-account';
 h.wx.getStorageSync = () => token;
 h.wx.showActionSheet = o => { token = 'second-account'; o.success({tapIndex:0}); };
 await h.p.handoffHuman();
 assert.equal(h.requests.length, 0);
});

test('a reader can only attach the entry supplied for this consultation and version', async () => {
 for (const [version,token,want] of [[7,'opaque','opaque'],[6,'opaque',undefined],[7,'old-entry',undefined]]) {
  const h=pageHarness();
  h.p.getOpenerEventChannel=()=>({on(name, receive) {
    assert.equal(name,'readerConsultationEntry');
    receive({contentId:'content-0001', version, entryToken:token});
  }});
  h.p.recordEvent=h.p.resetSilenceTimers=()=>{};
  h.p.onLoad({source:'content_reader',content_id:'content-0001',content_version:'7'});
  await h.p.createLead('handoff_human',{silent:true,contactMethod:'online'});
  assert.equal(h.requests[0].header['X-Tracking-Token'],want);
  assert.equal(JSON.stringify(h.requests[0].data).includes(token),false);
 }
});

test('a changed account cannot view or submit the previous consultation after returning', async () => {
 const h=pageHarness(), redirects=[];
 let token='account-a';
 h.wx.getStorageSync=key=>key==='token'?token:{};
 h.wx.redirectTo=o=>redirects.push(o.url);
 h.wx.showActionSheet=o=>o.success({tapIndex:0});
 h.p.recordEvent=h.p.resetSilenceTimers=()=>{};
 h.p.onLoad({source:'content_reader',content_id:'content-0001',content_version:'7'});
 const oldSession=h.p.data.sessionNo;
 h.p.setData({inputText:'private draft',contactPhoneConsent:true});
 h.p.onHide();
 h.p.onShow();
 assert.equal(h.p.data.inputText,'private draft');
 assert.equal(h.p.data.sessionNo,oldSession);
 assert.deepEqual(redirects,[]);
 token='account-b';
 h.p.onShow();
 await h.p.handoffHuman();
 await h.p.createLead('structured_requirement',{silent:true});
 assert.deepEqual(redirects,['/pages/customerservice/customerservice']);
 assert.equal(h.p.data.inputText,'');
 assert.equal(h.p.data.sessionNo,'');
 assert.equal(h.p.data.contactPhoneConsent,false);
 assert.equal(h.requests.filter(r=>r.method==='POST').length,0);
});

test('a failed callback request is disclosed even when enterprise chat is available', async () => {
 let opened=0;
 const h=pageHarness(async()=>{opened++;return {opened:true};});
 h.p.touchFlow=h.p.recordEvent=()=>{};
 h.p.data.contactPhoneConsent=true;
 h.p.createLead=async()=>{throw Object.assign(new Error('work withdrawn'),{statusCode:400});};
 h.wx.showActionSheet=o=>o.success({tapIndex:1});
 const dialogs=[];
 h.wx.showModal=o=>{dialogs.push(o);o.success({confirm:false,cancel:true});};
 await h.p.handoffHuman();
 assert.match(dialogs.map(o=>o.title+' '+o.content).join(' '),/回电请求未保存/);
 assert.equal(opened,0);
});

test('losing the receipt after submission reports uncertain delivery', async () => {
 const h=pageHarness();
 h.p.touchFlow=h.p.recordEvent=()=>{};
 h.p.createLead=async()=>{throw new Error('response lost');};
 h.wx.showActionSheet=o=>o.success({tapIndex:0});
 await h.p.handoffHuman();
 assert.match(h.toasts.join(' '),/暂未收到提交确认/);
});

test('a foreground account change cannot take an old task or draft into a new page', () => {
 for (const action of ['onPlanCardTap','goGenerate']) {
  const h=pageHarness(), urls=[];
  let token='account-a';
  h.wx.getStorageSync=key=>key==='token'?token:{};
  h.wx.navigateTo=o=>urls.push(o.url);
  h.wx.redirectTo=o=>urls.push(o.url);
  h.p.recordEvent=h.p.resetSilenceTimers=()=>{};
  h.p.onLoad({task_no:'previous-private-task',prompt:'previous-private-draft'});
  token='account-b';
  h.p[action]();
  assert.deepEqual(urls,['/pages/customerservice/customerservice']);
 }
});

test('reader proof may arrive later for this consultation, and the listener closes on unload', async () => {
 const h=pageHarness(), emitted=[];
 let listener;
 h.p.getOpenerEventChannel=()=>({
  on:(name,fn)=>{listener=fn;},
  off:(name,fn)=>{assert.equal(fn,listener);},
  emit:name=>emitted.push(name),
 });
 h.p.recordEvent=h.p.resetSilenceTimers=()=>{};
 h.p.onLoad({source:'content_reader',content_id:'content-0001',content_version:'7'});
 listener({contentId:'content-0001',version:7});
 listener({contentId:'another-0001',version:7,entryToken:'opaque'});
 assert.equal(h.p.readerEntryToken,'');
 listener({contentId:'content-0001',version:7,entryToken:'opaque'});
 await h.p.createLead('handoff_human',{silent:true,contactMethod:'online'});
 assert.equal(h.requests[0].header['X-Tracking-Token'],'opaque');
 h.p.onUnload();
 listener({contentId:'content-0001',version:7,entryToken:'opaque'});
 assert.equal(h.p.readerEntryToken,'');
 assert.deepEqual(emitted,['readerConsultationClosed']);
});

test('declining the phone authorization cancels submission and another tap can retry online', async () => {
 const h=pageHarness();
 h.p.touchFlow=h.p.recordEvent=()=>{};
 h.wx.showActionSheet=o=>o.success({tapIndex:1});
 h.wx.showModal=o=>o.success({confirm:false,cancel:true});
 await h.p.handoffHuman();
 assert.equal(h.requests.length,0);
 h.wx.showActionSheet=o=>o.success({tapIndex:0});
 await h.p.handoffHuman();
 assert.equal(h.requests.length,1);
 assert.equal(h.requests[0].data.contact_method,'online');
});

test('volunteering a callback number is separate from authorizing the account phone', async () => {
 for (const [input, shouldSubmit] of [[' 13800000001 ',true],['not a phone',false],['',false]]) {
  const h=pageHarness();
  h.p.touchFlow=h.p.recordEvent=()=>{};
  h.wx.showActionSheet=o=>o.success({tapIndex:2});
  h.wx.showModal=o=>o.success({confirm:true,content:input});
  await h.p.handoffHuman();
  assert.equal(h.requests.length,shouldSubmit?1:0);
  if (shouldSubmit) {
    assert.equal(h.requests[0].data.phone,input.trim());
    assert.equal(h.requests[0].data.contact_method,'provided_phone');
    assert.equal(JSON.stringify(h.requests[0].data.payload).includes(input.trim()),false);
  }
 }
});
