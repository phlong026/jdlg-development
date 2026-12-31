'use strict';
const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs');
const vm=require('node:vm');
const path=require('node:path');

const root=path.resolve(__dirname,'../miniprogram/pages/designercrm');
const compiler=process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
const event=(dataset,value)=>({currentTarget:{dataset},detail:{value}});
const futureDay=()=>new Date(Date.now()+8*3600000+86400000).toISOString().slice(0,10);
const granted={allowed:true,role:'boss',organizationId:7,organizationName:'南湖设计院',version:3,
  permissions:['view','assign','remind','transfer','handover']};
const customer={id:'c100',name:'王先生',version:5,ownerUsername:'managed-33',ownerName:'陈设计师',
  stage:'following',source:'miniprogram',intent:'high',assignable:false,groupId:'设计一组'};
const requests=[
  {id:11,consultation_no:'ZX2026123000000011',kind:'design_consultation',status:'processing',version:4,
    question:'咨询二层方案',source_version:2,owner_name:'平台客服',created_at:'2026-12-30T08:00:00+08:00',
    messages:[{id:1,sender_type:'customer',sender_name:'我',visibility:'public',body:'咨询二层方案',created_at:'2026-12-30T08:00:00+08:00'}]},
  {id:12,consultation_no:'ZX2026123000000012',kind:'design_consultation',status:'awaiting_customer',version:7,
    question:'咨询三层方案',source_version:1,owner_name:'平台客服',created_at:'2026-12-30T09:00:00+08:00',
    messages:[{id:2,sender_type:'staff',sender_name:'周设计师',visibility:'public',body:'三层原单回复',created_at:'2026-12-30T09:10:00+08:00'},
      {id:3,sender_type:'staff',sender_name:'周设计师',visibility:'internal',body:'不得泄露的内部记录',created_at:'2026-12-30T09:11:00+08:00'}]},
];
const thread={available:true,requests,messages:[],canReply:false,reason:'该客户有多张原咨询，请选择具体咨询编号后回复'};
const member={username:'managed-33',name:'陈设计师',active:false,customers:205,today:6,overdue:2,added:12,won:4,high:16,groupId:'设计一组'};
const target={username:'managed-44',name:'李设计师',active:true,customers:8,today:1,overdue:0,added:2,won:1,high:3,groupId:'设计一组'};

function mount(name,options={},overrides={}) {
  let token='session-a',userId=7,page;
  const calls=[],nav=[];
  const api={
    access:async()=>({allowed:true}),teamAccess:async()=>granted,
    detail:async()=>({customer,followups:[]}),consultation:async()=>thread,
    members:async q=>({items:[member,target],total:2,page:q.page,size:q.size}),
    customers:async q=>({items:[{...customer,assignable:true,ownerUsername:null,ownerName:'待分配'}],total:1,page:q.page,size:q.size}),
    teamDetail:async()=>({customer,timeline:[],tasks:[],reminders:[]}),
    overview:async()=>({customers:205,assigned:205,unassigned:0,high:16,uncontacted:1,added:12,today:6,overdue:2,won:4,
      memberCount:2,members:[member,target],groups:['设计一组'],asOf:'2026-12-30T09:00:00+08:00'}),
    operation:async()=>{throw Error('mock operation missing')},
    replyConsultation:async()=>{throw Error('mock reply missing')},
    ...overrides,
  };
  for(const [key,fn] of Object.entries(api)) api[key]=(...args)=>{calls.push([key,...args]);return fn(...args);};
  const wx={getStorageSync:key=>key==='userInfo'?{id:userId,token}:token,hideShareMenu(){},stopPullDownRefresh(){},showToast(){},setNavigationBarTitle(){},
    pageScrollTo(){},navigateTo:o=>nav.push(o.url),showModal:o=>o.success({confirm:true})};
  const script=path.join(root,name,name+'.js');
  vm.runInNewContext(fs.readFileSync(script,'utf8'),{wx,Page:value=>page=value,require:key=>key==='../api'?api:require(path.resolve(path.dirname(script),key)),
    console,Date,Promise,Math,Map,Set,Array,Object,Number,String});
  page.data=structuredClone(page.data);
  page.setData=(patch,cb)=>{
    for(const [key,value] of Object.entries(patch)) {
      const parts=key.replace(/\[(\d+)\]/g,'.$1').split('.').filter(Boolean);
      let target=page.data;
      for(let index=0;index<parts.length-1;index++) {
        const part=parts[index],next=parts[index+1];
        if(!target[part])target[part]=/^\d+$/.test(next)?[]:{};
        target=target[part];
      }
      target[parts.at(-1)]=value;
    }
    if(cb)cb();
  };
  page.onLoad?.(options);
  return {page,calls,nav,api,wx,switchUser:()=>{token='session-b';userId=8;}};
}

function compiledViews() {
  const files=['detail','team'].map(name=>'./pages/designercrm/'+name+'/'+name+'.wxml');
  const code=require('node:child_process').execFileSync(compiler,files,
    {cwd:path.resolve(root,'../..'),encoding:'utf8',timeout:10000,maxBuffer:8*1024*1024});
  const context=vm.createContext({window:{},console});
  vm.runInContext(code,context);
  return name=>context.$gwx('./pages/designercrm/'+name+'/'+name+'.wxml');
}
function nodes(node) {
  return typeof node==='object' && node ? [node,...(node.children || []).flatMap(nodes)] : [];
}
function text(node) {
  return typeof node==='object' && node ? (node.children || []).map(text).join('') : String(node ?? '');
}
const handlers=(tree,name)=>nodes(tree).filter(node=>node.attr?.bindtap===name || node.attr?.catchtap===name);
const tick=()=>new Promise(resolve=>setImmediate(resolve));
const attachmentID='ca_00000000000000000000000000000001';
const boundAttachment={attachment_id:attachmentID,name:'二层 V1.png',mime_type:'image/png',file_size:68,
  width:1,height:1,sha256:'a'.repeat(64),status:'bound',created_at:'2026-12-30T01:41:00Z'};
const attachmentThread=()=> {
  const messages=[
    {id:1,sender_type:'customer',sender_name:'王先生',visibility:'public',body:'请看这张现场图',
      created_at:'2026-12-30T08:00:00+08:00',attachments:[boundAttachment]},
    {id:2,sender_type:'staff',sender_name:'平台客服',visibility:'internal',body:'内部附件不得泄露',
      created_at:'2026-12-30T08:01:00+08:00',attachments:[{...boundAttachment,attachment_id:'ca_00000000000000000000000000000002'}]},
  ];
  return {available:true,requests:[{...requests[0],messages}],messages,canReply:false};
};

function designerAttachmentAPIHarness() {
  const downloads=[],signed=[];
  let token='account-a',automatic=true;
  const module={exports:{}};
  const base={ORIGIN:'https://api.example.test',authHeaders(path,body){signed.push([path,body]);return {token};}};
  const wx={
    getStorageSync(key){return key==='token'?token:'';},
    downloadFile(options){
      downloads.push(options);
      if(automatic)queueMicrotask(()=>options.success({statusCode:200,tempFilePath:'wxfile://'+(options.url.includes('thumbnail')?'thumbnail':'original')}));
    },
  };
  vm.runInNewContext(fs.readFileSync(path.join(root,'api.js'),'utf8'),{
    module,exports:module.exports,wx,Promise,Error,String,Object,RegExp,
    require(name){if(name==='../../utils/phase3-api')return base;throw new Error('Unexpected dependency '+name);},
  });
  return {api:module.exports,downloads,signed,switchUser(){token='account-b';},manual(){automatic=false;}};
}

test('YJ063/064/075 客户详情必须选择具体原咨询，内部备注不展示，回复携带原单版本与幂等键',async()=>{
  const {page,calls}=mount('detail',{id:'c100'},{
    replyConsultation:async(id,input)=>({id:input.consultation_id,version:input.version+1}),
  });
  await page.onShow();
  assert.equal(page.data.consultations.length,2);
  assert.equal(page.data.consultationIndex,-1);
  assert.equal(page.data.canReply,false);
  assert.doesNotMatch(JSON.stringify(page.data),/不得泄露的内部记录/);
  page.startConsultationReply();
  await page.submitConsultationReply();
  assert.equal(calls.some(x=>x[0]==='replyConsultation'),false);
  page.chooseConsultation(event({},1));
  assert.equal(page.data.consultationIndex,1);
  assert.equal(page.data.canReply,true);
  assert.equal(page.data.consultationMessages.length,1);
  page.startConsultationReply();
  page.consultationInput(event({},'三层窗户还需要调整'));
  const submitting=page.submitConsultationReply();
  await page.submitConsultationReply();
  await submitting;
  const sent=calls.filter(x=>x[0]==='replyConsultation');
  assert.equal(sent.length,1);
  const [,id,input]=sent[0];
  assert.equal(id,'c100');
  assert.equal(input.consultation_id,12);
  assert.equal(input.version,7);
  assert.match(input.idempotency_key,/^[A-Za-z0-9_-]{8,80}$/);
  assert.equal(input.body,'三层窗户还需要调整');
});

test('YJ075/076 原咨询转交或版本冲突后禁止旧回复，网络重试保持原幂等键',async()=>{
  let version=7;
  const {page,calls}=mount('detail',{id:'c100'},{replyConsultation:async(id,input)=>{
    const attempt=calls.filter(x=>x[0]==='replyConsultation').length;
    if(attempt===1) throw Object.assign(Error('offline'),{statusCode:502});
    if(attempt===3) throw Object.assign(Error('版本变化'),{statusCode:409});
    return {id:input.consultation_id,version:++version};
  }});
  await page.onShow();page.chooseConsultation(event({},1));page.startConsultationReply();
  page.consultationInput(event({},'只提交一次'));
  await page.submitConsultationReply();
  assert.equal(page.data.consultationUncertain,true);
  assert.equal(page.data.consultationReplyDisabled,true);
  await page.submitConsultationReply();
  const sent=calls.filter(x=>x[0]==='replyConsultation');
  assert.equal(sent.length,2);
  assert.equal(sent[0][1].idempotency_key,sent[1][1].idempotency_key);
  assert.equal(sent[0][1].body,sent[1][1].body);
  await page.onShow();page.chooseConsultation(event({},1));page.startConsultationReply();page.consultationInput(event({},'另一条'));
  await page.submitConsultationReply();
  assert.equal(page.data.consultationNeedsRefresh,true);
  await page.submitConsultationReply();
  assert.equal(calls.filter(x=>x[0]==='replyConsultation').length,3);
});

test('YJ075 多原咨询选择后仍校验当前接待人，他人接单不能显示回复入口',async()=>{
  const {page,calls}=mount('detail',{id:'c100'},{
    consultation:async()=>({...thread,requests:[requests[0],{...requests[1],owner_id:99}]}),
  });
  await page.onShow();
  page.chooseConsultation(event({},1));
  assert.equal(page.data.canReply,false);
  assert.match(page.data.consultationReason,/其他工作人员/);
  page.startConsultationReply();
  assert.equal(page.data.consultationForm,false);
  assert.equal(calls.some(x=>x[0]==='replyConsultation'),false);
});

test('YJ076 原咨询页面隐藏后拒绝晚到输入，不在页面状态保留回复草稿',async()=>{
  const {page}=mount('detail',{id:'c100'});
  await page.onShow();
  page.chooseConsultation(event({},1));
  page.startConsultationReply();
  page.consultationInput(event({},'页面可见时的回复草稿'));
  assert.equal(page.data.consultationText,'页面可见时的回复草稿');
  page.onHide();
  page.consultationInput(event({},'隐藏后才到达的敏感草稿'));
  assert.equal(page.data.consultationText,'');
  assert.equal(page.data.consultationForm,false);
});

test('YJ112 设计师客户详情仅展示公开附件，缩略图和原图分别授权下载并预览原图',async()=>{
  const previews=[],unlinked=[];
  const {page,calls,wx}=mount('detail',{id:'c100'},{
    consultation:async()=>attachmentThread(),
    consultationAttachment:async(_customer,_attachment,variant)=>'wxfile://'+variant,
  });
  wx.previewImage=value=>previews.push(value);
  wx.getFileSystemManager=()=>({unlink:value=>unlinked.push(value.filePath)});
  await page.onShow();
  for(let attempt=0;attempt<10&&!page.data.consultationMessages[0]?.attachments[0]?.local_url;attempt++)await tick();
  assert.equal(page.data.consultationMessages.length,1);
  assert.equal(page.data.consultationMessages[0].attachments.length,1);
  assert.equal(page.data.consultationMessages[0].attachments[0].local_url,'wxfile://thumbnail');
  assert.doesNotMatch(JSON.stringify(page.data),/内部附件不得泄露|00000000000000000000000000000002/);
  await page.openConsultationAttachment(event({attachmentId:attachmentID}));
  assert.deepEqual(calls.filter(x=>x[0]==='consultationAttachment').map(x=>x[3]),['thumbnail','original']);
  assert.equal(previews.length,1);
  assert.equal(previews[0].current,'wxfile://original');
  assert.equal(previews[0].urls[0],'wxfile://original');
  page.onHide();
  assert.deepEqual(unlinked.sort(),['wxfile://original','wxfile://thumbnail']);
  const viewConsultation={...requests[0],messages:[{id:1,sender_type:'customer',visibility:'public',body:'请看这张现场图',
    attachments:[boundAttachment]}]};
  const screen=text(compiledViews()('detail')({...page.data,__profileAccessMounted:true,customer,
    consultations:[viewConsultation],consultationIndex:0,
    consultationMessages:[{id:1,attachments:[boundAttachment],body:'请看这张现场图'}]}));
  assert.match(screen,/请看这张现场图/);
  assert.match(screen,/查看原图/);
  assert.ok(handlers(compiledViews()('detail')({...page.data,__profileAccessMounted:true,customer,
    consultations:[viewConsultation],consultationIndex:0,
    consultationMessages:[{id:1,attachments:[boundAttachment]}]}),'openConsultationAttachment').length>=1);
});

test('YJ112 设计师页面隐藏后迟到的缩略图不能写回，换号后迟到的原图不能预览',async()=>{
  let resolveThumbnail;
  const first=mount('detail',{id:'c100'},{
    consultation:async()=>attachmentThread(),
    consultationAttachment:(_customer,_attachment,variant)=>variant==='thumbnail'
      ?new Promise(resolve=>{resolveThumbnail=resolve;}):Promise.resolve('wxfile://original'),
  });
  await first.page.onShow();
  await tick();
  assert.ok(resolveThumbnail);
  first.page.onHide();
  resolveThumbnail('wxfile://late-thumbnail');
  await tick();
  assert.equal(first.page.data.consultationMessages.length,0);
  assert.doesNotMatch(JSON.stringify(first.page.data),/late-thumbnail/);

  let resolveOriginal;
  const previews=[];
  const second=mount('detail',{id:'c100'},{
    consultation:async()=>attachmentThread(),
    consultationAttachment:(_customer,_attachment,variant)=>variant==='thumbnail'
      ?Promise.resolve('wxfile://thumbnail'):new Promise(resolve=>{resolveOriginal=resolve;}),
  });
  second.wx.previewImage=value=>previews.push(value);
  await second.page.onShow();
  await tick();
  const opening=second.page.openConsultationAttachment(event({attachmentId:attachmentID}));
  await tick();
  assert.ok(resolveOriginal);
  second.switchUser();
  resolveOriginal('wxfile://late-original');
  await opening;
  assert.deepEqual(previews,[]);
  assert.doesNotMatch(JSON.stringify(second.page.data),/late-original/);
});

test('YJ112 设计师切换原咨询后，旧单回包不能覆盖新图或打开旧预览',async()=>{
  const secondID='ca_00000000000000000000000000000003';
  const previews=[],pending=[],removed=[];
  const {page,wx}=mount('detail',{id:'c100'},{
    consultation:async()=>({...thread,requests:requests.map((request,index)=>({...request,
      messages:[{...request.messages[0],attachments:[{...boundAttachment,attachment_id:index?secondID:attachmentID}]}],
    }))}),
    consultationAttachment:(_customer,id,variant)=>new Promise(resolve=>pending.push({id,variant,resolve})),
  });
  wx.previewImage=value=>previews.push(value.current);
  wx.getFileSystemManager=()=>({unlink:value=>removed.push(value.filePath)});
  await page.onShow();
  page.chooseConsultation(event({},0));
  const oldOpening=page.openConsultationAttachment(event({attachmentId:attachmentID}));
  page.chooseConsultation(event({},1));
  assert.equal(page.data.openingConsultationAttachment,'');
  assert.deepEqual(pending.map(x=>[x.id,x.variant]),[[attachmentID,'thumbnail'],[attachmentID,'original'],[secondID,'thumbnail']]);
  pending[2].resolve('wxfile://new-thumbnail');
  await tick();
  const newOpening=page.openConsultationAttachment(event({attachmentId:secondID}));
  pending[0].resolve('wxfile://old-thumbnail');
  pending[1].resolve('wxfile://old-original');
  await oldOpening;
  await tick();
  assert.equal(page.data.consultationMessages[0].attachments[0].local_url,'wxfile://new-thumbnail');
  assert.equal(page.data.openingConsultationAttachment,secondID);
  assert.deepEqual(previews,[]);
  assert.deepEqual(removed.sort(),['wxfile://old-original','wxfile://old-thumbnail']);
  pending[3].resolve('wxfile://new-original');
  await newOpening;
  assert.deepEqual(previews,['wxfile://new-original']);
});

test('YJ112 原图权限变化会显示错误并重新读取，网络失败保留重试入口',async()=>{
  let attempts=0;
  const {page,calls}=mount('detail',{id:'c100'},{
    consultation:async()=>attachmentThread(),
    consultationAttachment:async(_customer,_attachment,variant)=>{
      if(variant==='thumbnail')return 'wxfile://thumbnail';
      if(++attempts===1)throw Object.assign(Error('客户归属已变化，请刷新后重试'),{statusCode:403});
      throw Object.assign(Error('咨询图片加载失败，请重试'),{networkError:true});
    },
  });
  await page.onShow();
  await page.openConsultationAttachment(event({attachmentId:attachmentID}));
  await tick();
  assert.equal(calls.filter(x=>x[0]==='consultation').length,2);
  await page.openConsultationAttachment(event({attachmentId:attachmentID}));
  assert.match(page.data.consultationAttachmentError,/加载失败/);
  assert.equal(page.data.openingConsultationAttachment,'');
});

test('YJ112 设计师附件下载签名覆盖完整 variant 查询参数，换号后的回包被拒绝',async()=>{
  const h=designerAttachmentAPIHarness();
  await h.api.consultationAttachment('c100',attachmentID,'thumbnail');
  await h.api.consultationAttachment('c100',attachmentID,'original');
  assert.deepEqual(h.signed.map(([signedPath])=>signedPath),h.downloads.map(item=>{
    const url=new URL(item.url);return url.pathname+url.search;
  }));
  assert.match(h.signed[0][0],/\?variant=thumbnail$/);
  assert.doesNotMatch(h.signed[1][0],/\?/);
  await assert.rejects(h.api.consultationAttachment('c100','bad-id','original'),/编号无效/);

  h.manual();
  const pending=h.api.consultationAttachment('c100',attachmentID,'original');
  const request=h.downloads.at(-1);
  h.switchUser();
  request.success({statusCode:200,tempFilePath:'wxfile://old-account'});
  await assert.rejects(pending,error=>error.statusCode===401&&/账号已变更/.test(error.message));
});

test('YJ063/075 团队档案不把客户档案版本显示为来源方案版本',async()=>{
  const {page}=mount('team',{view:'detail',id:'c100'},{
    teamDetail:async()=>({customer:{...customer,consultationNo:'ZX2026123000000012',demandSummary:'三层新中式别墅'},
      timeline:[],tasks:[],reminders:[]}),
  });
  await page.onShow();
  assert.equal(page.data.customer.version,5);
  const screen=text(compiledViews()('team')({...page.data,__profileAccessMounted:true}));
  assert.match(screen,/咨询 ZX2026123000000012/);
  assert.doesNotMatch(screen,/来源方案 V5|来源方案 V/);
});

test('YJ055/057 首次分配先预览再确认，版本、截止时间、负责人与预览哈希保持一致',async()=>{
  const previews=[],assigns=[];
  const {page,calls}=mount('team',{view:'detail',id:'c100'},{
    teamDetail:async()=>({customer:{...customer,ownerUsername:null,ownerName:'待分配',assignable:true},timeline:[],tasks:[],reminders:[]}),
    operation:async(action,body)=>{
      if(action==='assign/preview') {previews.push(body);return {previewHash:'hash-preview-1',target:{username:target.username,customers:8,today:1,overdue:0},rules:{maxDeadlineDays:30}};}
      if(action==='assign') {assigns.push(body);return {id:'c100',version:body.version+1,ownerUsername:target.username,taskId:88,dueAt:body.dueAt,existed:false};}
      throw Error(action);
    },
  });
  await page.onShow();
  assert.equal(page.data.canAssign,true);
  await page.startAssign(event({id:'c100'}));
  page.operationInput(event({key:'target'},1));
  page.operationInput(event({key:'reason'},'机构分配首次联系'));
  page.setData({operationDate:futureDay(),operationTime:'15:00'});
  await page.previewOperation();
  const first=previews[0];
  assert.equal(first.customerId,'c100');assert.equal(first.version,5);assert.equal(first.ownerUsername,target.username);
  assert.equal(Date.parse(first.dueAt),Date.parse(futureDay()+'T15:00:00+08:00'));
  const previewScreen=text(compiledViews()('team')({...page.data,__profileAccessMounted:true}));
  assert.match(previewScreen,/接收人 李设计师/);
  assert.doesNotMatch(previewScreen,/managed-44/);
  const pending=page.confirmOperation();await page.confirmOperation();await pending;
  assert.equal(assigns.length,1);
  assert.equal(assigns[0].previewHash,'hash-preview-1');
  assert.equal(assigns[0].commandId,first.commandId);
  assert.equal(assigns[0].dueAt,first.dueAt);
  assert.equal(calls.find(x=>x[0]==='operation'&&x[1]==='assign')[3],granted.version);
});

test('YJ069/070 催办使用当前负责人和客户版本，已读状态不显示为已办结',async()=>{
  const {page,calls}=mount('team',{view:'detail',id:'c100'},{
    teamDetail:async()=>({customer,timeline:[],tasks:[{id:1,kind:'first_contact',title:'首次联系并完善客户资料',status:'pending',dueAt:'2026-12-31T08:00:00Z'}],
      reminders:[{id:2,kind:'manual',status:'read',content:'请今天联系',deadline:'2026-12-31T09:00:00Z',readAt:'2026-12-30T09:00:00Z'}]}),
    operation:async(action,body)=>({id:'reminder-1',version:body.version,status:'pending'}),
  });
  await page.onShow();
  assert.equal(page.data.canRemind,true);
  assert.equal(page.data.tasks[0].statusText,'待处理');
  assert.equal(page.data.reminders[0].statusText,'已读 · 未办结');
  page.startRemind(event({id:'c100'}));
  page.operationInput(event({key:'content'},'请在约定时间前完成首次联系'));
  page.setData({operationDate:futureDay(),operationTime:'15:00'});
  await page.confirmOperation();
  const sent=calls.find(x=>x[0]==='operation'&&x[1]==='remind');
  assert.equal(sent[2].customerId,'c100');assert.equal(sent[2].version,5);
  assert.equal(sent[2].ownerUsername,'managed-33');assert.equal(Date.parse(sent[2].deadline),Date.parse(futureDay()+'T15:00:00+08:00'));
  assert.equal(sent[3],granted.version);
});

test('YJ097 已转高意向访客只跳转服务端确认的站内档案目标',async()=>{
  const target='/pages/designercrm/team/team?view=detail&id=c100';
  const {page,nav}=mount('team',{view:'intents'},{
    intents:async()=>({visitors:3,high:3,converted:2,unconverted:1,members:[],items:[
      {label:'赵女士',converted:false,shares:1},
      {label:'王先生',converted:true,shares:1,can_open:true,target},
      {label:'无权访客',converted:true,shares:1,can_open:false,target:'https://evil.example/customer'},
    ]}),
  });
  await page.onShow();
  assert.equal(page.data.intents.items[1].target,target);
  page.openIntent(event({index:0}));
  page.openIntent(event({index:2}));
  assert.deepEqual(nav,[]);
  await page.openIntent(event({index:1}));
  assert.deepEqual(nav,[target]);
  const screen=text(compiledViews()('team')({...page.data,__profileAccessMounted:true}));
  assert.match(screen,/已转客户 ›/);
  assert.ok(handlers(compiledViews()('team')({...page.data,__profileAccessMounted:true}),'openIntent').length>=1);
});

test('YJ101 催办弹层直接显示服务端逾期 1 天和 2 天',async()=>{
  for(const days of [1,2]) {
    const {page}=mount('team',{view:'detail',id:'c100'},{
      teamDetail:async()=>({customer:{...customer,overdue:true,overdueDays:days,
        nextFollowupAt:new Date(Date.now()-days*86400000).toISOString()},
        timeline:[],tasks:[],reminders:[]}),
    });
    await page.onShow();
    await page.startRemind(event({id:'c100'}));
    assert.equal(page.data.operationCustomer.overdueDays,days);
    const screen=text(compiledViews()('team')({...page.data,__profileAccessMounted:true}));
    assert.match(screen,new RegExp('已逾期 '+days+' 天'));
  }
});

test('YJ073/074/076 单客转交带原负责人，旧预览冲突后不能直接重试',async()=>{
  const {page,calls,api}=mount('team',{view:'detail',id:'c100'},{operation:async(action,body)=>{
    if(calls.filter(x=>x[0]==='operation').length===1) throw Object.assign(Error('版本变化'),{statusCode:409});
    return {id:'c100',version:body.version+1,ownerUsername:body.toUsername};
  }});
  await page.onShow();await page.startTransfer(event({id:'c100'}));
  page.operationInput(event({key:'target'},1));page.operationInput(event({key:'reason'},'值班调整'));
  await page.confirmOperation();
  assert.equal(page.data.operationStale,true,JSON.stringify({error:page.data.operationError,operation:page.data.operation,calls:calls.filter(x=>x[0]==='operation')}));
  await page.confirmOperation();
  assert.equal(calls.filter(x=>x[0]==='operation').length,1);
  api.operation=async(action,body)=>({id:'c100',version:body.version+1,ownerUsername:body.toUsername});
  await page.onShow();await page.startTransfer(event({id:'c100'}));page.operationInput(event({key:'target'},1));page.operationInput(event({key:'reason'},'值班调整'));
  await page.confirmOperation();
  const sent=calls.filter(x=>x[0]==='operation').at(-1);
  assert.equal(sent[2].fromUsername,'managed-33');assert.equal(sent[2].toUsername,target.username);assert.equal(sent[2].version,5);
});

test('YJ077/078/079/080 离职交接使用完整服务端预览，批次结果保留失败项且企微明确延期',async()=>{
  const bodies=[];
  const {page}=mount('team',{view:'person',owner:member.username},{
    operation:async(action,body)=>{
      bodies.push([action,body]);
      if(action==='handover/preview') return {previewHash:'handover-hash',items:[{customerId:'c1',customerNumber:'N1',version:2,taskCount:1,transferable:true},{customerId:'c2',customerNumber:'N2',version:3,taskCount:0,transferable:false,reason:'已进入公海'}],
        counts:{total:205,taskCount:18},wecom:{status:'deferred',total:3}};
      if(action==='handover') return {batchId:'H100',status:'partial',totalCount:2,successCount:1,failedCount:1,skippedCount:0,taskCount:1,wecomTotal:3,wecomPending:3,wecomStatus:'pending',existed:false};
      if(action==='handover/status') return {batch:{batchId:'H100',status:'partial',totalCount:2,successCount:1,failedCount:1,skippedCount:0,taskCount:1,wecomTotal:3,wecomPending:3,wecomStatus:'pending'},
        items:[{customerId:'c1',customerNumber:'N1',status:'success',taskCount:1},{customerId:'c2',customerNumber:'N2',status:'skipped',reason:'已进入公海',retryable:false}],wecom:{status:'pending',total:3,pending:3}};
      throw Error(action);
    },
  });
  await page.onShow();
  await page.startHandover(event({from:member.username}));
  page.operationInput(event({key:'target'},1));page.operationInput(event({key:'reason'},'设计师离职'));
  await page.previewOperation();
  assert.equal(page.data.operation,'handover',page.data.operationError);
  assert.equal(page.data.operationPreview.counts.total,205);
  assert.equal(page.data.operationPreview.items[1].reason,'已进入公海');
  await page.confirmOperation();
  const execution=bodies.find(x=>x[0]==='handover');
  assert.equal(execution[1].previewHash,'handover-hash');
  assert.equal(execution[1].items,undefined);
  assert.equal(execution[1].fromUsername,member.username);
  assert.equal(execution[1].toUsername,target.username);
  assert.equal(page.data.operationResult.batch.status,'partial');
  assert.equal(page.data.operationResult.items[1].statusText,'已跳过');
  assert.match(page.data.operationResult.wecomText,/延期|未执行/);
});

test('YJ006/012/075/076 无操作权限不展示入口，撤权与换号清空操作草稿和预览',async()=>{
  const {page,calls,api,switchUser}=mount('team',{view:'detail',id:'c100'},{teamAccess:async()=>({...granted,permissions:['view']})});
  await page.onShow();
  for(const method of [page.startAssign,page.startRemind,page.startTransfer]) method.call(page,event({id:'c100'}));
  assert.equal(page.data.operation,'');
  assert.equal(calls.some(x=>x[0]==='operation'),false);
  api.teamAccess=async()=>({...granted,permissions:['view','assign','remind','transfer','handover']});
  await page.onShow();await page.startTransfer(event({id:'c100'}));page.operationInput(event({key:'reason'},'待提交草稿'));
  switchUser();await page.onShow();
  assert.equal(page.data.operationReason,'');assert.equal(page.data.operationPreview,null);
  assert.equal(page.data.customer,null);
});

test('YJ079/080 可重试交接失败项沿用原批次和预览，已成功项不重新建单',async()=>{
  const executions=[];let reads=0;
  const {page}=mount('team',{view:'person',owner:member.username},{
    operation:async(action,body)=>{
      if(action==='handover/preview') return {previewHash:'retry-preview',items:[{customerId:'c1',version:1,transferable:true}],counts:{total:1,taskCount:1},wecom:{status:'deferred',total:0}};
      if(action==='handover') {
        executions.push(body);
        return {batchId:'H200',status:reads?'completed':'partial',totalCount:1,successCount:reads?1:0,failedCount:reads?0:1,skippedCount:0,taskCount:1,wecomTotal:0,wecomPending:0,wecomStatus:'not_required'};
      }
      if(action==='handover/status') {
        reads++;
        return {batch:{batchId:'H200',status:reads>1?'completed':'partial',totalCount:1,successCount:reads>1?1:0,failedCount:reads>1?0:1,skippedCount:0,taskCount:1,wecomTotal:0,wecomPending:0,wecomStatus:'not_required'},
          items:[{customerId:'c1',status:reads>1?'success':'failed',retryable:true,reason:reads>1?'':'暂时失败'}],wecom:{status:'not_required',total:0,pending:0}};
      }
      throw Error(action);
    },
  });
  await page.onShow();await page.startHandover(event({from:member.username}));
  page.operationInput(event({key:'target'},1));page.operationInput(event({key:'reason'},'离职交接'));
  await page.previewOperation();await page.confirmOperation();
  assert.equal(page.data.operationResult.hasRetryable,true);
  await page.retryHandover();
  assert.equal(executions.length,2);
  assert.equal(executions[0].commandId,executions[1].commandId);
  assert.equal(executions[0].previewHash,executions[1].previewHash);
  assert.equal(page.data.operationResult.batch.status,'completed');
  assert.equal(page.data.operationResult.hasRetryable,false);
});

test('YJ063/064 咨询读取与回复使用固定客户路径，团队写操作携带当前授权版本',async()=>{
  const sent=[];
  const phase3={module:{exports:{}},require:()=>({generateRequestParams:(token,body,path)=>({path}),paramsToHeaders:p=>p}),
    wx:{getStorageSync:()=> 'session',request:r=>{sent.push(r);r.success({statusCode:200,data:{code:0,data:{id:'c'}}});}}};
  vm.runInNewContext(fs.readFileSync(path.join(root,'../../utils/phase3-api.js'),'utf8'),phase3);
  const client={module:{exports:{}},require:()=>phase3.module.exports};
  vm.runInNewContext(fs.readFileSync(path.join(root,'api.js'),'utf8'),client);
  await client.module.exports.consultation('c100');
  await client.module.exports.replyConsultation('c100',{version:4,consultation_id:12,body:'公开回复',idempotency_key:'reply-000001'});
  await client.module.exports.operation('assign',{customerId:'c100',version:5},7);
  assert.match(sent[0].url,/\/customers\/c100\/consultation$/);
  assert.match(sent[1].url,/\/customers\/c100\/consultation\/reply$/);
  assert.match(sent[2].url,/\/team\/assign$/);
  assert.equal(sent[2].header['X-CRM-Grant-Version'],'7');
  assert.equal(sent[1].header['X-CRM-Grant-Version'],undefined);
});

test('YJ006/012/055-080 微信编译模板按权限展示分配、催办、转交和交接，原咨询门禁内才可回复',
  {skip:!fs.existsSync(compiler)?'需要微信 WXML 编译器':false},async()=>{
    const render=compiledViews();
    const readonly=mount('team',{view:'detail',id:'c100'},{
      teamAccess:async()=>({...granted,permissions:['view']}),
    });
    await readonly.page.onShow();
    const readOnlyTree=render('team')({...readonly.page.data,__profileAccessMounted:true});
    for(const handler of ['startAssign','startRemind','startTransfer','startHandover']) {
      assert.equal(handlers(readOnlyTree,handler).length,0,handler+' 不应在只读权限下出现');
    }
    assert.match(JSON.stringify(readOnlyTree),/王先生/);

    const allowed=mount('team',{view:'detail',id:'c100'},{
      teamDetail:async()=>({customer,
        timeline:[],tasks:[],reminders:[]}),
    });
    await allowed.page.onShow();
    await allowed.page.startRemind(event({id:'c100'}));
    const allowedTree=render('team')({...allowed.page.data,__profileAccessMounted:true});
    assert.equal(handlers(allowedTree,'startAssign').length,0,'已有负责人时不显示首次分配');
    assert.equal(handlers(allowedTree,'startRemind').length,1,'有催办权限时保留入口');
    assert.equal(handlers(allowedTree,'confirmOperation').length,1);
    assert.match(text(allowedTree),/站内催办/);
    await allowed.page.closeOperation();
    await allowed.page.startTransfer(event({id:'c100'}));
    const transferTree=render('team')({...allowed.page.data,__profileAccessMounted:true});
    assert.match(text(transferTree),/原负责人 陈设计师/);
    assert.doesNotMatch(text(transferTree),/managed-33/);
    assert.equal(handlers(transferTree,'confirmOperation').length,1);

    const assignment=mount('team',{view:'detail',id:'c100'},{
      teamDetail:async()=>({customer:{...customer,assignable:true,ownerUsername:null,ownerName:'待分配'},
        timeline:[],tasks:[],reminders:[]}),
    });
    await assignment.page.onShow();
    const assignmentTree=render('team')({...assignment.page.data,__profileAccessMounted:true});
    assert.equal(handlers(assignmentTree,'startAssign').length,1);
    assert.equal(handlers(assignmentTree,'startRemind').length,0);
    assert.equal(handlers(assignmentTree,'startTransfer').length,0);

    const handover=mount('team',{view:'person',owner:member.username});
    await handover.page.onShow();
    const beforeHandover=render('team')({...handover.page.data,__profileAccessMounted:true});
    assert.equal(handlers(beforeHandover,'startHandover').length,1);
    await handover.page.startHandover(event({from:member.username}));
    handover.page.operationInput(event({key:'target'},1));
    handover.page.operationInput(event({key:'reason'},'设计师离职'));
    handover.page.setData({operationPreview:{previewHash:'preview-native',items:[],counts:{total:205,taskCount:18},wecom:{status:'deferred',total:3}}});
    const previewTree=render('team')({...handover.page.data,__profileAccessMounted:true});
    assert.match(text(previewTree),/陈设计师/);
    assert.doesNotMatch(text(previewTree),/managed-33/);
    assert.match(text(previewTree),/共 205 位客户 · 18 项未完成任务/);
    assert.match(text(previewTree),/企业微信关系 3 项，接替继续延期/);
    assert.doesNotMatch(text(previewTree),/当前已执行|已发送企业微信/);

    const consultation=mount('detail',{id:'c100'});
    await consultation.page.onShow();
    const multiple=render('detail')({...consultation.page.data,__profileAccessMounted:true});
    assert.equal(handlers(multiple,'startConsultationReply').length,0,'多张原咨询未选择时不能回复');
    assert.equal(nodes(multiple).filter(node=>node.attr?.bindchange==='chooseConsultation').length,1);
    consultation.page.chooseConsultation(event({},1));
    consultation.page.startConsultationReply();
    consultation.page.consultationInput(event({},'仅针对第二张原咨询公开回复'));
    const replyTree=render('detail')({...consultation.page.data,__profileAccessMounted:true});
    assert.match(text(replyTree),/ZX2026123000000012/);
    assert.match(text(replyTree),/三层原单回复/);
    assert.doesNotMatch(text(replyTree),/不得泄露的内部记录|ZX2026123000000011/);
    assert.equal(handlers(replyTree,'submitConsultationReply').length,1);
    assert.equal(handlers(replyTree,'startConsultationReply').length,0);
    const guarded=render('detail')({...consultation.page.data,__profileAccessMounted:false});
    assert.equal(guarded.children.length,1);
    assert.equal(guarded.children[0].attr.id,'profileAccessGuard');
    assert.doesNotMatch(JSON.stringify(guarded),/王先生|三层原单回复|submitConsultationReply/);
});

const dAccess={...granted,canonical:true,userId:7,groupLabels:[{key:'g1',name:'设计一组'},{key:'g2',name:'设计二组'}]};
const dMember={...member,active:true,groupId:'g1',miniUserId:3};
const dTarget={...target,groupId:'g1',miniUserId:4};
const dUser={...customer,groupId:'g1'};
function dTeam(view='detail',overrides={}){
  return mount('team',{view,id:'c100',owner:dMember.username},{
    teamAccess:async()=>dAccess,teamDetail:async()=>({customer:dUser,timeline:[],tasks:[],reminders:[]}),
    members:async()=>({items:[dMember,dTarget],total:2}),customers:async()=>({items:[dUser],total:1}),...overrides,
  });
}
test('V062/V063 团队列表按独立动作显示站内催办或受限提示，切组不留失效权限', {skip:!fs.existsSync(compiler)},async()=>{
  const render=compiledViews()('team');
  const h=dTeam('customers',{teamAccess:async()=>({...dAccess,role:'supervisor',groupId:'g1',groupName:'设计一组',permissions:['view','remind']}),
    customers:async()=>({items:[dUser,{...dUser,id:'new',ownerUsername:'',assignable:true}],total:2}),
    operation:async()=>({id:'remind-1'})});
  await h.page.onShow();
  const tree=render({...h.page.data,__profileAccessMounted:true});
  assert.equal(handlers(tree,'startAssign').length,0);assert.equal(handlers(tree,'startRemind').length,1);
  assert.match(text(tree),/设计一组/);assert.match(text(tree),/未获分配权限/);
  assert.match(text(tree),/2 位客户/);
  assert.ok(JSON.stringify(tree).includes('搜索姓名、编号或项目'));
  const before=h.calls.length;
  await h.page.startRemind(event({id:'c100'}));
  assert.equal(h.calls.length,before,'催办接收人固定，无需获取候选人');
  const opened=render({...h.page.data,__profileAccessMounted:true});
  assert.match(text(opened),/仅发送站内提醒/);
  h.page.operationInput(event({key:'content'},'请继续联系'));
  await Promise.all([h.page.confirmOperation(),h.page.confirmOperation()]);
  assert.equal(h.calls.filter(c=>c[0]==='operation').length,1);
  assert.equal(h.calls.find(c=>c[0]==='operation')[2].ownerUsername,dMember.username);
});
test('V063 本组接收人必须在职、同组且允许接单',async()=>{
  const h=dTeam('detail',{teamAccess:async()=>({...dAccess,role:'supervisor',groupId:'g1',groupName:'设计一组'}),
    members:async()=>({items:[dMember,dTarget,{...dTarget,username:'outside',groupId:'g2'},{...dTarget,username:'left',active:false}],total:4})});
  await h.page.onShow();await h.page.startTransfer(event({id:'c100'}));
  assert.deepEqual(Array.from(h.page.data.operationReceivers,v=>v.username),['',target.username]);
  assert.equal(h.page.data.canHandover,false);
});
test('V064/V065 团队页通过小程序账号进入统一盘点，缺少账号禁止回退旧批次',async()=>{
  const h=dTeam('person');
  await h.page.onShow();await h.page.startHandover(event({from:dMember.username}));
  assert.equal(h.nav[0],'/pages/organization/manage?view=exit&userId=3');
  assert.equal(h.page.data.operation,'');
  const b=dTeam('person',{members:async()=>({items:[member],total:1})});
  await b.page.onShow();await b.page.startHandover(event({from:member.username}));
  assert.equal(b.nav.length,0);assert.equal(b.page.data.operation,'');
});
async function openTransfer(h){
  await h.page.onShow();await h.page.startTransfer(event({id:'c100'}));
  h.page.operationInput(event({key:'target'},1));h.page.operationInput(event({key:'reason'},'值班调整'));
}
test('V074 明确拒绝后重新核实查看权并读当前档案，关闭原转交',async()=>{
  const h=dTeam('detail',{operation:async()=>{throw Object.assign(Error('已撤销转交'),{statusCode:403})}});
  await openTransfer(h);
  h.api.teamAccess=async()=>({...dAccess,version:8,permissions:['view']});
  await h.page.confirmOperation();
  assert.equal(h.page.data.operation,'');assert.equal(h.page.data.canTransfer,false);
  assert.equal(h.page.data.customer.ownerName,dUser.ownerName);assert.match(h.page.data.transferNotice,/未执行/);
  assert.equal(h.calls.filter(x=>x[0]==='teamDetail').length,2);
  assert.equal(h.calls.filter(x=>x[0]==='teamDetail').at(-1)[2],8);
});
test('V075 断回包跨页面按原编号查结果，禁止重发或保留接收人资料',async()=>{
  const receipts=require('../miniprogram/pages/designercrm/team/transfers');let cmd,lookups=0;
  const h=dTeam('detail',{operation:async(action,body)=>{
    if(action==='transfer'){cmd=body.commandId;throw Object.assign(Error('断回包'),{networkError:true})}
    throw Error('提交之后请重新打开');
  }});
  await openTransfer(h);await h.page.confirmOperation();await h.page.confirmOperation();
  assert.match(h.page.data.transferNotice,/待核对|尚未确认/);assert.equal(h.page.data.canTransfer,false);
  assert.equal(h.calls.filter(x=>x[1]==='transfer').length,1);
  assert.equal(h.page.data.customer,null);assert.equal(h.page.data.canRemind,false);
  const render=compiledViews()('team');
  const pending=render({...h.page.data,__profileAccessMounted:true});
  assert.match(text(pending),/查询原操作/);
  assert.doesNotMatch(text(pending),/陈设计师|李设计师|王先生|站内催办|转交客户/);
  h.api.operation=async(action)=>{assert.equal(action,'transfer/status');return {state:'unknown'};};
  await h.page.retry();
  assert.equal(h.page.data.customer,null);assert.equal(h.page.data.transferPending,true);
  assert.equal(h.calls.filter(x=>x[0]==='teamDetail').length,1);
  assert.equal(receipts.receipt(dAccess,dUser.id),cmd);assert.equal(receipts.receipt({...dAccess,userId:123},dUser.id),'');
  assert.equal(receipts.receipt({...dAccess,organizationId:123},dUser.id),'');
  h.page.onHide();h.page.onUnload();
  const b=dTeam('detail',{operation:async(action,body)=>{
    assert.equal(action,'transfer/status');assert.equal(body.commandId,cmd);assert.equal(body.customerId,dUser.id);
    lookups++;return {state:'succeeded'};
  }});
  await b.page.onShow();
  assert.equal(lookups,1);assert.equal(receipts.receipt(dAccess,dUser.id),'');assert.match(b.page.data.transferNotice,/已完成/);
  assert.ok(b.calls.findIndex(x=>x[0]==='operation')<b.calls.findIndex(x=>x[0]==='teamDetail'));
});
test('V075 转交后失去查看权仅显示安全入口，不查客户或显示上位姓名',async()=>{
  const h=dTeam('detail',{operation:async()=>{throw Object.assign(Error('拒绝'),{statusCode:403})}});
  await openTransfer(h);h.api.teamAccess=async()=>({allowed:false});await h.page.confirmOperation();
  assert.equal(h.page.data.customer,null);assert.equal(h.page.data.accessDenied,true);
  assert.doesNotMatch(JSON.stringify(h.page.data),/陈设计师|李设计师|王先生|managed-/);
  assert.equal(h.calls.filter(x=>x[0]==='teamDetail').length,1);
});
test('V075 查到原转交成功但读回档案断网时，再次打开仍能在原编号下核对结果',async t=>{
  const receipts=require('../miniprogram/pages/designercrm/team/transfers');
  const cmd='transfer-test-network';
  receipts.remember(dAccess,dUser.id,cmd);
  t.after(()=>receipts.remember(dAccess,dUser.id,''));
  const status=async(action,body)=>{
    assert.equal(action,'transfer/status');assert.equal(body.commandId,cmd);
    return {state:'succeeded'};
  };
  const h=dTeam('detail',{operation:status,teamDetail:async()=>{throw Error('断网')}});
  await h.page.onShow();
  assert.match(h.page.data.error,/断网/);
  assert.equal(receipts.receipt(dAccess,dUser.id),cmd);
  h.page.onUnload();
  const reopened=dTeam('detail',{operation:status});
  await reopened.page.onShow();
  assert.match(reopened.page.data.transferNotice,/已完成/);
  assert.equal(receipts.receipt(dAccess,dUser.id),'');
  await reopened.page.load(true,true);
  assert.match(reopened.page.data.transferNotice,/已完成/);
  assert.equal(reopened.calls.filter(x=>x[1]==='transfer/status').length,1);
  reopened.page.onHide();
  assert.equal(reopened.page.data.transferNotice,'');
});

test('GV027 失去原单权限后马上清除已下载的附件、咨询编号和草稿，允许重新核验',async()=>{
  const removed=[];
  const {page,wx}=mount('detail',{id:'c100'},{
    consultation:async()=>({...attachmentThread(),canReply:true}),
    consultationAttachment:async()=> 'wxfile://g3-thumbnail',
    replyConsultation:async()=>{throw Object.assign(new Error('权限已变更'),{statusCode:403});},
  });
  wx.getFileSystemManager=()=>({unlink:({filePath})=>removed.push(filePath)});
  await page.onShow();await tick();
  page.startConsultationReply();
  page.consultationInput(event({},'不可保留的草稿'));
  await page.submitConsultationReply();
  assert.deepEqual(removed,['wxfile://g3-thumbnail']);
  assert.equal(page.data.canReply,false);
  assert.equal(page.data.consultationLabels.length,0);
  assert.equal(page.data.consultationMessages.length,0);
  assert.equal(page.data.consultationText,'');
  assert.equal(page.data.customer,null);
  await page.reload();
  assert.equal(page.data.consultations.length,1);
});

test('GV027 缩略图授权失败时不能继续显示已失效的图文',async()=>{
  const {page}=mount('detail',{id:'c100'},{
    consultation:async()=>({...attachmentThread(),canReply:true}),
    consultationAttachment:async()=>{throw Object.assign(new Error('已解除关联'),{statusCode:403});},
  });
  await page.onShow();await tick();
  assert.equal(page.data.consultations.length,0);
  assert.equal(page.data.consultationMessages.length,0);
  assert.equal(page.data.canReply,false);
  assert.match(page.data.error,/重新核对|刷新/);
});

test('GV032/GV033/GV034 专业结果、交回和内部建议分权，断回包按原操作号重试',async()=>{
 for (const [role,action,denied] of [['professional','resolve','suggest'],['professional','return_platform','suggest'],['platform','suggest','resolve']]){
  let n=0;
  const {page,calls}=mount('detail',{id:'c100'},{
   consultation:async()=>({available:true,canReply:role==='professional',requests:[{...requests[0],designer_action:role,owner_id:role==='platform'?55:7}]}),
   decideConsultation:async(_,arg)=>{if(!n++)throw new Error('response lost');return {id:arg.consultation_id,version:arg.version+1};},
  });
  await page.onShow();
  page.startConsultationReply(event({action:denied}));
  assert.equal(page.data.consultationForm,false);
  page.startConsultationReply(event({action}));
  page.consultationInput(event({},'处理意见'));
  const pending=page.submitConsultationReply();
  await page.submitConsultationReply();await pending;
  assert.equal(page.data.consultationUncertain,true);
  await page.submitConsultationReply();
  const sent=calls.filter(x=>x[0]==='decideConsultation');
  assert.equal(sent.length,2);assert.equal(sent[0][2].action,action);assert.equal(sent[0][2].consultation_id,11);
  assert.deepEqual(sent[0][2],sent[1][2]);
  assert.equal(calls.filter(x=>x[0]==='replyConsultation').length,0);
 }
});

test('未接待的专业单与已交回的原单不虚构平台接待人',async()=>{
 for(const role of ['professional','waiting_platform']){
  const {page}=mount('detail',{id:'c100'},{consultation:async()=>({available:true,canReply:role==='professional',
    requests:[{...requests[0],status:'pending',designer_action:role,owner_id:0,owner_name:''}]})});
  await page.onShow();
  const view=page.data.consultations[0];
  assert.equal(view.ownerName,role==='professional'?'尚未接待':'平台待接单');
  assert.equal(view.statusText,role==='professional'?'待接待':'待平台接单');
 }
});
