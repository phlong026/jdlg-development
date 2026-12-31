// @ts-nocheck
'use strict';
const api = require('../../utils/phase3-api');
const { visitorPresentation, displayTime, compactTime, visitDuration, visitEnvironmentNote } = require('./visitor-presentation');
const { resolveProtectedMediaURL } = require('../../utils/protected-media');
function routeValue(value) { try { return decodeURIComponent(String(value || '')); } catch (_) { return String(value || ''); } }

function forwardingSummary(raw, incomplete) {
  if (!raw) return null;
  const count = n => Number.isSafeInteger(n) && n > 0 ? n : 0;
  const identified = count(raw.identified_count), anonymous = count(raw.anonymous_count);
  const partial = incomplete || raw.partial === true;
  const recent = (Array.isArray(raw.recent) ? raw.recent : []).slice(0, 5).map((card, index) => {
    const channel = card.channel === 'timeline' ? '朋友圈' : card.channel === 'app_message' ? '微信好友或群聊' : '分享卡';
    const version = count(card.version) ? ' · V' + card.version : '';
    return {
      index, title: (card.title && !String(card.title).startsWith('pages/') ? card.title : '分享内容') + version,
      source: channel + ' · ' + (card.initiated_at ? compactTime(card.initiated_at) + ' 发起' : '仅核实到打开记录'),
      result: count(card.view_count) > 0 ? count(card.visitor_count) + ' 个访客 · 查看 ' + card.view_count + ' 次' : '暂未记录到其他访客打开',
      last: card.last_view ? '最近查看 ' + compactTime(card.last_view) : '',
    };
  });
  return {
    initiated: count(raw.initiated), visitors: identified + anonymous, views: count(raw.view_count),
    breakdown: '账号 ' + identified + ' · 匿名 ' + anonymous,
    first: partial ? 0 : Math.min(count(raw.first_accounts), identified),
    partial, recent, cardCount: count(raw.card_count), sameCardOthers: partial ? 0 : count(raw.same_card_others),
  };
}

function projectActivityPresentation(item) {
  const namedVersion = !!item.version_id || Number(item.revision || 0) > 0;
  const kindText = item.kind === 'note_view' ? (item.view_source === 'project' ? '项目内查看' : item.view_source === 'share' ? '分享卡查看' : item.view_source === 'package' ? (namedVersion ? '资料包内方案' : '资料包目录') : namedVersion ? '打开方案' : '打开资料包') : ({ note_open: '发送阅读回执', note_feedback: '提交反馈', note_confirm: '确认方案', project_linked: '已关联项目' })[item.kind] || '项目动态';
  const content = [];
  if (item.title) content.push(String(item.title));
  if (Number(item.revision || 0) > 0) content.push('V' + Number(item.revision));
  return { ...item, kindText, contentText: content.join(' · '), occurredText: displayTime(item.occurred_at), occurredShortText: compactTime(item.occurred_at) };
}

Page({
  data: { visitEnvironmentNote: visitEnvironmentNote(wx), mode: 'share', visitor: '', id: '', title: '分享访问详情', loading: true, loadingMore: false, error: '', denied: false, loginRequired: false, items: [], entries: [], next_cursor: '', as_of: '', metric_version: '', identified_count: 0, anonymous_count: 0, intent_level: '', visitor_name: '', customerViews: 0, customerContents: 0, forwarding: null, forwardingExpanded: false, customerDuration: '未采集', customerHasPublicViews: false, customerMetricsText: '', canConvertLead: false, leadBusy: false, leadID: 0, crmID: '', leadConverted: false, handoffText: '', conversionReason: '', projectActivities: [], visibleProjectActivities: [], projectActivitiesExpanded: false, projectActivityCount: 0, contentTitle: '', customerAvatar: '', customerIdentityLabel: '', contactLabel: '', contactReady: false, visibleEntries: [], entriesExpanded: false, relatedProjects: [] },
  onLoad(options) {
    const visitorKey = routeValue(options.visitor);
    const id = routeValue(options.id || options.share_id);
    this._visitor = visitorKey;
    this._focusForwarding = options.focus === 'forwarding';
    this._entryFilters = {};
    this._rollingDays = [0, 3, 7, 30][Number(options.range_index)];
    if (['app_message', 'timeline', 'unknown', 'direct', 'code_link', 'project'].includes(options.channel)) this._entryFilters.channel = options.channel;
    if (options.share_cursor) this._entryFilters.share_cursor = routeValue(options.share_cursor);
    for (const key of ['as_of', 'start', 'end']) if (options[key] && !Number.isNaN(new Date(routeValue(options[key])).getTime())) this._entryFilters[key] = routeValue(options[key]);
    for (const key of ['content_id', 'route_key']) if (options[key]) this._entryFilters[key] = routeValue(options[key]);
    const contentVersion = Number(options.content_version || 0); if (Number.isInteger(contentVersion) && contentVersion > 0) this._entryFilters.content_version = contentVersion;
    this._mode = visitorKey ? 'customer' : 'share';
    if (this._mode === 'share' && !id) { this.setData({ loading: false, error: '缺少分享记录标识' }); return; }
    this.setData({
      mode: visitorKey ? 'customer' : 'share',
      visitor: visitorKey, canLinkProject: /^u:[1-9][0-9]*$/.test(visitorKey),
      id,
      title: routeValue(options.title) || '客户访问详情',
      intent_level: routeValue(options.intent),
      visitor_name: routeValue(options.name),
      contentTitle: routeValue(options.content_title),
    });
    const account = String(wx.getStorageSync('token') || '');
    this._contextAlive = true;
    const channel = this.getOpenerEventChannel && this.getOpenerEventChannel();
    if (channel && channel.on) channel.on('customerContext', context => {
      if (!this._contextAlive || account !== String(wx.getStorageSync('token') || '') || !context || context.visitor_key !== this._visitor) return;
      this._entryCoverContext = context;
      const entries = this.data.entries.map(entry => this.withEntryCover(entry));
      this.setData({ entries, visibleEntries: this.data.entriesExpanded ? entries : entries.slice(0, 2) });
    });
  },
  onShow() {
    this._contextAlive = true;
    wx.hideShareMenu();
    const token = String(wx.getStorageSync('token') || '');
    if (this._token !== undefined && this._token !== token) {
      this._entryCoverContext = null;
      delete this._entryFilters.share_cursor;
      delete this._entryFilters.as_of;
    }
    this._token = token; this._epoch = (this._epoch || 0) + 1; this._morePending = false;
    this.setData({ entries: [], visibleProjectActivities: [], eventsTruncated: false, projectActivitiesTruncated: false, intentTruncated: false, intentWindowDays: 0, intent_level: '', canLinkProject: false, forwarding: null, forwardingExpanded: false, visitor_name: '', canConvertLead: false, leadBusy: false, customerAvatar: '', customerIdentityLabel: '', contactLabel: '', contactReady: false, visibleEntries: [], entriesExpanded: false, relatedProjects: [], crmID: '', leadConverted: false, handoffText: '', conversionReason: '', projectActivities: [], projectActivityCount: 0, customerHasPublicViews: false, customerMetricsText: '', items: [], next_cursor: '', as_of: '', metric_version: '', identified_count: 0, anonymous_count: 0, error: '', denied: false, loginRequired: !token, loading: !!token, loadingMore: false });
    if (this._mode === 'customer' && !this._visitor) { this.setData({ loading: false, error: '缺少访客标识' }); return; }
    if (this._mode === 'share' && !this.data.id) { this.setData({ loading: false, error: '缺少分享记录标识' }); return; }
    if (token) this.load(true, this._epoch);
  },
  onHide() { this.setData({ crmID: '', forwarding: null, forwardingExpanded: false }); this._contextAlive = false; this._epoch = (this._epoch || 0) + 1; },
  onUnload() { this.onHide(); this._entryCoverContext = null; },
  withEntryCover(entry) {
    if (entry.cover || entry.status !== 'published') return entry;
    const context = this._entryCoverContext;
    return context && context.cover && context.content_id === entry.content_id && Number(context.content_version) === entry.content_version && context.route_key === entry.route_key ? { ...entry, cover: context.cover } : entry;
  },
  current(epoch) { return epoch === this._epoch && this._token === String(wx.getStorageSync('token') || ''); },
  onPullDownRefresh() { const epoch = (this._epoch || 0) + 1; this._epoch = epoch; this._morePending = false; this._entryFilters = { ...(this._entryFilters || {}) }; delete this._entryFilters.as_of; delete this._entryFilters.share_cursor;
    if (this._rollingDays) {
      const day = 86400000, offset = 8 * 3600000;
      const end = (Math.floor((Date.now() + offset) / day) + 1) * day - offset;
      this._entryFilters.start = new Date(end - day * this._rollingDays).toISOString();
      this._entryFilters.end = new Date(end).toISOString();
    }
    this.setData({ as_of: '' }); return this.load(true, epoch).finally(() => wx.stopPullDownRefresh()); },
  async load(reset, suppliedEpoch) {
    if (this._mode === 'customer') return this.loadCustomerEntries(reset, suppliedEpoch);
    if (!this._token) this._token = String(wx.getStorageSync('token') || '');
    if (!this._token || !this.data.id || !reset && (this._morePending || !this.data.next_cursor)) return;
    const epoch = suppliedEpoch || (reset ? (this._epoch = (this._epoch || 0) + 1) : this._epoch);
    if (!reset) this._morePending = true;
    if (reset) this.setData({ loading: true, error: '', denied: false, items: [], next_cursor: '', as_of: '', metric_version: '' });
    else this.setData({ loadingMore: true, error: '' });
    try {
      const query = { limit: 20, ...(this._entryFilters || {}) };
      if (!reset) Object.assign(query, { cursor: this.data.next_cursor, as_of: this.data.as_of, metric_version: this.data.metric_version });
      const page = await api.listMyShareVisits(this.data.id, query);
      if (!this.current(epoch)) return;
      const rows = (page.items || []).map(item => {
        const identity = visitorPresentation(item.visitor);
        const decorated = { ...item, visitor_key: item.visitor && item.visitor.visitor_key || '', visitor_name: identity.nickname, avatar: identity.avatar, identity_label: identity.identity_label, first_visit_text: displayTime(item.first_visit), last_visit_text: displayTime(item.last_visit), visible_text: visitDuration(item.visible_ms, item.visible_ms_available), expanded: false };
        // B21: 从聚合数据推导简易时间线节点（首次→最近）；逐次明细需后端扩展。
        const sessions = Number(item.session_count || 0);
        if (sessions > 1 && item.first_visit && item.last_visit) {
          decorated.timeline = [
            { label: '首次访问', time: decorated.first_visit_text, detail: '开始关注' },
            { label: '最近访问', time: decorated.last_visit_text, detail: sessions + ' 次会话 · ' + (item.page_views || 0) + ' 次浏览' },
          ];
        } else if (item.first_visit) {
          decorated.timeline = [{ label: '访问', time: decorated.first_visit_text, detail: sessions + ' 次会话 · ' + (item.page_views || 0) + ' 次浏览' }];
        }
        return decorated;
      });
      this.setData({ items: reset ? rows : this.data.items.concat(rows), next_cursor: page.next_cursor || '', as_of: page.as_of || this.data.as_of, metric_version: page.metric_version || this.data.metric_version, identified_count: page.identified_count || 0, anonymous_count: page.anonymous_count || 0, loading: false, loadingMore: false });
    } catch (error) { if (this.current(epoch)) this.setData({ error: error.message || '分享访问详情加载失败', denied: error.statusCode === 403 || error.statusCode === 404, loginRequired: error.statusCode === 401, loading: false, loadingMore: false }); }
    finally { if (this.current(epoch)) { this._morePending = false; this.setData({ loading: false, loadingMore: false }); } }
  },
  async loadCustomerEntries(reset, suppliedEpoch) {
    if (this._mode !== 'customer' || !this._visitor) return;
    if (!reset && (this._morePending || !this.data.next_cursor)) return;
    const epoch = suppliedEpoch || (this._epoch = (this._epoch || 0) + 1);
    this._morePending = !reset;
    if (reset) this.setData({ crmID: '', loading: true, error: '', denied: false, contactLabel: '', contactReady: false, forwarding: null, canConvertLead: false, entries: [], next_cursor: '', as_of: '' });
    else this.setData({ loadingMore: true });
    try {
      const query = { limit: 50, ...(this._entryFilters || {}), as_of: this.data.as_of || (this._entryFilters || {}).as_of };
      if (!reset) query.cursor = this.data.next_cursor;
      const detail = await api.listMyVisitorEntries(this._visitor, query);
      if (!this.current(epoch)) return;
      if (detail.share_window?.current_cursor) this._entryFilters.share_cursor = detail.share_window.current_cursor;
      else if (!detail.share_window) delete this._entryFilters.share_cursor;
      const rows = (detail.items || []).map(entry => ({
        view_id: entry.view_id,
        session_id: entry.session_id,
        route_key: entry.route_key || '',
        content_id: entry.content_id || '',
        content_version: Number(entry.content_version || 0),
        status: entry.status,
        can_manage_preview: entry.status === 'published' && entry.route_key === 'pages/contentreader/contentreader' && !!entry.content_id && Number(entry.content_version || 0) > 0,
        occurred_at: entry.occurred_at, occurred_text: displayTime(entry.occurred_at), occurred_short_text: compactTime(entry.occurred_at),
        coverAsset: entry.status === 'published' && entry.cover?.kind === 'image' ? entry.cover : null, cover: '',
        is_video: entry.type === 'video' || Number(entry.video_watch_ms || 0) > 0,
        title: entry.title && !String(entry.title).startsWith('pages/') ? entry.title : '分享内容',
        visible_text: visitDuration(entry.visible_ms, entry.visible_ms_available),
        watch_text: visitDuration(entry.video_watch_ms, entry.video_watch_ms_available),
        progress: entry.progress_available === true ? Number(entry.progress_pct || 0) : null,
      })).map(entry => this.withEntryCover(entry));
      const info = detail.visitor || detail;
      if (info.visitor_key && info.visitor_key !== this._visitor) throw new Error('访客已变更，请重新加载');
      const identity = visitorPresentation({ ...info, visitor_key: this._visitor });
      let contactLabel = '', contactReady = false;
      if (identity.identity_state === 'identified') {
        const ready = info.visitor_key === this._visitor && info.identity_state === 'identified' ? detail.customer_handoff?.contact_ready : undefined;
        contactReady = ready === true;
        contactLabel = contactReady ? '已授权使用账号手机号联系' : ready === false ? '尚不能用账号手机号联系' : '联系资格未核实';
      }
      const entries = reset ? rows : this.data.entries.concat(rows);
      const projects = new Map();
      for (const activity of detail.project_activities || []) {
        if (activity.project_id && !projects.has(activity.project_id)) projects.set(activity.project_id, { project_id: activity.project_id, project_name: activity.project_name });
      }
      const projectActivities = (detail.project_activities || []).map(projectActivityPresentation);
      const customerViews = Number(detail.page_views || info.page_views || 0);
      this.setData({
        entries, visibleEntries: this.data.entriesExpanded ? entries : entries.slice(0, 2),
        forwarding: info.visitor_key === this._visitor && info.identity_state === 'identified' && identity.identity_state === 'identified'
          ? forwardingSummary(detail.forwarding, detail.events_truncated === true) : null,
        forwardingExpanded: reset ? this._focusForwarding : this.data.forwardingExpanded,
        customerAvatar: identity.avatar, customerIdentityLabel: identity.identity_label, contactLabel, contactReady, canLinkProject: identity.identity_state === 'identified', relatedProjects: Array.from(projects.values()),
        next_cursor: detail.next_cursor || '',
        as_of: detail.as_of || this.data.as_of,
        visitor_name: identity.nickname,
        customerViews,
        customerContents: Number(detail.content_count || 0),
        customerDuration: visitDuration(detail.visible_ms ?? info.visible_ms, detail.visible_ms_available ?? info.visible_ms_available),
        customerHasPublicViews: customerViews > 0,
        customerMetricsText: detail.project_views > 0 ? (detail.project_activities_truncated ? '已统计项目查看' : '项目查看') + detail.project_views + '次' : customerViews === 0 && projectActivities.length > 0 ? `${projectActivities.length}条项目动态` : '',
        canConvertLead: detail.can_convert_lead === true && !(detail.customer_handoff && detail.customer_handoff.converted),
        leadConverted: !!(detail.customer_handoff && detail.customer_handoff.converted),
        handoffText: this.handoffLabel(detail.customer_handoff),
        conversionReason: String(detail.conversion_reason || ''),
        projectActivities,
        visibleProjectActivities: projectActivities.slice(0, 3),
        projectActivitiesExpanded: false,
        projectActivityCount: projectActivities.length,
        projectActivitiesTruncated: detail.project_activities_truncated === true,
        eventsTruncated: detail.events_truncated === true, projectViews: Number(detail.project_views || 0),
        intentTruncated: detail.intent_truncated === true, intentWindowDays: Number(detail.intent_window_days || 0),
        intent_level: !detail.intent_truncated && info.intent && info.intent.level ? info.intent.level : '',
        loading: false, loadingMore: false,
      });
      if (this.data.leadConverted && info.visitor_key === this._visitor && info.identity_state === 'identified') void this.loadCRMTarget(epoch);
      void this.loadEntryCovers(rows, epoch);
    } catch (error) {
      if (this.current(epoch)) this.setData({ error: error.statusCode === 404 ? '当前可见范围内尚无可核实的打开记录' : error.message || '客户浏览明细加载失败', forwarding: null, contactLabel: '', contactReady: false, canConvertLead: false, denied: error.statusCode === 403, loginRequired: error.statusCode === 401, loading: false, loadingMore: false });
    } finally { if (this.current(epoch)) { this._morePending = false; this.setData({ loading: false, loadingMore: false }); } }
  },
  async loadEntryCovers(rows, epoch) {
    const queue = rows.filter(entry => entry.coverAsset?.url && !entry.cover);
    const isCurrent = () => this._contextAlive && this.current(epoch);
    const worker = async () => {
      while (queue.length && isCurrent()) {
        const item = queue.shift();
        const url = String(item.coverAsset.url);
        try {
          const source = url.startsWith('/') && !url.startsWith('//') ? api.ORIGIN + url : url;
          const cover = await resolveProtectedMediaURL(source);
          if (!isCurrent()) return;
          if (!cover) continue;
          const entries = this.data.entries.map(entry => entry.view_id === item.view_id && !entry.cover
            && entry.coverAsset?.url === url ? { ...entry, cover } : entry);
          this.setData({ entries, visibleEntries: this.data.entriesExpanded ? entries : entries.slice(0, 2) });
        } catch (error) {
          console.warn('[visitdetail] entry cover resolve failed', { view_id: item.view_id, status: error && (error.statusCode || error.code) || 'unknown' });
        }
      }
    };
    await Promise.all([worker(), worker()]);
  },
  customerAvatarLoadError(event) {
    if (this._token === String(wx.getStorageSync('token') || '') && event.currentTarget.dataset.avatar === this.data.customerAvatar) this.setData({ customerAvatar: '' });
  },
  entryCoverLoadError(event) {
    if (!this._contextAlive || this._token !== String(wx.getStorageSync('token') || '')) return;
    const { id, cover } = event.currentTarget.dataset;
    const failed = this.data.entries.find(entry => entry.view_id === id && entry.cover === cover);
    if (!failed) return;
    const context = this._entryCoverContext;
    if (context && context.cover === cover && context.content_id === failed.content_id && Number(context.content_version) === failed.content_version && String(context.route_key || '') === failed.route_key) this._entryCoverContext = null;
    const fallback = entry => entry.view_id === id && entry.cover === cover ? { ...entry, cover: '' } : entry;
    this.setData({ entries: this.data.entries.map(fallback), visibleEntries: this.data.visibleEntries.map(fallback) });
  },
  showCustomerIdentity() {
    const intent = ({ high: '高意向', medium: '中意向', low: '低意向', unknown: '待判断' })[this.data.intent_level] || '待判断';
    wx.showModal({ confirmColor: '#744125', title: this.data.customerIdentityLabel, content: this.data.intentTruncated ? '意向依据不全，暂不判断。' : '系统意向为' + intent + (this.data.intentWindowDays ? '，依据近' + this.data.intentWindowDays + '天的公开内容互动' : '') + '。请结合实际沟通判断。', showCancel: false });
  },
  toggleForwarding() {
    if (this.data.forwarding && this.current(this._epoch)) this.setData({ forwardingExpanded: !this.data.forwardingExpanded });
  },
  toggleEntries() {
    const expanded = !this.data.entriesExpanded;
    this.setData({ entriesExpanded: expanded, visibleEntries: expanded ? this.data.entries : this.data.entries.slice(0, 2) });
  },
  async convertLead() {
    if (!this.data.canConvertLead || this.data.leadBusy || !this._visitor || this._token !== String(wx.getStorageSync('token') || '')) return;
    const epoch = this._epoch;
    this.setData({ leadBusy: true });
    try {
      const filters = this._entryFilters || {};
      const scope = {};
      for (const key of ['start', 'end', 'content_id', 'content_version', 'route_key', 'channel']) {
        if (filters[key]) scope[key] = filters[key];
      }
      if (this.data.as_of || filters.as_of) scope.as_of = this.data.as_of || filters.as_of;
      const result = await api.convertMyVisitorToLead(this._visitor, scope);
      if (!this.current(epoch)) return;
      this.setData({ leadID: Number(result.lead_id || 0), leadConverted: result.converted === true || result.existed === true || Number(result.lead_id || 0) > 0, handoffText: '已提交，等待承接', conversionReason: '', canConvertLead: false });
      if (this.data.leadConverted) void this.loadCRMTarget(epoch);
      wx.showToast({ title: result.existed ? '已在线索中' : '已转为线索', icon: 'success' });
    } catch (error) { if (this.current(epoch)) wx.showToast({ title: error.message || '暂时无法转为线索', icon: 'none' }); }
    finally { if (this.current(epoch)) this.setData({ leadBusy: false }); }
  },
  async loadCRMTarget(epoch) {
    if (!api.designerCRMTarget || !this._visitor) return;
    try {
      const target = await api.designerCRMTarget(this._visitor);
      if (!this.current(epoch)) return;
      if (!target.id) {
        const states = { waiting_customer: '待主动咨询', syncing: '待同步', review: '待核实' };
        this.setData({ crmID: '', handoffText: states[target.state] || '暂不可访问' });
        return;
      }
      const stage = { new: '待跟进', following: '跟进中', paused: '暂停跟进', won: '已成交', invalid: '已归档' };
      this.setData({ crmID: target.id, handoffText: '已建档 · ' + (stage[target.stage] || '待跟进') +
        (target.nextFollowupAt ? ' · 下次跟进 ' + displayTime(target.nextFollowupAt) : '') });
    } catch (error) {
      // CRM is optional. A missing assignment must not hide the visitor's activity.
      if (this.current(epoch)) this.setData({ crmID: '', handoffText: '暂不可访问，请刷新核对' });
    }
  },
  async openCRM() {
    const epoch = this._epoch, id = this.data.crmID;
    if (!id || !this._contextAlive || !this.current(epoch) || this._openingCRM) return;
    this._openingCRM = true;
    try { await this.loadCRMTarget(epoch); } finally { this._openingCRM = false; }
    if (!this._contextAlive || !this.current(epoch) || this.data.crmID !== id) return;
    wx.navigateTo({ url: '/pages/designercrm/detail/detail?id=' + encodeURIComponent(id),
      fail: () => wx.showToast({ title: '暂时无法打开档案', icon: 'none' }) });
  },
  handoffLabel(state) {
    if (!state || !state.converted) return '';
    const labels = { new: state.assigned ? '已分配，等待跟进' : '已提交，等待承接', contacted: '已开始跟进', converted: '已完成转化', invalid: '本次线索已结束' };
    const label = labels[state.status] || '已提交，承接状态待更新';
    return label + (state.next_followup_at ? ' · 下次跟进 ' + displayTime(state.next_followup_at) : '');
  },
  explainConversion() { wx.showModal({ confirmColor: '#744125', title: '业务联系授权', content: (this.data.conversionReason || '请客户本人核实授权。') + '\n客户操作路径为「我的 → 个人设置 → 业务联系授权」。', confirmText: '查看设置', success: res => {
    if (res.confirm && this._contextAlive && this.current(this._epoch)) wx.navigateTo({ url: '/pages/settings/settings?tab=contact' });
  } }); },
  openCustomerProject(event) {
    const id = String(event.currentTarget.dataset.id || '');
    if ((this.data.projectActivities || []).some(item => item.project_id === id)) wx.navigateTo({ url: '/pages/projectnotes/projectnotes?project_id=' + encodeURIComponent(id) });
  },
  createCustomerProject() { if (this.data.canLinkProject && /^u:[1-9][0-9]*$/.test(this._visitor || '')) wx.navigateTo({ url: '/pages/projectnotes/projectnotes?customer_ref=' + encodeURIComponent(this._visitor) }); },
  toggleProjectActivities() { const expanded = !this.data.projectActivitiesExpanded; this.setData({ projectActivitiesExpanded: expanded, visibleProjectActivities: expanded ? this.data.projectActivities : this.data.projectActivities.slice(0, 3) }); },
  openEntryContent(event) { const entry = this.data.entries[Number(event.currentTarget.dataset.index)]; if (!entry || entry.can_manage_preview !== true) return; wx.navigateTo({ url: '/pages/contentreader/contentreader?management_preview=1&content_id=' + encodeURIComponent(entry.content_id) + '&content_version=' + encodeURIComponent(String(entry.content_version)) }); },
  goBackToCustomers() { wx.navigateBack({ fail: () => wx.redirectTo({ url: '/pages/sharevisits/sharevisits' }) }); },
  retry() { this.load(true); },
  loadMore() { this.load(false, this._epoch); },
  goArchive() { wx.navigateTo({ url: '/pages/projectnotes/projectnotes' }); },
  goLogin() { wx.navigateTo({ url: '/pages/login/login' }); },
  toggleTimeline(event) {
    const key = String(event.currentTarget.dataset.key || '');
    this.setData({ items: this.data.items.map(item => item.visitor_key === key ? { ...item, expanded: !item.expanded } : item) });
  },
});
