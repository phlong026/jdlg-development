// @ts-nocheck
'use strict';

const api = require('../../../utils/customer-service-requests');
const ACTIVE_STATUSES = ['pending', 'accepted', 'processing', 'awaiting_customer', 'manual_review'];
const STATUS_LABELS = {
  pending: '待分配', accepted: '已接单', processing: '处理中', awaiting_customer: '待你补充',
  resolved: '处理结果待确认', cancelled: '已取消', manual_review: '待人工核对',
};
const STATUS_NOTES = {
  pending: '正在安排接待人，你可以继续补充问题。',
  accepted: '工作人员已接单，请等待回复。',
  processing: '工作人员正在处理，有新情况可以继续补充。',
  awaiting_customer: '请查看最新回复，补充所需信息。',
  manual_review: '工作人员正在核对，请等待回复。',
  cancelled: '咨询已取消，仍可查看沟通记录。',
};
const KIND_LABELS = { design_consultation: '建房设计咨询', support: '售后与账号支持' };
const SOURCE_LABELS = {
  home_mascot: '首页顾问', home_contact: '帮助与客服', my_service: '我的咨询',
  ai_result: 'AI 结果页', designer_home: '设计师主页', designer_list: '设计师名录',
  content_reader: '作品阅读', share_note: '分享笔记', template_budget: '模板预算',
  aicost: '建房造价', renovation_budget: '装修预算', generated_details: '生成详情',
  topup: '充值与到账', order: '订单', orders: '订单列表', withdrawal: '提现',
  certification: '认证', project: '项目资料', task: '任务', download: '下载',
  report: '报告交付', account: '账号', privacy: '隐私与授权',
};
const CALLBACK_LABELS = {
  none: '未安排', scheduled: '待回电', in_progress: '回电处理中', completed: '回电已完成',
  no_answer: '未接通，可改约', cancelled: '回电已取消',
};

function formatTime(value, beijing = false) {
  if (!value) return '暂无';
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return String(value);
  if (beijing) {
    const local = chinaDate(new Date(date.getTime() + 8 * 60 * 60 * 1000));
    return `${local.date} ${local.time}`;
  }
  const pad = number => String(number).padStart(2, '0');
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

function contactLabel(item) {
  if (item.contact_revoked_at) return '联系授权已撤回';
  return item.contact_method === 'online' ? '仅在线沟通' : item.contact_method === 'account_phone' ? '账号手机号回电' : '本次号码回电';
}

function publicMessages(item) {
  return (Array.isArray(item?.messages) ? item.messages : [])
    .filter(message => message?.visibility === 'public')
    .map(message => ({
      ...message,
      created_text: message.created_at ? formatTime(message.created_at) : '',
      attachments: (Array.isArray(message.attachments) ? message.attachments : [])
        .filter(attachment => attachment?.attachment_id)
        .map(attachment => ({ ...attachment, local_url: '', load_error: '' })),
    }));
}

function presentConsultation(item) {
  const active = ACTIVE_STATUSES.includes(item.status);
  const messages = publicMessages(item);
  const confirmed = item.status === 'resolved' && item.resolution_confirmed_at;
  const callbackCanReschedule = item.contact_method !== 'online' && !item.contact_revoked_at && active &&
    ['scheduled', 'in_progress', 'no_answer'].includes(item.callback_status);
  return {
    ...item,
    messages,
    source_version: [item.source_version, item.context?.content_version, item.context?.budget_version]
      .find(value => Number.isSafeInteger(value) && value > 0) || 0,
    question_in_thread: messages[0]?.sender_type === 'customer' && messages[0].body === item.question,
    status_label: confirmed ? '已确认解决' : STATUS_LABELS[item.status] || '状态待核对',
    status_note: confirmed ? '如有新情况，可以重新打开本次咨询。'
      : item.status === 'resolved' ? '请核对处理结果，确认已解决或重新打开。' : STATUS_NOTES[item.status] || '',
    kind_label: KIND_LABELS[item.kind] || '服务咨询',
    source_label: SOURCE_LABELS[item.source] || item.source || '其他入口',
    contact_label: contactLabel(item),
    callback_label: CALLBACK_LABELS[item.callback_status] || '未安排',
    created_text: item.created_at ? formatTime(item.created_at) : '',
    callback_due_text: formatTime(item.callback_due_at, true),
    first_response_text: item.first_response_at ? formatTime(item.first_response_at) : '',
    resolved_text: formatTime(item.resolved_at),
    owner_text: item.owner_name || (item.status === 'pending' ? '等待平台分配' : ''),
    can_reply: active,
    can_cancel: active,
    can_reopen: item.status === 'resolved',
    can_confirm_resolved: item.status === 'resolved' && !item.resolution_confirmed_at,
    can_revoke: item.contact_method !== 'online' && !item.contact_revoked_at && active,
    can_reschedule: callbackCanReschedule,
  };
}

function nextCallbackDate() {
  return chinaDate(new Date(Date.now() + 8 * 60 * 60 * 1000 + 20 * 60 * 1000));
}

function chinaDate(china) {
  const pad = number => String(number).padStart(2, '0');
  return {
    date: `${china.getUTCFullYear()}-${pad(china.getUTCMonth() + 1)}-${pad(china.getUTCDate())}`,
    time: `${pad(china.getUTCHours())}:${pad(china.getUTCMinutes())}`,
  };
}

function callbackDueAt(date, time) {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(String(date || '')) || !/^\d{2}:\d{2}$/.test(String(time || ''))) return '';
  const value = `${date}T${time}:00+08:00`;
  const timestamp = Date.parse(value);
  if (!Number.isFinite(timestamp) || timestamp < Date.now() + 5 * 60 * 1000 || timestamp > Date.now() + 30 * 24 * 60 * 60 * 1000) return '';
  return value;
}

Page({
  data: {
    loginRequired: false,
    loading: true,
    error: '',
    consultationId: 0,
    consultation: null,
    infoOpen: false,
    keyboardHeight: 0,
    requests: [],
    total: 0,
    page: 1,
    hasMore: false,
    replyText: '',
    replyAttachments: [],
    attachmentBusy: false,
    attachmentError: '',
    openingAttachment: '',
    actionBusy: false,
    canConfirmResolved: false,
    callbackEditorVisible: false,
    callbackDate: '',
    callbackTime: '',
    callbackMinDate: '',
    callbackMaxDate: '',
  },

  onLoad(options) {
    this._closed = false;
    this._token = String(wx.getStorageSync('token') || '');
    this._actionKeys = Object.create(null);
    this._attachmentSequence = 0;
    this._attachmentTempFiles = new Set();
    this._page = 1;
    const id = Number(options && options.id);
    const maxDate = new Date(Date.now() + 30 * 24 * 60 * 60 * 1000 + 8 * 60 * 60 * 1000);
    const maxCallback = chinaDate(maxDate);
    this.setData({
      consultationId: Number.isSafeInteger(id) && id > 0 ? id : 0,
      infoOpen: false,
      callbackMinDate: nextCallbackDate().date,
      callbackMaxDate: maxCallback.date,
    });
  },

  onShow() {
    wx.hideShareMenu();
    const token = String(wx.getStorageSync('token') || '');
    if (this._token !== token) {
      this._token = token;
      this._actionKeys = Object.create(null);
      this.discardAttachmentTempFiles();
      this.setData({
        consultation: null, requests: [], replyText: '', replyAttachments: [], attachmentBusy: false, infoOpen: false, keyboardHeight: 0,
        attachmentError: '', openingAttachment: '', consultationId: this.data.consultationId,
      });
    }
    this._epoch = (this._epoch || 0) + 1;
    void this.loadConsultation(true);
  },

  onUnload() {
    this._closed = true;
    this._epoch = (this._epoch || 0) + 1;
    this.discardAttachmentTempFiles();
  },

  current(token) {
    return !this._closed && token === String(wx.getStorageSync('token') || '');
  },

  async loadConsultation(reset = false) {
    const token = String(wx.getStorageSync('token') || '');
    const epoch = this._epoch || 0;
    if (!token) {
      this.setData({ loginRequired: true, loading: false, error: '', consultation: null, requests: [], infoOpen: false });
      return;
    }
    this.setData({ loginRequired: false, loading: true, error: '' });
    if (reset) this._page = 1;
    const requestedPage = this._page || 1;
    try {
      if (this.data.consultationId) {
        const item = await api.getConsultationRequest(this.data.consultationId);
        if (!this.current(token) || epoch !== (this._epoch || 0)) return;
        if (Number(item.id) !== this.data.consultationId) throw new Error('返回的咨询编号不一致');
        this.applyConsultation(item);
      } else {
        const page = requestedPage;
        const result = await api.listConsultationRequests({ page, page_size: 20 });
        if (!this.current(token) || epoch !== (this._epoch || 0)) return;
        const list = Array.isArray(result.list) ? result.list : [];
        const total = Number(result.total) || 0;
        // Newer consultations can shift the server's offset between pages.
        const byId = new Map((page === 1 ? [] : this.data.requests).map(item => [item.id, item]));
        for (const item of list) byId.set(item.id, presentConsultation(item));
        this.setData({
          requests: Array.from(byId.values()),
          total,
          page,
          hasMore: page * 20 < total,
        });
      }
    } catch (error) {
      if (!this.current(token) || epoch !== (this._epoch || 0)) return;
      if (!this.data.consultationId && requestedPage > 1) this._page = requestedPage - 1;
      this.setData({
        error: error.statusCode === 401 ? '登录已失效，请重新登录' : error.statusCode === 404 ? '咨询不存在或不属于当前账号' : error.message || '咨询暂时无法加载',
        loginRequired: error.statusCode === 401,
        ...(this.data.consultationId ? { consultation: null, infoOpen: false } : {}),
      });
    } finally {
      if (this.current(token) && epoch === (this._epoch || 0)) this.setData({ loading: false });
    }
  },

  applyConsultation(item) {
    const presented = presentConsultation(item);
    const infoOpen = this.data.infoOpen && this.data.consultation?.id === presented.id;
    this.setData({ consultation: presented, infoOpen, canConfirmResolved: presented.can_confirm_resolved, error: '' });
    void this.loadAttachmentThumbnails();
  },

  toggleInfo() {
    if (this.current(this._token) && Number(this.data.consultation?.id) === this.data.consultationId)
      this.setData({ infoOpen: !this.data.infoOpen });
  },

  copyNumber() {
    const item = this.data.consultation;
    if (this.data.infoOpen && this.current(this._token) && Number(item?.id) === this.data.consultationId && item.consultation_no)
      wx.setClipboardData({ data: item.consultation_no });
  },

  rememberAttachmentTempFile(filePath) {
    if (filePath) this._attachmentTempFiles?.add(filePath);
  },

  discardAttachmentTempFiles() {
    const files = this._attachmentTempFiles;
    if (!files?.size) return;
    this._attachmentTempFiles = new Set();
    try {
      const fileSystem = wx.getFileSystemManager?.();
      for (const filePath of files) {
        try { fileSystem.unlink({ filePath, fail() {} }); } catch (_) {}
      }
    } catch (_) {
      // Host-managed temporary files are also discarded when the page exits.
    }
  },

  async loadAttachmentThumbnails() {
    const token = String(wx.getStorageSync('token') || '');
    const epoch = this._epoch || 0;
    const requestID = Number(this.data.consultation?.id || 0);
    const attachments = [];
    for (const message of this.data.consultation?.messages || []) {
      for (const attachment of message.attachments || []) {
        if (attachment.attachment_id) attachments.push({ messageID: message.id, attachmentID: attachment.attachment_id });
      }
    }
    const attachmentPath = (messageID, attachmentID) => {
      const messages = this.data.consultation?.messages || [];
      const messageIndex = messages.findIndex(message => message.id === messageID);
      const attachmentIndex = messageIndex < 0 ? -1 : (messages[messageIndex].attachments || [])
        .findIndex(attachment => attachment.attachment_id === attachmentID);
      return messageIndex < 0 || attachmentIndex < 0 ? '' :
        `consultation.messages[${messageIndex}].attachments[${attachmentIndex}]`;
    };
    await Promise.all(attachments.map(async ({ messageID, attachmentID }) => {
      try {
        const localURL = await api.downloadConsultationAttachment(requestID, attachmentID, 'thumbnail');
        if (!this.current(token) || epoch !== (this._epoch || 0)) return;
        const target = attachmentPath(messageID, attachmentID);
        if (!target) return;
        this.rememberAttachmentTempFile(localURL);
        this.setData({ [target + '.local_url']: localURL, [target + '.load_error']: '' });
      } catch (_error) {
        if (!this.current(token) || epoch !== (this._epoch || 0)) return;
        const target = attachmentPath(messageID, attachmentID);
        if (target) this.setData({ [target + '.load_error']: '缩略图暂不可用，点击查看原图' });
      }
    }));
  },

  actionKey(name) {
    if (!this._actionKeys[name]) this._actionKeys[name] = api.consultationKey(name);
    return this._actionKeys[name];
  },

  mutation(name, values = {}) {
    return { idempotency_key: this.actionKey(name), version: Number(this.data.consultation.version), ...values };
  },

  async runAction(name, operation, message) {
    if (this.data.actionBusy || !this.data.consultation) return false;
    const token = String(wx.getStorageSync('token') || '');
    this.setData({ actionBusy: true, error: '' });
    try {
      const result = await operation(this.mutation(name));
      if (!this.current(token)) return false;
      this.applyConsultation(result);
      delete this._actionKeys[name];
      if (message) {
        const consultationNo = result?.consultation_no ? `，编号 ${result.consultation_no}` : '';
        wx.showToast({ title: message + consultationNo, icon: 'none' });
      }
      return true;
    } catch (error) {
      if (!this.current(token)) return false;
      if (error.statusCode === 409 && error.statusCode !== 401) void this.loadConsultation();
      this.setData({ error: error.message || '操作暂未确认，请刷新后重试', loginRequired: error.statusCode === 401 });
      return false;
    } finally {
      if (this.current(token)) this.setData({ actionBusy: false });
    }
  },

  onKeyboardChange(event) {
    const height = Math.max(0, Number(event.detail?.height) || 0);
    if (this.data.keyboardHeight !== height) this.setData({ keyboardHeight: height });
  },

  onReplyBlur() {
    if (this.data.keyboardHeight) this.setData({ keyboardHeight: 0 });
  },

  onReplyInput(event) {
    const value = String(event.detail.value || '');
    if (value !== this.data.replyText) delete this._actionKeys.followup;
    this.setData({ replyText: value });
  },

  async uploadReplyAttachmentAt(index, batch = false) {
    if (!this.current(this._token) || this.data.actionBusy) return false;
    const previous = this.data.replyAttachments[index];
    if (!previous || previous.status === 'ready' || (this.data.attachmentBusy && !batch) ||
      (previous.status === 'uploading' && !batch)) return false;
    const token = String(wx.getStorageSync('token') || '');
    const update = value => {
      const next = this.data.replyAttachments.slice();
      next[index] = { ...next[index], ...value };
      this.setData({ replyAttachments: next });
    };
    this.setData({ attachmentBusy: true, attachmentError: '' });
    update({ status: 'uploading', error: '' });
    try {
      const item = await api.uploadConsultationAttachment(previous.tempFilePath);
      if (!this.current(token)) return false;
      update({
        attachment_id: item.attachment_id, name: item.name || previous.name, mime_type: item.mime_type,
        file_size: item.file_size, width: item.width, height: item.height, sha256: item.sha256,
        status: 'ready', error: '',
      });
      delete this._actionKeys.followup;
      return true;
    } catch (error) {
      if (!this.current(token)) return false;
      update({ status: 'failed', error: error.message || '图片上传失败，可点击重试' });
      this.setData({ attachmentError: error.message || '图片上传失败，可点击重试' });
      return false;
    } finally {
      if (!batch && this.current(token)) this.setData({ attachmentBusy: false });
    }
  },

  chooseReplyAttachments() {
    if (!this.current(this._token) || !this.data.consultation?.can_reply || this.data.actionBusy || this.data.attachmentBusy) return Promise.resolve();
    const token = String(wx.getStorageSync('token') || '');
    const remaining = 9 - this.data.replyAttachments.length;
    if (remaining <= 0) {
      wx.showToast({ title: '每条追问最多添加 9 张图片', icon: 'none' });
      return Promise.resolve();
    }
    return new Promise(resolve => {
      let settled = false;
      const finish = () => {
        if (!settled) { settled = true; resolve(); }
      };
      try {
        wx.chooseMedia({
          count: remaining,
          mediaType: ['image'],
          sizeType: ['original'],
          sourceType: ['album', 'camera'],
          success: async result => {
            if (!this.current(token)) { finish(); return; }
            const files = (Array.isArray(result.tempFiles) ? result.tempFiles : []).slice(0, remaining);
            const next = this.data.replyAttachments.slice();
            const additions = files.map(file => ({
              local_id: `reply_${Date.now()}_${++this._attachmentSequence}`,
              tempFilePath: String(file.tempFilePath || ''),
              name: String(file.name || `咨询图片${next.length + 1}.jpg`),
              status: 'uploading', error: '',
            }));
            this.setData({ replyAttachments: next.concat(additions), attachmentError: '', attachmentBusy: true });
            delete this._actionKeys.followup;
            for (let index = next.length; index < this.data.replyAttachments.length; index += 1) {
              if (!this.current(token)) break;
              const file = files[index - next.length];
              if (!Number.isFinite(Number(file.size)) || Number(file.size) <= 0 || Number(file.size) > 10 * 1024 * 1024) {
                const items = this.data.replyAttachments.slice();
                items[index] = { ...items[index], status: 'failed', error: '请使用 10 MiB 以内的 JPG 或 PNG 图片' };
                this.setData({ replyAttachments: items, attachmentError: items[index].error });
                continue;
              }
              await this.uploadReplyAttachmentAt(index, true);
            }
            if (this.current(token)) this.setData({ attachmentBusy: false });
            finish();
          },
          fail: error => {
            if (this.current(token) && !/cancel/i.test(String(error?.errMsg || ''))) {
              this.setData({ attachmentError: '选图未完成，请重新选择图片' });
            }
            finish();
          },
        });
      } catch (_error) {
        if (this.current(token)) this.setData({ attachmentError: '当前微信无法选图，请更新微信后重试' });
        finish();
      }
    });
  },

  retryReplyAttachment(event) {
    const index = Number(event?.currentTarget?.dataset?.index);
    if (!Number.isSafeInteger(index) || index < 0 || index >= this.data.replyAttachments.length) return Promise.resolve();
    return this.uploadReplyAttachmentAt(index);
  },

  removeReplyAttachment(event) {
    if (this.data.actionBusy) return;
    const index = Number(event?.currentTarget?.dataset?.index);
    if (!Number.isSafeInteger(index) || index < 0 || index >= this.data.replyAttachments.length || this.data.attachmentBusy) return;
    const next = this.data.replyAttachments.slice();
    next.splice(index, 1);
    delete this._actionKeys.followup;
    this.setData({ replyAttachments: next, attachmentError: '' });
  },

  async openAttachment(event) {
    const attachmentID = String(event?.currentTarget?.dataset?.attachmentId || '');
    const attachment = (this.data.consultation?.messages || []).flatMap(message => message.attachments || [])
      .find(item => item.attachment_id === attachmentID);
    if (!attachment || this.data.openingAttachment) return;
    const token = String(wx.getStorageSync('token') || '');
    const epoch = this._epoch || 0;
    this.setData({ openingAttachment: attachmentID, attachmentError: '' });
    try {
      const localURL = await api.downloadConsultationAttachment(this.data.consultation.id, attachmentID, 'original');
      if (!this.current(token) || epoch !== (this._epoch || 0)) return;
      this.rememberAttachmentTempFile(localURL);
      wx.previewImage({
        current: localURL,
        urls: [localURL],
        fail: () => {
          if (this.current(token) && epoch === (this._epoch || 0)) {
            this.setData({ attachmentError: '原图预览未能打开，请重试' });
          }
        },
      });
    } catch (error) {
      if (this.current(token) && epoch === (this._epoch || 0)) {
        this.setData({ attachmentError: error.message || '原图暂时无法打开，请重试' });
      }
    } finally {
      if (this.current(token) && epoch === (this._epoch || 0)) this.setData({ openingAttachment: '' });
    }
  },

  async sendFollowUp() {
    if (!this.current(this._token) || !this.data.consultation?.can_reply || this.data.actionBusy) return;
    const draft = this.data.replyText;
    const body = String(draft || '').trim();
    const attachments = this.data.replyAttachments;
    if (this.data.attachmentBusy || attachments.some(item => item.status === 'uploading')) {
      wx.showToast({ title: '图片还在上传，请稍候', icon: 'none' });
      return;
    }
    if (attachments.some(item => item.status !== 'ready' || !item.attachment_id)) {
      wx.showToast({ title: '请先重试或移除上传失败的图片', icon: 'none' });
      return;
    }
    const attachmentIDs = attachments.map(item => item.attachment_id);
    if (!body && !attachmentIDs.length) {
      wx.showToast({ title: '请先填写追问内容或添加图片', icon: 'none' });
      return;
    }
    if (body.length > 4000) {
      wx.showToast({ title: '追问内容不能超过 4000 字', icon: 'none' });
      return;
    }
    const sent = await this.runAction('followup', input => api.followUpConsultation(this.data.consultation.id, {
      ...input, body, ...(attachmentIDs.length ? { attachments: attachmentIDs } : {}),
    }), '追问已提交');
    if (sent && this.data.replyText === draft) {
      this.setData({ replyText: '', replyAttachments: [], attachmentError: '' });
    }
  },

  cancelConsultation() {
    const token = this._token;
    const target = this.data.consultation;
    if (this.data.actionBusy || !target?.can_cancel || !this.current(token)) return;
    const question = Array.from(String(target.question || '').trim().replace(/\s+/g, ' '));
    const summary = question.slice(0, 36).join('') + (question.length > 36 ? '…' : '');
    const reference = [target.consultation_no, target.status_label].filter(Boolean).join(' · ');
    wx.showModal({
      cancelColor: '#5f564e',
      title: '要撤销这条咨询吗？',
      content: [summary, reference && reference + '。',
        '撤销后本单停止处理，不能再追问。已有记录会保留。'].filter(Boolean).join('\n'),
      cancelText: '保留咨询',
      confirmText: '确认撤销',
      confirmColor: '#963729',
      success: result => {
        if (!result.confirm || !this.current(token) || this.data.consultation !== target || !target.can_cancel) return;
        void this.runAction('cancel', input => api.cancelConsultation(target.id,
          { ...input, reason: '客户主动取消' }), '咨询已取消');
      },
    });
  },

  confirmResolution() {
    if (this.data.actionBusy || !this.data.consultation?.can_confirm_resolved) return;
    wx.showModal({
      confirmColor: '#744125',
      cancelColor: '#5f564e',
      title: '确认问题已经解决',
      content: '确认后会记录你的解决回执。若仍有问题，可以重新打开原咨询。',
      confirmText: '确认解决',
      success: result => {
        if (result.confirm) void this.runAction('confirm_resolution', input => api.confirmConsultationResolved(this.data.consultation.id, input), '已确认问题解决');
      },
    });
  },

  reopenConsultation() {
    if (!this.data.consultation?.can_reopen) return;
    void this.runAction('reopen', input => api.reopenConsultation(this.data.consultation.id, input), '咨询已重新打开');
  },

  revokeContact(event) {
    const normalized = typeof event === 'string' ? event : event?.currentTarget?.dataset?.scope;
    if (!['request', 'all'].includes(normalized)) return;
    const token = this._token;
    const target = this.data.consultation;
    if (this.data.actionBusy || !this.data.consultation?.can_revoke) return;
    wx.showModal({
      cancelColor: '#5f564e',
      title: normalized === 'all' ? '撤回全部业务联系授权' : '撤回本单联系授权',
      content: normalized === 'all'
        ? '关闭长期授权，取消你所有未完成的回电预约，包括自填号码。各单仍可在线沟通。'
        : '仅取消本单回电，不影响其他预约和长期授权。本单仍可在线沟通。',
      confirmText: '确认撤回',
      cancelText: '保留授权',
      confirmColor: '#963729',
      success: result => {
        if (result.confirm && this.current(token) && this.data.consultation === target) void this.runAction('revoke_' + normalized,
          input => api.revokeConsultationContact(this.data.consultation.id, { ...input, scope: normalized }), '联系授权已撤回');
      },
    });
  },

  toggleCallbackEditor() {
    if (!this.data.consultation?.can_reschedule) return;
    const next = nextCallbackDate();
    this.setData({ callbackEditorVisible: !this.data.callbackEditorVisible, callbackDate: this.data.callbackDate || next.date,
      callbackTime: this.data.callbackTime || next.time });
  },

  onCallbackDate(event) { this.setData({ callbackDate: String(event.detail.value || '') }); },
  onCallbackTime(event) { this.setData({ callbackTime: String(event.detail.value || '') }); },

  async saveCallbackReschedule() {
    if (!this.data.consultation?.can_reschedule) return;
    const dueAt = callbackDueAt(this.data.callbackDate, this.data.callbackTime);
    if (!dueAt) {
      wx.showToast({ title: '请选择 5 分钟后、30 天内的回电时间', icon: 'none' });
      return;
    }
    await this.runAction('callback', input => api.rescheduleConsultationCallback(this.data.consultation.id,
      { ...input, due_at: dueAt, consent: true }), '回电改约已提交');
    if (!this.data.error) this.setData({ callbackEditorVisible: false });
  },

  openDetail(event) {
    const id = Number(event.currentTarget.dataset.id);
    if (Number.isSafeInteger(id) && id > 0) wx.navigateTo({ url: '/pages/customerservice/requests/requests?id=' + id });
  },

  backToList() {
    wx.redirectTo({ url: '/pages/customerservice/requests/requests', fail: () => wx.navigateTo({ url: '/pages/customerservice/requests/requests' }) });
  },

  openNewConsultation() {
    wx.showActionSheet({
      itemColor: '#744125',
      itemList: ['建房设计咨询', '售后与账号支持'],
      success: result => {
        const kind = result.tapIndex === 1 ? 'support' : 'design_consultation';
        wx.navigateTo({ url: '/pages/customerservice/customerservice?source=my_service&kind=' + kind });
      },
    });
  },

  onRetry() { void this.loadConsultation(true); },
  onLoadMore() {
    if (!this.data.consultationId && this.data.hasMore && !this.data.loading && !this.data.actionBusy) {
      this._page = (this._page || 1) + 1;
      void this.loadConsultation();
    }
  },
  onLogin() { wx.navigateTo({ url: '/pages/login/login' }); },
});

export {};
