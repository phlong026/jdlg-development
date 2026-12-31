// @ts-nocheck
'use strict';
const { validDelivery } = require('./design-view');
const api = require('../../utils/agent-api');
const { generateRequestParams, paramsToHeaders } = require('../../utils/parameter');
const ORIGIN = 'https://api.jiadilingguang.com';
const PREFIX = '/api/v1/miniprogram';
const coverRooms = ['客厅', '会客厅', '接待区', '客餐厅', '起居室', '会客与学习区', '书房', '主人房', '主卧'];
const empty = { floors: [], rows: [], selectedPage: '', documentLabel: '', pendingPDF: false,
  documentTitle: '', documentCover: '', packageName: '', packageSummary: '', downloadLabel: '', gallery: [],
  scopeLabel: '', scopeOpen: false, manifestTop: '',
  ready: false, loading: false, busy: false, authOpen: false, error: '', message: '' };

function identity() {
  const token = String(wx.getStorageSync('token') || ''), profile = wx.getStorageSync('userInfo') || {};
  const id = Number(profile.id);
  return token && Number.isSafeInteger(id) && id > 0 && (!profile.token || token === profile.token) ? { token, id } : null;
}

function thumbnail(url) {
  return typeof url === 'string' && url.startsWith('https://') && url.length <= 8192 ? url : '';
}

function scopedFiles(rows, floors, page, documentLabel) {
  const floor = floors.find(item => item.page === page);
  const selected = floor ? rows.filter(row => row.page === page) : rows;
  return {
    selectedPage: page,
    scopeLabel: floor ? floor.caption : '整套',
    packageName: floor ? floor.filename : '整套设计成果.zip',
    packageSummary: floor ? floor.summary : selected.length + ' 张原图' + (documentLabel ? '和 1 份方案册' : ''),
    downloadLabel: floor ? '下载' + floor.caption + '原图' : '下载整套 ZIP',
    // The overview uses folder covers. Only send individual URLs for the open floor.
    rows: floor ? selected : selected.map(({id, label, version, page}) => ({id, label, version, page})),
    gallery: [], scopeOpen: false, manifestTop: page ? 'floorTop-' + page : 'packageTop',
  };
}

function manifest(snapshot, task) {
  const progress = snapshot?.design_progress, items = progress?.items;
  if (snapshot?.task_no !== task || snapshot.status !== 'completed' || !Array.isArray(items)
      || !items.length || items.length > 256 || items.length !== progress.total || items.length !== progress.completed) return null;
  const pages = new Map(), seen = new Set(), rows = [];
  let thumbnailBudget = 320000;
  for (const item of items) {
    const art = item?.artifact;
    if (item?.status !== 'completed' || typeof item.id !== 'string' || !validDelivery(item)
        || !/^art_[0-9a-f]{32}$/.test(art?.artifact_id) || !Number.isSafeInteger(art.version_no) || art.version_no < 1
        || seen.has(item.id) || seen.has(art.artifact_id)) return null;
    seen.add(item.id); seen.add(art.artifact_id);
    // A floor can have multiple alternatives. The source-page key is authoritative.
    const page = item.id.split('R')[0];
    if (!pages.has(page)) pages.set(page, { page, label: item.floor || '图纸', count: 0, plans: 0, thumbnail: '', names: [] });
    const folder = pages.get(page);
    const plan = item.kind === 'color_plan';
    let label = String(item.room || item.label || '图纸').slice(0, 100);
    if (item.view_index) {
      const lens = '镜头 ' + item.view_index + '/' + item.view_count;
      if (!label.includes(lens)) label = lens + ' · ' + label;
    }
    const url = art.preview_unavailable ? '' : thumbnail(art.thumbnail_url);
    const photo = url.length <= thumbnailBudget ? url : '';
    thumbnailBudget -= photo.length;
    folder.count++;
    if (plan) folder.plans++;
    else if (folder.names.length < 3) folder.names.push(label);
    const rank = plan ? 0 : coverRooms.includes(item.room) ? 2 : 1;
    if (photo && (!folder.thumbnail || rank > folder.coverRank)) {
      folder.thumbnail = photo;
      folder.planCover = plan;
      folder.coverRank = rank;
    }
    const feature = rank === 2 || (!plan && ['次卧','儿童房'].includes(item.room));
    rows.push({ id: item.id, page, label, plan, feature, thumbnail: photo, version: art.version_no });
  }
  for (const item of items) {
    if (!item.view_count) continue;
    const base = item.id.slice(0, -2);
    for (let i = 1; i <= item.view_count; i++) {
      if (!items.some(other => other.id === base + 'V' + i && other.view_count === item.view_count)) return null;
    }
  }
  const floors = [...pages.values()];
  for (const [index, entry] of floors.entries()) {
    // Keep source ids in requests only. Never use a raw floor name as a file path.
    const label = String(entry.label).trim();
    const valid = label && label !== '图纸' && label !== entry.page && label.length <= 36
      && Array.from(label).every(c => c.charCodeAt(0) >= 32 && !'<>:"/\\|?*.'.includes(c));
    const name = valid ? label : '第 ' + (index + 1) + ' 组';
    const matching = floors.filter(other => other.label === entry.label);
    const choice = valid && matching.length > 1 ? '方案 ' + (matching.indexOf(entry) + 1) : '';
    entry.caption = choice ? name + ' · ' + choice : name;
    entry.filename = name + '图纸' + (choice ? '（' + choice + '）' : '') + '.zip';
    const rooms = entry.count - entry.plans;
    entry.summary = [entry.plans && entry.plans + ' 张彩平', rooms && rooms + ' 张效果图'].filter(Boolean).join(' · ');
    entry.description = [entry.caption, entry.summary, ...entry.names].join('，');
    delete entry.names;
    delete entry.coverRank;
  }
  const doc = Array.isArray(snapshot.documents) && snapshot.documents.find(item => item?.current_run === true);
  const pageCount = Number.isSafeInteger(doc?.page_count) && doc.page_count > 0 ? ' · ' + doc.page_count + ' 页' : '';
  const pdf = 'PDF' + pageCount + (doc?.version_no ? ' · 第 ' + doc.version_no + ' 版' : '');
  const documentLabel = progress.pdf_state === 'generated' ? pdf : '';
  const documentTitle = documentLabel ? String(doc?.title || '设计方案册').slice(0, 100) : '';
  const documentCover = documentLabel && !doc?.cover_unavailable ? thumbnail(doc?.cover_url) : '';
  return { rows, floors, documentLabel, documentTitle, documentCover, pendingPDF: progress.pdf_state === 'pending' };
}

const failure = status => new Error(({
  401: '登录已失效，请重新登录。', 403: '未通过手机号验证，请重新核对下载权限。', 404: '成果暂不可用，请返回任务核对。',
  409: '方案已更新或 PDF 尚未生成，请返回任务核对。', 413: '文件较大，请尝试分楼层下载。',
  429: '下载过于频繁，请稍后再试。', 503: '暂时无法打包，请稍后再试。',
})[status] || '下载失败，请检查网络和剩余存储空间后重试。');
function headers(session, path, body) {
  return paramsToHeaders(generateRequestParams(session.token, body, path, String(wx.getStorageSync('device_fingerprint') || '')));
}

function removeTemp(path) {
  if (!path) return;
  const failed = () => console.warn('临时成果包未能即时清理');
  try { wx.getFileSystemManager().unlink({ filePath: path, fail: failed }); }
  catch (_) { failed(); }
}

Page({
  data: { ...empty, canSave: false, canShare: false, fromChat: false },
  onLoad(options) {
    this._task = String(options?.task || '');
    const platform = wx.getDeviceInfo?.().platform;
    const stack = typeof getCurrentPages === 'function' ? getCurrentPages() : [];
    this.setData({ fromChat: stack[stack.length - 2]?.route === 'pages/agentdetail/agentdetail',
      canSave: ['windows', 'mac'].includes(platform) && typeof wx.saveFileToDisk === 'function',
      canShare: typeof wx.shareFileMessage === 'function' });
  },
  goBack() {
    if (getCurrentPages().length <= 1) return this.goHome();
    wx.navigateBack({delta:1, fail:() => this.goHome()});
  },
  continueChat(event) {
    const session = this._session, action = event.currentTarget.dataset.action;
    if (!this.data.ready || !this.data.fromChat || this.data.busy || !this.current(session)
        || !['focus','attach','voice'].includes(action)) return;
    const stack = getCurrentPages(), parent = stack[stack.length - 2];
    if (parent?.route !== 'pages/agentdetail/agentdetail') return;
    const cancel = parent.queueBookComposer?.(this._task, action);
    if (!cancel) { this.setData({error:'当前对话暂时无法继续，请稍后重试。'}); return; }
    wx.navigateBack({ delta: 1, fail: () => {
      cancel();
      if (this.current(session)) this.setData({ error: '暂时无法返回对话，请重试。' });
    } });
  },
  goHome() {
    wx.switchTab({ url:'/pages/index/index', fail:() => wx.showToast({title:'暂时无法返回首页，请重试',icon:'none'}) });
  },
  onShow() { return this.reload(); },
  onHide() { this.clearSession(); },
  onUnload() { this.clearSession(); },
  clearSession() {
    this._session = null;
    this._request?.abort?.(); this._request = null;
    this._download?.abort?.(); this._download = null;
    this._ticket = ''; this._rows = [];
    this.releaseFile();
    this.setData(empty);
  },
  releaseFile() {
    if (this._file && this._handoff !== this._file) removeTemp(this._file);
    this._file = '';
  },
  current(session) {
    if (!session || session !== this._session) return false;
    const now = identity();
    if (now?.token === session.token && now?.id === session.id) return true;
    this.clearSession();
    this.setData({error:'登录账号已变化，请重新打开任务。'});
    return false;
  },
  async reload() {
    this.clearSession();
    const session = this._session = identity();
    if (!session || !/^run_[0-9a-f]{32}$/.test(this._task)) {
      this.setData({ error: session ? '任务编号无效。' : '请先登录。' }); return;
    }
    this.setData({ loading: true });
    try {
      const snapshot = await api.getRun(this._task);
      if (!this.current(session)) return;
      const result = manifest(snapshot, this._task);
      if (!result) { this.setData({error: '图纸尚未全部就绪，请返回任务核对。'}); return; }
      this._rows = result.rows;
      this.setData({ ...result, ...scopedFiles(result.rows, result.floors, '', result.documentLabel) });
    } catch (_) {
      if (this.current(session)) this.setData({ error: '暂时无法读取成果，请稍后重试。' });
    } finally { if (this.current(session)) this.setData({ loading: false }); }
  },
  selectFloor(event) {
    const page = event.currentTarget.dataset.page;
    if (!this.current(this._session) || this.data.busy || this.data.authOpen || this.data.selectedPage === page
        || (page !== '' && !this.data.floors.some(row => row.page === page))) return;
    this.releaseFile();
    this.setData({ ...scopedFiles(this._rows, this.data.floors, page, this.data.documentLabel), ready: false, error: '', message: '' });
  },
  toggleScope() {
    if (!this.data.busy && this.current(this._session)) this.setData({scopeOpen:!this.data.scopeOpen});
  },
  preparePackage() {
    if (this.data.authOpen || this.data.ready) return;
    return this.obtainPackage('');
  },
  authorizePhone(event) {
    if (!this.data.authOpen || this.data.busy || !this.current(this._session)) return;
    const code = String(event.detail?.code || '').trim();
    if (!code || code.length > 1024) { this.setData({error:'手机号未授权，未下载文件。'}); return; }
    return this.obtainPackage(code);
  },
  dismissAuth() { if (!this.data.busy) { this._ticket = ''; this.setData({ authOpen: false, error: '' }); } },
  async obtainPackage(code) {
    const session = this._session, page = this.data.selectedPage;
    if (!this.current(session) || this.data.busy || !this.data.rows.length || (!page && this.data.pendingPDF)) return;
    this.setData({ busy: true, error: '', message: '' });
    try {
      const path = PREFIX + '/user/ai/' + (code ? 'wecom/verify-phone' : 'download-config');
      const body = code ? {code, ticket:this._ticket} : {};
      const config = await new Promise((resolve, reject) => {
        this._request = wx.request({ url: ORIGIN + path, method: code ? 'POST' : 'GET', data: body,
          header: { ...headers(session, path, body), 'Content-Type':'application/json' }, timeout:15000,
          success(response) {
            if (response.statusCode === 200 && response.data?.code === 0) resolve(response.data.data || {});
            else reject(failure(response.statusCode));
          }, fail: () => reject(failure(0)) });
      });
      if (!this.current(session)) return;
      this._request = null;
      if (config.enterprise_wechat_verified !== true || !String(config.enterprise_wechat_contact || '').trim()) {
        if (code) throw failure(403);
        this._ticket = String(config.enterprise_wechat_bind_ticket || '');
        this.setData({ authOpen: true }); return;
      }
      this._ticket = '';
      this.setData({authOpen:false});
      const file = await this.download(session, page);
      if (!this.current(session)) { removeTemp(file); return; }
      this._file = file;
      const pictures = this._rows.filter(row => (!page || row.page === page) && row.thumbnail);
      const gallery = pictures.filter(row => row.feature).concat(pictures.filter(row => !row.feature && !row.plan), pictures.filter(row => row.plan))
        .slice(0, 3).map(row => row.thumbnail);
      this.setData({ ready: true, gallery, message:'下载完成。请在离开页面前保存或转发。' });
    } catch (error) {
      if (this.current(session)) this.setData({ error: error instanceof Error ? error.message : failure(0).message });
    } finally {
      if (this.current(session)) { this._request = null; this._download = null; this.setData({busy:false}); }
    }
  },
  download(session, page) {
    const path = PREFIX + '/agent/runs/' + this._task + '/deliverables' + (page ? '?page=' + encodeURIComponent(page) : '');
    return new Promise((resolve, reject) => {
      this._download = wx.downloadFile({ url: ORIGIN + path, header: headers(session, path, {}), timeout:120000,
        success: response => {
          const file = response.tempFilePath;
          const invalid = () => { removeTemp(file); reject(failure(response.statusCode)); };
          if (!this.current(session) || response.statusCode !== 200 || !file) { invalid(); return; }
          // Reject a 200 HTML or JSON error page before offering a file to WeChat.
          try {
            wx.getFileSystemManager().readFile({filePath:file, position:0, length:4,
              success: result => {
                if (result.data?.byteLength === 4 && new Uint8Array(result.data).join(',') === '80,75,3,4') resolve(file);
                else invalid();
              }, fail:invalid });
          } catch (_) { invalid(); }
        }, fail: () => reject(failure(0)) });
    });
  },
  sharePackage() { if (this.data.canShare) this.handOff('shareFileMessage'); },
  savePackage() { if (this.data.canSave) this.handOff('saveFileToDisk'); },
  handOff(action) {
    const session = this._session, file = this._file;
    if (!this.current(session) || !file || !this.data.ready || this.data.busy || this._handoff) return;
    this._handoff = file;
    const finish = error => {
      if (this._handoff !== file) return;
      this._handoff = '';
      if (this._file !== file) removeTemp(file);
      if (this.current(session)) this.setData({ busy:false, error });
    };
    this.setData({busy:true,error:''});
    try {
      wx[action]({ filePath:file, fileName:this.data.packageName,
        success: () => finish(''), fail: err => finish(String(err?.errMsg || '').includes('cancel') ? '' : '文件操作未完成，请稍后重试。') });
    } catch (_) { finish('当前微信版本暂不支持此操作。'); }
  },
});
export {};
