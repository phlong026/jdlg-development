'use strict';
const api = require('./api');
const {titles, roleLabels, roleKeys, statusKeys, actions, id, person, directoryPerson, candidate, permissionOptions, eventRow, presentOverview} = require('./presentation');
const {presentExit,exitInput} = require('./exit');
const {initialForm, validateRole, makeDraft} = require('./changes');

const base = '/pages/organization/manage?view=';
const token = () => String(wx.getStorageSync('token') || '');
const dataset = e => e.currentTarget.dataset;
const validView = v => Object.prototype.hasOwnProperty.call(titles,v);
const forbidden = error => [401,403].includes(error?.statusCode);
const pageSize = 20;
const empty = {
  overview:null, member:null, groups:[], group:null, groupOptions:[], groupNames:'', filterGroups:[],
  expiry:'', starts:'', ownerExpiry:'', maxDay:'', today:'', capacity:'', percent:0, supervisorCount:0,
  ownerPermissions:'', supervisorPermissions:'', permissionOptions:[], candidate:null, form:{}, step:1,
  rows:[], total:0, page:1, more:false, selectedEvent:null, keyword:'', businessNo:'', targetUser:0,
  filterGroup:0, filterRole:0, status:'active', previewData:null, pendingOperation:null, reviewingPending:false, result:null, ready:false, denied:false,
  exit:null, exitReason:'', exitSeat:false, exitRecipient:0, canHandover:false,
  busy:false, error:'', message:'', stale:false,
};
function hide(page) {
  page._revision++;
  page._preview = page._exitPreview = null;
  page.setData({...empty});
}
function deny(page) {
  page._filters = null;
  page._operation = null;
  page._scope = '';
  hide(page);
  page.setData({denied:true,error:'机构管理权限已变更，请返回「我的」重新核对。'});
}
function current(page,revision) {
  if (page._revision !== revision) return false;
  if (token() && token() === page._token) return true;
  deny(page);
  return false;
}
function interactive(page) {
  const d = page.data;
  return current(page,page._revision) && d.ready && !d.busy && !d.stale && !d.denied;
}
function editable(page) {
  return interactive(page) && !page.data.previewData && !page.data.result;
}
function message(page,text) {
  page.setData({message:text});
  wx.showToast({title:text,icon:'none'});
}
function errorState(page,revision,error,loading = false) {
  if (!current(page,revision)) return;
  if (forbidden(error)) return deny(page);
  if (loading) {
    hide(page);
    page.setData({error:error.message || '暂时无法读取机构资料，请稍后重试'});
  } else if (error.statusCode === 409) {
    page._preview = null;
    page._operation = null;
    page.setData({busy:false,previewData:null,result:null,stale:true,message:error.message || '资料已变更，请刷新后重新核对。'});
  } else {
    page.setData({busy:false});
    message(page,error.message || '暂时无法办理，请重试');
  }
}
function showTitle(page) {
  const {view,step,previewData,result,member} = page.data;
  const title = result ? '办理结果' : previewData ? '确认变更' : view === 'role' && step === 2 ? titles.permissions
    : view === 'add' && member ? '开通业务' : titles[view];
  wx.setNavigationBarTitle({title});
}
function displayKeyword(value) {
  return value.length === 11 && value.startsWith('1') && String(Number(value)) === value
    ? value.slice(0,3) + '****' + value.slice(-4) : value;
}
function initFilters(options) {
  return {keyword:'',businessNo:String(options.businessNo || '').slice(0,96),targetUser:id(options.userId),
    groupId:String(options.groupId) === '0' ? 0 : id(options.groupId) || undefined,
    filterRole:Math.max(0,roleKeys.indexOf(options.role)), status:statusKeys.includes(options.status) ? options.status : 'active'};
}
function directoryQuery(data,page) {
  const query = {page,page_size:pageSize};
  if (data.view === 'events') {
    if (data.businessNo.trim()) query.business_no = data.businessNo.trim();
    if (data.targetUser) query.target_user_id = data.targetUser;
  } else {
    const group = data.view === 'group' ? data.group : data.filterGroups[data.filterGroup];
    if (group?.id !== undefined) query.group_id = group.id;
    if (data.keyword.trim()) query.keyword = data.keyword.trim();
    if (data.filterRole) query.role = roleKeys[data.filterRole];
    query.employment_status = data.status === 'disabled' ? 'disabled' : 'active';
    if (data.status === 'pending') query.pending_binding = 1;
  }
  return query;
}
async function directory(data,page = 1) {
  const events = data.view === 'events';
  const response = await (events ? api.events : api.members)(directoryQuery(data,page));
  if (!Number.isInteger(response.total) || !Array.isArray(response.list)) throw Error('列表暂不可用，请重试');
  const incoming = response.list.map(events ? eventRow : directoryPerson);
  const rows = page === 1 ? incoming : data.rows.concat(incoming);
  return {rows,total:response.total,page,more:incoming.length > 0 && rows.length < response.total};
}
function patchForm(page,patch) {
  const form = {...page.data.form,...patch};
  page.setData({form,message:'',permissionOptions:permissionOptions(page.data.overview.policy,form)});
}
function displayResult(page,output) {
  const op = page._operation;
  if (!op || output?.operation_id && output.operation_id !== op.operation_id) throw Error('批次不一致，请查询原批次');
  const state = ['succeeded','processing','failed'].includes(output?.state) ? output.state : 'unknown';
  const result = {state,operation_id:op.operation_id,business_no:output?.business_no || '',message:output?.message || '',
    title:actions[op.action],user_id:op.user_id || 0};
  page.setData({result,previewData:null, busy:false,message:''});
  page._preview = null;
  showTitle(page);
  wx.pageScrollTo({scrollTop:0,duration:0});
}

Page({
  data:{
    ...empty,view:'home',roleFilters:['全部角色',...Object.values(roleLabels)],
    statuses:[{key:'active',name:'在职',field:'active_people'},{key:'pending',name:'待核对',field:'pending_binding'},
      {key:'disabled',name:'已停用',field:'disabled_people'}],
  },
  onLoad(options = {}) {
    this._options = options;
    this._filters = initFilters(options);
    // The profile guard may reuse this same page object after an account
    // change. Never recycle a revision held by an earlier async request.
    this._revision = Number(this._revision || 0) + 1;
    this.setData({...empty,view:validView(options.view) ? options.view : 'home'});
    wx.hideShareMenu({menus:['shareAppMessage','shareTimeline']});
  },
  onShow() { return this.reload(); },
  onHide() { hide(this); },
  onUnload() {
    this._revision++;
    this._operation = this._preview = this._exitPreview = this._filters = null;
    this._token = this._scope = '';
  },
  async onPullDownRefresh() {
    try { await this.reload(); } finally { wx.stopPullDownRefresh(); }
  },
  async reload() {
    hide(this);
    showTitle(this);
    const revision = this._revision;
    const view = this.data.view;
    this._token = token();
    if (!this._token) return deny(this);
    try {
      const access = await api.access();
      if (!current(this,revision)) return;
      const org = access?.capabilities?.organization;
      const canHandover = org?.role === 'boss' && Array.isArray(org.permissions) &&
        org.permissions.includes('view') && org.permissions.includes('handover');
      if (org?.allowed !== true || org.role !== 'boss' || !id(org.organization_id) ||
          (view === 'exit' ? !canHandover : org.organization_management !== true)) return deny(this);
      const scope = [this._token,org.organization_id,org.user_id].join('/');
      if (this._scope && this._scope !== scope) return deny(this);
      this._scope = scope;
      if (view === 'exit') {
        const user = id(this._options.userId);
        if (!user) throw Error('请先选择本机构成员');
        const raw = await api.exit(user);
        if (!current(this,revision)) return;
        const exit = presentExit(raw,user,true);
        this.setData({exit,ready:true,canHandover});
        wx.setNavigationBarTitle({title:exit.title});
        return;
      }
      // A committed removal may have deleted the route's own object. After
      // verifying this account and institution, recover the receipt first.
      if (this._operation) {
        this.setData({ready:true});
        displayResult(this,null);
        return this.checkStatus();
      }
      const value = await api.overview();
      if (!current(this,revision)) return;
      const d = {...empty,view,canHandover,...presentOverview(value,org)};
      const pending = value.pending_operation;
      if (view === 'home' && pending?.state === 'processing' && pending.operation_id) {
        d.pendingOperation = {operation_id:pending.operation_id,business_no:pending.business_no};
      }
      const opts = this._options, user = id(opts.userId);
      const filters = this._filters || initFilters({});
      if (view === 'group' || view === 'rename') {
        d.group = d.groups.find(g => g.id === id(opts.groupId));
        if (!d.group) throw Error('该小组已移除或不可用，请返回组织架构');
      }
      if (view === 'members' || view === 'events') {
        d.filterGroups = [{name:'全部小组'},...d.groupOptions];
        const index = d.filterGroups.findIndex(g => g.id === filters.groupId);
        if (view === 'members' && index < 0) throw Error('原小组已不可用，请返回后重新选择');
        Object.assign(d,{keyword:filters.keyword,businessNo:filters.businessNo,targetUser:filters.targetUser,
          filterRole:filters.filterRole,status:filters.status,filterGroup:Math.max(0,index)});
      }
      if (['group','members','events'].includes(view)) Object.assign(d,await directory(d));
      if (view === 'members') d.keyword = displayKeyword(d.keyword);
      if (view === 'mine') d.member = d.overview.me;
      if (['member','edit','role','permissions','regroup'].includes(view) || (view === 'add' && user)) {
        if (!user) throw Error('请先选择本机构成员');
        d.member = person(await api.member(user));
        if (d.member.user_id !== user) throw Error('成员资料已变更，请重新选择');
        const managed = d.groups.find(g => g.id === d.member.managementGroupId);
        if (managed) d.member.scope = managed.name;
        if (view !== 'member' && !d.member.active) throw Error('成员已停用，请联系平台复核');
        if (['role','permissions'].includes(view) && d.member.role === 'boss') throw Error('机构负责人由平台指定，不能在这里修改');
        if (view === 'permissions' && d.member.role !== 'supervisor') throw Error('当前无有效主管任命，请从成员详情重新核对');
        if (view === 'add' && d.member.user_id === d.overview.me.user_id) throw Error('本人业务资格请联系平台开通');
        if (view === 'add' || view === 'permissions') d.step = 2;
      }
      if (!current(this,revision)) return;
      d.form = initialForm(d.member,d.group,d.groupOptions);
      d.permissionOptions = permissionOptions(d.overview.policy,d.form);
      this.setData({...d,ready:true});
      showTitle(this);
    } catch (error) { errorState(this,revision,error,true); }
  },

  go(e) {
    if (!current(this,this._revision) || !this.data.ready || this.data.busy) return;
    const {view,userId,groupId,businessNo,status,role} = dataset(e);
    if (!validView(view) || view === 'exit' && !this.data.canHandover) return;
    let url = base + view;
    if (id(userId)) url += '&userId=' + id(userId);
    if (id(groupId) || String(groupId) === '0') url += '&groupId=' + Number(groupId);
    if (businessNo) url += '&businessNo=' + encodeURIComponent(businessNo);
    if (statusKeys.includes(status)) url += '&status=' + status;
    if (roleKeys.includes(role) && role) url += '&role=' + role;
    wx.navigateTo({url,fail:()=>wx.showToast({title:'请先返回上一级再打开',icon:'none'})});
  },
  back() { wx.navigateBack({delta:1,fail:()=>wx.switchTab({url:'/pages/my/my'})}); },
  myPage() { wx.switchTab({url:'/pages/my/my'}); },

  exitField(e) {
    if (!interactive(this) || !['inventory','disabled'].includes(this.data.exit?.state)) return;
    const {key} = dataset(e), value = e.detail.value;
    if (key === 'recipient' && this.data.exit.recipients[Number(value)]) this.setData({exitRecipient:Number(value),message:''});
    if (key === 'reason') this.setData({exitReason:String(value || '').slice(0,160),message:''});
    if (key === 'seat' && !this.data.exit.full) this.setData({exitSeat:value === true,message:''});
  },
  async submitExit(e) {
    if (!interactive(this) || this.data.view !== 'exit' || !this.data.canHandover) return;
    const {action} = dataset(e), revision = this._revision, previous = this.data.exit;
    let body;
    try {
      body = exitInput(this.data,action,this._exitPreview);
      if (!body) return;
      this.setData({busy:true,message:''});
      const raw = await api.exit(previous.user_id,action,body);
      if (!current(this,revision)) return;
      const exit = presentExit(raw,previous.user_id);
      if (exit.operation_id !== body.operation_id) throw Error('批次编号不一致，请查询原批次');
      this._exitPreview = null;
      if (action === 'preview') {
        if (exit.state !== 'preview' || !raw.preview_token || (body.to_user_id && body.to_user_id !== raw.to_user_id)) {
          throw Error('接收人或交接范围已经变化，请重新核对');
        }
        this._exitPreview = {...body,preview_token:raw.preview_token};
      }
      this.setData({exit,busy:false,exitReason:'',exitSeat:false,exitRecipient:0});
      wx.setNavigationBarTitle({title:exit.title});
      wx.pageScrollTo({scrollTop:0,duration:0});
    } catch (error) {
      if (!current(this,revision)) return;
      if (!body || action === 'preview' || forbidden(error) || [400,404,409,422].includes(error.statusCode)) {
        return errorState(this,revision,error);
      }
      // A write can have taken effect before the connection was lost. Drop
      // every write control, including resume, until the server has read it.
      this._exitPreview = null;
      this.setData({busy:false,exitReason:'',exitSeat:false,exitRecipient:0,
        exit:{user_id:previous.user_id,name:previous.name,state:'unknown',operation_id:body.operation_id,
          title:'办理结果待核对',message:'返回中断，请先查询原批次。请勿重复发起。',canResume:false,canFinish:false}});
      wx.setNavigationBarTitle({title:'办理结果待核对'});
    }
  },

  input(e) {
    if (!editable(this)) return;
    const {key} = dataset(e);
    const value = String(e.detail.value || '');
    if (key === 'keyword' || key === 'businessNo') this.setData({[key]:value.slice(0,96)});
    else if (['name','displayName','jobTitle','reason','expires','account'].includes(key)) {
      if (key === 'account') {
        this.setData({candidate:null,step:1,form:initialForm(null,null,this.data.groupOptions)});
      }
      patchForm(this,{[key]:value.slice(0,key === 'reason' ? 160 : 64)});
    }
  },
  async search() {
    if (!editable(this) || !['members','events'].includes(this.data.view)) return;
    const {keyword,businessNo,status,filterGroup,filterGroups,filterRole,targetUser} = this.data;
    const raw = this._filters?.keyword || '';
    const submitted = keyword === displayKeyword(raw) ? raw : keyword.trim();
    this.setData({keyword:displayKeyword(submitted)});
    this._filters = {keyword:submitted,businessNo:businessNo.trim(),status,groupId:filterGroups[filterGroup]?.id,filterRole,targetUser};
    return this.loadList(1);
  },
  async loadList(page) {
    const revision = this._revision;
    this.setData({busy:true,message:'',selectedEvent:null,...(page === 1 ? {rows:[],total:0,more:false} : {})});
    try {
      const patch = await directory({...this.data,keyword:this._filters.keyword,businessNo:this._filters.businessNo},page);
      if (current(this,revision)) this.setData({...patch,busy:false});
    } catch (error) { errorState(this,revision,error); }
  },
  onReachBottom() {
    if (editable(this) && this.data.more) return this.loadList(this.data.page + 1);
  },
  filter(e) {
    if (!editable(this)) return;
    const {status,key} = dataset(e);
    const value = Number(e.detail?.value);
    if (statusKeys.includes(status)) this.setData({status});
    else if (key === 'group' && this.data.filterGroups[value]) this.setData({filterGroup:value});
    else if (key === 'role' && roleKeys[value] !== undefined) this.setData({filterRole:value});
    else if (key === 'all') this.setData({targetUser:0,businessNo:'',keyword:'',filterGroup:0,filterRole:0,status:'active'});
    else return;
    return this.search();
  },
  async toggleGroup(e) {
    if (!editable(this)) return;
    const revision = this._revision;
    const group = this.data.groups.find(g => g.id === id(dataset(e).id));
    if (!group) return;
    const update = patch => this.setData({groups:this.data.groups.map(g => g.id === group.id ? {...group,...patch} : g),busy:false});
    if (group.expanded || !group.member_count) return update({expanded:!group.expanded,rows:[]});
    this.setData({busy:true,message:''});
    try {
      const response = await directory({...this.data,view:'group',group});
      if (current(this,revision)) update({expanded:true,rows:response.rows});
    } catch (error) { errorState(this,revision,error); }
  },
  async openEvent(e) {
    if (!editable(this)) return;
    const row = this.data.rows[Number(dataset(e).index)];
    if (!row) return;
    this.setData({selectedEvent:row});
    if (!row.target_user_id) return;
    const revision = this._revision;
    this.setData({busy:true,message:''});
    try {
      const affected = person(await api.member(row.target_user_id));
      if (current(this,revision) && this.data.selectedEvent) this.setData({selectedEvent:{...row,affected},busy:false});
    } catch (error) { errorState(this,revision,error); }
  },
  closeEvent() { if (!this.data.busy) this.setData({selectedEvent:null}); },

  async lookup() {
    if (!editable(this) || this.data.view !== 'add' || this.data.member || this.data.step !== 1) return;
    const text = this.data.form.account.trim(), user = id(text);
    this.setData({candidate:null,message:''});
    if (!user || String(user) !== text) return message(this,'请输入完整的数字用户 ID');
    const revision = this._revision;
    this.setData({busy:true});
    try {
      const raw = await api.candidate(user);
      if (current(this,revision)) this.setData({candidate:candidate(raw,user),busy:false});
    } catch (error) { errorState(this,revision,error); }
  },
  pickGroup(e) {
    if (!editable(this)) return;
    const index = Number(e.detail.value);
    if (!this.data.groupOptions[index]) return message(this,'请选择本机构的有效小组');
    if (this.data.view === 'regroup' || this.data.view === 'add' && !this.data.member) patchForm(this,{groupIndex:index});
  },
  toggle(e) {
    if (!editable(this)) return;
    const key = dataset(e).key, enabled = e.detail.value === true;
    const {view,member,form,permissionOptions:options} = this.data;
    if (view === 'add' && ['seat','crm'].includes(key)) {
      if (key === 'seat' && !member?.seat_enabled) {
        if (enabled && !(member || this.data.candidate)?.certified) return message(this,'请先完成设计师认证');
        if (enabled || !member?.personal_crm.requested) patchForm(this,{seat:enabled,crm:enabled && form.crm});
      }
      if (key === 'crm' && form.seat && !member?.personal_crm.requested) patchForm(this,{crm:enabled});
    } else if (form.role === 'supervisor' && options.some(o => o.key === key && !o.locked)) patchForm(this,{[key]:enabled});
  },
  chooseRole(e) {
    if (!editable(this) || this.data.view !== 'role') return;
    const {role} = dataset(e);
    if (['member','supervisor'].includes(role)) patchForm(this,{role});
  },
  nextStep() {
    if (!editable(this)) return;
    const d = this.data;
    try {
      if (d.view === 'add') {
        if (d.candidate?.status !== 'available') return message(this,'请先核对可加入的账号');
      } else if (d.view === 'role' && d.form.role === 'supervisor') validateRole(d);
      else return;
      this.setData({step:2,message:''});
      showTitle(this);
      wx.pageScrollTo({scrollTop:0,duration:0});
    } catch (error) { message(this,error.message); }
  },
  previous() {
    if (!interactive(this)) return;
    if (this.data.previewData) {
      this._preview = null;
      this.setData({previewData:null,message:'',step:this.data.view === 'add' ? 2 : this.data.step});
    } else if (this.data.step === 2 && (this.data.view === 'role' || this.data.view === 'add' && !this.data.member)) {
      this.setData({step:1,message:''});
    } else return this.back();
    showTitle(this);
  },

  reviewPending() {
    if (!editable(this) || !this.data.pendingOperation) return;
    this.setData({reviewingPending:true});
  },
  cancelPending() { if (editable(this)) this.setData({reviewingPending:false}); },
  resumePending() {
    if (!editable(this) || !this.data.reviewingPending || !this.data.pendingOperation) return;
    this._operation = {action:'regroup',operation_id:this.data.pendingOperation.operation_id,transferred:true};
    this.setData({reviewingPending:false});
    return this.sendOperation(false);
  },
  removeGroup() { return this.preview(true); },
  async preview(remove = false) {
    if (!editable(this)) return;
    const revision = this._revision;
    try {
      const draft = makeDraft(this.data,remove === true);
      this.setData({busy:true,message:''});
      const raw = await api.preview(draft);
      if (!current(this,revision)) return;
      const allowed = raw.can_commit === true && !!raw.preview_token;
      this._preview = allowed ? {...draft,preview_token:raw.preview_token} : null;
      const order = ['成员','小程序用户编号','小组','原主管','原主管权限','新主管','新主管权限','授权截止日','已用席位',
        '业务小组','确认后在职人数','确认后席位','设计工作台','个人客户管理','原组','目标组','负责客户','未结待办','待审批'];
      const rank = key => order.includes(key) ? order.indexOf(key) : order.length;
      const impact = Object.entries(raw.impact || {}).filter(([key,v]) => key !== '变更原因' && ['number','string'].includes(typeof v))
        .sort(([a],[b]) => rank(a)-rank(b)).map(([label,value]) => ({label,value:String(value)}));
      this.setData({busy:false,previewData:{can_commit:allowed,title:actions[draft.action],message:raw.message || '',
        action:draft.action,reason:draft.reason,impact},step:this.data.view === 'add' ? 3 : this.data.step});
      showTitle(this);
      wx.pageScrollTo({scrollTop:0,duration:0});
    } catch (error) { errorState(this,revision,error); }
  },
  commit() {
    if (!interactive(this) || !this._preview || !this.data.previewData?.can_commit || this._operation) return;
    this._operation = this._preview;
    return this.sendOperation(false);
  },
  resume() {
    if (!interactive(this) || !this._operation || !['processing','unknown'].includes(this.data.result?.state)) return;
    return this.sendOperation(false);
  },
  checkStatus() {
    if (!interactive(this) || !this._operation) return;
    return this.sendOperation(true);
  },
  async sendOperation(query) {
    const revision = this._revision;
    const op = this._operation;
    this.setData({busy:true,message:''});
    try {
      const raw = await (query ? api.status(op.operation_id) : op.transferred ? api.resume(op.operation_id) : api.commit(op));
      if (current(this,revision)) displayResult(this,raw);
    } catch (error) {
      if (!current(this,revision)) return;
      if (forbidden(error) || error.statusCode === 409) return errorState(this,revision,error);
      if (!query && error.statusCode === 400) {
        this._operation = this._preview = null;
        this.setData({previewData:null,step:this.data.view === 'add' ? 2 : this.data.step});
        showTitle(this);
        return errorState(this,revision,error);
      }
      displayResult(this,null);
      message(this,'尚未查到最终结果，请查询原批次，勿重新提交。');
    }
  },
});
