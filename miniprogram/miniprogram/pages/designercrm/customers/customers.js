'use strict';
const api = require('../api');
const { present, stages, intents, localTime, planTime } = require('../presentation');
const initial = { filtersOpen: false, keyword: '', queue: 'all', stageIndex: 0, intentIndex: 0 };
const closedInbox = { noticesOpen:false, notices:[], noticeBusy:false, noticeError:'' };
function noticeItems(items) {
  if(!Array.isArray(items)) throw Error('提醒数据不完整');
  const result = new Map();
  for(const row of items) {
    const id = row?.id, customerId = row?.customerId;
    if(typeof id!=='string' || !/^[a-f0-9]{64}$/.test(id) || result.has(id)
      || typeof customerId!=='string' || !customerId || customerId!==customerId.trim() || customerId.length>128
      || customerId==='.' || customerId==='..' || /[/\\%;?#\r\n]/.test(customerId)
      || typeof row.content!=='string' || !row.content.trim() || typeof row.seen!=='boolean') continue;
    result.set(id,{id,customerId,content:row.content,time:localTime(row.createdAt),seen:row.seen,pending:false});
    if(result.size===100) break;
  }
  return Array.from(result.values());
}
// Count only validated records already returned by the on-demand inbox.
function unreadCount(rows) {
  return rows.filter(row => !row.seen).length;
}
function customerCard(customer, today, tomorrow) {
  const card = present(customer);
  const time = card.canFollow && card.stage !== 'paused' && planTime(customer);
  if (customer.canFollow === false) card.canFollow = false;
  if (!time) return card;
  const date = time.slice(0, 10);
  const label = date === today ? '今天' : date === tomorrow ? '明天' : date.slice(0, 4) === today.slice(0, 4)
    ? date.slice(5).replace('-', '/') : date;
  return { ...card, nextLabel: label + time.slice(10) };
}
const stageKeys = ['', ...Object.keys(stages)];
const intentKeys = ['', ...Object.keys(intents), 'unknown'];
Page({
  data: { ...initial, ...closedInbox, unread:0, noticeAllowed:false,
    queues: [{ key: 'all', text: '全部' }, { key: 'today', text: '今日跟进' }, { key: 'overdue', text: '已逾期' },
      { key: 'unplanned', text: '未安排' }, { key: 'pending', text: '待核实' }],
    stages: ['全部阶段', ...Object.values(stages)], intents: ['全部意向', ...Object.values(intents), '待判断'],
    teamRole: '', items: [], total: 0, ready: false, loading: true, more: false, error: '' },
  onShow() {
    wx.hideShareMenu();
    const token = String(wx.getStorageSync('token') || '');
    if (this._token !== token) { this._scrollTop=0; this._page=0; this.setData({ ...initial }); this._search = ''; }
    this._token = token;
    this._visible = true;
    this.setData({teamRole:'',noticeAllowed:false,unread:0,filtersOpen:false});
    const epoch=this._accountEpoch=(this._accountEpoch || 0)+1;
    if (this.current() && api.access) {
      api.access().then(a=>{
        if(this.current() && epoch===this._accountEpoch && a?.allowed===true) this.setData({noticeAllowed:true});
      }).catch(()=>{ if(this.current() && epoch===this._accountEpoch) this.clearNotices(true); });
    }
    if (this.current() && api.teamAccess) {
      api.teamAccess().then(a=>{
        if(this.current() && epoch===this._accountEpoch && a?.allowed===true && ['boss','supervisor'].includes(a.role)
          && a.organizationId && (a.role!=='supervisor' || a.groupId) && Array.isArray(a.permissions) && a.permissions.includes('view')) {
          this.setData({teamRole:a.role});
        }
      }).catch(()=>{ if(this.current() && epoch===this._accountEpoch) this.setData({teamRole:''}); });
    }
    return this.load(true,true);
  },
  onPageScroll({scrollTop}) { if(this.data.ready) this._scrollTop=scrollTop; },
  team(e) {
    const view = e.currentTarget.dataset.view;
    if(!this.current() || !this.data.teamRole || !['customers','overview'].includes(view)) return;
    const pages=typeof getCurrentPages==='function'?getCurrentPages():[];
    const previous=pages[pages.length-2];
    if(previous?.route==='pages/designercrm/team/team' && previous.data.view===view) wx.navigateBack();
    else wx.navigateTo({url:'/pages/designercrm/team/team?view='+view});
  },
  workflow(e) {
    const view=e.currentTarget.dataset.view;
    if(this.current() && this.data.ready && ['requests','pool'].includes(view))
      wx.navigateTo({url:'/pages/designercrm/workflow/workflow?view='+view});
  },
  // The profile gate may unload and reinitialize this same visible page on
  // account changes. Its wrapped onHide must only run for actual hides.
  onHide() { this.clearVisibleState(); },
  clearVisibleState() {
    this._visible = false; this._epoch++;this._accountEpoch++;
    this.clearNotices(true);
    this.setData({ teamRole:'', filtersOpen:false, items: [], total: 0, ready: false, error: '', loading: false, more: false });
  },
  onUnload() { this.clearVisibleState(); },
  current() { return this._visible && this._token && this._token === String(wx.getStorageSync('token') || ''); },
  clearNotices(revoke=false) {
    this._noticeEpoch=(this._noticeEpoch||0)+1;
    const uncertain = this.data.noticeError || this.data.notices.some(row => row.pending);
    this.setData({ ...closedInbox, unread: revoke || uncertain ? 0 : this.data.unread,
      ...(revoke ? { noticeAllowed:false } : {}) });
  },
  noticesCurrent(epoch=this._noticeEpoch) {
    if(!this._visible || epoch!==this._noticeEpoch) return false;
    if(!this.current()) {this.clearNotices(true);return false;}
    return this.data.ready && this.data.noticeAllowed;
  },
  toggleNotices() {
    if(!this.noticesCurrent()) return;
    if(this.data.noticesOpen) return this.clearNotices();
    this.setData({noticesOpen:true});
    return this.reloadNotices();
  },
  async reloadNotices() {
    if(!this.noticesCurrent() || !this.data.noticesOpen || this.data.noticeBusy) return;
    const epoch=++this._noticeEpoch;
    this.setData({noticeBusy:true,noticeError:'',notices:[],unread:0});
    try {
      const result=await api.notices();
      if(!this.noticesCurrent(epoch)) return;
      const notices = noticeItems(result?.items);
      this.setData({noticeBusy:false,notices,unread:unreadCount(notices)});
    } catch(e) {
      if(!this.noticesCurrent(epoch)) return;
      if([401,403,404].includes(e.statusCode)) return this.clearNotices(true);
      this.setData({noticeBusy:false,noticeError:'站内提醒读取失败，请重新读取'});
    }
  },
  noticeFor(e) {
    if(this.noticesCurrent() && this.data.noticesOpen) return this.data.notices.find(n=>n.id===e.currentTarget.dataset.id);
  },
  openNotice(e) {
    const row=this.noticeFor(e);
    if(row) wx.navigateTo({url:'/pages/designercrm/detail/detail?id='+encodeURIComponent(row.customerId)});
  },
  async markSeen(e) {
    const row=this.noticeFor(e);
    if(!row || row.seen || row.pending) return;
    const epoch=this._noticeEpoch;
    const update=patch=>this.data.notices.map(n=>n.id===row.id?{...n,...patch}:n);
    this.setData({notices:update({pending:true}),noticeError:''});
    try {
      const result=await api.markSeen(row.id);
      if(!this.noticesCurrent(epoch)) return;
      if(result?.id!==row.id || result.seen!==true) throw Error('回执不匹配');
      const notices = update({pending:false,seen:true});
      this.setData({notices,unread:unreadCount(notices)});
    } catch(e) {
      if(!this.noticesCurrent(epoch)) return;
      if([401,403,404].includes(e.statusCode)) return this.clearNotices(true);
      this.setData({notices:update({pending:false}),noticeError:'已读状态未确认，请重新读取'});
    }
  },
  async load(reset,restore=false) {
    if(reset || !this.current()) this.clearNotices(!this.current());
    if (!this.current()) {this.setData({loading:false,ready:false,items:[],error:'请重新登录'});return;}
    if (!reset && (this.data.loading || !this.data.more)) return;
    const epoch = this._epoch = (this._epoch || 0) + 1;
    const restoreTo=restore?this._page || 1:1, top=restore?this._scrollTop || 0:0;
    let page = reset ? 1 : this._page + 1;
    if (reset) this.setData({ items: [], total: 0, ready: false, more: false });
    this.setData({ loading: true, error: '' });
    try {
      const rows = new Map(this.data.items.map(item => [item.id,item]));
      for (;;) {
        const result = await api.list({ queue:this.data.queue, keyword:this._search,
          stage:stageKeys[this.data.stageIndex], intent:intentKeys[this.data.intentIndex], page, page_size:20 });
        if (!this.current() || epoch !== this._epoch) return;
        const now = Date.now();
        const today = localTime(new Date(now).toISOString()).slice(0,10);
        const tomorrow = localTime(new Date(now + 86400000).toISOString()).slice(0,10);
        result.list.forEach(item => rows.set(item.id,customerCard(item,today,tomorrow)));
        const more=result.list.length>0 && (result.page_size ? page*result.page_size : rows.size)<result.total;
        if (more && page<restoreTo) { page++; continue; }
        this._page=page;
        this.setData({items:Array.from(rows.values()),total:result.total,ready:true,loading:false,more},()=>{
          if(reset && wx.pageScrollTo && this.current() && this._epoch===epoch) wx.pageScrollTo({scrollTop:top,duration:0});
        });
        break;
      }
    } catch (e) {
      if (!this.current() || epoch !== this._epoch) return;
      const revoked = e.statusCode === 401 || e.statusCode === 403;
      if(revoked) this.clearNotices(true);
      this.setData({ ...(revoked ? { items: [], total: 0, more: false, ready: false } : {}),
        loading: false, error: e.message || '客户列表加载失败' });
    }
  },
  onPullDownRefresh() { return this.load(true).finally(() => wx.stopPullDownRefresh()); },
  onReachBottom() { if (!this.data.error) return this.load(false); },
  retry() { return this.load(!this.data.ready); },
  toggleFilters() { this.setData({filtersOpen:!this.data.filtersOpen}); },
  quickFollow(e) {
    const id = e.currentTarget.dataset.id;
    if (this.current() && this.data.ready && this.data.items.some(c => c.id === id && c.canFollow)) {
      wx.navigateTo({url:'/pages/designercrm/detail/detail?id='+encodeURIComponent(id)+'&action=follow'});
    }
  },
  searchInput(e) { this.setData({ keyword: e.detail.value }); },
  search() { this._search = this.data.keyword.trim(); return this.load(true); },
  clear() { this.setData({ ...initial }); this._search = ''; return this.load(true); },
  filterQueue(e) {
    const queue = e.currentTarget.dataset.queue;
    if (!this.data.queues.some(q => q.key === queue)) return;
    this.setData({ queue }); return this.load(true);
  },
  stage(e) { this.setData({ stageIndex: Number(e.detail.value) }); return this.load(true); },
  intent(e) { this.setData({ intentIndex: Number(e.detail.value) }); return this.load(true); },
  open(e) {
    const id = e.currentTarget.dataset.id;
    if (this.current() && this.data.items.some(c => c.id === id))
      wx.navigateTo({ url: '/pages/designercrm/detail/detail?id=' + encodeURIComponent(id) });
  },
  create() {
    if (this.current() && this.data.ready) wx.navigateTo({ url: '/pages/designercrm/report/report' });
  },
});
