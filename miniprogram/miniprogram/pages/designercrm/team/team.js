'use strict';
const api = require('../api');
const { localTime, sources, stages, intents, planTime } = require('../presentation');
const base = '/pages/designercrm/';
const titles = { overview:'客户管理', customers:'客户管理', members:'设计师客户情况', person:'设计师客户情况', detail:'客户档案', intents:'客户意向' };
const queues = { all:'全部', unassigned:'待分配', following:'跟进中', overdue:'已逾期', high:'高意向', uncontacted:'高意向尚未联系', today:'今日跟进', added:'月新增', won:'月成交' };
const sorts = { customers:'客户数', today:'今日跟进', overdue:'逾期', won:'月成交', added:'月新增', high:'高意向' };
const filters = { keyword:'', queue:'all', stage:0, owner:0, source:0, intent:0, group:0, sort:0 };
const operationEmpty = { operation:'', operationReason:'', operationContent:'', operationTarget:0, operationDate:'', operationTime:'',
  operationReceivers:[], operationPreview:null, operationPreviewHash:'', operationResult:null, operationTitle:'',operationPreviewing:false,
  operationSaving:false, operationStale:false, operationUncertain:false, operationError:'', operationCustomer:null, operationFrom:'' };
const empty = { rows:[], more:false, ready:false, error:'', total:0, member:null, overview:null, intents:null,
  customer:null, timeline:[], plan:null, planText:'', planError:'', opening:false, owners:[], groups:[], groupKeys:[], groupLabels:[], updated:'',
  permissions:[], accessDenied:false, transferNotice:'', transferPending:false, tasks:[], reminders:[], canAssign:false, canRemind:false, canTransfer:false, canHandover:false, ...operationEmpty };
const blank = { ...empty, personal:false, canApprove:false, scope:'', role:'', loading:false };
const pendingTransfer = { ...blank,ready:true,transferPending:true,transferNotice:'转交结果尚未确认，请查询原操作，勿重复转交。' };
const event = e => e.currentTarget.dataset;
const has = (o,k) => Object.prototype.hasOwnProperty.call(o,k);
const display = (s,n=80) => String(s || '').slice(0,n);
const validId = value => typeof value === 'string' && value.length && value.length <= 128 && !/[/\\?%#\r\n]/.test(value);
const navigate = page => wx.navigateTo({ url:base+page, fail:()=>wx.showToast({title:'请返回上一级重新打开',icon:'none'}) });
const list = v => Array.isArray(v) ? v : [];
const operationKey = prefix => prefix+'_'+Date.now().toString(36)+'_'+Math.random().toString(36).slice(2,10);
const operationTime = () => {
  const value=localTime(new Date(Date.now()+30*60000).toISOString());
  return {operationDate:value.slice(0,10),operationTime:value.slice(11)};
};
const taskStatus={pending:'待处理',completed:'已完成',cancelled:'已取消',processing:'处理中'};
const reminderStatus={pending:'待处理',read:'已读 · 未办结',processed:'已办理',overdue:'已逾期',invalidated:'已失效'};
function taskView(task) {
  return {id:task.id,kind:task.kind==='first_contact'?'首次联系':'客户待办',title:task.title || '',
    statusText:taskStatus[task.status] || '待核对',dueAt:localTime(task.dueAt),completedAt:localTime(task.completedAt),result:task.result || ''};
}
function reminderView(reminder) {
  return {id:reminder.id,kind:reminder.kind==='first_contact'?'首次联系提醒':'跟进提醒',statusText:reminderStatus[reminder.status] || '待核对',
    content:reminder.content || '',deadline:localTime(reminder.deadline),readAt:localTime(reminder.readAt),processedAt:localTime(reminder.processedAt)};
}
const batchStatus={processing:'交接处理中',partial:'部分交接成功',completed:'交接已完成',failed:'交接失败'};
const itemStatus={pending:'待交接',success:'已交接',failed:'交接失败',skipped:'已跳过'};
function handoverResult(result) {
  const batch=result?.batch || result || {};
  const items=list(result?.items).map(item=>({...item,statusText:itemStatus[item.status] || '待核对',
    reason:item.reason || '',retryable:item.retryable===true}));
  const wecomStatus=batch.wecomStatus || result?.wecom?.status || 'deferred';
  return {...batch,batch,statusText:batchStatus[batch.status] || '待核对',items,
    hasRetryable:items.some(item=>item.retryable && ['pending','failed'].includes(item.status)),
    wecomText:wecomStatus==='not_required'?'无企业微信关系需要接替':'企业微信接替继续延期，当前未执行'};
}
const makeMetrics = (source,keys) => keys.map(key=>({key,value:source[key],label:key==='all'?'名下客户':queues[key]}));
function staff(m,labels) {
  const {username,name,groupId,active,customers,today,overdue,won,added,high} = m;
  return {username,name,groupId,groupName:groupLabel(labels,groupId),miniUserId:m.miniUserId,active,customers,today,overdue,won,added,high,
    label:name+(active===false?' · 待交接':''),initial:display(name,1), metrics:makeMetrics({...m,all:customers},['all','added','won','high'])};
}
// The management view never shares the personal detail object or its unrestricted fields.
function card(c,labels) {
  return { id:c.id, name:c.name, groupName:groupLabel(labels,c.groupId), number:c.customerNumber, ownerName:c.ownerName || '待分配', initial:display(c.name,1),
    ownerUsername:c.ownerUsername || '', canRemind:!!c.ownerUsername && ['new','following','paused'].includes(c.stage), version:c.version, assignable:c.assignable===true, consultationNo:c.consultationNo || '',
    demandSummary:c.demandSummary || '', contactPreference:c.contactPreference || '', assignedAt:localTime(c.assignedAt),
    firstFollowupAt:localTime(c.firstFollowupAt),
    origin:c.originName || '', category:c.category, buildingArea:c.buildingArea, source:sources[c.source] || '其他来源', stage:c.stage, stageText:stages[c.stage] || '待核实',
    intent:intents[c.intent] || '', overdue:c.overdue === true,
    overdueDays:Number.isSafeInteger(c.overdueDays) && c.overdueDays>0?c.overdueDays:0, uncontacted:c.uncontacted===true, next:planTime(c),
    last:localTime(c.lastFollowupAt), updated:localTime(c.updatedAt) };
}
function history(h) {
  const kinds = {merge:'合并档案',unlink:'解除关联',restore:'恢复档案',release:'进入公海',activate:'重新激活',source:'补充来源',won:'确认成交',decision:'审批',assign:'分配客户',assigned:'分配客户',transfer:'转交客户',followup:'日常跟进',communication:'需求沟通',quotation:'报价',drawing:'图纸',report:'报备客户',claim:'认领客户',deal:'成交',archive:'归档',first_assignment:'机构首次分配',manual_reminder:'站内催办',handover:'离职交接'};
  const outcomes = {contacted:'已联系', no_reply:'未回复',no_answer:'未接听',internal:'内部记录'};
  return {id:h.id,customerId:h.customerId,customerName:h.customerName,kind:kinds[h.kind] || '业务变更',
    stage:stages[h.stage] || '',operator:h.operatorName,outcome:outcomes[h.outcome] || '',date:localTime(h.createdAt),next:localTime(h.nextFollowupAt)};
}
function intentSummary(d) {
  const metric = x => ({visitors:x.visitors,high:x.high,converted:x.converted,unconverted:x.unconverted,
    rateText:x.high>0 && Number.isFinite(x.rate)?x.rate.toFixed(1)+'%':'暂无数据'});
  return {...metric(d),members:list(d.members).map(x=>({...metric(x),name:x.name,username:x.username})),
    items:list(d.items).map(x=>({label:x.label,converted:x.converted===true,shares:x.shares,
      stateLabel:({waiting_customer:'待主动咨询',syncing:'待同步',review:'待核实',inaccessible:'不可访问',ready:'已建档'})[x.state] || '',
      canOpen:x.converted===true && x.can_open===true && typeof x.target==='string',target:x.target || ''}))};
}
const groupLabel = (labels,key) => list(labels).find(item=>item.key===key)?.name || key || '';
const transfers = require('./transfers');
const grantStamp = a => [a.organizationId,a.role,a.groupId,a.version].join('/');
function confirmNamedRead() {
  return new Promise(resolve=>wx.showModal({
    title:'实名阅读',
    content:'该方案需要实名阅读，打开后会按原规则记录本人阅读。是否继续？',
    confirmText:'继续阅读',cancelText:'取消',confirmColor:'#744125',cancelColor:'#5f564e',
    success:result=>resolve(result.confirm===true),fail:()=>resolve(false),
  }));
}
function checkedPlan(data,plan) {
  if (data.available===false || data.contentId!==plan.contentId || data.version!==plan.version) throw Error('版本不一致');
  const text=typeof data.text==='string'?data.text.trim():'';
  // Keep the same identifier rules as the fixed-version public reader. Never use a supplied URL.
  const readable=data.readPublished===true && typeof data.requiresLogin==='boolean'
    && /^[A-Za-z0-9_-]{8,128}$/.test(plan.contentId);
  if(!readable && !text) throw Error('无可用方案');
  return {readable,requiresLogin:data.requiresLogin,text};
}
function validateOverview(d,labels) {
  const fields=['customers','added','high','won','today','overdue','unassigned','uncontacted'];
  if (fields.some(k=>!Number.isSafeInteger(d[k]) || d[k]<0)) throw Error('汇总数据尚未完整，请重新加载');
  return { customers:d.customers, memberCount:d.memberCount, assigned:d.assigned, unassigned:d.unassigned, unknownWon:d.unknownWon, unknownAdded:d.unknownAdded,
    metrics:makeMetrics(d,['added','high','won','today']), alerts:makeMetrics(d,['overdue','uncontacted','unassigned']), members:list(d.members).map(m=>staff(m,labels)) };
}

Page({
  data:{ ...blank,...filters,loading:true,view:'overview',section:'customers',month:'',stages:['全部阶段',...Object.values(stages)],
    sources:['全部来源',...Object.values(sources)],intentNames:['全部意向',...Object.values(intents)],sorts:Object.values(sorts),queues:Object.keys(queues).map(key=>({key,text:queues[key]})) },
  onLoad(options={}) {
    this._id=validId(options.id)?options.id:'';
    this._owner=validId(options.owner)?options.owner:'';
    this._search='';
    this.setData({section:options.view==='person' && options.section==='intents'?'intents':'customers',view:has(titles,options.view)?options.view:'overview',queue:has(queues,options.queue)?options.queue:'all',
      month:/^\d{4}-(0[1-9]|1[0-2])$/.test(options.month)?options.month:localTime(new Date().toISOString()).slice(0,7)});
  },
  onShow() {
    wx.hideShareMenu();
    const token=String(wx.getStorageSync('token') || '');
    if (this._token && this._token!==token) this.resetScope();
    this._visible=true;
    this._token=token;
    wx.setNavigationBarTitle({title:titles[this.data.view]});
    return this.load(true,true);
  },
  resetScope() {
    this._selectedOwner='';this._selectedGroup='';
    this._search=''; this._page=0;this._top=0;this._id='';this._owner='';
    this._operationCommand=null;this._operationBody=null;this._access=null;
    this.setData({...blank,...filters,section:'customers',view:'overview'});
  },
  onPageScroll(e) { if (this.data.ready) this._top=e.scrollTop; },
  // The profile gate may unload and reinitialize this same visible page on
  // account changes. Its wrapped onHide must only run for actual hides.
  onHide() { this.clearVisibleState(); },
  clearVisibleState() { this._visible=false; this._epoch++;this._operationCommand=null;this._operationBody=null; this.setData({...blank}); },
  onUnload() { this.clearVisibleState(); },
  current(epoch=this._epoch) { return this._visible && epoch===this._epoch && !!this._token && this._token===String(wx.getStorageSync('token') || ''); },
  retry() { return this.load(true,true); },
  returnHome() { wx.switchTab({url:'/pages/my/my'}); },
  onPullDownRefresh() { return this.load(true).finally(()=>wx.stopPullDownRefresh()); },
  onReachBottom() { if (!this.data.loading && this.data.more) return this.load(false); },
  async load(reset,restore=false,rejected=false) {
    if (!this.current()) { this.setData({...blank,error:'请重新登录后查看'});return; }
    const epoch=this._epoch=(this._epoch || 0)+1;
    const resumePage=restore?this._page || 1:1, resumeTop=restore?this._top || 0:0;
    const lastNotice=restore && !this.data.transferPending && this.data.customer?.id===this._id ? this.data.transferNotice : '';
    if(reset) this.setData({...blank});
    this.setData({loading:true,error:''});
    try {
      const [a, personal]=await Promise.all([api.teamAccess(),api.access().catch(()=>null)]);
      if (!this.current(epoch)) return;
      if (a.allowed!==true || !['boss','supervisor'].includes(a.role) || !a.organizationId || (a.role==='supervisor' && !a.groupId)
          || !list(a.permissions).includes('view')) throw Object.assign(Error('当前账号无团队查看权限'),{statusCode:403});
      const stamp=grantStamp(a);
      const receipt=this.data.view==='detail' && a.userId ? transfers.receipt(a,this._id) : '';
      if (this._stamp && stamp!==this._stamp && !(this.data.view==='detail' &&
          (receipt || rejected) && a.organizationId===this._access?.organizationId && a.userId===this._access?.userId)) {
        this._stamp=stamp;this.resetScope();
        wx.setNavigationBarTitle({title:titles.overview});
        return this.load(true);
      }
      this._stamp=stamp;this._grant=a.version;this._access=a;
      const {view,month,section,queue,stage,owner,source,intent,group,sort}=this.data;
      const patch={personal:personal?.allowed===true, role:a.role, groupLabels:list(a.groupLabels),
        scope:a.organizationName+(a.role==='supervisor'?' · '+(a.groupName || a.groupId):''),
        canApprove:a.permissions.includes('approve'),canHandover:a.role==='boss' && a.permissions.includes('handover'),
        canRemind:a.permissions.includes('remind'), canAssign:a.permissions.includes('assign'),permissions:list(a.permissions),loading:false,ready:true};
      if(a.role==='supervisor' && a.groupName) patch.groupLabels=[{key:a.groupId,name:a.groupName}];
      if (view==='overview') {
        const data=await api.overview({month},a.version);
        patch.overview=validateOverview(data,patch.groupLabels);patch.updated=localTime(data.asOf);
      } else if (view==='detail') {
        if(!this._id) throw Error('请从客户列表重新打开档案');
        if (receipt) {
          const status=await api.operation('transfer/status',{commandId:receipt,customerId:this._id},a.version);
          if(!this.current(epoch)) return;
          if (status?.state==='succeeded' || status?.state==='rejected') {
            patch.transferNotice=status.state==='succeeded'?'已核实，原转交已完成。':'原转交未执行，已核对当前负责人。';
          } else {
            this.setData({...pendingTransfer});
            return;
          }
        } else if (rejected) {
          patch.transferNotice='转交未执行，已核对当前负责人。';
          patch.operationStale=true;
        } else if(lastNotice) {
          patch.transferNotice=lastNotice;
        }
        const events=reset?[]:this.data.timeline.slice();
        let page=reset?1:(this._page || 0)+1, data;
        for (;;) {
          if (!this.current(epoch)) return;
          data=await api.teamDetail({customerId:this._id,page,size:20},a.version);
          if (!this.current(epoch)) return;
          if (data.customer?.id!==this._id) throw Error('档案已变化，请重新选择');
          events.push(...list(data.timeline).map(history));
          patch.more=!!data.timeline?.length && page*20<data.total;
          if (!patch.more || page>=resumePage) break;
          page++;
        }
        this._page=page;
        patch.customer=card(data.customer,patch.groupLabels);
        patch.canAssign=list(a.permissions).includes('assign') && patch.customer.assignable;
        patch.canRemind=list(a.permissions).includes('remind') && !!patch.customer.ownerUsername && ['new','following','paused'].includes(patch.customer.stage);
        patch.canTransfer=list(a.permissions).includes('transfer') && !!patch.customer.ownerUsername;
        if(reset) {
          patch.tasks=list(data.tasks).map(taskView);
          patch.reminders=list(data.reminders).map(reminderView);
        }
        patch.updated=localTime(data.asOf);
        patch.timeline=Array.from(new Map(events.map(r=>[r.id,r])).values());
        patch.planText='';patch.planError='';patch.plan=null;patch.opening=false;
        const p=data.plan;
        if(p) patch.plan={available:p.available===true && typeof p.contentId==='string' && !!p.contentId && Number.isSafeInteger(p.version) && p.version>0, contentId:p.contentId,version:p.version,
          title:p.available?display(p.title):'',reason:display(p.reason)};
      } else {
        const params={month,size:20};
        if(view==='person') {
          if (!this._owner) throw Error('请重新选择设计师');
          params.ownerUsername=this._owner;
          const person=await api.members({...params,page:1},a.version);
          const row=list(person.items).find(m=>m.username===this._owner);
          if(!row) throw Error('该成员已不在可查看范围内');
          patch.member=staff(row,patch.groupLabels);
        }
        if (!this.current(epoch)) return;
        if (view==='intents' || (view==='person' && section==='intents')) {
          const data=await api.intents({ownerUsername:params.ownerUsername},a.version);
          if (!Number.isSafeInteger(data.visitors) || !Number.isSafeInteger(data.high)) throw Error('意向统计加载失败');
          patch.intents=intentSummary(data);
        } else {
          if(view==='members') {
            const overview=await api.overview({month},a.version);
            patch.groupKeys=['',...list(overview.groups)];
            patch.groups=['全部小组',...list(overview.groups).map(key=>groupLabel(patch.groupLabels,key))];
            params.sort=Object.keys(sorts)[sort];
            if(group) params.filterGroup=this._selectedGroup;
            patch.group=Math.max(0,patch.groupKeys.indexOf(params.filterGroup));
            if(group && !patch.group) throw Error('小组已变更，请重置筛选');
          } else if (view==='customers') {
            // Re-resolve the selection by stable username after roster changes.
            const choices=[{label:'全部设计师',username:''}];
            if (reset) {
              for (let p=1;this.current(epoch);p++) {
                const roster=await api.members({page:p,size:100,month},a.version);
                if (!this.current(epoch)) return;
                if (!Array.isArray(roster.items)) throw Error('暂时无法获取成员');
                choices.push(...roster.items.map(({username,name,active})=>({username,label:name+(active===false?' · 待交接':'')})));
                if (!roster.items.length || choices.length-1>=roster.total || !Number.isSafeInteger(roster.total)) break;
              }
              patch.owners=choices;
            } else patch.owners=this.data.owners;
            patch.owner=owner?patch.owners.findIndex(m=>m.username===this._selectedOwner):0;
            if(patch.owner<0) throw Error('成员已变更，请重置筛选');
            params.ownerUsername=patch.owners[patch.owner].username;
            params.q=this._search;params.source=Object.keys(sources)[source-1];
            params.intent=Object.keys(intents)[intent-1];
            params.sort='updated';
          }
          if (view!=='members') {
            params.queue=section==='followups'?'followups':queue==='following'?'all':queue;
            params.stage=queue==='following'?'following':Object.keys(stages)[stage-1];
          }
          const isStaff=view==='members', follow=view==='person' && section==='followups';
          const rows=reset?[]:this.data.rows.slice();
          let page=reset?1:(this._page || 0)+1;
          for (;;) {
            if(!this.current(epoch)) return;
            const result=await (isStaff?api.members:api.customers)({...params,page},a.version);
            if(!this.current(epoch)) return;
            if (!Array.isArray(result.items) || !Number.isSafeInteger(result.total)) throw Error('名单加载失败');
            rows.push(...result.items.map(row=>isStaff?staff(row,patch.groupLabels):follow?history(row):card(row,patch.groupLabels)));
            patch.total=result.total;patch.updated=localTime(result.asOf);patch.more=result.items.length>0 && page*20<result.total;
            if (!patch.more || page>=resumePage) break;
            page++;
          }
          this._page=page;
          patch.rows=Array.from(new Map(rows.map(r=>[isStaff?r.username:r.id,r])).values());
        }
      }
      if(!this.current(epoch)) return;
      // Keep the receipt until the current customer has also been read back.
      // A failed read or a superseded load must leave the original query available.
      if(receipt && transfers.receipt(a,this._id)===receipt) {
        transfers.remember(a,this._id,'');
      }
      this._top=resumeTop;
      this.setData(patch,()=>{if(this.current(epoch) && reset && wx.pageScrollTo) wx.pageScrollTo({scrollTop:resumeTop,duration:0});});
    } catch(e) {
      if(!this.current(epoch)) return;
      if([401,403,404].includes(e.statusCode)) {
        this._search='';this._selectedOwner='';this._selectedGroup='';this._page=0;this._top=0;
        this._operationCommand=null;this._operationBody=null;
        this.setData({...blank,...filters,accessDenied:true,error:'当前无团队查看权限或档案已变更，请返回「我的」核对权限。'});
        return;
      }
      this.setData({...blank,error:e.message || '暂时无法查看，请重试'});
    }
  },
  changeTab(e) {
    const view=event(e).view;
    if (!this.current()) return;
    if(view==='personal' && this.data.personal) {
      const pages=typeof getCurrentPages==='function'?getCurrentPages():[];
      if (pages[pages.length-2]?.route==='pages/designercrm/customers/customers') wx.navigateBack();
      else navigate('customers/customers');
    } else if(['overview','customers'].includes(view)){
      this.setData({view});this._page=0;
      return this.load(true);
    }
  },
  monthChanged(e) {
    if(!/^\d{4}-(0[1-9]|1[0-2])$/.test(e.detail.value)) return;
    this.setData({month:e.detail.value});return this.load(true);
  },
  showQueue(e) {
    const queue=event(e).queue;
    if(!has(queues,queue)) return;
    const fromList=this.data.view==='customers';
    if(!fromList) this._search='';
    this.setData({...(fromList?{}:filters),queue,...(queue==='following'?{stage:0}:{}),
      view:this.data.view==='person'?'person':'customers',section:'customers'});
    return this.load(true);
  },
  changeSection(e) {
    const section=event(e).section;
    if (!['intents','customers','followups'].includes(section)) return;
    this.setData({section,queue:'all',stage:0});return this.load(true);
  },
  choose(e) {
    const key=event(e).key, index=Number(e.detail.value);
    const values={stage:this.data.stages,owner:this.data.owners,source:this.data.sources,intent:this.data.intentNames,sort:this.data.sorts,group:this.data.groups}[key];
    if(!Number.isInteger(index) || !Array.isArray(values) || !values[index]) return;
    if(key==='owner') this._selectedOwner=values[index].username;
    if(key==='group') this._selectedGroup=this.data.groupKeys[index];
    this.setData({[key]:index,...(key==='stage' && this.data.queue==='following'?{queue:'all'}:{})});return this.load(true);
  },
  searchInput(e) { this.setData({keyword:e.detail.value}); },
  search() { this._search=this.data.keyword.trim(); return this.load(true); },
  resetFilters() {this._search='';this.setData({...filters});return this.load(true);},
  allMembers() {if(this.current() && this.data.overview) navigate('team/team?view=members&month='+this.data.month);},
  openMember(e) {
    const owner=event(e).owner, data=this.data;
    const visible=data.overview?.members || data.intents?.members || data.rows;
    if(this.current() && validId(owner) && visible.some(m=>m.username===owner)) navigate('team/team?view=person&owner='+encodeURIComponent(owner)+'&month='+data.month+(data.intents?'&section=intents':''));
  },
  openDetail(e) {
    const id=event(e).id;
    if(this.current() && validId(id) && this.data.rows.some(c=>(c.customerId || c.id)===id)) navigate('team/team?view=detail&id='+encodeURIComponent(id));
  },
  async openIntent(e) {
    const item=this.data.intents?.items?.[Number(event(e).index)];
    const target=typeof item?.target==='string'?item.target:'';
    const prefix='/pages/designercrm/team/team?view=detail&id=';
    if(!this.current() || !item?.canOpen || !item.converted || !target.startsWith(prefix) ||
      target.length>256 || /[\\\r\n#]/.test(target) || target.slice(prefix.length).length===0)return;
    const epoch=this._epoch;
    if(this._openingIntent || !validId(target.slice(prefix.length))) return;
    this._openingIntent=true;
    try {
      const data=await api.intents({ownerUsername:this.data.view==='person'?this._owner:undefined},this._grant);
      if(!this.current(epoch)) return;
      const intents=intentSummary(data);
      this.setData({intents});
      const fresh=intents.items[Number(event(e).index)];
      if(!fresh?.canOpen || fresh.target!==target) return;
      wx.navigateTo({url:target,fail:()=>wx.showToast({title:'档案已变化，请刷新客户意向',icon:'none'})});
    } catch(error) {
      if(this.current(epoch)) this.setData({...blank,error:'权限或客户归属已变化，请重新核对'});
    } finally { this._openingIntent=false; }
  },
  openApprovals() {
    if(this.current() && this.data.canApprove) navigate('workflow/workflow?view=approvals');
  },
  myIntents() {
    if(this.current() && this.data.personal) wx.navigateTo({url:'/pages/sharevisits/sharevisits'});
  },
  hasOperationPermission(permission) {
    return this.current() && this.data.permissions.includes(permission);
  },
  operationCustomer(id) {
    if(this.data.customer?.id===id) return this.data.customer;
    return this.data.rows.find(row=>row.id===id);
  },
  async beginOperation(operation,customer,fromUsername='') {
    if(this.data.operationSaving || !this.hasOperationPermission(operation) || !customer || !Number.isSafeInteger(customer.version) || customer.version<0) return;
    this._operationCommand=operationKey(operation);
    this._operationBody=null;
    const titles={assign:'首次分配',remind:'站内催办',transfer:'单客转交',handover:'离职交接'};
    this.setData({...operationEmpty,operation,operationTitle:titles[operation],operationCustomer:customer,operationFrom:fromUsername,operationReason:'',operationContent:'',
      operationTarget:0,...operationTime()},()=>{
      if(this.current() && this.data.operation===operation) wx.pageScrollTo?.({selector:'#crm-operation',duration:200});
    });
    if(operation!=='remind') await this.loadOperationReceivers();
  },
  startAssign(e) {
    const customer=this.operationCustomer(event(e).id);
    if(!customer?.assignable) return Promise.resolve();
    return this.beginOperation('assign',customer);
  },
  startRemind(e) {
    const customer=this.operationCustomer(event(e).id);
    if(!customer?.ownerUsername || !['new','following','paused'].includes(customer.stage)) return Promise.resolve();
    return this.beginOperation('remind',customer);
  },
  startTransfer(e) {
    const customer=this.operationCustomer(event(e).id);
    if(!customer?.ownerUsername || this.data.transferPending) return Promise.resolve();
    return this.beginOperation('transfer',customer,customer.ownerUsername);
  },
  startHandover(e) {
    const from=event(e).from;
    const visible=[...(this.data.overview?.members || []),...(this.data.intents?.members || []),...(this.data.member?[this.data.member]:[]),...(this.data.rows || [])];
    const member=visible.find(item=>item.username===from);
    if(!this.data.canHandover || !this.hasOperationPermission('handover') || !validId(from) || !member) return Promise.resolve();
    if(this._access?.canonical) {
      if(!Number.isSafeInteger(member.miniUserId) || member.miniUserId<=0) {
        wx.showToast({title:'请先在成员管理核对账号',icon:'none'});
        return;
      }
      wx.navigateTo({url:'/pages/organization/manage?view=exit&userId='+member.miniUserId,
        fail:()=>wx.showToast({title:'请返回上一级再打开',icon:'none'})});
      return;
    }
    return this.beginOperation('handover',{id:'',name:member.name || from,version:0},from);
  },
  async loadOperationReceivers() {
    const epoch=this._epoch,operation=this.data.operation;
    this.setData({operationReceivers:[],operationError:''});
    try {
      const receivers=[];
      for(let page=1;this.current(epoch);page++) {
        const result=await api.members({page,size:100,month:this.data.month},this._grant);
        if(!this.current(epoch) || operation!==this.data.operation) return;
        if(!Array.isArray(result.items) || !Number.isSafeInteger(result.total)) throw Error('接收人名单暂未完整，请重新加载');
        receivers.push(...result.items);
        if(!result.items.length || receivers.length>=result.total) break;
      }
      const from=this.data.operationFrom;
      const choices=receivers.filter(item=>item.active===true && item.username!==from &&
        (this.data.role!=='supervisor' || item.groupId===this._access?.groupId))
        .map(item=>({username:item.username,label:item.name+(item.groupId && this.data.role==='boss'?' · '+groupLabel(this.data.groupLabels,item.groupId):'')}));
      this.setData({operationReceivers:[{username:'',label:'请选择接收人'},...choices]});
      if(!choices.length) this.setData({operationError:'没有可接收此项工作的在职成员'});
    } catch(e) {
      if(this.current(epoch)) this.setData({operationError:e.message || '接收人名单读取失败'});
    }
  },
  operationInput(e) {
    if(!this.current() || this.data.operationSaving || this.data.operationStale || this.data.operationUncertain) return;
    const key=event(e).key;
    if(key==='target') {
      const index=Number(e.detail.value);
      if(!Number.isInteger(index) || !this.data.operationReceivers[index]) return;
      this._operationBody=null;
      this.setData({operationTarget:index,operationPreview:null,operationPreviewHash:'',operationError:''});
      return;
    }
    if(!['reason','content','date','time'].includes(key)) return;
    this._operationBody=null;
    this.setData({['operation'+key[0].toUpperCase()+key.slice(1)]:e.detail.value,
      operationPreview:null,operationPreviewHash:'',operationError:''});
  },
  operationDueAt() {
    const timestamp=Date.parse(this.data.operationDate+'T'+this.data.operationTime+':00+08:00');
    if(!Number.isFinite(timestamp) || timestamp<=Date.now() || timestamp>Date.now()+30*86400000)
      throw Error('请选择未来 30 天内的截止时间');
    return new Date(timestamp).toISOString();
  },
  operationBody() {
    const {operation,operationCustomer:customer,operationTarget,operationReceivers,operationReason,operationContent,operationFrom}=this.data;
    const target=operationReceivers[operationTarget]?.username,reason=operationReason.trim(),commandId=this._operationCommand;
    if(!/^[A-Za-z0-9_-]{8,80}$/.test(commandId || '')) throw Error('操作编号已失效，请重新打开');
    if(['assign','remind','transfer'].includes(operation)) {
      if(!customer?.id) throw Error('客户档案已变化，请刷新');
      if(operation!=='remind' && !target) throw Error('请选择接收人');
      if(operation!=='remind' && !reason) throw Error('请填写原因');
      const base={customerId:customer.id,version:customer.version,commandId};
      if(operation==='assign') return {...base,ownerUsername:target,dueAt:this.operationDueAt(),reason};
      if(operation==='transfer') return {...base,fromUsername:operationFrom,toUsername:target,reason};
      const content=operationContent.trim();
      if(!content || Array.from(content).length>500) throw Error('请填写 1 至 500 字的催办内容');
      return {...base,ownerUsername:customer.ownerUsername,deadline:this.operationDueAt(),content};
    }
    if(operation==='handover') {
      if(!target || !reason) throw Error('请选择接收人并填写交接原因');
      return {fromUsername:operationFrom,toUsername:target,reason,commandId};
    }
    throw Error('操作类型无效');
  },
  async previewOperation() {
    const epoch=this._epoch,{operation}=this.data;
    if(!this.current(epoch) || !['assign','handover'].includes(operation) || this.data.operationSaving || this.data.operationStale) return;
    this.setData({operationSaving:true,operationPreviewing:true,operationError:''});
    try {
      const body=this.operationBody();
      const result=await api.operation(operation==='assign'?'assign/preview':'handover/preview',body,this._grant);
      if(!this.current(epoch)) return;
      if(typeof result?.previewHash!=='string' || !result.previewHash) throw Error('预览结果未确认');
      this._operationBody=body;
      this.setData({operationSaving:false,operationPreviewing:false,operationPreview:result,operationPreviewHash:result.previewHash});
    } catch(e) {this.operationError(e,epoch);}
  },
  async confirmOperation() {
    const epoch=this._epoch,{operation,operationCustomer:customer}=this.data;
    if(!this.current(epoch) || !operation || this.data.operationSaving || this.data.operationStale || this.data.transferPending) return;
    this.setData({operationSaving:true,operationPreviewing:false,operationError:''});
    let sent=false;
    try {
      const preview=['assign','handover'].includes(operation);
      const body=preview?this._operationBody:this.operationBody();
      if(!body || preview && !this.data.operationPreviewHash) throw Error('请先完成操作预览');
      if(preview) body.previewHash=this.data.operationPreviewHash;
      if(operation==='transfer' && this._access?.userId) transfers.remember(this._access,body.customerId,body.commandId);
      sent=true;
      const result=await api.operation(operation,body,this._grant);
      if(!this.current(epoch)) return;
      if(operation==='handover') {
        if(!result?.batchId) throw Error('交接批次未确认');
        const status=await api.operation('handover/status',{batchId:result.batchId},this._grant);
        if(!this.current(epoch)) return;
        if(status?.batch?.batchId!==result.batchId || !Array.isArray(status.items)) throw Error('交接明细未确认');
        this.setData({operationSaving:false,operationUncertain:false,operation:'handover_result',operationResult:handoverResult(status)});
        return;
      }
      if(!result || result.id===undefined || result.id===null) throw Error('操作结果未确认');
      if(operation==='transfer') {
        if(result.id!==customer.id) throw Error('档案回执需核对');
        if(this._access?.userId) transfers.remember(this._access,customer.id,'');
      }
      this._operationCommand=null;this._operationBody=null;
      this.setData({...operationEmpty});
      wx.showToast({title:operation==='remind'?'催办已发送':'客户责任已更新',icon:'success'});
      await this.load(true);
    } catch(e) {
      if(!this.current(epoch)) return;
      if (!sent) {
        this.setData({operationSaving:false,operationError:e.message || '请重新核对操作内容'});
        return;
      }
      if (operation!=='transfer') return this.operationError(e,epoch);
      this._operationCommand=null;this._operationBody=null;
      this.setData({...operationEmpty});
      if([400,401,403,404,409,422].includes(e.statusCode)) {
        if(this._access?.userId) transfers.remember(this._access,customer.id,'');
        return this.load(true,false,true);
      }
      this.setData({...pendingTransfer});
      wx.pageScrollTo?.({scrollTop:0,duration:0});
    }
  },
  operationError(error,epoch) {
    if(!this.current(epoch)) return;
    if([401,403,404].includes(error.statusCode)) {
      this.setData({...blank,error:'操作权限或客户归属已变化，请刷新核对'});
      return;
    }
    const invalid=[400,422].includes(error.statusCode),stale=error.statusCode===409;
    this.setData({operationSaving:false,operationStale:stale,operationUncertain:!invalid&&!stale,
      operationError:stale?'记录、归属或预览已变化，请关闭后刷新并重新预览':
        invalid?error.message || '请核对操作内容':'提交结果尚未确认，请使用原编号重试，不要重复新建'});
  },
  async refreshOperationResult() {
    const batchId=this.data.operationResult?.batchId,epoch=this._epoch;
    if(!this.current(epoch) || this.data.operation!=='handover_result' || this.data.operationSaving || !batchId) return;
    this.setData({operationSaving:true,operationError:''});
    try {
      const result=await api.operation('handover/status',{batchId},this._grant);
      if(!this.current(epoch)) return;
      if(result?.batch?.batchId!==batchId || !Array.isArray(result.items)) throw Error('交接明细未确认');
      this.setData({operationSaving:false,operationResult:handoverResult(result)});
    } catch(e) {this.operationError(e,epoch);}
  },
  async retryHandover() {
    const epoch=this._epoch,result=this.data.operationResult;
    if(!this.current(epoch) || this.data.operation!=='handover_result' || this.data.operationSaving || this.data.operationStale
        || !list(result?.items).some(item=>item.retryable && ['pending','failed'].includes(item.status))) return;
    this.setData({operationSaving:true,operationError:''});
    try {
      const body=this._operationBody;
      if(!body?.previewHash || !body.commandId) throw Error('原交接编号已失效，请重新预览');
      const response=await api.operation('handover',body,this._grant);
      if(!this.current(epoch)) return;
      if(!response?.batchId) throw Error('重试批次未确认');
      const status=await api.operation('handover/status',{batchId:response.batchId},this._grant);
      if(!this.current(epoch)) return;
      if(status?.batch?.batchId!==response.batchId || !Array.isArray(status.items)) throw Error('重试明细未确认');
      this.setData({operationSaving:false,operationUncertain:false,operationResult:handoverResult(status)});
    } catch(e) {this.operationError(e,epoch);}
  },
  async closeOperation(reload=false) {
    if(this.data.operationSaving) return;
    this._operationCommand=null;this._operationBody=null;
    this.setData({...operationEmpty});
    if(reload===true || reload?.currentTarget?.dataset?.reload===true) await this.load(true);
  },
  async openPlan() {
    const {plan,opening}=this.data, epoch=this._epoch;
    if(!this.current(epoch)||!plan?.available||opening) return;
    this.setData({opening:true,planText:'',planError:''});
    try {
      const read=async()=>checkedPlan(await api.plan({customerId:this._id},this._grant),plan);
      let proof=await read();
      if(!this.current(epoch)) return;
      if(proof.readable && proof.requiresLogin) {
        const confirmed=await confirmNamedRead();
        if(!this.current(epoch)) {
          if(this._visible && epoch===this._epoch) this.setData({...blank,error:'账号已变化，请刷新后核对'});
          return;
        }
        if(!confirmed) {this.setData({opening:false,planText:proof.text});return;}
        const access=await api.teamAccess();
        if(!this.current(epoch)) return;
        if(access.allowed!==true || !list(access.permissions).includes('view') || grantStamp(access)!==this._stamp)
          throw Object.assign(Error('授权已变化'),{statusCode:403});
        proof=await read();
        if(!this.current(epoch)) return;
        if(proof.requiresLogin!==true) throw Error('阅读条件已变化');
      }
      if(!proof.readable) {this.setData({opening:false,planText:proof.text});return;}
      const url='/pages/contentreader/contentreader?content_id='+encodeURIComponent(plan.contentId)
        +'&content_version='+plan.version+(proof.requiresLogin?'':'&untracked_share=1');
      wx.navigateTo({url,fail:()=>{
        if(this.current(epoch)) this.setData({opening:false,planText:proof.text,planError:'暂时无法打开原版，请稍后重试'});
      }});
    } catch(e) {
      if(!this.current(epoch)) return;
      this.setData({opening:false,planError:'该版本暂无查看权限或已撤回',planText:''});
      if(e.statusCode===403 || e.statusCode===401) this.setData({...blank,error:'访问权限已变化，请刷新后核对'});
      if(e.statusCode===404) this.setData({plan:{available:false,reason:'该版本已撤回或不可访问'},planError:''});
    }
  },
});
