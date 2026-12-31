'use strict';
const {test} = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const {execFileSync} = require('node:child_process');

const root = path.resolve(__dirname, '../miniprogram');
const file = name => './pages/designercrm/' + name + '/' + name;
const compiler = process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
const native = fs.existsSync(compiler) ? test : test.skip;
let runtime;
function render(name, page) {
  if (!runtime) {
    const files = ['detail','report','workflow'].map(n => file(n) + '.wxml');
    runtime = vm.createContext({window:{},console});
    vm.runInContext(execFileSync(compiler, files, {cwd:root,encoding:'utf8',maxBuffer:8*1024*1024,timeout:10000}), runtime);
  }
  return runtime.$gwx(file(name)+'.wxml')({...page.data,__profileAccessMounted:true});
}
function text(node) {
  return typeof node==='object' && node ? (node.children || []).map(text).join('') : String(node ?? '');
}
function find(node, key, val) {
  if (!node || typeof node!=='object') return [];
  return [...(node.attr?.[key]===val?[node]:[]),...(node.children || []).flatMap(child=>find(child,key,val))];
}
const tap = (node, name) => find(node,'bindtap',name);
const customer = {id:'c1',version:1,name:'许女士',stage:'new',ownerName:'周设计师',addedTimeSource:'manual',contactPreference:'online',
  nextAction:'contact',firstFollowupAt:'2099-01-01T09:00:00Z',nextFollowupAt:'2099-01-01T09:00:00Z'};
async function mount(name, options, overrides={}, wxOverrides={}) {
  let page;
  const api = {
    access:async()=>({allowed:true}),teamAccess:async()=>({allowed:true,permissions:['approve'],version:1}),
    detail:async()=>({customer}),consultation:async()=>({canReply:true,requests:[
      {id:2,consultation_no:'ZX-2',status:'accepted',designer_action:'professional',question:'请在线沟通',owner_name:'周设计师',
        messages:[{id:1,visibility:'public',sender_type:'customer',body:'请在线沟通'}]}]}),
    ...overrides
  };
  const wx = {getStorageSync:()=> 'test-user',hideShareMenu(){},setNavigationBarTitle(){},pageScrollTo(){},...wxOverrides};
  const script = path.resolve(root,file(name)+'.js');
  vm.runInNewContext(fs.readFileSync(script,'utf8'),{
    wx,Page:value=>page=value,require:key=>key==='../api'?api:require(path.resolve(path.dirname(script),key))
  });
  page.data=structuredClone(page.data);
  page.setData=(patch,done)=>{ Object.assign(page.data,patch); done?.(); };
  page.onLoad(options);await page.onShow();
  return page;
}
native('K01/K02 先显示联系限制与原单，公开发送写明对象，原问题只显示一次',async()=>{
  const page=await mount('detail',{id:'c1'});
  const tree=render('detail',page), content=text(tree);
  assert.match(content,/仅在线.*首次联系.*17:00/);
  assert.match(content,/请在线沟通.*回复许女士.*记录内部跟进.*客户资料/);
  assert.equal(content.split('请在线沟通').length,2);
  page.startConsultationReply();
  const form=render('detail',page);
  assert.match(text(form),/客户可见/);
  assert.equal(text(tap(form,'submitConsultationReply')[0]),'发送给许女士');
  assert.equal(tap(form,'startFollow').length,0);
});
native('K02 移交后只有内部建议，不把平台建议显示为公开发送',async()=>{
  const page=await mount('detail',{id:'c1'},{consultation:async()=>({canReply:false,reason:'请由当前接待人回复',
    requests:[{id:3,consultation_no:'ZX-3',status:'processing',designer_action:'platform',question:'看图'}]})});
  page.startConsultationReply({currentTarget:{dataset:{action:'suggest'}}});
  const tree=render('detail',page);
  assert.match(text(tree),/仅平台可见/);
  assert.doesNotMatch(text(tree),/发送给许女士|公开回复给许女士/);
});
native('K03 记录内部跟进只显示内部表单，暂停时收起下次计划',async()=>{
  const page=await mount('detail',{id:'c1'});
  page.startFollow();
  let tree=render('detail',page);
  assert.match(text(tree),/客户不可见.*本次跟进.*下次计划.*北京时间.*保存内部跟进/);
  assert.equal(tap(tree,'startConsultationReply').length,0);
  assert.equal(tap(tree,'apply').length,0);
  page.setData({stage:2});tree=render('detail',page);
  assert.doesNotMatch(text(tree),/下次计划/);
  assert.match(text(tree),/取消下次跟进安排/);
});
native('L01/L02 四项建房类型单选，重复报备只显示脱敏核实，并保留返回编辑的原值',async()=>{
  const page=await mount('report',{}, {report:async()=>{throw Object.assign(Error('13800000000 已有客户档案'),{statusCode:409});}});
  const start=render('report',page);
  assert.equal(tap(start,'chooseType').length,4);
  assert.match(text(start),/姓名.*\*.*联系电话.*\*.*建房类型.*\*.*建房面积.*\*.*建房时间.*\*.*建房地址.*\*/);
  const form={name:'测试客户',phone:'13800000000',buildingArea:'220',address:'测试镇',buildingType:'新建',expectedBuildTime:'明年',remark:'保留草稿'};
  page.setData({form});await page.submit();
  const review=render('report',page);
  assert.match(text(review),/暂未建档.*138.*\*\*\*\*.*0000.*提交核实申请.*返回修改资料/);
  assert.doesNotMatch(JSON.stringify(review),/13800000000/);
  assert.equal(find(review,'formType','submit').length,0);
  await page.submitReview();
  assert.match(text(render('report',page)),/请说明需要核实的原因/);
  page.cancelReview();
  assert.equal(page.data.form.remark,'保留草稿');
  assert.equal(find(render('report',page),'formType','submit').length,1);
});
native('L03 公海使用入池时间和编号，不回显客户名或建档时间',async()=>{
  const page=await mount('workflow',{view:'pool'},{pool:async()=>({content:[
    {id:'p1',name:'不应展示的人名',customerNumber:'KH-123',poolAt:'2026-12-31T01:00:00Z',createdAt:'2025-10-01T01:00:00Z',stage:'new',version:2},
    {id:'p2',name:'不应展示的人名',stage:'paused',version:1}],totalElements:2})});
  const tree=render('workflow',page);
  assert.match(text(tree),/可认领.*2 位.*KH-123.*12-31 09:00/);
  assert.doesNotMatch(text(tree),/不应展示|2025/);
  assert.equal(tap(tree,'claim').length,2);
});
native('M03 本人申请按办理状态分组，翻页去重后待办在前，未知状态不归入已处理',async()=>{
  const pending={id:1,kind:'deal',status:'pending',customerNumber:'KH-456'};
  const page=await mount('workflow',{view:'requests'},{requests:async({page})=>({content:page===1?
    [{id:2,kind:'archive',status:'approved'},pending]:[pending,{id:3,kind:'report',status:'rejected'},{id:4,kind:'report',status:'other'}],totalElements:21})});
  await page.onReachBottom();
  const txt=text(render('workflow',page));
  assert.match(txt,/进行中.*成交申请.*KH-456.*待核对.*已处理.*已批准.*已驳回/);
  assert.equal(txt.split('成交申请').length,2);
});
native('S04 审批先核对客户与凭证，再显示有明确影响的决定按钮',async()=>{
  const page=await mount('workflow',{view:'approvals'},{approvals:async()=>({content:[
    {id:1,kind:'deal',status:'pending',version:1,customerNumber:'KH-ABC',attachmentIds:['proof-1']}],totalElements:1})});
  page.selectCase({currentTarget:{dataset:{id:'1'}}});
  const tree=render('workflow',page);
  assert.match(text(tree),/客户编号.*KH-ABC.*凭证 1.*审批依据.*已成交/);
  assert.deepEqual(tap(tree,'decide').map(text),['驳回申请','批准成交']);
  assert.equal(tap(tree,'openProof').length,1);
});
test('K03 名单快捷写跟进仅在首次通过档案核对时打开一次，无权限、已成交或已退出时不打开',async()=>{
  const params={id:'c1',action:'follow'};
  let writes=0;
  const page=await mount('detail',params,{follow:async()=>{writes++;}});
  assert.equal(page.data.form,true);
  assert.equal(writes,0);
  page.cancel();await page.reload();
  assert.equal(page.data.form,false);
  for (const patch of [{stage:'won'},{lifecycle:'archived'},{canFollow:false},{id:'another'}]) {
    const closed=await mount('detail',params,{detail:async()=>({customer:{...customer,...patch}})});
    assert.equal(closed.data.form,false);
  }
  let visible=false;
  const returned=await mount('detail',params,{detail:async()=>{if(!visible)throw Error('暂无权限');return {customer};}});
  returned.onHide();visible=true;await returned.onShow();
  assert.equal(returned.data.form,false);
});

test('K03 明确禁止跟进时，手动、快捷、旧表单和关联申请均不写入或跳转',async()=>{
  for (const action of ['','follow']) {
    const writes=[],routes=[];
    const page=await mount('detail',{id:'c1',action},{
      detail:async()=>({customer:{...customer,canFollow:false}}),
      follow:async(...args)=>{writes.push(args);}
    },{navigateTo:route=>routes.push(route)});
    page.startFollow();
    const opened=page.data.form;
    for (const view of ['deal','archive']) page.apply({currentTarget:{dataset:{view}}});
    page.setData({form:true,content:'旧表单',stage:2});
    await page.submit();
    assert.deepEqual({opened,routes,writes},{opened:false,routes:[],writes:[]});
    assert.equal(page.data.customer.canFollow,false);
  }
});
native('K03 不可跟进档案无新增、申请入口，保留独立的原咨询回复权限',async()=>{
  const page=await mount('detail',{id:'c1'},{
    detail:async()=>({customer:{...customer,canFollow:false}})
  });
  const tree=render('detail',page);
  assert.equal(tap(tree,'startFollow').length,0);
  assert.equal(tap(tree,'apply').length,0);
  assert.equal(tap(tree,'startConsultationReply').length>0,true);
  assert.doesNotMatch(text(tree),/已读仅表示/);
});
native('K01 个人档案仅用实际计划字段，原咨询接待人不推断为客户负责人',async()=>{
  const basic={id:'c1',version:1,name:'许女士',stage:'new',addedTimeSource:'miniprogram',nextAction:'contact'};
  const screen=async patch=>{
    const page=await mount('detail',{id:'c1'},{
      detail:async()=>({customer:{...basic,...patch}}),
      consultation:async()=>({requests:[{id:5,status:'accepted',owner_name:'周顾问',consultation_no:'ZX-5'}]})
    });
    return text(render('detail',page));
  };
  const normal=await screen({nextFollowupAt:'2099-01-01T07:00:00Z'});
  assert.match(normal,/待跟进.*下次计划.*2099-01-01 15:00 · 联系.*接待人 周顾问/);
  assert.doesNotMatch(normal,/首次联系|仅在线|回电|负责人|undefined|来源方案 V/);
  assert.match(await screen({nextFollowupAt:'2020-01-01T07:00:00Z',nextAction:'drawing'}),/跟进已逾期.*2020-01-01 15:00 · 出图/);
  assert.match(await screen({nextFollowupAt:''}),/未安排下次跟进/);
  assert.doesNotMatch(await screen({stage:'paused',nextFollowupAt:'2099-01-01T07:00:00Z'}),/下次计划|15:00|首次联系/);
});

test('档案、报备和申请只用中性底，公开与内部依靠文字、锁和品牌色区分',()=>{
  const css=name=>fs.readFileSync(path.join(root,file(name)+'.wxss'),'utf8');
  for (const name of ['detail','report','workflow']) {
    for (const entry of css(name).matchAll(/background:\s*(#[0-9a-f]+)/gi)) {
      assert.ok(['#fff','#f3efe9','#f7f6f3','#744125','#30261b'].includes(entry[1]),name+' 底色 '+entry[1]);
    }
  }
  assert.match(css('detail'),/\.public\{[^}]*color:#744125[^}]*background:#fff/);
  assert.match(css('detail'),/\.internal\{[^}]*color:#5f564e[^}]*background:#f3efe9/);
  assert.match(css('detail'),/\.public-send\{background:#744125/);
  assert.match(css('report'),/button\.secondary\{[^}]*#dfd4c7/);
  assert.match(css('workflow'),/\.workflow \.outline\{[^}]*#dfd4c7/);
});
native('内部建议和交回平台展示灰锁，公开消息编辑区不混入内部标记',async()=>{
  const page=await mount('detail',{id:'c1'});
  for (const decision of ['reply','resolve','suggest','return_platform']) {
    page.setData({consultationForm:true,decision});
    const editor=find(render('detail',page),'id','consultation-editor')[0];
    assert.ok(editor);
    const internal=['suggest','return_platform'].includes(decision);
    assert.equal(find(editor,'name','lock-on').length,Number(internal));
    assert.match(text(editor),internal?/仅平台可见/:/客户可见/);
  }
});

test('认领与审批的原生确认窗使用品牌棕，驳回用深砖红，取消不提交',async()=>{
  const dialogs=[];
  const wx={showModal:opts=>{dialogs.push(opts);opts.success({confirm:false});}};
  const api={pool:async()=>({content:[{id:'p1',version:1}],totalElements:1}),
    approvals:async()=>({content:[{id:'8',kind:'archive',status:'pending',version:1}],totalElements:1})};
  const event=dataset=>({currentTarget:{dataset}});
  const pool=await mount('workflow',{view:'pool'},api,wx);
  await pool.claim(event({id:'p1'}));
  const review=await mount('workflow',{view:'approvals'},api,wx);
  review.selectCase(event({id:'8'}));
  review.setData({reason:'已核对材料'});
  for(const decision of ['approve','reject']) await review.decide(event({decision}));
  assert.deepEqual(dialogs.map(item=>item.confirmColor),['#744125','#744125','#963729']);
  assert.ok(dialogs.every(item=>item.cancelColor==='#5f564e'));
  assert.equal(review.data.selected.id,'8');
  assert.equal(review.data.reason,'已核对材料');
});
