'use strict';

const api = require('../../../../utils/ai-video-studio-api');
const pageSize = 20;
const types = { image: '图片', video: '视频', audio: '音频' };
const titles = { first_frame: '添加首帧', last_frame: '添加尾帧', reference: '添加参考素材' };
const idle = { items: [], page: 0, hasMore: false, loading: false, listError: '', uploadError: '', choosing: false, uploading: false, uploadProgress: 0, accessBlocked: false };

function token() {
  return String(wx.getStorageSync('token') || '');
}

function matchingMedia(item, type) {
  if (!item || !String(item.media_id || '').trim() || (item.media_type || item.kind) !== type) return null;
  return { ...item, media_type: type };
}

function displayMedia(item) {
  const preview = String(item.preview_url || item.poster_url || item.thumbnail_url || (item.media_type === 'image' ? item.url || '' : ''));
  return { ...item, sheetPreview: preview.startsWith('/') ? api.ORIGIN + preview : preview, typeLabel: types[item.media_type] };
}

Component({
  properties: {
    target: { type: String, value: '', observer(target) { if (this._attached) this.openTarget(target); } },
    capabilities: { type: Object, value: null },
  },
  data: { ...idle, activeTarget: '', title: '', mediaType: 'image', tabs: Object.entries(types).map(([type, label]) => ({ type, label })) },

  lifetimes: {
    attached() { this._attached = true; this.openTarget(this.data.target); },
    detached() { this._attached = false; this.endSession(); },
  },
  pageLifetimes: {
    show() {
      if (this._session && this._session.token !== token()) this.dismiss();
    },
  },

  methods: {
    openTarget(target) {
      if (!Object.prototype.hasOwnProperty.call(titles, target)) { this.clearSheet(); return; }
      const accountToken = token();
      if (this._session && this._session.target === target && this._session.token === accountToken) return;
      this.endSession();
      this._session = { target, token: accountToken };
      this.setData({ ...idle, activeTarget: target, title: titles[target], mediaType: 'image' });
      if (!accountToken) { this.blockAccess(this._session, 401); return; }
      return this.load(false);
    },

    owns(session) {
      return !!session && this._attached && this._session === session && !!session.token && session.token === token();
    },

    endSession() {
      this._session = null;
      this._listRequest = null;
      this._picker = null;
      this.abortUpload();
    },

    clearSheet() {
      this.endSession();
      this.setData({ ...idle, activeTarget: '' });
    },

    dismiss() {
      if (!this.data.activeTarget) return;
      this.clearSheet();
      this.triggerEvent('close');
    },

    swallowTouch() {},

    blockAccess(session, status) {
      if (this._session !== session) return;
      this.endSession();
      this.setData({ ...idle, accessBlocked: true, listError: status === 403 ? '当前账号无权使用素材，请重新进入' : '请登录后重新进入素材选择' });
    },

    async load(append) {
      const session = this._session;
      if (!this.owns(session) || (append && (this.data.loading || !this.data.hasMore))) return;
      const request = {};
      this._listRequest = request;
      const page = append ? this.data.page + 1 : 1;
      const mediaType = this.data.mediaType;
      const current = () => this.owns(session) && this._listRequest === request;
      this.setData(append ? { loading: true, listError: '' } : { items: [], page: 0, hasMore: false, loading: true, listError: '' });
      try {
        const result = await api.listMedia({ page, page_size: pageSize, media_type: mediaType });
        if (!current()) return;
        const items = append ? this.data.items.slice() : [];
        const seen = new Set(items.map(item => String(item.media_id)));
        for (const row of result.items || []) {
          const item = matchingMedia(row, mediaType);
          if (!item || seen.has(String(item.media_id))) continue;
          seen.add(String(item.media_id));
          items.push(displayMedia(item));
        }
        const hasMore = result.has_more === undefined ? page * pageSize < Number(result.total || 0) : !!result.has_more;
        this.setData({ items, page, hasMore, loading: false });
      } catch (error) {
        if (!current()) return;
        const status = Number(error?.statusCode);
        if (status === 401 || status === 403) { this.blockAccess(session, status); return; }
        this.setData({ loading: false, listError: error?.message || '素材加载失败，请重试' });
      }
    },

    loadMore() { return this.load(true); },
    retryList() { if (!this.data.loading) return this.load(this.data.page > 0); },

    selectType(event) {
      const type = event.currentTarget.dataset.type;
      if (!this.owns(this._session) || this.data.activeTarget !== 'reference' || !Object.prototype.hasOwnProperty.call(types, type)
        || this.data.mediaType === type || this._picker || this._upload) return;
      this.setData({ mediaType: type });
      return this.load(false);
    },

    selectItem(event) {
      const session = this._session;
      if (!this.owns(session) || this._picker || this._upload) return;
      const row = this.data.items.find(item => String(item.media_id) === String(event.currentTarget.dataset.id));
      if (!row) return;
      const { sheetPreview, typeLabel, ...item } = row;
      this.finishSelection(session, item);
    },

    finishSelection(session, item) {
      if (!this.owns(session)) return;
      this.clearSheet();
      this.triggerEvent('selected', { target: session.target, item });
    },

    chooseUpload(event) {
      const session = this._session;
      const type = event.currentTarget.dataset.type;
      const capabilities = this.data.capabilities || {};
      if (!this.owns(session) || !Object.prototype.hasOwnProperty.call(types, type) || (type !== 'image' && session.target !== 'reference')
        || !(type === 'image' ? capabilities.image_upload_enabled : capabilities.media_upload_enabled)
        || this._picker || this._upload) return;
      const picker = {};
      this._picker = picker;
      this.setData({ choosing: true, uploadError: '' });
      const finish = () => {
        if (!this.owns(session) || this._picker !== picker) return false;
        this._picker = null;
        this.setData({ choosing: false });
        return true;
      };
      const success = result => {
        if (!finish()) return;
        const file = result.tempFiles && result.tempFiles[0];
        const filePath = file && (file.tempFilePath || file.path);
        if (filePath) this.upload(session, type, filePath);
      };
      const fail = error => {
        if (!finish() || /cancel/i.test(String(error?.errMsg || ''))) return;
        this.setData({ uploadError: type === 'audio' ? '无法读取音频文件，请检查权限后重试' : '无法打开相册，请检查权限后重试' });
      };
      try {
        if (type === 'audio') wx.chooseMessageFile({ count: 1, type: 'file', extension: ['mp3', 'wav', 'ogg', 'flac'], success, fail });
        else wx.chooseMedia({ count: 1, mediaType: [type], sourceType: ['album', 'camera'], success, fail });
      } catch (error) { fail(error); }
    },

    async upload(session, type, filePath) {
      if (!this.owns(session)) return;
      const upload = { operation: null };
      this._upload = upload;
      const current = () => this.owns(session) && this._upload === upload;
      this.setData({ uploading: true, uploadProgress: 0, uploadError: '' });
      try {
        upload.operation = api.uploadMedia(filePath, progress => {
          if (current()) this.setData({ uploadProgress: Math.max(0, Math.min(100, Number(progress.progress) || 0)) });
        });
        const result = await upload.operation.promise;
        if (!current()) return;
        const item = matchingMedia(result, type);
        if (!item) throw new Error('上传结果无法选用，请从素材库重试');
        this._upload = null;
        this.finishSelection(session, item);
      } catch (error) {
        if (!current()) return;
        this._upload = null;
        const status = Number(error?.statusCode);
        if (status === 401 || status === 403) { this.blockAccess(session, status); return; }
        this.setData({ uploading: false, uploadProgress: 0, uploadError: error?.message || '素材上传失败，请重试' });
      }
    },

    abortUpload() {
      const upload = this._upload;
      this._upload = null;
      if (upload?.operation) upload.operation.cancel();
    },

    cancelUpload() {
      if (!this.owns(this._session) || !this._upload) return;
      this.abortUpload();
      this.setData({ uploading: false, uploadProgress: 0, uploadError: '已取消上传' });
    },
  },
});
