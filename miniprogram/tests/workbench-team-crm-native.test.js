'use strict';
const {test} = require('node:test');
const assert = require('node:assert/strict');
const {execFileSync} = require('node:child_process');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const compiler = process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
const root = path.resolve(__dirname, '../miniprogram');
const native = (name, fn) => test(name, {skip:!fs.existsSync(compiler)}, fn);
const file = page => './pages/designercrm/' + page + '/' + page;
let runtime;
function template(name) {
  if (!runtime) {
    const files = ['team','customers','detail'].map(n=>file(n)+'.wxml');
    const code = execFileSync(compiler, files, {cwd:root,encoding:'utf8',timeout:10000});
    runtime = vm.createContext({window:{},console});
    vm.runInContext(code,runtime);
  }
  return runtime.$gwx(file(name)+'.wxml');
}
function nodes(node) {
  return typeof node==='object' && node ? [node,...(node.children || []).flatMap(nodes)] : [];
}
function text(node) {
  return typeof node==='object' && node ? (node.children || []).map(text).join('') : String(node ?? '');
}
const chen = {username:'managed-33',name:'陈设计师',active:true,customers:48,today:6,overdue:2,added:12,won:4,high:16,groupId:'设计一组'};
const zhang = {...chen,username:'managed-44',name:'张设计师',customers:36};
const wang = {id:'c100',name:'王先生',nextAction:'quotation',version:5,ownerUsername:chen.username,ownerName:chen.name,stage:'following',source:'miniprogram',intent:'high',nextFollowupAt:'2026-12-31T07:00:00Z'};
const lin = {...wang,id:'c200',name:'林先生',ownerUsername:zhang.username,ownerName:zhang.name,overdue:true};
const summary = {customers:286,assigned:283,unassigned:3,high:56,uncontacted:5,added:38,today:23,overdue:8,won:12,memberCount:8,members:[chen,zhang]};
const grant = {allowed:true,role:'boss',organizationId:7,organizationName:'南湖设计院',version:16,permissions:['view']};
const plan = {available:true,contentId:'article-123',version:3,title:'南湖小院'};
const prefix = '/api/v1/miniprogram/designer-crm/';

test('小程序通过同一授权接口读取组织、团队、工作台和个人 CRM 能力', async () => {
  const requests = [];
  const module = { exports: {} };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/phase3-api.js'), 'utf8'), {
    module,
    wx: {
      getStorageSync: key => key === 'token' ? 'fixture' : '',
      request(request) {
        requests.push(request);
        request.success({
          statusCode: 200,
          data: { code: 0, data: { allowed: false, capabilities: { team: false } } },
        });
      },
    },
    require: () => ({
      generateRequestParams: (token, body, signedPath) => ({ token, signedPath }),
      paramsToHeaders: value => value,
    }),
  });

  const result = await module.exports.getOrganizationControlAccess();

  assert.equal(requests.length, 1);
  assert.equal(requests[0].method, 'GET');
  assert.match(requests[0].url, /\/api\/v1\/miniprogram\/organization-control\/access$/);
  assert.equal(requests[0].header.signedPath, '/api/v1/miniprogram/organization-control/access');
  assert.deepEqual(JSON.parse(JSON.stringify(result)), {
    allowed: false,
    capabilities: { team: false },
  });
});

// Exercise the original page, compiled WXML event bindings and both API layers.
// Only the device, signing adapter and transport are simulated.
function client() {
  const state = {grant,personal:false,roster:[chen,zhang],rows:[wang,lin],summary,plan,
    proof:{...plan,text:'南湖小院 · 原版已核实，受限内容请由项目负责人查看'}};
  const requests=[], nav=[], toasts=[], dialogs=[];
  let token='fixture';
  const wx = {
    getStorageSync:key=>key==='token'?token:'', hideShareMenu(){},setNavigationBarTitle(){},pageScrollTo(){},
    showModal:o=>{dialogs.push(o.content);state.onModal?.();o.success({confirm:state.confirm===true});},
    navigateTo:o=>state.navigationFailed?o.fail?.():nav.push(o.url),showToast:o=>toasts.push(o.title),stopPullDownRefresh(){},
    request(r) {
      const url=new URL(r.url), route=url.pathname.slice(prefix.length), q=Object.fromEntries(url.searchParams);
      requests.push({route,q,body:r.data,method:r.method,grant:r.header['X-CRM-Grant-Version'],path:r.header.path,expectedPath:url.pathname+url.search});
      const respond=(data,status=200)=>r.success({statusCode:status,data:{code:status===200?0:status,data}});
      if(state.fail===route) return r.fail();
      if(state.denied===route) return respond({},403);
      if(route===state.pause){state.finish=respond;return;}
      if(route.startsWith('notices/') && route.endsWith('/seen')) return respond(state.seen || {id:route.split('/')[1],seen:true});
      switch(route) {
        case 'notices':return respond({items:state.notices,raw:'private-body'});
        case 'access':return respond({allowed:state.personal});
        case 'team/access':return respond(state.grant);
        case 'team/overview':return respond(state.summary);
        case 'team/members': {
          const items=state.roster.filter(m=>!q.ownerUsername || m.username===q.ownerUsername);
          return respond({items,total:items.length});
        }
        case 'team/customers': {
          const items=state.queue?.[q.queue] || state.rows.filter(c=>!q.ownerUsername || c.ownerUsername===q.ownerUsername);
          return respond({items,total:items.length});
        }
        case 'team/intents':return respond({visitors:41,high:10,converted:3,unconverted:7,rate:30,members:[],items:[]});
        case 'team/detail':return respond({customer:state.rows.find(c=>c.id===q.customerId),plan:state.plan,
          timeline:[{kind:'quotation',id:7,operatorName:chen.name,createdAt:'2026-12-30T02:10:00Z',nextFollowupAt:wang.nextFollowupAt}],total:1});
        case 'team/plan':return respond(state.proof);
        case 'customers/c100':return respond({customer:state.rows[0],followups:[]});
        case 'customers/c100/followups':
          state.rows[0]={...state.rows[0],nextAction:r.data.nextAction,nextFollowupAt:r.data.nextFollowupAt,
            stage:r.data.stage,version:r.data.version+1};
          return respond(state.rows[0]);
        case 'customers':return respond({list:[{...wang,name:'本人客户',...state.myCustomer}],total:1,page_size:20});
        default:throw Error('未预期的请求 '+route);
      }
    },
  };
  function load(filename,resolve) {
    const module={exports:{}};
    vm.runInNewContext(fs.readFileSync(path.join(root,filename),'utf8'),{wx,module,require:resolve},{filename});
    return module.exports;
  }
  const transport=load('utils/phase3-api.js',()=>({generateRequestParams:(token,body,path)=>({path}),paramsToHeaders:x=>x}));
  const api=load('pages/designercrm/api.js',()=>transport);
  async function open(url='/pages/designercrm/team/team?view=overview&month=2026-12') {
    const location=new URL(url,'https://local.test'), name=location.pathname.split('/').at(-1);
    const render=template(name), filename=file(name)+'.js';
    let page;
    vm.runInNewContext(fs.readFileSync(path.join(root,filename),'utf8'),{
      wx,console,Page:p=>page=p,require:k=>k==='../api'?api:require(path.join(root,'pages/designercrm/presentation')),
    },{filename});
    page.data=structuredClone(page.data);
    page.setData=(data,done)=>{Object.assign(page.data,data);done?.();};
    page.onLoad?.(Object.fromEntries(location.searchParams));
    await page.onShow();
    const screen=()=>render({...page.data,__profileAccessMounted:true});
    const find=(key,value)=>nodes(screen()).filter(n=>n.attr?.[key]===value);
    async function act(handler,select={},value) {
      const binding=value===undefined?'bindtap':select.key==='content'?'bindinput':'bindchange';
      const node=find(binding,handler).find(n=>Object.entries(select).every(([k,v])=>n.attr['data-'+k]===v));
      assert.ok(node,handler+' '+JSON.stringify(select)+' 未渲染');
      const dataset=Object.fromEntries(Object.entries(node.attr).filter(([k])=>k.startsWith('data-')).map(([k,v])=>[k.slice(5),v]));
      return page[node.attr[binding]]({currentTarget:{dataset},detail:{value}});
    }
    return {page,act,find,screen:()=>text(screen()),tabs:()=>find('role','tab').map(text)};
  }
  return {open,state,requests,nav,toasts,dialogs,switchUser:()=>{token='other';}};
}
const roster=(count,kind)=>Array.from({length:count},(_,i)=>({...wang,id:kind+i,name:'客户'+i}));

native('YJ027 原生概览切月并点击 8、5、3 位三条提醒，返回保留所选月份',async()=>{
  const c=client(),ui=await c.open();
  await ui.act('monthChanged',{},'2026-11');
  c.state.queue={};
  for(const [key,count] of [['overdue',8],['uncontacted',5],['unassigned',3]]) {
    c.state.queue[key]=roster(count,key);
    const item=ui.find('bindtap','showQueue').find(n=>n.attr['data-queue']===key);
    assert.ok(text(item).includes(count+' 位'));
    await ui.act('showQueue',{queue:key});
    assert.equal(c.requests.at(-1).q.queue,key);
    assert.equal(c.requests.at(-1).q.month,'2026-11');
    assert.equal(ui.find('bindtap','openDetail').length,count);
    await ui.act('changeTab',{view:'overview'});
    assert.match(ui.screen(),/2026-11/);
  }
});
native('YJ023/024/036 月度明细解释历史责任与当前可见范围，普通名单不显示该说明',async()=>{
  const ui=await client().open();
  for(const queue of ['added','won']) {
    await ui.act('showQueue',{queue});
    assert.match(ui.screen(),/2026-12.*当时.*当前可查看/);
    await ui.act('showQueue',{queue:'all'});
    assert.doesNotMatch(ui.screen(),/当时.*当前可查看/);
  }
});
native('YJ028 主管返回本组后网络中断，原生重试恢复，再切个人不带团队条件',async()=>{
  const c=client();c.state.grant={...grant,role:'supervisor',groupId:'设计一组'};c.state.personal=true;
  const ui=await c.open();
  assert.deepEqual(ui.tabs(),['我的客户','本组客户','本组概览']);
  await ui.act('changeTab',{view:'customers'});assert.match(ui.screen(),/王先生/);
  ui.page.onHide();c.state.fail='team/customers';await ui.page.onShow();
  assert.match(ui.screen(),/网络不可用.*重新加载/);
  assert.doesNotMatch(ui.screen(),/王先生|林先生|0 位客户/);
  c.state.fail='';await ui.act('retry');assert.match(ui.screen(),/王先生/);
  await ui.act('changeTab',{view:'personal'});ui.page.onHide();
  const mine=await c.open(c.nav.at(-1));
  assert.match(mine.screen(),/本人客户/);assert.doesNotMatch(mine.screen(),/王先生|林先生/);
  assert.equal(c.requests.at(-1).route,'customers');assert.equal(c.requests.at(-1).q.ownerUsername,undefined);
});
native('YJ033/034 双身份与纯老板渲染三、两页签，陈、张归属对应且只读档案无写入入口',async()=>{
  for(const personal of [true,false]) {
    const c=client();c.state.personal=personal;
    const ui=await c.open();await ui.act('changeTab',{view:'customers'});
    assert.deepEqual(ui.tabs(),personal?['我的客户','团队客户','经营概览']:['团队客户','经营概览']);
    const rows=ui.find('bindtap','openDetail').map(text);
    assert.match(rows[0],/王先生.*陈设计师/);assert.match(rows[1],/林先生.*张设计师/);
    await ui.act('openDetail',{id:wang.id});
    const file=await c.open(c.nav.at(-1));
    assert.match(file.screen(),/王先生.*陈设计师/);
    assert.doesNotMatch(file.screen(),/催办|转交客户|记录跟进|审批事项|导出/);
    assert.equal(c.toasts.length,0);assert.ok(c.requests.every(r=>r.method==='GET'));
  }
});
native('YJ035 原生设计师三栏核对 48、12、4、16，今日 6、逾期 2 并进入王先生档案',async()=>{
  const c=client(), dashboard=await c.open();await dashboard.act('openMember',{owner:chen.username});
  const ui=await c.open(c.nav.at(-1));
  assert.deepEqual(ui.tabs(),['客户意向','名下客户','跟进记录']);
  assert.match(ui.screen(),/48名下客户12月新增4月成交16高意向/);
  c.state.queue={today:[wang,...roster(5,'today')],overdue:roster(2,'due'),
    followups:[{kind:'communication',customerId:wang.id,id:11,customerName:wang.name,outcome:'contacted'}]};
  for(const queue of ['overdue','today']) {
    await ui.act('showQueue',{queue});
    assert.equal(ui.find('bindtap','openDetail').length,chen[queue]);
  }
  await ui.act('changeSection',{section:'intents'});assert.match(ui.screen(),/30.0%/);
  await ui.act('changeSection',{section:'followups'});assert.match(ui.screen(),/王先生.*需求沟通/);
  await ui.act('changeSection',{section:'customers'});await ui.act('openDetail',{id:wang.id});
  assert.match((await c.open(c.nav.at(-1))).screen(),/王先生/);
  assert.ok(c.requests.filter(r=>['team/intents','team/customers'].includes(r.route)).every(r=>r.q.ownerUsername===chen.username));
});
native('YJ036 转交后陈名下更新，分享贡献保留，主管失权返回时移除旧档与统计',async()=>{
  const c=client();c.state.grant={...grant,role:'supervisor',groupId:'设计一组'};
  const ui=await c.open('/pages/designercrm/team/team?view=person&owner='+chen.username);
  assert.match(ui.screen(),/王先生/);ui.page.onHide();
  c.state.rows=[{...wang,ownerUsername:zhang.username,ownerName:zhang.name},lin];
  c.state.roster=[{...chen,customers:47},{...zhang,customers:37}];await ui.page.onShow();
  assert.match(ui.screen(),/47名下客户/);assert.doesNotMatch(ui.screen(),/王先生/);
  const after=await c.open('/pages/designercrm/team/team?view=person&owner='+zhang.username);
  assert.match(after.screen(),/37名下客户.*王先生/);
  await ui.act('changeSection',{section:'intents'});
  assert.equal(c.requests.at(-1).q.ownerUsername,chen.username);assert.match(ui.screen(),/30.0%/);
  ui.page.onHide();c.state.grant={allowed:false};await ui.page.onShow();
  assert.match(ui.screen(),/无团队查看权限/);assert.doesNotMatch(ui.screen(),/王先生|陈设计师|30.0%/);
  assert.deepEqual(c.requests.slice(-2).map(r=>r.route).sort(),['access','team/access']);
});
native('YJ039/040 点击受理时 V3 经授权路径只读原版，拒绝错版、明确不可用和撤权',async()=>{
  const c=client(),ui=await c.open('/pages/designercrm/team/team?view=detail&id=c100');
  assert.match(ui.screen(),/王先生.*2026-12-31 15:00 · 报价.*南湖小院.*第 3 版.*报价.*2026-12-31 15:00/);
  assert.doesNotMatch(ui.screen(),/原版已核实/);
  await ui.act('openPlan');assert.match(ui.screen(),/原版已核实/);
  const last=c.requests.at(-1);
  assert.equal(last.route,'team/plan');assert.equal(last.method,'GET');
  assert.equal(last.path,prefix+'team/plan?customerId=c100');assert.equal(last.grant,'16');
  assert.equal(last.path,last.expectedPath);
  for (const invalid of [{version:4},{contentId:'different'},{available:false}]) {
    c.state.proof={...plan,...invalid,text:'不应显示的内容'};
    await ui.act('openPlan');
    assert.doesNotMatch(ui.screen(),/不应显示的内容|原版已核实/);
  }
  c.state.denied='team/plan';await ui.act('openPlan');
  assert.match(ui.screen(),/访问权限已变化/);assert.doesNotMatch(ui.screen(),/王先生|南湖小院|第 3 版/);
  assert.ok(c.requests.every(r=>['access','team/access','team/detail','team/plan'].includes(r.route)));
  assert.equal(c.nav.length,0);
});

native('YJ018/039 个人跟进选择联系、报价或出图后按枚举保存，读回个人和管理档案',async()=>{
  for (const [index,value,label] of [[1,'contact','联系'],[2,'quotation','报价'],[3,'drawing','出图']]) {
    const c=client(),ui=await c.open('/pages/designercrm/detail/detail?id=c100');
    assert.match(ui.screen(),/2026-12-31 15:00 · 报价/);
    await ui.act('startFollow');
    assert.match(ui.screen(),/下次计划.*暂不指定/);
    await ui.act('change',{key:'content'},'沟通完成');
    await ui.act('change',{key:'date'},'2099-01-01');
    await ui.act('change',{key:'time'},'15:00');
    await ui.act('change',{key:'nextAction'},index);
    await ui.act('submit');
    const sent=c.requests.find(r=>r.route==='customers/c100/followups');
    assert.equal(sent.method,'POST');assert.equal(sent.body.nextAction,value);
    assert.equal(sent.body.nextFollowupAt,'2099-01-01T07:00:00.000Z');
    assert.ok(ui.screen().includes('2099-01-01 15:00 · '+label));
    const other=await c.open('/pages/designercrm/team/team?view=detail&id=c100');
    assert.ok(other.screen().includes('2099-01-01 15:00 · '+label));
  }
});

native('YJ018/039 未指定不推断，暂停跟进清空下次计划，缺时间或未知动作不展示',async()=>{
  for(const paused of [false,true]) {
    const c=client();c.state.rows=[{...wang,nextAction:'unknown'}];
    const ui=await c.open('/pages/designercrm/detail/detail?id=c100');
    assert.doesNotMatch(ui.screen(),/15:00 · |unknown/);
    await ui.act('startFollow');await ui.act('change',{key:'content'},'已核对');
    await ui.act('change',{key:'date'},'2099-01-01');
    if(paused) {
      await ui.act('change',{key:'nextAction'},2);await ui.act('change',{key:'stage'},2);
      assert.doesNotMatch(ui.screen(),/下次计划/);
    }
    await ui.act('submit');
    const sent=c.requests.find(r=>r.route==='customers/c100/followups');
    assert.equal(sent.body.nextAction || '','');
    if(paused) assert.equal(sent.body.nextFollowupAt,null);
    c.state.rows=[{...wang,nextAction:'drawing',nextFollowupAt:null}];
    await ui.page.onShow();assert.doesNotMatch(ui.screen(),/出图/);
    const other=await c.open('/pages/designercrm/team/team?view=detail&id=c100');
    assert.doesNotMatch(other.screen(),/出图/);
  }
});

const readerPath='/pages/contentreader/contentreader?content_id=article-123&content_version=3';
const teamFile='/pages/designercrm/team/team?view=detail&id=c100';
native('YJ039 公开原版仅使用固定阅读页和未跟踪入口，不接受后台链接、客户或分享参数',async()=>{
  const c=client();c.state.proof={...plan,readPublished:true,requiresLogin:false,
    url:'https://example.invalid/detail?customerId=c100&st=other',workbench_preview:true};
  const ui=await c.open(teamFile);
  assert.equal(c.requests.some(r=>r.route==='team/plan'),false);
  await ui.act('openPlan');
  assert.equal(c.requests.at(-1).route,'team/plan');
  assert.deepEqual(c.nav,[readerPath+'&untracked_share=1']);assert.equal(c.dialogs.length,0);
  ui.page.onHide();await ui.page.onShow();
  c.state.denied='team/plan';await ui.act('openPlan');
  assert.equal(c.nav.length,1);assert.doesNotMatch(ui.screen(),/南湖小院/);
});
native('YJ039 实名门禁先确认，仅按本人身份再次核实同版本后进入，取消不产生阅读',async()=>{
  const c=client();c.state.proof={...plan,readPublished:true,requiresLogin:true,text:'已核实'};
  const ui=await c.open(teamFile);await ui.act('openPlan');
  assert.deepEqual(c.dialogs,['该方案需要实名阅读，打开后会按原规则记录本人阅读。是否继续？']);
  assert.equal(c.nav.length,0);assert.equal(ui.page.data.opening,false);
  c.state.confirm=true;await ui.act('openPlan');
  assert.deepEqual(c.nav,[readerPath]);
  const reads=c.requests.filter(r=>r.route==='team/plan');
  assert.equal(reads.length,3);
  assert.ok(reads.every(r=>r.grant==='16'&&r.path===prefix+'team/plan?customerId=c100'));
});
native('YJ039/040 实名确认间换号、授权撤回、改版或原版不可读均不得继续打开',async()=>{
  for(const change of ['account','revoked','version','id','unpublished','scope']) {
    const c=client();c.state.confirm=true;
    c.state.proof={...plan,requiresLogin:true,readPublished:true,text:'已核实'};
    c.state.onModal=()=>{
      if(change==='account') c.switchUser();
      if(change==='revoked') c.state.denied='team/plan';
      if(change==='version') c.state.proof.version=4;
      if(change==='id') c.state.proof.contentId='other-123';
      if(change==='unpublished') c.state.proof.readPublished=false;
      if(change==='scope') c.state.grant={...grant,version:17};
    };
    const ui=await c.open(teamFile);await ui.act('openPlan');
    assert.equal(c.dialogs.length,1,change);assert.equal(c.nav.length,0,change);
    if(['revoked','scope'].includes(change))assert.doesNotMatch(ui.screen(),/王先生|南湖小院/);
  }
});
native('YJ039/040 仅摘要、发布状态缺失或阅读页导航失败保留安全概述，拒绝错误版本与标识',async()=>{
  const c=client(),ui=await c.open(teamFile);
  for(const attrs of [{},{readPublished:false},{readPublished:'true'},{readPublished:true}]) {
    c.state.proof={...plan,text:'仅核对摘要',...attrs};
    await ui.act('openPlan');assert.match(ui.screen(),/仅核对摘要/);assert.equal(c.nav.length,0);
  }
  c.state.navigationFailed=true;
  c.state.proof={...plan,text:'安全概述',readPublished:true,requiresLogin:false};
  await ui.act('openPlan');assert.match(ui.screen(),/安全概述/);assert.equal(ui.page.data.opening,false);
  c.state.navigationFailed=false;
  for(const attrs of [{contentId:'another-file'},{version:4},{available:false}]) {
    c.state.proof={...plan,readPublished:true,requiresLogin:false,text:'不可见',...attrs};
    await ui.act('openPlan');assert.equal(c.nav.length,0);assert.doesNotMatch(ui.screen(),/不可见/);
  }
});

const inboxRoute='/pages/designercrm/customers/customers';
const notice={id:'a'.repeat(64),customerId:'mini-41',content:'您有一位新分配的客户，请在工作台查看',
  seen:false,createdAt:'2026-12-30T06:00:00Z',pushError:'private-error',username:'private-name'};
async function inbox(extra={}){
 const c=client();
 Object.assign(c.state,{personal:true,notices:[notice]},extra);
 return {...c,ui:await c.open(inboxRoute)};
}
native('站内提醒 · 仅本人有权时显示，首次展开才加载，按提醒取档，正文不进持久缓存',async()=>{
 const {ui,requests,nav}=await inbox();
 assert.match(ui.screen(),/站内提醒/);assert.doesNotMatch(ui.screen(),/新分配/);
 assert.equal(requests.some(r=>r.route==='notices'),false);
 await ui.act('toggleNotices');assert.match(ui.screen(),/新分配/);assert.match(ui.screen(),/2026-12-30 14:00/);
 const r=requests.at(-1);assert.equal(r.route,'notices');assert.equal(r.method,'GET');assert.equal(r.expectedPath,prefix+'notices');assert.equal(r.expectedPath,r.path);
 assert.doesNotMatch(JSON.stringify(ui.page.data),/private/);
 ui.page.openNotice({currentTarget:{dataset:{id:'mini-41'}}});assert.equal(nav.length,0);
 await ui.act('openNotice',{id:notice.id});assert.deepEqual(nav,['/pages/designercrm/detail/detail?id=mini-41']);
 assert.doesNotMatch(fs.readFileSync(path.join(root,file('customers')+'.js'),'utf8'),/setStorage|console\.|retry-push/);
});
native('站内提醒 · 纯管理者、个人授权失败或名单核验未通过均不挂载，不因提醒影响名单',async()=>{
 for(const extra of [{personal:false},{fail:'access'},{denied:'customers'}]){
  const {ui,requests}=await inbox(extra);assert.doesNotMatch(ui.screen(),/站内提醒/);
  await ui.page.toggleNotices();assert.equal(requests.some(r=>r.route==='notices'),false);
  if(!extra.denied)assert.match(ui.screen(),/本人客户/);
 }
});
native('站内提醒 · 已读请求只提交一次空对象，确认同一通知后才改变状态',async()=>{
 const {ui,requests,state}=await inbox();
 await ui.act('toggleNotices');const route='notices/'+notice.id+'/seen';
 state.pause=route;
 const send=ui.act('markSeen',{id:notice.id});await ui.act('markSeen',{id:notice.id});
 assert.equal(requests.filter(r=>r.route===route).length,1);
 const call=requests.at(-1);assert.equal(call.method,'POST');assert.equal(JSON.stringify(call.body),'{}');
 assert.equal(call.path,prefix+route);assert.equal(ui.page.data.notices[0].seen,false);
 state.finish({id:notice.id,seen:true});await send;
 assert.match(ui.screen(),/已读/);assert.equal(ui.find('bindtap','markSeen').length,0);
});
native('站内提醒 · 读取失败隔离到提醒面板，重新读取后空列表可关闭',async()=>{
 const {ui,state}=await inbox({fail:'notices'});
 await ui.act('toggleNotices');assert.match(ui.screen(),/提醒.*失败/);assert.match(ui.screen(),/本人客户/);
 state.fail='';state.notices=[];await ui.act('reloadNotices');assert.match(ui.screen(),/暂无站内提醒/);
 await ui.act('toggleNotices');assert.doesNotMatch(ui.screen(),/暂无站内提醒/);
});
native('站内提醒 · 关面板、离页或换号后，迟到的提醒响应不重新填回',async()=>{
 for(const mode of ['close','hide','switch']){
  const {ui,state,switchUser}=await inbox({pause:'notices'});
  const waiting=ui.act('toggleNotices');
  if(mode==='close')await ui.act('toggleNotices');
  if(mode==='hide')ui.page.onHide();
  if(mode==='switch'){switchUser();state.personal=false;await ui.page.onShow();}
  state.finish({items:[notice]});await waiting;
  assert.equal(ui.page.data.notices.length,0);assert.doesNotMatch(JSON.stringify(ui.page.data),/新分配|mini-41/);
 }
});
native('站内提醒 · 晚到的已读回执和旧账号不能修改重新展开的面板',async()=>{
 const {ui,state,switchUser,nav}=await inbox();
 await ui.act('toggleNotices');state.pause='notices/'+notice.id+'/seen';
 const sending=ui.act('markSeen',{id:notice.id});
 await ui.act('toggleNotices');assert.doesNotMatch(JSON.stringify(ui.page.data),/新分配|mini-41/);
 assert.equal(ui.page.data.unread,0);
 await ui.act('toggleNotices');state.finish({id:notice.id,seen:true});await sending;
 assert.equal(ui.page.data.notices[0].seen,false);
 switchUser();await ui.act('openNotice',{id:notice.id});assert.equal(nav.length,0);
 assert.equal(ui.page.data.notices.length,0);
});
native('站内提醒 · 失权清空提醒，回执错号不误标，普通名单仍可用',async()=>{
 const {ui,state}=await inbox({seen:{id:'wrong',seen:true}});
 await ui.act('toggleNotices');await ui.act('markSeen',{id:notice.id});
 assert.equal(ui.page.data.notices[0].seen,false);assert.match(ui.screen(),/未确认/);
 state.denied='notices/'+notice.id+'/seen';await ui.act('markSeen',{id:notice.id});
 assert.doesNotMatch(JSON.stringify(ui.page.data),/新分配|mini-41/);assert.match(ui.screen(),/本人客户/);
});
native('站内提醒 · 非法档案与空标识不可见，已读与未读分列，显示数量不超过 100',async()=>{
 const invalid=[null,'','../cross','bad/target'].map((customerId,i)=>({...notice,customerId,content:'无权',id:String(i).repeat(64)}));
 const entries=Array.from({length:101},(_,i)=>({...notice,id:i.toString(16).padStart(64,'0'),seen:i===0,content:'验收提醒'+i}));
 const {ui}=await inbox({notices:[...invalid,...entries]});
 await ui.act('toggleNotices');assert.doesNotMatch(ui.screen(),/无权/);
 assert.equal(ui.page.data.notices.length,100);assert.equal(ui.find('bindtap','markSeen').length,99);
 assert.equal(ui.find('bindtap','openNotice').length,100);
});
native('站内提醒 · 窄屏入口单排且按钮有独立点击区，长列表独立滚动',()=>{
  const wcsc=path.join(path.dirname(compiler),'wcsc');
  const css=execFileSync(wcsc,[file('customers')+'.wxss','./pages/designercrm/base.wxss'],{cwd:root,encoding:'utf8'}).replaceAll('%%HERESUFFIX%%','');
  assert.match(css,/\.head wx-button[^{}]*\.notice-actions wx-button\{[^}]*width:auto/);
  assert.match(css,/\.head\{[^}]*flex-wrap:nowrap/);
  assert.match(css,/\.head wx-button[^{}]*\{[^}]*min-height:44px/);
  assert.match(css,/\.head \.primary\{[^}]*flex-basis:80px/);
  assert.match(css,/\.inbox\{[^}]*position:fixed/);
  assert.match(css,/\.inbox-list\{max-height:48vh;overflow-y:auto/);
});

test('V011 已挂载 CRM 页面换号时内部卸载只清理数据，不把资料门禁的当前页面再次隐藏',()=>{
  for(const name of ['team','customers','detail','workflow']){
    let page;
    vm.runInNewContext(fs.readFileSync(path.join(root,file(name)+'.js'),'utf8'),{
      Page:config=>page=config,wx:{},require:k=>k==='../presentation'?require(path.join(root,'pages/designercrm/presentation')):{},console,
    });
    page._visible=true;
    page._epoch=7;
    page.clearNotices=()=>{};
    page.cleanProof=()=>{};
    page.setData=patch=>Object.assign(page.data,patch);
    page.onHide=()=>assert.fail(name+' 内部卸载触发外层 onHide，阻止新账号 onShow');
    page.onUnload();
    assert.equal(page._visible,false,name);
    assert.equal(page._epoch,8,name);
  }
});
native('客户名单 · 收起提醒仅保留本次可见未读数量，已读后和退出后消除角标', async()=>{
  const {ui,requests}=await inbox({notices:[notice,{...notice,id:'b'.repeat(64),seen:true}]});
  assert.equal(ui.page.data.unread,0);
  assert.equal(requests.some(r=>r.route==='notices'),false);
  await ui.act('toggleNotices');
  assert.equal(ui.page.data.unread,1);
  await ui.act('toggleNotices');
  assert.match(ui.screen(),/站内提醒\s*1/);
  assert.equal(ui.page.data.notices.length,0);
  await ui.act('toggleNotices');
  await ui.act('markSeen',{id:notice.id});
  assert.equal(ui.page.data.unread,0);
  ui.page.onHide();
  assert.equal(ui.page.data.unread,0);
});

native('客户名单 · 筛选入口只展开选项，选中后沿用原服务端条件并保留重置',async()=>{
  const {ui,requests}=await inbox();
  const count=requests.length;
  assert.equal(ui.find('bindchange','stage').length,0);
  await ui.act('toggleFilters');
  assert.equal(requests.length,count);
  await ui.act('stage',{},'1');
  assert.equal(requests.at(-1).q.stage,'new');
  assert.equal(ui.page.data.stageIndex,1);
  assert.match(ui.screen(),/待跟进/);
  await ui.act('intent',{},'1');
  assert.equal(requests.at(-1).q.intent,'high');
  await ui.act('toggleFilters');
  assert.equal(ui.find('bindchange','intent').length,0);
  await ui.act('clear');
  assert.equal(ui.page.data.stageIndex+ui.page.data.intentIndex,0);
  assert.equal(ui.page.data.queue,'all');
});

native('客户名单 · 快捷写跟进只打开本人档案表单，不发起写请求',async()=>{
  const {ui,nav,requests}=await inbox();
  assert.equal(ui.find('catchtap','quickFollow').length,1);
  const before=requests.length;
  ui.page.quickFollow({currentTarget:{dataset:{id:'missing'}}});
  assert.equal(nav.length,0);
  ui.page.quickFollow({currentTarget:{dataset:{id:'c100'}}});
  assert.deepEqual(nav,['/pages/designercrm/detail/detail?id=c100&action=follow']);
  assert.equal(requests.length,before);
  ui.page.onHide();
  ui.page.quickFollow({currentTarget:{dataset:{id:'c100'}}});
  assert.equal(nav.length,1);
});

native('客户名单 · 无跟进权保留计划和档案，隐藏快捷入口',async()=>{
  const {ui,nav}=await inbox({myCustomer:{canFollow:false}});
  assert.equal(ui.find('catchtap','quickFollow').length,0);
  ui.page.quickFollow({currentTarget:{dataset:{id:'c100'}}});
  assert.equal(nav.length,0);
  assert.ok(ui.page.data.items[0].plan);
  ui.page.open({currentTarget:{dataset:{id:'c100'}}});
  assert.deepEqual(nav,['/pages/designercrm/detail/detail?id=c100']);
});

test('客户跟进和访客页使用同一套棕色操作按钮，状态不用蓝色或粉色底',()=>{
  const styles = ['designercrm/base', 'designercrm/customers/customers', 'designercrm/detail/detail',
    'designercrm/team/team','designercrm/workflow/workflow','designercrm/report/report',
    'organization/manage','sharevisits/sharevisits','visitdetail/visitdetail'];
  for (const page of styles) {
    const text=fs.readFileSync(path.join(root,'pages',page+'.wxss'),'utf8');
    assert.match(text,/#744125/i,page);
    assert.doesNotMatch(text,/#(?:255e85|e1f0fa|fbe7e3|fce9e5|e4f2ed|def0e8|e8f0f6|f7e2df|fae2ce|ede5f6)\b/i,page);
  }
});
