'use strict';
const api = require('../api');
const { present, sources, localTime, stages, nextActions, planTime } = require('../presentation');
const outcomes = { contacted: '已联系', no_answer: '未接听', no_reply: '未回复', internal: '内部记录' };
const contactMethods = {online:'仅在线', '仅在线沟通':'仅在线', '仅在线':'仅在线', account_phone:'账号号码回电', provided_phone:'本次号码回电'};
function profile(c) {
  const customer = present(c);
  if (c.canFollow === false) customer.canFollow = false;
  customer.contactText = contactMethods[c.contactPreference] || (c.contactPreference ? '联系偏好待核对' : '');
  customer.scheduledTime = customer.plan && planTime(c);
  customer.firstContactTime = customer.scheduledTime && c.nextAction === 'contact' && c.firstFollowupAt &&
    Date.parse(c.firstFollowupAt) === Date.parse(c.nextFollowupAt) ? localTime(c.firstFollowupAt) : '';
  return customer;
}
const activities = { followup: '跟进', communication: '沟通', drawing: '图纸', quotation: '报价' };
const consultationStatus = { pending:'待分配', accepted:'待首答', processing:'处理中', awaiting_customer:'待客户补充', resolved:'处理结果待确认', cancelled:'已取消', manual_review:'待人工核对' };
const decisions = {
  reply: {label:'发送公开回复', prompt:'针对原咨询填写回复，客户可以在我的咨询中看到', limit:4000},
  resolve: {label:'提交处理结果', prompt:'客户将看到处理结果，并可确认或继续追问', limit:2000},
  return_platform: {label:'交回平台', prompt:'请填写交回原因，仅平台可见。接管后由平台回复', limit:2000},
  suggest: {label:'提交内部建议', prompt:'只发给平台客服，客户不会看到这条建议', limit:2000},
};
function mayDecide(item,action,canReply) {
  if (!openConsultation(item)) return false;
  if (action==='reply') return canReply;
  if (action==='suggest') return item.role==='platform';
  return item.role==='professional' && canReply && (action==='return_platform' || (action==='resolve' && !item.pendingCallback));
}
const openConsultation = item => item && !['resolved','cancelled'].includes(item.status);
function currentActorId() {
  const token=String(wx.getStorageSync('token') || ''), profile=wx.getStorageSync('userInfo') || {}, id=Number(profile.id);
  return token && profile.token===token && Number.isSafeInteger(id) && id>0 ? id : 0;
}
function consultationAccess(item) {
  if (!openConsultation(item)) return {canReply:false,reason:'咨询已结束，请从客户档案写新的业务跟进'};
  if (item.role==='waiting_platform') return {canReply:false,reason:'已交回平台，等待坐席接管'};
  if (item.role && item.role!=='professional') return {canReply:false,reason:'请由当前接待人回复'};
  const actor=currentActorId();
  if (!actor) return {canReply:false,reason:'无法确认当前接待人，请刷新后重试'};
  if (item.ownerId>0 && item.ownerId!==actor) return {canReply:false,reason:'咨询已由其他工作人员接手，不能从设计师工作台继续回复'};
  return {canReply:true,reason:''};
}
const initial = { canReply:false, consultationLabels:[], customer: null, history: [], origins: '', form: false, content: '', date: '', time: '', nextAction: 0,
  saving: false, needsRefresh: false, feedback: '', error: '', consultations: [], consultationIndex: 0,
  consultationMessages: [], consultationAvailable: false, consultationReason: '', consultationForm: false,
  consultationText: '', decision:'reply', decisionInfo:decisions.reply, consultationSaving: false, consultationNeedsRefresh: false, consultationUncertain: false,
  consultationReplyDisabled: false, consultationFeedback: '', consultationError: '',
  openingConsultationAttachment: '', consultationAttachmentError: '' };
const options = ['following', 'new', 'paused'];
function consultationView(item) {
  const waiting = item.designer_action === 'waiting_platform';
  const statusText = waiting ? '待平台接单' : item.status === 'pending' && item.designer_action === 'professional'
    ? '待接待' : item.status === 'resolved' && item.resolution_confirmed_at
    ? '客户已确认解决' : consultationStatus[item.status] || '待核对';
  return { id:item.id, consultationNo:item.consultation_no || '', kind:item.kind, status:item.status,
    role:item.designer_action || '', pendingCallback:['scheduled','in_progress'].includes(item.callback_status),
    statusText, question:item.question || '', version:item.version,
    sourceVersion:item.source_version || 0, hasOwnerName:!!item.owner_name,
    ownerId:Number(item.owner_id || 0), ownerName:item.owner_name || (waiting ? '平台待接单' : item.owner_id ? '当前接待人' : '尚未接待'), createdAt:localTime(item.created_at),
    firstResponseAt:localTime(item.first_response_at), resolvedAt:localTime(item.resolved_at),
    messages:listMessages(item.messages) };
}
function listMessages(messages) {
  return (Array.isArray(messages) ? messages : []).filter(message => message.visibility === 'public').map(message => ({
    id:message.id, senderType:message.sender_type, senderName:message.sender_type === 'customer' ? '客户' : message.sender_name || '平台客服',
    body:message.body || '', createdAt:localTime(message.created_at), readAt:localTime(message.read_at),
    attachments:(Array.isArray(message.attachments) ? message.attachments : []).filter(attachment => attachment?.attachment_id)
      .map(attachment => ({...attachment, local_url:'', load_error:''})),
  }));
}
function operationKey(prefix) {
  return prefix+'_'+Date.now().toString(36)+'_'+Math.random().toString(36).slice(2,10);
}
function removeConsultationTempFile(filePath) {
  try {
    wx.getFileSystemManager?.().unlink({filePath, fail(){}});
  } catch (_) {
    // The host also expires temporary download files.
  }
}
Page({
  data: { ...initial, loading: true, outcomeLabels: Object.values(outcomes), stageLabels: options.map(s => stages[s]),
    nextActionLabels: ['暂不指定', ...Object.values(nextActions)],
    kindLabels: ['日常跟进','需求沟通'], kind: 0, stage: 0, outcome: 0 },
  onLoad(opts) {
    this._focusFollow = opts.action === 'follow';
    const id = String(opts.id || '');
    this._id = id && id.length <= 128 && id !== '.' && id !== '..' && !/[/\\%;\r\n]/.test(id) ? id : '';
    this._consultationAttachmentTempFiles = new Set();
  },
  onShow() {
    wx.hideShareMenu();
    this._visible = true;
    this._token = String(wx.getStorageSync('token') || '');
    return this.reload();
  },
  // The profile gate may unload and reinitialize this same visible page on
  // account changes. Its wrapped onHide must only run for actual hides.
  onHide() { this.clearVisibleState(); },
  clearVisibleState() {
    this._visible = false; this._epoch++;
    this._focusFollow = false;
    this._consultationKey=null;
    this.discardConsultationAttachmentTempFiles();
    this.setData({ ...initial, loading: false });
  },
  onUnload() { this.clearVisibleState(); },
  invalidateConsultation() {
    // In-flight downloads and writes must not put the old thread back after a
    // revocation. Reopening always starts with fresh customer and source checks.
    this._epoch++;
    this._consultationKey=null;
    this.discardConsultationAttachmentTempFiles();
    this.setData({...initial,loading:false,error:'客户归属或咨询权限已变化，请刷新后重新核对'});
  },
  current(epoch) {
    return this._visible && epoch === this._epoch && this._token && this._token === String(wx.getStorageSync('token') || '');
  },
  async reload() {
    if (this.data.saving) return;
    this._consultationKey=null;
    const epoch = this._epoch = (this._epoch || 0) + 1;
    this.discardConsultationAttachmentTempFiles();
    this.setData({ ...initial, loading: true });
    if (!this._id || !this.current(epoch)) {
      this.setData({ loading: false, error: '请返回客户管理重新选择客户' });
      return;
    }
    try {
      const [detailResult, threadResult] = await Promise.all([
        api.detail(this._id).then(value=>({value}),error=>({error})),
        Promise.resolve().then(()=>api.consultation(this._id)).then(value=>({value}),error=>({error})),
      ]);
      if (detailResult.error) throw detailResult.error;
      const detail = detailResult.value;
      if (!this.current(epoch)) return;
      const c = detail.customer;
      if (!c || c.id !== this._id || !Number.isSafeInteger(c.version) || c.version < 0) throw new Error('档案信息不一致，请刷新核对');
      const sourceNames = (detail.sources || []).map(item => sources[item.kind]).filter(Boolean);
      const history = (detail.followups || []).map(f => ({
        content: f.content || '', kind: activities[f.kind] || '跟进', date: localTime(f.createdAt),
        outcome: outcomes[f.outcome] || '', stage: stages[f.stage] || '', next: localTime(f.nextFollowupAt),
      }));
      let thread = {available:false,requests:[],messages:[],canReply:false,reason:''};
      let consultationError = '';
      if (threadResult.error) {
        if ([401,403,404].includes(threadResult.error.statusCode)) throw threadResult.error;
        consultationError = '原咨询暂时无法读取，客户档案仍可查看；请稍后刷新核对';
      } else thread = threadResult.value || thread;
      const consultations = (Array.isArray(thread.requests) ? thread.requests : []).map(consultationView);
      const consultationIndex = consultations.length === 1 ? 0 : consultations.length ? -1 : 0;
      const selected = consultations[consultationIndex];
      const consultationMessages = consultations.length === 1
        ? (Array.isArray(thread.messages) && thread.messages.length ? listMessages(thread.messages) : selected.messages) : [];
      const canReply = consultations.length === 1 && thread.canReply === true && openConsultation(selected);
      this.setData({ customer: profile(c), history, origins: [...new Set(sourceNames)].join(' · '), loading: false,
        consultations, consultationIndex, consultationMessages, consultationAvailable:thread.available === true,
        consultationReason:thread.reason || (consultations.length ? '' : '该档案没有关联站内咨询'), canReply,
        consultationLabels:consultations.map(item=>item.consultationNo+' · '+item.statusText), consultationError });
      if (this._focusFollow) {
        this._focusFollow = false;
        if (this.data.customer.canFollow) this.startFollow();
      }
      void this.loadConsultationThumbnails();
    } catch (e) {
      if (this.current(epoch)) this.setData({ loading: false, error: e.message || '档案读取失败' });
    }
  },
  apply(e) {
    const {customer:c,saving,needsRefresh}=this.data;
    const view=e.currentTarget.dataset.view;
    if(this.current(this._epoch) && c?.canFollow && !saving && !needsRefresh && ['deal','archive'].includes(view))
      wx.navigateTo({url:'/pages/designercrm/workflow/workflow?view='+view+'&id='+encodeURIComponent(c.id)});
  },
  edit() {
    const c = this.data.customer;
    if (this.current(this._epoch) && c && c.addedTimeSource === 'manual' && !this.data.saving && !this.data.needsRefresh)
      wx.navigateTo({ url: '/pages/designercrm/report/report?id=' + encodeURIComponent(c.id) });
  },
  startFollow() {
    const c = this.data.customer;
    if (!c || !c.canFollow || !this.current(this._epoch) || this.data.form) return;
    const now = Date.now();
    const planned = Date.parse(c.nextFollowupAt);
    const next = localTime(new Date(planned > now ? planned : now + 86400000).toISOString());
    this.setData({ form: true, content: '', outcome: 0, kind: 0, stage: 0, nextAction: 0, feedback: '',
      today: localTime(new Date(now).toISOString()).slice(0,10), date: next.slice(0,10), time: next.slice(11) }, () => wx.pageScrollTo?.({scrollTop:0, duration:0}));
  },
  chooseConsultation(e) {
    const index=Number(e.detail.value);
    if (!this.current(this._epoch) || this.data.consultationSaving || this.data.consultationNeedsRefresh || this.data.consultationUncertain
        || !Number.isInteger(index) || !this.data.consultations[index]) return;
    const selected=this.data.consultations[index];
    this._consultationKey=null;
    const access=consultationAccess(selected);
    this.discardConsultationAttachmentTempFiles();
    this.setData({consultationIndex:index,consultationMessages:selected.messages,canReply:access.canReply,
      openingConsultationAttachment:'',consultationAttachmentError:'',
      consultationForm:false,consultationText:'',consultationFeedback:'',consultationReason:access.reason});
    void this.loadConsultationThumbnails();
  },
  rememberConsultationAttachmentTempFile(filePath) {
    if (filePath) this._consultationAttachmentTempFiles?.add(filePath);
  },
  discardConsultationAttachmentTempFiles() {
    const files = this._consultationAttachmentTempFiles;
    // A new set marks a new selection even if every previous download is still pending.
    this._consultationAttachmentTempFiles = new Set();
    files?.forEach(removeConsultationTempFile);
  },
  consultationAttachmentGuard() {
    const epoch = this._epoch;
    const files = this._consultationAttachmentTempFiles;
    return () => this.current(epoch) && this._consultationAttachmentTempFiles === files;
  },
  consultationAttachmentPath(messageId, attachmentId) {
    const messageIndex = this.data.consultationMessages.findIndex(message => message.id === messageId);
    const attachmentIndex = messageIndex < 0 ? -1 : (this.data.consultationMessages[messageIndex].attachments || [])
      .findIndex(attachment => attachment.attachment_id === attachmentId);
    return messageIndex < 0 || attachmentIndex < 0 ? '' :
      `consultationMessages[${messageIndex}].attachments[${attachmentIndex}]`;
  },
  async loadConsultationThumbnails() {
    const current = this.consultationAttachmentGuard();
    const entries = [];
    for (const message of this.data.consultationMessages || []) {
      for (const attachment of message.attachments || []) {
        if (attachment.attachment_id && attachment.status === 'bound') entries.push({messageId:message.id, attachmentId:attachment.attachment_id});
      }
    }
    await Promise.all(entries.map(async ({messageId, attachmentId}) => {
      try {
        const filePath = await api.consultationAttachment(this._id, attachmentId, 'thumbnail');
        const target = current() && this.consultationAttachmentPath(messageId, attachmentId);
        if (!target) return removeConsultationTempFile(filePath);
        this.rememberConsultationAttachmentTempFile(filePath);
        this.setData({[target + '.local_url']:filePath, [target + '.load_error']:''});
      } catch (e) {
        const target = current() && this.consultationAttachmentPath(messageId, attachmentId);
        if (!target) return;
        if ([401,403,404].includes(e.statusCode)) return this.invalidateConsultation();
        this.setData({[target + '.load_error']:e.message || '缩略图暂不可用，点击查看原图'});
      }
    }));
  },
  async openConsultationAttachment(e) {
    const attachmentId = String(e?.currentTarget?.dataset?.attachmentId || '');
    const message = (this.data.consultationMessages || []).find(item => (item.attachments || []).some(attachment => attachment.attachment_id === attachmentId));
    const attachment = message && message.attachments.find(item => item.attachment_id === attachmentId);
    if (!attachment || attachment.status !== 'bound' || this.data.openingConsultationAttachment || !this.current(this._epoch)) return;
    const current = this.consultationAttachmentGuard();
    this.setData({openingConsultationAttachment:attachmentId, consultationAttachmentError:''});
    try {
      const filePath = await api.consultationAttachment(this._id, attachmentId, 'original');
      if (!current() || !this.consultationAttachmentPath(message.id, attachmentId)) return removeConsultationTempFile(filePath);
      this.rememberConsultationAttachmentTempFile(filePath);
      wx.previewImage({current:filePath, urls:[filePath]});
    } catch (error) {
      if (current()) {
        this.setData({consultationAttachmentError:error.message || '原图暂时无法打开，请重试'});
        if ([401,403,404].includes(error.statusCode)) {
          this.invalidateConsultation();
          void this.reload();
        }
      }
    } finally {
      if (current()) this.setData({openingConsultationAttachment:''});
    }
  },
  startConsultationReply(e) {
    const decision=e?.currentTarget?.dataset?.action || 'reply';
    const d=this.data;
    if (!this.current(this._epoch) || !mayDecide(d.consultations[d.consultationIndex],decision,d.canReply) || this.data.consultationSaving || this.data.consultationNeedsRefresh || this.data.consultationUncertain) return;
    this._consultationKey=null;
    this.setData({decision,decisionInfo:decisions[decision],consultationForm:true,consultationText:'',consultationFeedback:''},
      () => wx.pageScrollTo?.({selector:'#consultation-editor', duration:0}));
  },
  consultationInput(e) {
    if (!this.current(this._epoch) || this.data.consultationSaving || this.data.consultationNeedsRefresh || this.data.consultationUncertain) return;
    this._consultationKey=null;
    this.setData({consultationText:e.detail.value,consultationFeedback:''});
  },
  cancelConsultationReply() {
    if (this.current(this._epoch) && !this.data.consultationSaving && !this.data.consultationNeedsRefresh && !this.data.consultationUncertain)
      this.setData({consultationForm:false,consultationText:'',consultationFeedback:''});
  },
  async submitConsultationReply() {
    const d=this.data,epoch=this._epoch,selected=d.consultations[d.consultationIndex];
    if (!this.current(epoch) || !d.consultationForm || !mayDecide(selected,d.decision,d.canReply) || d.consultationSaving || d.consultationNeedsRefresh) return;
    const body=d.consultationText.trim();
    if (!body || body.length>d.decisionInfo.limit) {this.setData({consultationFeedback:'请填写办理内容，最多 '+d.decisionInfo.limit+' 字'});return;}
    if (!d.consultationUncertain && !this._consultationKey) this._consultationKey=operationKey('consultation_'+d.decision);
    const input={version:selected.version,idempotency_key:this._consultationKey,body,consultation_id:selected.id};
    this.setData({consultationSaving:true,consultationFeedback:'',consultationReplyDisabled:true});
    try {
      const result=d.decision==='reply' ? await api.replyConsultation(d.customer.id,input)
        : await api.decideConsultation(d.customer.id,{...input,action:d.decision});
      if (!this.current(epoch)) return;
      if (!result || result.id!==selected.id || !(result.version>selected.version)) throw Error('回复结果未确认');
      this._consultationKey=null;
      this.setData({consultationSaving:false,consultationUncertain:false,consultationReplyDisabled:false});
      wx.showToast({title:d.decision==='reply'?'公开回复已发送':'已提交',icon:'success'});
      await this.reload();
    } catch(e) {
      if (!this.current(epoch)) return;
      if ([401,403,404].includes(e.statusCode)) {
        return this.invalidateConsultation();
      }
      const invalid=[400,422].includes(e.statusCode);
      const conflict=e.statusCode===409;
      this.setData({consultationSaving:false,consultationNeedsRefresh:conflict,consultationUncertain:!invalid&&!conflict,
        consultationReplyDisabled:conflict||!invalid&&e.statusCode!==409,
        consultationFeedback:conflict?'原咨询已更新或已转交，请刷新后核对，不能沿用旧回复':
          invalid?e.message||'请核对回复内容':'发送结果尚未确认，请使用同一编号重试，不要重复新建回复'});
      if (invalid) this._consultationKey=null;
    }
  },
  change(e) {
    const key = e.currentTarget.dataset.key;
    if (this.data.saving || this.data.needsRefresh) return;
    if (['date','time','content'].includes(key)) this.setData({ [key]: e.detail.value, feedback: '' });
    if (['outcome','stage','kind','nextAction'].includes(key)) this.setData({ [key]: Number(e.detail.value), feedback: '' });
  },
  cancel() {
    if (!this.data.saving && !this.data.needsRefresh) this.setData({ form: false, content: '', feedback: '' });
  },
  async submit() {
    const d = this.data, epoch = this._epoch;
    if (!this.current(epoch) || !d.form || !d.customer?.canFollow || d.saving || d.needsRefresh) return;
    const content = d.content.trim();
    const stage = options[d.stage];
    if (!content || content.length > 2000) { this.setData({ feedback: '请填写本次沟通情况，最多 2000 字' }); return; }
    let nextFollowupAt = null;
    if (stage !== 'paused') {
      const timestamp = Date.parse(d.date + 'T' + d.time + ':00+08:00');
      if (!Number.isFinite(timestamp) || timestamp <= Date.now()) {
        this.setData({ feedback: '下次跟进时间需要晚于现在' }); return;
      }
      nextFollowupAt = new Date(timestamp).toISOString();
    }
    const nextAction = nextFollowupAt && Object.keys(nextActions)[d.nextAction - 1];
    this.setData({ saving: true, feedback: '' });
    try {
      const result = await api.follow(d.customer.id, { content, stage, nextFollowupAt, ...(nextAction ? { nextAction } : {}),
        version: d.customer.version, outcome: Object.keys(outcomes)[d.outcome], kind: d.kind === 1 ? 'communication' : 'followup' });
      if (!this.current(epoch)) return;
      if (!result || result.id !== this._id || !(result.version > d.customer.version)) throw new Error('请先刷新档案核对结果');
      this.setData({ saving: false });
      wx.showToast({ title: '跟进已保存', icon: 'success' });
      await this.reload();
    } catch (e) {
      if (!this.current(epoch)) return;
      if ([401,403,404].includes(e.statusCode)) {
        return this.invalidateConsultation();
      }
      const needsRefresh = ![400,422].includes(e.statusCode);
      const feedback = e.statusCode === 409 ? '档案已更新，请刷新后确认跟进记录。' :
        needsRefresh ? '保存结果尚未确认，请先刷新查看记录，避免重复跟进。' : e.message || '请核对跟进内容';
      this.setData({ saving: false, feedback, needsRefresh });
    }
  },
});
