const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const b = require('../miniprogram/utils/templateBudget');
const estimate = require('../miniprogram/utils/buildingEstimate');
const tracking = require('../miniprogram/utils/tracking/consultation');
const unifiedPath = '/api/v1/miniprogram/customer-service/requests';
const detail = {
  id:987,name:'新中式合院',images:['https://test.local/main.jpg','https://test.local/second.jpg'],
  budget_reference:{version:2, rates:{},master:{id:'a',name:'三层',footprintArea:142,buildingArea:380,
    floorCount:3,basementType:'全地下室',roofType:'坡屋顶',facadeStyle:'真石漆',windowStandard:'标准型'}},
};
function fixture(t,{noPrice=false,adjusted=false,orphan=false,cancel=false}={}) {
  let p, nav;
  const sent=[], timers=[], events={}, store={token:'one',userInfo:{id:7,token:'one'}};
  const wx=global.wx={
    getStorageSync:k=>store[k],navigateTo:o=>{nav=o},hideShareMenu(){},showToast(){},showModal(){},
    showActionSheet(o){cancel?o.fail():o.success({tapIndex:0})},redirectTo(){},
  };
  t.after(()=>{ delete global.wx });
  const channel={once(k,f){events[k]=f},emit(k,v){events[k]?.(v)}};
  const context=b.templateSource(noPrice?{...detail,budget_reference:null}:detail,1);
  const input=adjusted?{...b.referenceInput(context),buildingArea:400,footprintArea:150,windowStandard:'品质型'}:undefined;
  b.consultTemplate(context,input);
  nav.success({eventChannel:channel});
  vm.runInNewContext(fs.readFileSync(path.join(__dirname,'../miniprogram/pages/customerservice/customerservice.js'),'utf8'),{
    exports:{},console,Page(v){p=v},wx,setTimeout(fn){timers.push(fn)},clearTimeout(){},
    require(id){
      if (id.endsWith('/templateBudget')) return b;
      if (id.endsWith('/buildingEstimate')) return estimate;
      if (id.endsWith('/tracking/consultation')) return tracking;
      if (id.endsWith('/sha256.js')) return require('../miniprogram/utils/crypto-js/src/sha256.js');
      if (id.endsWith('/customer-service-requests')) return {BASE:unifiedPath,consultationKey:()=> 'request_template_key'};
      if (id.endsWith('/ai-stream')) return {startAIStream:()=>({abort(){}})};
      return {resolveAssetPath:v=>v,blockUnsafeText:()=>false};
    },
  });
  Object.assign(p,{getOpenerEventChannel:()=>orphan?undefined:channel,setData(data){Object.assign(this.data,data)},
    postCustomerService(url,payload){sent.push({url,payload});return Promise.resolve({id:83,consultation_no:'CS-000083'})},
    recordEvent(){throw Error('不得上报私人咨询内容')},promptNicknameIfMissing(){},
    loadBusinessContactConsent(){}});
  p.onLoad({source:'template_budget'});
  p.onShow();
  assert.equal(sent.length,0);
  assert.equal(timers.length,0);
  return {p,sent,store};
}

test('确认前可核对图号、问题与金额，主动选择联系方式后仅提交一次，不信任客户端金额',async t=>{
  const {p,sent}=fixture(t,{adjusted:true});
  assert.equal(p.data.templatePreview.image,detail.images[1]);
  assert.ok(p.data.templatePreview.amount.includes('883,575'));
  assert.equal(p.data.includeBudget,true);
  p.onInput({detail:{value:'这种外墙能改吗？'}});
  await Promise.all([p.handoffHuman(),p.handoffHuman()]);
  await p.handoffHuman();
  assert.equal(sent.length,1);
  const {url,payload}=sent[0];
  assert.equal(url,unifiedPath);
  assert.equal(payload.source,'template_budget');
  assert.equal(payload.contact_method,'online');
  assert.equal(payload.question,'这种外墙能改吗？');
  assert.equal(payload.context.template_id,987);
  assert.equal(payload.context.image_index,1);
  assert.equal(payload.context.source_url,detail.images[1]);
  assert.equal(payload.context.budget_version,2);
  assert.deepEqual({...payload.context.input},{footprintArea:150,buildingArea:400,floorCount:3,
    foundationType:'桩基础',structureType:'框架结构',basementType:'全地下室',
    roofType:'坡屋顶',facadeStyle:'真石漆',windowStandard:'品质型'});
  assert.match(payload.context.title,/地上 400㎡/);
  assert.equal(payload.context.estimate_amount,undefined);
  assert.equal(p.data.templateReceipt,83);
  assert.equal(p.data.lastConsultation.consultation_no,'CS-000083');
});
for(const noPrice of [false,true]) test(noPrice?'无价格时仍可只带图咨询':'移除个人预算后仅发送图与问题',async t=>{
  const {p,sent}=fixture(t,{adjusted:!noPrice,noPrice});
  if(!noPrice)p.toggleTemplateBudget();
  await p.handoffHuman();
  const {payload}=sent[0];
  assert.equal(payload.context.template_id,987);
    assert.equal(payload.context.image_index,1);
  assert.equal(payload.context.source_url,detail.images[1]);
  assert.equal(payload.context.budget_version,undefined);
    assert.equal(payload.context.input,undefined);
  assert.equal(JSON.stringify(sent).includes('883575'),false);
  assert.equal(payload.question,'我喜欢这套外观，想请设计师看看我家的地块是否适合。');
});
test('从详情页仅带图进入后，可选附加参考预算',async t=>{
  const {p,sent}=fixture(t);
  assert.equal(p.data.includeBudget,false);
  p.toggleTemplateBudget();
  await p.handoffHuman();
  assert.equal(sent[0].payload.context.budget_version,2);
  assert.match(sent[0].payload.context.title,/地上 380㎡/);
});
for(const mode of ['cancel','orphan','account','empty']) test('不提交 '+mode,async t=>{
  const {p,sent,store}=fixture(t,{[mode]:true,adjusted:true});
  if(mode==='account')store.token='other';
  if(mode==='empty')p.onInput({detail:{value:' '}});
  await p.handoffHuman();
  assert.equal(sent.length,0);
});

test('意向设计师从真实名录搜索及分页，发送编号，不由客户端指定姓名或负责人',async t=>{
  const {p,sent}=fixture(t);
  const requests=[];
  global.wx.request=o=>{requests.push(o); return {abort(){}}};
  p.openDesignerPicker();
  assert.ok(requests[0].url.endsWith('/api/v1/miniprogram/designers'));
  const supply=(index,id)=>requests[index].success({statusCode:200,data:{code:0,data:{
    list:[{designer_user_id:id,designer_name:'方工',designer_title:'乡墅建筑'}],total:18
  }}});
  supply(0,22);
  p.onDesignerKeyword({detail:{value:'  方工  '}});
  p.searchPreferredDesigner();
  assert.deepEqual({...requests[1].data},{keyword:'方工',page:1,page_size:10});
  supply(1,39);
  p.changeDesignerPage({currentTarget:{dataset:{delta:1}}});
  assert.equal(requests[2].data.page,2);
  supply(2,51);
  p.choosePreferredDesigner({currentTarget:{dataset:{id:51}}});
  assert.equal(p.data.preferredDesigner.name,'方工');
  await p.handoffHuman();
  assert.equal(sent[0].payload.context.designer_user_id,51);
  assert.equal(sent[0].payload.assigned_to,undefined);
  assert.equal(sent[0].payload.context.designer_name,undefined);
});
test('名录读取失败仍可由平台安排，退出选择后不提交多余资料',async t=>{
  const {p,sent}=fixture(t);
  global.wx.request=o=>{o.fail();return {abort(){}}};
  p.openDesignerPicker();
  assert.ok(p.data.designerError);
  p.closeDesignerPicker();
  await p.handoffHuman();
  assert.equal(sent[0].payload.context.designer_user_id,undefined);
});
