// Production TSX handlers with fake network only; no backend writes or browser claims.
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';
import { createRequire } from 'node:module';
import ts from 'typescript';
import React from 'react';
import { requireDisplayUtil } from './helpers/display-utils.mjs';
const require = createRequire(import.meta.url);
const tick = () => new Promise(resolve => setImmediate(resolve));
const deferred = () => { let resolve, reject; const promise = new Promise((y,n) => { resolve=y; reject=n; }); return { promise, resolve, reject }; };
const item = (id, extra={}) => ({id,user_id:id,username:`User${id}`,type:'complaint',source_type:'manual',source_id:'',title:`Ticket${id}`,content:'Description',resolution_note:'Saved note',priority:'medium',status:'open',assignee_id:0,assignee_name:'',created_by:'Fixture',created_at:'2026-10-11',updated_at:'2026-10-11',...extra});
const overview = {total_count:21,open_count:20,in_progress_count:1,closed_count:0,high_priority_count:1,today_count:2,overdue_count:3};
const text = node => Array.isArray(node) ? node.map(text).join('') : node == null || typeof node==='boolean' ? '' : typeof node!=='object' ? String(node) : ['children','controls','actions','summary'].map(k=>text(node.props?.[k])).join('');
function nodes(tree) { if(Array.isArray(tree)) return tree.flatMap(nodes); if(!tree || typeof tree!=='object') return []; return [tree,...['children','controls','actions','summary'].flatMap(k=>nodes(tree.props?.[k]))]; }
function runtime(overrides={}, mobile=false) {
 const h={navigation:[],slots:[],cursor:0,pending:[],tree:null,reads:[],details:[],writes:[],notices:[],recovered:0,confirm:true,confirms:[]};
 const api={
  getSupportTicketOverview:async()=>overview,
  getSupportTicketList:async p=>({list:p.page===1?[item(1),item(2)]:[item(21)],total:21,page:p.page,page_size:20}),
  getSupportTicketDetail:async id=>item(Number(id)),
  assignSupportTicket:async()=>{},updateSupportTicketStatus:async()=>{},updateSupportTicketResolutionNote:async()=>{},createSupportTicket:async()=>31,syncSupportTicketSystemExceptions:async()=>2,
  ...overrides,
 };
 h.api=api;
 const wrapped=Object.fromEntries(Object.keys(api).map(name=>[name,(...args)=>{
  if(name==='getSupportTicketList') h.reads.push(args[0]);
  else if(name==='getSupportTicketDetail') h.details.push(args[0]);
  else if(!name.startsWith('get')) h.writes.push({name,args});
  return api[name](...args);
 }]));
 const react={...React,
  useState(initial) { const i=h.cursor++;if(!(i in h.slots)) h.slots[i]=typeof initial==='function'?initial():initial;return [h.slots[i],v=>h.slots[i]=typeof v==='function'?v(h.slots[i]):v]; },
  useRef(initial) { const i=h.cursor++;if(!(i in h.slots)) h.slots[i]={current:initial};return h.slots[i]; },
  useEffect(fn,deps) { const i=h.cursor++,prior=h.slots[i];if(!prior||deps.some((v,j)=>!Object.is(v,prior.deps[j]))) {h.slots[i]={deps,cleanup:prior?.cleanup};h.pending.push(()=>{h.slots[i].cleanup?.();h.slots[i].cleanup=fn();});} },
 };
 const mod={exports:{}};
 const code=ts.transpileModule(fs.readFileSync(new URL('../src/pages/supportTickets.tsx',import.meta.url),'utf8'),{compilerOptions:{module:ts.ModuleKind.CommonJS,target:ts.ScriptTarget.ES2020,jsx:ts.JsxEmit.ReactJSX,esModuleInterop:true}}).outputText;
 vm.runInNewContext(code,{module:mod,exports:mod.exports,console:{error(){}},window:{confirm:m=>{h.confirms.push(m);return h.confirm;}},require(name){
  if(name==='react')return react;if(name==='react/jsx-runtime')return require(name);
  if(name==='react-router-dom')return {useNavigate:()=>url=>h.navigation.push(url)};
  if(name==='react-icons/fi')return new Proxy({},{get:()=>()=>null});
  if(name==='../api/supportTickets')return wrapped;
  if(name==='../utils/pageLoadError')return {reportPageLoadError:()=>h.notices.push('load-error'),reportPageLoadRecovered:()=>h.recovered++};
  if(name==='../component/managementSearchPanel')return ()=>null;
  if(name.includes('useIsMobile'))return {useIsMobile:()=>mobile};
  if(name.endsWith('.scss'))return {};
  if (requireDisplayUtil(name)) return requireDisplayUtil(name);
  throw Error(name);
 }});
 h.render=()=>{h.cursor=0;h.tree=mod.exports.default();for(const f of h.pending.splice(0)) f();return h.tree;};
 h.settle=async()=>{for(let i=0;i<3;i++){await tick();h.render();}};
 h.find=(predicate,scope=h.tree)=>{const found=nodes(scope).filter(predicate);assert.equal(found.length,1,`Expected one node, found ${found.length}`);return found[0];};
 h.button=(label,scope)=>h.find(n=>n.type==='button'&&text(n).trim()===label,scope);
 h.row=id=>h.find(n=>n.type==='tr'&&text(n).includes(`Ticket${id}`));
 h.dialog=()=>h.find(n=>n.props?.['aria-labelledby']==='support-detail-title');
 h.create=()=>h.find(n=>n.props?.['aria-labelledby']==='support-create-title');
 h.click=(label,scope)=>{const n=h.button(label,scope);assert.notEqual(n.props.disabled,true,label);const promise=n.props.onClick();h.render();return promise;};
 h.note=value=>{h.find(n=>n.type==='textarea'&&n.props.className==='detail-note-textarea').props.onChange({target:{value}});h.render();};
 h.noteValue=()=>h.find(n=>n.type==='textarea'&&n.props.className==='detail-note-textarea').props.value;
 h.open=async id=>{h.click('详情',h.row(id));await h.settle();};
 h.close=()=>{h.find(n=>n.type==='button'&&n.props['aria-label']==='关闭工单详情').props.onClick();h.render();};
 h.unmount=()=>{for(const slot of h.slots) if(slot?.cleanup)slot.cleanup();};
 h.render();return h;
}
async function ready(overrides){const h=runtime(overrides);await h.settle();return h;}

test('support: loading/error/empty are distinct, retry clears the failure',async()=>{
 const first=deferred();const h=runtime({getSupportTicketList:()=>first.promise});
 assert.match(text(h.tree),/正在加载工单/);assert.doesNotMatch(text(h.tree),/暂无工单数据/);
 first.reject(Error('offline'));await h.settle();assert.match(text(h.tree),/工单未能加载/);assert.doesNotMatch(text(h.tree),/暂无工单数据/);
 h.api.getSupportTicketList=async()=>({list:[],total:0});h.click('重试加载');await h.settle();assert.match(text(h.tree),/暂无工单数据/);assert.doesNotMatch(text(h.tree),/工单未能加载/);assert.equal(h.recovered,1);
});
test('support: real pagination and filter reset, repeated same filter still reloads',async()=>{
 const h=await ready();h.click('下一页');await h.settle();assert.equal(h.reads.at(-1).page,2);assert.match(text(h.tree),/Ticket21/);
 h.click('今日新增2');await h.settle();assert.equal(h.reads.at(-1).page,1);assert.equal(h.reads.at(-1).status,'today');
 const select=h.find(n=>n.type==='select'&&n.props.value==='today');assert.ok(nodes(select).some(n=>n.type==='option'&&n.props.value==='today'));
 const count=h.reads.length;h.click('今日新增2');await h.settle();assert.equal(h.reads.length,count+1);assert.doesNotMatch(text(h.tree),/正在加载工单/);
});
test('support: old list response cannot replace a newer filter',async()=>{
 const h=await ready();const a=deferred(),b=deferred();h.api.getSupportTicketList=p=>p.status==='today'?a.promise:b.promise;
 h.click('今日新增2');h.click('超48小时3');b.resolve({list:[item(9)],total:1});await h.settle();a.resolve({list:[item(8)],total:1});await h.settle();assert.match(text(h.tree),/Ticket9/);assert.doesNotMatch(text(h.tree),/Ticket8/);
});
test('support: A detail response cannot replace later B',async()=>{
 const h=await ready();const a=deferred(),b=deferred();h.api.getSupportTicketDetail=id=>id==='1'?a.promise:b.promise;
 h.click('详情',h.row(1));h.click('详情',h.row(2));b.resolve(item(2));await h.settle();a.resolve(item(1));await h.settle();assert.match(text(h.dialog()),/Ticket2/);assert.doesNotMatch(text(h.dialog()),/Ticket1/);
});
test('support: assignment and status refresh preserve unsaved note',async()=>{
 const h=await ready();await h.open(1);h.note('Unsubmitted work');h.api.getSupportTicketDetail=async()=>item(1,{resolution_note:'Server old',assignee_name:'Owner'});
 h.click('分配给我',h.dialog());await h.settle();assert.equal(h.noteValue(),'Unsubmitted work');
 h.click('开始处理',h.dialog());await h.settle();assert.equal(h.noteValue(),'Unsubmitted work');assert.equal(h.writes.length,2);
});
test('support: note save acknowledges only its snapshot and preserves later typing',async()=>{
 const pending=deferred();const h=await ready({updateSupportTicketResolutionNote:()=>pending.promise});await h.open(1);h.note('First draft');h.click('保存备注',h.dialog());h.note('Later draft');
 pending.resolve();await h.settle();assert.equal(h.noteValue(),'Later draft');assert.deepEqual(h.writes[0].args,['1','First draft']);assert.match(text(h.tree),/处理备注已保存/);
});
test('support: write succeeds but reread fails; no duplicate write or false failure',async()=>{
 const h=await ready();await h.open(1);h.note('Draft');h.api.getSupportTicketDetail=async()=>{throw Error('read offline');};h.click('保存备注',h.dialog());await h.settle();
 assert.match(text(h.tree),/处理备注已保存/);assert.match(text(h.tree),/read offline/);assert.doesNotMatch(text(h.tree),/操作未完成/);assert.equal(h.writes.length,1);
 h.api.getSupportTicketDetail=async()=>item(1,{resolution_note:'Draft'});h.click('重新读取详情');await h.settle();assert.equal(h.writes.length,1);assert.equal(h.noteValue(),'Draft');
});
test('support: pending note lock blocks duplicate, close and switching target',async()=>{
 const pending=deferred();const h=await ready({updateSupportTicketResolutionNote:()=>pending.promise});await h.open(1);h.note('Draft');const save=h.button('保存备注',h.dialog()).props.onClick;
 save();save();h.render();h.close();h.button('详情',h.row(2)).props.onClick();h.render();assert.match(text(h.dialog()),/Ticket1/);assert.equal(h.writes.length,1);
 pending.reject(Error('offline'));await h.settle();assert.equal(h.noteValue(),'Draft');assert.match(text(h.tree),/原输入已保留/);assert.equal(h.button('保存备注',h.dialog()).props.disabled,false);
});
test('support: dismiss dirty note has explicit keep/discard behavior',async()=>{
 const h=await ready();await h.open(1);h.note('Draft');h.confirm=false;h.close();assert.equal(h.noteValue(),'Draft');assert.equal(h.confirms.length,1);
 h.confirm=true;h.close();assert.equal(nodes(h.tree).filter(n=>n.props?.['aria-labelledby']==='support-detail-title').length,0);await h.open(2);assert.equal(h.confirms.length,2);assert.equal(h.noteValue(),'Saved note');
});
test('support: created ticket stays successful after list failure; duplicate and close are locked',async()=>{
 const pending=deferred();const h=await ready({createSupportTicket:()=>pending.promise});h.click('新建工单');const title=h.find(n=>n.type==='input'&&n.props.placeholder?.includes('付款后'),h.create());title.props.onChange({target:{value:'New ticket'}});h.render();
 const submit=h.button('创建工单',h.create()).props.onClick;submit();submit();h.render();h.find(n=>n.props?.['aria-label']==='关闭新建工单').props.onClick();h.render();assert.ok(h.create());assert.equal(h.writes.length,1);
 h.api.getSupportTicketList=async()=>{throw Error('refresh offline');};pending.resolve(31);await h.settle();assert.match(text(h.tree),/工单 31 已创建/);assert.match(text(h.tree),/工单未能加载/);assert.doesNotMatch(text(h.tree),/创建工单未完成/);assert.equal(h.writes.length,1);
});
test('support: same-frame sync is issued once and successful refresh cannot look like write failure',async()=>{
 const pending=deferred();const h=await ready({syncSupportTicketSystemExceptions:()=>pending.promise});const click=h.button('同步异常').props.onClick;click();click();h.render();assert.equal(h.writes.length,1);
 h.api.getSupportTicketList=async()=>{throw Error('offline');};pending.resolve(4);await h.settle();assert.match(text(h.tree),/本次新增 4 条/);assert.doesNotMatch(text(h.tree),/同步系统异常工单未完成/);
});
test('support: unmounted pending mutation cannot trigger new reads',async()=>{
 const pending=deferred();const h=await ready({assignSupportTicket:()=>pending.promise});await h.open(1);h.click('分配给我',h.dialog());const reads=h.reads.length,details=h.details.length;h.unmount();pending.resolve();await tick();await tick();assert.equal(h.reads.length,reads);assert.equal(h.details.length,details);
});


test('support: old save handler cannot submit after closing and reopening the same ticket',async()=>{
 const h=await ready();await h.open(1);h.note('Old draft');const oldSave=h.button('保存备注',h.dialog()).props.onClick;h.close();await h.open(1);h.note('New draft');oldSave();await h.settle();assert.equal(h.writes.length,0);assert.equal(h.noteValue(),'New draft');
});
test('support: a now-empty last page returns to the last valid page',async()=>{
 const h=await ready();h.api.getSupportTicketList=async p=>({list:p.page===2?[]:[item(1)],total:20,page:p.page});h.click('下一页');await h.settle();assert.deepEqual(h.reads.slice(-2).map(p=>p.page),[2,1]);assert.match(text(h.tree),/Ticket1/);assert.doesNotMatch(text(h.tree),/正在加载工单/);
});
test('support: source status uses business labels and original values remain in collapsed diagnostics',async()=>{
 const h=await ready({getSupportTicketDetail:async()=>item(1,{source_type:'task',source_id:'image-8',source_payload:JSON.stringify({task_type:'image',status:'failed',raw_error_message:'raw failure fixture',error_message:'Retry after quota refresh'})})});await h.open(1);assert.match(text(h.dialog()),/任务类型图片任务/);assert.match(text(h.dialog()),/任务状态失败/);const debug=h.find(n=>n.type==='details',h.dialog());assert.notEqual(debug.props.open,true);assert.match(text(debug),/raw failure fixture/);assert.match(text(h.dialog()),/Retry after quota refresh/);
});


test('support: cancelled create handler cannot submit or act on a reopened draft',async()=>{
 const h=await ready();h.click('新建工单');h.find(n=>n.type==='input'&&n.props.placeholder?.includes('付款后'),h.create()).props.onChange({target:{value:'Cancelled title'}});h.render();const create=h.button('创建工单',h.create()).props.onClick;h.click('取消',h.create());create();await h.settle();assert.equal(h.writes.length,0);
 h.click('新建工单');create();await h.settle();assert.equal(h.writes.length,0);assert.ok(h.create());
});
test('support: stale assignment/status/close handlers cannot operate after same-ID reopen',async()=>{
 const h=await ready();await h.open(1);const assign=h.button('分配给我',h.dialog()).props.onClick;const status=h.button('开始处理',h.dialog()).props.onClick;const close=h.find(n=>n.props?.['aria-label']==='关闭工单详情').props.onClick;h.close();await h.open(1);assign();status();close();await h.settle();assert.equal(h.writes.length,0);assert.ok(h.dialog());
});


test('support: mismatched detail identity is blocked before any action can target it',async()=>{
 const h=await ready({getSupportTicketDetail:async()=>item(2)});await h.open(1);assert.match(text(h.dialog()),/返回的工单与请求对象不一致/);assert.match(text(h.dialog()),/Ticket1/);assert.doesNotMatch(text(h.dialog()),/Ticket2/);h.button('分配给我',h.dialog()).props.onClick();await h.settle();assert.equal(h.writes.length,0);
});
test('工单列表把系统生成的任务工单翻成中文：任务号尾号、失败、场景中文名、备用服务、用户显示名',async()=>{
 const sys=item(5,{username:'wx_o_abc',nickname:'',source_type:'task',source_id:'image-10308',
  title:'AI图片任务待排查：9d0fed07a1b2c3d4e5f60718293a4b5c',
  content:'任务状态：failed；场景：ai_draw_single；模型：seedream-4-5-251128；灵石：10；错误信息：图片处理失败'});
 const h=runtime({getSupportTicketList:async()=>({list:[sys],total:1,page:1,page_size:20})});
 await h.settle();
 const all=text(h.tree);
 assert.match(all,/AI图片任务待排查：尾号 3a4b5c/);
 assert.match(all,/任务状态：失败；场景：AI 绘画-单图；模型：备用服务/);
 assert.match(all,/图片任务 #10308/);
 assert.match(all,/微信用户 #5/);
 assert.doesNotMatch(all,/failed|ai_draw_single|seedream|wx_o_abc|image-10308|9d0fed07a1b2/);
});

test('外部退款按来源筛选历史投诉、充值和认证，在表格、卡片和详情按商户订单号核对', async () => {
  for (const mobile of [false, true]) for (const type of ['complaint', 'order', 'certification']) {
    const order = 'fixture/merchant+id&orderId=99';
    const payload = type === 'certification'
      ? { order_no: order, application_id: 17, order_fee_fen: 500, coupon_fee_fen: 125, refund_fee_fen: 375 }
      : { order_no: order, user_id: 1, stones: 50, refund_fee_fen: 500 };
    const source = item(1, { type, source_type: 'external_refund', source_id: order, source_payload: JSON.stringify(payload) });
    const h = runtime({
      getSupportTicketList: async () => ({ list:[source], total:1, page:1, page_size:20 }),
      getSupportTicketDetail: async () => source,
    }, mobile);
    await h.settle();
    const filter = h.find(n => n.type === 'select' && text(n).includes('全部来源'));
    for (const value of ['manual', 'order', 'task', 'external_refund']) {
      assert.ok(nodes(filter).some(n => n.type === 'option' && n.props.value === value), value);
    }
    filter.props.onChange({target:{value:'external_refund'}});
    h.render();
    await h.settle();
    assert.equal(h.reads.at(-1).source_type, 'external_refund');
    assert.equal(h.reads.at(-1).type, 'all');
    const record = mobile ? h.find(n => n.props?.className === 'ticket-card-foot') : h.row(1);
    assert.match(text(record), /外部退款/);
    h.click('查看原订单');
    h.click('详情');
    await h.settle();
    assert.match(text(h.dialog()), /来源外部退款/);
    const summary = text(h.find(n => n.props?.className === 'detail-block source-summary-card', h.dialog()));
    assert.ok(summary.includes('商户订单号' + order));
    if (type === 'certification') {
      for (const value of ['认证申请17', '原订单金额500 分', '优惠金额125 分', '现金实退375 分']) assert.ok(summary.includes(value), summary);
      assert.doesNotMatch(summary, /灵石/);
    } else {
      assert.match(summary, /现金实退500 分/);
      assert.match(summary, /待核对灵石50 枚/);
    }
    h.click('查看原订单', h.dialog());
    assert.deepEqual(h.navigation, Array(2).fill('/recharge?orderNo=' + encodeURIComponent(order)));
    assert.deepEqual(h.writes, []);
  }
});

test('外部退款来源冲突或缺少凭证时不拼接资金数据，原有订单和任务仍按各自编号打开', async () => {
  const h = await ready({
    getSupportTicketList: async () => ({ list:[
      item(1,{source_type:'order', source_id:'287'}),
      item(2,{source_type:'task', source_id:'image-12'}),
      item(3,{source_type:'external_refund', source_id:'  '}),
    ], total:3, page:1, page_size:20 }),
    getSupportTicketDetail: async () => item(3, {source_type:'external_refund', source_id:'merchant-1',
      source_payload:JSON.stringify({order_no:'merchant-2',refund_fee_fen:200,stones:19})}),
  });
  h.click('查看原订单',h.row(1)); h.click('查看原任务',h.row(2));
  assert.deepEqual(h.navigation,['/recharge?orderId=287','/ai-tasks?tab=image&taskId=12']);
  assert.doesNotMatch(text(h.row(3)),/查看原订单/);
  await h.open(3);
  const summary=text(h.find(n => n.props?.className === 'detail-block source-summary-card', h.dialog()));
  assert.match(summary,/订单号与退款凭证不一致/);
  assert.doesNotMatch(summary,/现金实退|待核对灵石|200 分|19 枚/);
  assert.doesNotMatch(text(h.dialog()),/查看原订单/);
  assert.deepEqual(h.writes,[]);
});

test('会员退款工单按来源筛选，表格、卡片和详情按商户号跳转，不能提示再次扣款或承诺恢复', async () => {
  const order = 'charge/old+renewal&orderId=999';
  for (const mobile of [false,true]) {
    const source = item(1,{ type:'order',priority:'high',created_by:'system:membership_refund',
      source_type:'membership_refund', source_id:order, source_payload:JSON.stringify({
        order_no:order, user_id:1, review_reason:'membership_previous_unverified',
      }) });
    const h=runtime({ getSupportTicketList:async()=>({list:[source],total:1,page:1,page_size:20}), getSupportTicketDetail:async()=>source },mobile);
    await h.settle();
    const filter=h.find(n=>n.type==='select'&&text(n).includes('全部来源'));
    assert.equal(text(h.find(n=>n.type==='option'&&n.props.value==='membership_refund',filter)),'会员退款核对');
    filter.props.onChange({target:{value:'membership_refund'}}); h.render(); await h.settle();
    assert.equal(h.reads.at(-1).source_type,'membership_refund');
    assert.equal(h.reads.at(-1).type,'all');
    const record=mobile?h.find(n=>n.props?.className==='ticket-card-foot'):h.row(1);
    assert.match(text(record),/会员退款核对/);
    h.click('查看原订单'); h.click('详情'); await h.settle();
    const info=text(h.find(n=>n.props?.className==='detail-block source-summary-card',h.dialog()));
    assert.ok(info.includes('商户订单号'+order));
    assert.match(info,/无法核实授予前的权益/);
    assert.match(info,/请勿再次扣款或退款/);
    assert.match(info,/关闭工单不会变更会员权益/);
    assert.doesNotMatch(info,/现金实退|待核对灵石|自动恢复|会员已回收/);
    h.click('查看原订单',h.dialog());
    assert.deepEqual(h.navigation,Array(2).fill('/recharge?orderNo='+encodeURIComponent(order)));
    assert.deepEqual(h.writes,[]);
  }
});

test('会员核对凭据残缺、订单或用户不一致时不跨单，未知原因与外部退款分别展示',async()=>{
  for (const [source_type,payload,expect,allow] of [
    ['membership_refund','{',/凭据不完整/,false],
    ['membership_refund',{order_no:'other',user_id:1},/订单号与退款凭证不一致/,false],
    ['membership_refund',{order_no:'700',user_id:2},/用户与退款凭证不一致/,false],
    ['membership_refund',{order_no:'700'},/凭据不完整/,false],
    ['membership_refund',{order_no:'700',user_id:1,review_reason:'unknown',stones:99,refund_fee_fen:500},/权益依据待核实/,true],
    ['external_refund',{order_no:'700',user_id:1,review_reason:'membership_changed',stones:50,refund_fee_fen:500},/当前会员权益已变更/,true],
    ['external_refund',{order_no:'700',user_id:1,review_reason:'refund_after_release',stones:50,refund_fee_fen:500},/预扣已返还.*收到成功回执.*暂停再次退款/,true],
  ]) {
    const h=await ready({getSupportTicketDetail:async()=>item(1,{type:'order',source_type,source_id:'700',
      source_payload:typeof payload==='string'?payload:JSON.stringify(payload)})});
    await h.open(1);
    const info=text(h.find(n=>n.props?.className==='detail-block source-summary-card',h.dialog()));
    assert.match(info,expect);
    assert.doesNotMatch(info,/membership_changed|refund_after_release|unknown/);
    if(source_type==='membership_refund')assert.doesNotMatch(info,/现金实退|待核对灵石|99 枚|500 分/);
    else if(payload.review_reason==='refund_after_release'){
      assert.match(info,/成功回执金额500 分/);
      assert.doesNotMatch(info,/现金实退|自动结案/);
    }else{
      assert.match(info,/现金实退500 分/);
      assert.match(info,/待核对灵石50 枚/);
    }
    if(allow){h.click('查看原订单',h.dialog());assert.deepEqual(h.navigation,['/recharge?orderNo=700']);}
    else assert.doesNotMatch(text(h.dialog()),/查看原订单/);
    assert.deepEqual(h.writes,[]);
  }
});

test('会员核对单收到错误类型的来源编号时仍可查看工单且不创建错误的订单链接',async()=>{
  for(const source_id of [700,null,'  ']){
    const record=item(1,{type:'order',source_type:'membership_refund',source_id,
      source_payload:JSON.stringify({order_no:source_id,user_id:1,review_reason:'membership_snapshot_missing'})});
    const h=await ready({getSupportTicketList:async()=>({list:[record],total:1,page:1,page_size:20}), getSupportTicketDetail:async()=>record});
    assert.doesNotMatch(text(h.row(1)),/查看原订单/);
    await h.open(1);
    assert.match(text(h.dialog()),/凭据不完整/);
    assert.doesNotMatch(text(h.dialog()),/查看原订单/);
    assert.deepEqual(h.writes,[]);
  }
});

test('退款号冲突工单区分当前预扣和外部成功回执，关闭跟进不会自动处理资金',async()=>{
  const payload={order_no:'700',user_id:1,review_reason:'refund_during_hold',current_refund_id:'RF-NEW',mch_refund_id:'RF-ORIG',wx_refund_id:'WX-1',refund_fee_fen:400,stones:50};
  for (const extra of [{},{current_refund_id:12,mch_refund_id:'   ',wx_refund_id:null},{user_id:2}]) {
    const h=await ready({getSupportTicketDetail:async()=>item(1,{type:'order',source_type:'external_refund',source_id:'700',
      source_payload:JSON.stringify({...payload,...extra})})});
    await h.open(1);
    const info=text(h.find(n=>n.props?.className==='detail-block source-summary-card',h.dialog()));
    assert.doesNotMatch(info,/refund_during_hold|现金实退|权益依据待核实/);
    if(extra.user_id){
      assert.match(info,/用户与退款凭证不一致/);
      assert.doesNotMatch(info,/RF-|WX-1|400 分|50 枚/);
    }else{
      assert.match(info,/预扣.*冻结待核/);
      assert.match(info,/成功回执金额400 分/);
      assert.match(info,/待核对灵石50 枚/);
      assert.match(info,/核对两笔退款.*流水/);
      assert.match(info,/关闭工单不会释放预扣或再次退款/);
      assert.match(info,extra.current_refund_id?/当前退款号待核对.*回执商户退款号待核对.*微信退款号待核对/:/当前退款号RF-NEW.*回执商户退款号RF-ORIG.*微信退款号WX-1/);
    }
    assert.deepEqual(h.writes,[]);
  }
});

test('工单详情将关闭的影响放在处理记录旁，工单统计默认收起', async () => {
  const h=await ready();
  assert.notEqual(h.find(n=>n.type==='details' && n.props.className==='support-overview').props.open,true);
  await h.open(1);
  assert.match(text(h.dialog()), /关闭工单.*不会自动退款或变更权益/);
});
