// @ts-nocheck
'use strict';

const api = require('../../utils/ai-video-studio-api');
const rules = require('../../utils/ai-video-studio');
const { pickStudioUpload } = require('../../utils/ai-video-studio-upload-picker');
const MIN_DURATION = 4;
const MAX_DURATION_BY_RESOLUTION = Object.freeze({ '768p': 30, '2k': 15 });

function mediaPreview(item, type) {
  if (type === 'video') return item.poster_url || item.thumbnail_url || item.cover_url || '';
  return item.preview_url || item.thumbnail_url || item.cover_url || item.url || '';
}

function normalizedMedia(item, type, mediaID) {
  const source = item || {};
  const mediaType = source.media_type || source.kind || type || '';
  return Object.assign({}, source, {
    media_id: source.media_id || mediaID || '', media_type: mediaType,
    duration: Number(source.duration_seconds || source.duration || 0),
    preview_url: mediaPreview(source, mediaType),
    media_url: source.url || (mediaType === 'video' ? source.preview_url : '') || '',
  });
}

Page({
  data: {
    loading: true, loadError: '', checkingCapabilities: false, draftLoading: false, draftLoadError: '',
    error: '', notice: '', saving: false, quoting: false, submitting: false, polishing: false, submissionUncertain: false,
    polishCapability: { enabled: false, disabled_reason: '', total_stones: 0, config_version: 0 }, polishPending: false,
    capabilities: {}, limits: rules.DEFAULT_LIMITS, modeOptions: [], activeTab: 'creation', mode: 'text', selectedModeEnabled: false,
    name: '', prompt: '', reference_prompt: '', draft_id: '', revision: 0,
    first_frame_media_id: '', last_frame_media_id: '', firstFrame: {}, lastFrame: {}, references: [],
    ratio: '16:9', resolution: '768p', duration: 5, quantity: 1,
    ratioOptions: ['16:9', '9:16'], resolutionOptions: ['768p'], durationOptions: [], quantityOptions: [1],
    ratioOptionLabels: ['16:9', '9:16'],
    ratioIndex: 0, resolutionIndex: 0, durationIndex: 1, quantityIndex: 0,
    ratioLabel: '16:9', resolutionLabel: '768P', durationLabel: '待配置', durationPreviewLabel: '', durationRetired: false, durationReplacementLabel: '', quantityLabel: '1条',
    quote: null, quoteReady: false, quoteStatus: 'incomplete', quoteHint: '完善内容后显示预计费用',
    playingAudioID: '', loadingAudioID: '', audioPreviewError: '',
    referencePromptLength: 0, referenceAllowanceLabel: '还可加 图片8 · 视频3/15秒 · 音频3/15秒',
    referenceRemaining: { image: 8, video: 3, audio: 3 },
    choosingMedia: false, uploadingMedia: false, mediaUploadProgress: 0, mediaUploadError: '',
    inlineBatchId: '', inlineResultCollapsed: false, inlinePreviewVisible: false, polishTask: null,
    libraryTab: '', libraryItems: [], libraryLoading: false, libraryError: '', libraryMore: false,
  },

  onLoad(options) {
    this.cancelMediaUpload(true);
    this._sessionEpoch = (this._sessionEpoch || 0) + 1;
    this._quoteEpoch = (this._quoteEpoch || 0) + 1;
    this._quoteRequest = null;
    this._unloaded = false;
    this._visible = true;
    this.options = options || {};
    this._token = String(wx.getStorageSync('token') || '');
    this._editVersion = 0;
    this._savedEditVersion = 0;
    this._tabStates = {};
    this._submittedBatchId = '';
    this._submittedDraftId = '';
    this._inlinePolish = null;
    this.setData({
      saving: false, quoting: false, submitting: false, polishing: false,
      draftLoading: !!this.options.draft_id, draftLoadError: '',
      choosingMedia: false, uploadingMedia: false, mediaUploadProgress: 0, mediaUploadError: '',
      inlineBatchId: '', inlineResultCollapsed: false, inlinePreviewVisible: false, polishTask: null, libraryTab: '',
    });
    try { if (api.pendingPolish && api.pendingPolish()) this.setData({ polishPending: true }); }
    catch (_) { /* Account profile loading must not prevent draft editing. */ }
    try { if (api.pendingSubmission && api.pendingSubmission()) this.setData({ submissionUncertain: true }); }
    catch (_) { /* Account profile loading must not prevent draft editing. */ }
    this.load();
  },
  onUnload() {
    this.cancelMediaUpload(true);
    this._previewEpoch = (this._previewEpoch || 0) + 1;
    this.stopAudioPreview(true);
    this._unloaded = true;
    this._loadEpoch = (this._loadEpoch || 0) + 1;
    if (this._quoteTimer) clearTimeout(this._quoteTimer);
  },
  onHide() { this._visible = false; this.setData({ durationPreviewLabel: '', inlinePreviewVisible: false }); if (this._quoteTimer) clearTimeout(this._quoteTimer); this._quoteTimer = null; this._previewEpoch = (this._previewEpoch || 0) + 1; this.stopAudioPreview(true); },
  onShow() {
    const returning = this._visible === false;
    this._visible = true;
    if (this._token && this._token !== String(wx.getStorageSync('token') || '')) {
      this._previewEpoch = (this._previewEpoch || 0) + 1;
      this.stopAudioPreview(true);
      this.cancelMediaUpload(true);
      this.setData({ inlineBatchId: '', inlinePreviewVisible: false, polishTask: null, libraryTab: '' });
      return;
    }
    if (returning && !this.data.quote && !this.data.polishing) this.scheduleAutoQuote();
  },
  current(epoch) { return !this._unloaded && this._token === String(wx.getStorageSync('token') || '') && (epoch === undefined || epoch === this._loadEpoch); },
  session() { return { epoch: this._sessionEpoch, token: this._token }; },
  ownsSession(session) { return !!session && session.epoch === this._sessionEpoch && session.token === this._token && this.current(); },

  async load() {
    const epoch = this._loadEpoch = (this._loadEpoch || 0) + 1;
    this.setData({ loading: true, draftLoading: !!this.options.draft_id, loadError: '' });
    const capabilities = await this.readCapabilities();
    if (!this.current(epoch)) return;
    const initialMode = this.options.kind === 'reference' ? 'reference' : 'text';
    this.setData({ loading: false, activeTab: initialMode === 'reference' ? 'reference' : 'creation', mode: initialMode });
    this.applyCapabilities(capabilities, false);
    this.seedTabStates();
    const polish = this.loadPolishCapability(epoch);
    if (this.options.draft_id) await this.restoreDraft(this.options.draft_id, epoch);
    else this.scheduleAutoQuote();
    await polish;
    if (!this.current(epoch)) return;
    if (this.data.submissionUncertain) await this.checkSubmission();
    if (this.data.polishPending) await this.checkPolishPending();
  },

  async readCapabilities() {
    try {
      const capabilities = await api.capabilities();
      return capabilities && typeof capabilities.enabled === 'boolean' ? capabilities : null;
    } catch (_) { return null; }
  },
  applyCapabilities(value, preserveDraft) {
    const capabilities = value || {};
    const modeOptions = ['text', 'first_frame', 'first_last_frame', 'reference'].map(code => {
      const server = (capabilities.modes || []).find(item => item.code === code) || {};
      return { code, enabled: !!server.enabled, disabled_reason: server.disabled_reason || '' };
    });
    const mode = this.data.mode;
    const parameters = this.parameterState(capabilities, mode, this.data.resolution, this.data, preserveDraft);
    const limits = Object.assign({}, rules.DEFAULT_LIMITS, capabilities.reference_limits || {});
    this.setData(Object.assign({
      capabilities, limits,
      loadError: value ? '' : '暂时无法读取生成状态，可继续编辑草稿',
      modeOptions, selectedModeEnabled: this.modeEnabled(mode, modeOptions), quote: null, quoteReady: false,
    }, parameters, rules.referenceDisplayState(this.data.reference_prompt, this.data.references, limits)));
  },
  async retryCapabilities() {
    if (this.data.checkingCapabilities || this.data.saving || this.data.quoting || this.data.submitting || this.data.polishing) return;
    const epoch = this._loadEpoch;
    this.setData({ checkingCapabilities: true });
    const capabilities = await this.readCapabilities();
    if (!this.current(epoch)) return;
    this.setData({ checkingCapabilities: false });
    this.applyCapabilities(capabilities, true);
    this.scheduleAutoQuote();
  },
  retryDraftLoad() {
    if (this.options.draft_id && !this.data.draftLoading) return this.restoreDraft(this.options.draft_id, this._loadEpoch);
  },

  modeEnabled(mode, options) { return !!((options || this.data.modeOptions).find(item => item.code === mode) || {}).enabled; },
  async loadPolishCapability(epoch) {
    if (typeof api.polishCapabilities !== 'function') return;
    try {
      const capability = await api.polishCapabilities();
      if (this.current(epoch)) this.setData({ polishCapability: capability || { enabled: false } });
    } catch (error) {
      if (this.current(epoch)) this.setData({ polishCapability: { enabled: false, disabled_reason: error.message || 'AI 润色暂不可用', total_stones: 0, config_version: 0 } });
    }
  },
  parameterState(capabilities, mode, resolution, previous, preserveDraft = false) {
    const resolutions = capabilities.resolutions?.length ? capabilities.resolutions.slice() : ['768p', '2k'];
    if (preserveDraft && ['768p', '2k'].includes(resolution) && !resolutions.includes(resolution)) resolutions.push(resolution);
    const nextResolution = resolutions.includes(resolution) ? resolution : resolutions[0];
    const ratios = rules.ratioOptionsForMode(mode, capabilities.ratios || ['16:9', '9:16', '1:1', 'adaptive']);
    const maxDuration = MAX_DURATION_BY_RESOLUTION[nextResolution] || 0;
    const availableDurations = (capabilities.durations_by_resolution || {})[nextResolution];
    const durations = Array.isArray(availableDurations)
      ? Array.from(new Set(availableDurations.filter(value => Number.isSafeInteger(value) && value >= MIN_DURATION && value <= maxDuration))).sort((left, right) => left - right)
      : [];
    const savedDuration = Number(previous && previous.duration);
    const savedDurationAllowed = Number.isSafeInteger(savedDuration) && savedDuration >= MIN_DURATION && savedDuration <= maxDuration;
    const keepSavedDuration = preserveDraft && savedDurationAllowed;
    const quantities = Array.from({ length: Number(capabilities.quantity_max || 1) }, (_, index) => index + 1);
    const ratio = ratios.includes(previous && previous.ratio) ? previous.ratio : ratios[0] || '';
    const pricedFallback = durations.filter(value => value <= savedDuration).pop();
    const duration = keepSavedDuration || durations.includes(savedDuration) ? savedDuration
      : pricedFallback !== undefined ? pricedFallback
        : durations.includes(5) ? 5 : durations[0] || (savedDurationAllowed ? savedDuration : Math.min(5, maxDuration || 5));
    const durationIndex = durations.findIndex(value => value >= duration);
    const resolvedDurationIndex = durationIndex < 0 ? Math.max(0, durations.length - 1) : durationIndex;
    const durationRetired = durations.length > 0 && !durations.includes(duration);
    const quantity = quantities.includes(Number(previous && previous.quantity)) ? Number(previous.quantity) : quantities[0];
    return {
      ratioOptions: ratios, resolutionOptions: resolutions, durationOptions: durations, quantityOptions: quantities,
      ratioOptionLabels: rules.ratioLabelsForMode(mode, ratios),
      ratio, resolution: nextResolution, duration, quantity,
      ratioIndex: Math.max(0, ratios.indexOf(ratio)), resolutionIndex: Math.max(0, resolutions.indexOf(nextResolution)),
      durationIndex: resolvedDurationIndex, quantityIndex: Math.max(0, quantities.indexOf(quantity)),
      ratioLabel: rules.ratioLabelsForMode(mode, [ratio])[0] || '', resolutionLabel: String(nextResolution || '').toUpperCase(),
      durationLabel: durations.length || preserveDraft ? `${duration}秒` : '待配置', durationPreviewLabel: '',
      durationRetired, durationReplacementLabel: durationRetired ? `${durations[resolvedDurationIndex]}秒` : '', quantityLabel: `${quantity}条`,
    };
  },
  parameterPatch(mode, resolution) { return this.parameterState(this.data.capabilities, mode, resolution || this.data.resolution, this.data, !resolution || resolution === this.data.resolution); },
  decorateReferences(references) {
    const counts = { image: 0, video: 0, audio: 0 };
    return (references || []).map((item, index) => {
      const type = item.media_type;
      counts[type] = Number(counts[type] || 0) + 1;
      const videoID = type === 'video' ? `ai-reference-video-${String(item.media_id || index).replace(/[^A-Za-z0-9_-]/g, '-')}` : '';
      return Object.assign({}, item, { position: index + 1, display_index: counts[type], video_dom_id: videoID });
    });
  },
  referenceState(patch) {
    const next = patch || {};
    return rules.referenceDisplayState(
      Object.prototype.hasOwnProperty.call(next, 'reference_prompt') ? next.reference_prompt : this.data.reference_prompt,
      Object.prototype.hasOwnProperty.call(next, 'references') ? next.references : this.data.references,
      Object.prototype.hasOwnProperty.call(next, 'limits') ? next.limits : this.data.limits,
    );
  },

  seedTabStates() {
    this._tabStates.creation = this.captureTab('creation');
    this._tabStates.reference = this.defaultTab('reference');
    if (this.data.activeTab === 'reference') {
      this._tabStates.reference = this.captureTab('reference');
      this._tabStates.creation = this.defaultTab('creation');
    }
  },
  defaultTab(tab) {
    const mode = tab === 'reference' ? 'reference' : 'text';
    return Object.assign({ mode, prompt: '', reference_prompt: '', first_frame_media_id: '', last_frame_media_id: '', firstFrame: {}, lastFrame: {}, references: [] }, this.parameterState(this.data.capabilities, mode, this.data.resolution, this.data));
  },
  captureTab(tab) {
    return {
      mode: tab === 'reference' ? 'reference' : this.derivedCreationMode(), prompt: this.data.prompt, reference_prompt: this.data.reference_prompt,
      first_frame_media_id: this.data.first_frame_media_id, last_frame_media_id: this.data.last_frame_media_id,
      firstFrame: this.data.firstFrame, lastFrame: this.data.lastFrame, references: this.data.references.slice(),
      ratio: this.data.ratio, resolution: this.data.resolution, duration: this.data.duration, quantity: this.data.quantity,
    };
  },
  switchTab(event) {
    const tab = event.currentTarget.dataset.tab;
    if (!['creation', 'reference'].includes(tab) || tab === this.data.activeTab) return;
    this.cancelMediaUpload(true);
    this.stopAudioPreview(true);
    this._tabStates[this.data.activeTab] = this.captureTab(this.data.activeTab);
    const saved = this._tabStates[tab] || this.defaultTab(tab);
    const mode = tab === 'reference' ? 'reference' : (saved.mode || 'text');
    const parameters = this.parameterState(this.data.capabilities, mode, saved.resolution, saved, true);
    this._editVersion += 1;
    this.setData(Object.assign({}, saved, parameters, this.referenceState(saved), { activeTab: tab, mode, selectedModeEnabled: this.modeEnabled(mode), quote: null, error: '', notice: '' }));
    this.scheduleAutoQuote();
  },

  async restoreDraft(id, epoch) {
    this.setData({ draftLoading: true, draftLoadError: '' });
    const editVersion = this._editVersion || 0;
    try {
      const draft = await api.getDraft(id);
      if (!this.current(epoch)) return;
      if (editVersion !== (this._editVersion || 0)) {
        this.setData({ draftLoadError: '草稿尚未恢复，请重试读取' });
        return;
      }
      const activeTab = draft.mode === 'reference' ? 'reference' : 'creation';
      const references = this.decorateReferences((draft.references || []).map((item, index) => Object.assign(normalizedMedia(item, item.media_type, item.media_id), {
        position: Number(item.position || index + 1), label: item.name || `参考素材 ${item.position || index + 1}`,
      })));
      const parameters = this.parameterState(this.data.capabilities, draft.mode, draft.resolution, draft, true);
      this.setData(Object.assign({}, draft, parameters, {
        loading: false, activeTab, references,
        firstFrame: normalizedMedia(draft.first_frame, 'image', draft.first_frame_media_id),
        lastFrame: normalizedMedia(draft.last_frame, 'image', draft.last_frame_media_id),
        selectedModeEnabled: this.modeEnabled(draft.mode), quote: null,
      }, rules.referenceDisplayState(draft.reference_prompt, references, this.data.limits)));
      this.seedTabStates();
      await this.hydrateDraftMedia(epoch, editVersion);
      if (!this.current(epoch) || editVersion !== (this._editVersion || 0)) return;
      this.seedTabStates();
      this._savedEditVersion = editVersion;
      this.setData({ draftLoading: false });
      this.scheduleAutoQuote();
    } catch (_) {
      if (this.current(epoch)) this.setData({ draftLoadError: '草稿暂时无法恢复' });
    } finally {
      if (this.current(epoch)) this.setData({ draftLoading: false });
    }
  },
  async hydrateDraftMedia(epoch, editVersion) {
    const requests = [];
    const add = (target, mediaID, item, type) => {
      if (!mediaID) return;
      const lacksPreview = type === 'image' && !item.preview_url;
      const lacksVideo = type === 'video' && (!item.media_url || !Number(item.duration));
      const lacksAudio = type === 'audio' && !Number(item.duration);
      if (!lacksPreview && !lacksVideo && !lacksAudio) return;
      requests.push({ target, mediaID, type, promise: typeof api.getMedia === 'function' ? api.getMedia(mediaID) : Promise.reject(new Error('素材详情接口未就绪')) });
    };
    add('first', this.data.first_frame_media_id, this.data.firstFrame || {}, 'image');
    add('last', this.data.last_frame_media_id, this.data.lastFrame || {}, 'image');
    this.data.references.forEach(item => add('reference', item.media_id, item, item.media_type));
    if (!requests.length) return;
    const settled = await Promise.allSettled(requests.map(item => item.promise));
    if (!this.current(epoch) || editVersion !== (this._editVersion || 0)) return;
    let firstFrame = this.data.firstFrame;
    let lastFrame = this.data.lastFrame;
    let references = this.data.references.slice();
    let failed = false;
    settled.forEach((result, index) => {
      const request = requests[index];
      if (result.status !== 'fulfilled') { failed = true; return; }
      const media = normalizedMedia(result.value, request.type, request.mediaID);
      if (request.target === 'first') firstFrame = media;
      else if (request.target === 'last') lastFrame = media;
      else references = references.map(item => item.media_id === request.mediaID ? Object.assign({}, media, { purpose: item.purpose, position: item.position, display_index: item.display_index }) : item);
    });
    references = this.decorateReferences(references);
    this.setData(Object.assign({ firstFrame, lastFrame, references }, this.referenceState({ references })));
    if (failed) this.setData({ error: '部分素材详情加载失败，素材标识已保留；请重试进入草稿或重新选择素材' });
  },

  markEdited(patch) {
    this._editVersion = (this._editVersion || 0) + 1;
    this.setData(Object.assign({}, patch, this.referenceState(patch), { quote: null, quoteReady: false, notice: '', error: '' }));
    this.scheduleAutoQuote();
  },
  inputField(event) { this.markEdited({ [event.currentTarget.dataset.field]: event.detail.value }); },
  derivedCreationMode(firstID, lastID) {
    const first = firstID === undefined ? this.data.first_frame_media_id : firstID;
    const last = lastID === undefined ? this.data.last_frame_media_id : lastID;
    if (first && last) return 'first_last_frame';
    if (first) return 'first_frame';
    return 'text';
  },
  applyCreationMode(firstID, lastID, extra) {
    const mode = this.derivedCreationMode(firstID, lastID);
    this.markEdited(Object.assign({}, extra, this.parameterPatch(mode), { mode, selectedModeEnabled: this.modeEnabled(mode) }));
  },

  chooseReferenceMaterial() {
    if (!this.current() || this.data.activeTab !== 'reference') return;
    if (this._mediaPicker || this._mediaUpload) {
      wx.showToast({ title: '请等待当前素材处理完成', icon: 'none' });
      return;
    }
    const availableChoices = () => {
      const capabilities = this.data.capabilities || {};
      const remaining = this.data.referenceRemaining || {};
      return [
        { type: 'image', label: '图片', enabled: capabilities.image_upload_enabled === true },
        { type: 'video', label: '视频', enabled: capabilities.media_upload_enabled === true },
        { type: 'audio', label: '音频', enabled: capabilities.media_upload_enabled === true },
      ].filter(item => item.enabled && Number(remaining[item.type] || 0) > 0);
    };
    const choices = availableChoices();
    if (!choices.length) {
      wx.showToast({ title: '参考素材已达上限或上传暂不可用', icon: 'none' });
      return;
    }
    const picker = { kind: 'reference_type', session: this.session(), tab: this.data.activeTab };
    this._mediaPicker = picker;
    this._quoteEpoch = (this._quoteEpoch || 0) + 1;
    if (this._quoteTimer) clearTimeout(this._quoteTimer);
    this._quoteTimer = null;
    this.setData({
      choosingMedia: true, mediaUploadError: '', quote: null, quoteReady: false,
      quoteStatus: 'waiting', quoteHint: '素材选择完成后更新价格',
    });
    const current = () => this._mediaPicker === picker && this.ownsSession(picker.session) && this.data.activeTab === picker.tab;
    const release = () => {
      if (!current()) return;
      this._mediaPicker = null;
      this.setData({ choosingMedia: false });
      this.scheduleAutoQuote();
    };
    try {
      wx.showActionSheet({
        itemList: choices.map(item => item.label),
        success: result => {
          const choice = choices[Number(result.tapIndex)];
          if (!current() || !choice) return;
          if (!availableChoices().some(item => item.type === choice.type)) {
            this._mediaPicker = null;
            this.setData({ choosingMedia: false });
            wx.showToast({ title: '该类参考素材已达上限或暂不可用', icon: 'none' });
            this.scheduleAutoQuote();
            return;
          }
          this._mediaPicker = null;
          this.setData({ choosingMedia: false });
          this.chooseMaterial({ currentTarget: { dataset: { target: 'reference', type: choice.type } } });
        },
        fail: release,
      });
    } catch (_) {
      release();
      wx.showToast({ title: '暂时无法打开素材选择，请重试', icon: 'none' });
    }
  },

  chooseMaterial(event) {
    const target = event.currentTarget.dataset.target;
    const type = event.currentTarget.dataset.type || 'image';
    if (!this.current() || !['first_frame', 'last_frame', 'reference'].includes(target)
      || !['image', 'video', 'audio'].includes(type) || (target !== 'reference' && type !== 'image')) return;
    if ((this.data.activeTab === 'reference') !== (target === 'reference')) return;
    if (this.data.draftLoading || this.data.submitting || this.data.inlineBatchId) {
      wx.showToast({ title: this.data.draftLoading ? '请等待草稿恢复完成' : '请先完成当前生成任务', icon: 'none' });
      return;
    }
    if (target === 'last_frame' && !this.data.first_frame_media_id) {
      wx.showToast({ title: '请先添加首帧图片', icon: 'none' });
      return;
    }
    const enabled = type === 'image' ? this.data.capabilities.image_upload_enabled : this.data.capabilities.media_upload_enabled;
    if (enabled === false) {
      wx.showToast({ title: this.data.capabilities.media_disabled_reason || '当前素材上传暂不可用', icon: 'none' });
      return;
    }
    if (this._mediaPicker || this._mediaUpload) {
      wx.showToast({ title: '请等待当前素材处理完成', icon: 'none' });
      return;
    }
    this.stopAudioPreview(true);
    const picker = { session: this.session(), target, type, tab: this.data.activeTab };
    this._mediaPicker = picker;
    this._quoteEpoch = (this._quoteEpoch || 0) + 1;
    if (this._quoteTimer) clearTimeout(this._quoteTimer);
    this._quoteTimer = null;
    this.setData({
      choosingMedia: true, uploadingMedia: false, mediaUploadError: '', quote: null, quoteReady: false,
      quoteStatus: 'waiting', quoteHint: '素材选择完成后更新价格',
    });
    const current = () => this._mediaPicker === picker && this.ownsSession(picker.session) && this.data.activeTab === picker.tab;
    pickStudioUpload(wx, type, current,
      file => { if (current()) this.uploadMaterial(picker, file); },
      error => {
        if (!current()) return;
        this._mediaPicker = null;
        this.setData({ choosingMedia: false, mediaUploadError: error || '' });
        this.scheduleAutoQuote();
      },
    );
  },
  async uploadMaterial(picker, file) {
    if (this._mediaPicker !== picker || !this.ownsSession(picker.session)) return;
    this._mediaPicker = null;
    const upload = { picker, operation: null };
    this._mediaUpload = upload;
    const current = () => this._mediaUpload === upload && this.ownsSession(picker.session) && this.data.activeTab === picker.tab;
    this.setData({ choosingMedia: false, uploadingMedia: true, mediaUploadProgress: 0, mediaUploadError: '' });
    try {
      upload.operation = api.uploadMedia(file.tempFilePath || file.path, progress => {
        if (current()) this.setData({ mediaUploadProgress: Math.max(0, Math.min(100, Number(progress.progress) || 0)) });
      }, { type: picker.type, name: file.name });
      const item = await upload.operation.promise;
      if (!current()) return;
      if (!item || !String(item.media_id || '').trim() || (item.media_type || item.kind) !== picker.type) throw new Error('上传结果无法选用，请重新上传');
      this._mediaUpload = null;
      this.setData({ uploadingMedia: false, mediaUploadProgress: 0, mediaUploadError: '' });
      this.applyMaterial(picker.target, item);
    } catch (error) {
      if (!current()) return;
      this._mediaUpload = null;
      this.setData({ uploadingMedia: false, mediaUploadProgress: 0, mediaUploadError: error?.message || '素材上传失败，请重试' });
      this.scheduleAutoQuote();
    }
  },
  cancelMediaUpload(silent) {
    this._mediaPicker = null;
    const upload = this._mediaUpload;
    this._mediaUpload = null;
    try { if (upload?.operation) upload.operation.cancel(); } catch (_) { /* Cancellation is best-effort. */ }
    if (!this._unloaded && this.setData) this.setData({
      choosingMedia: false, uploadingMedia: false, mediaUploadProgress: 0,
      mediaUploadError: silent === true ? '' : '已取消上传',
    });
    if (silent !== true && this._visible !== false) this.scheduleAutoQuote();
  },
  applyMaterial(target, source) {
    if (!this.current() || !source || !source.media_id) return;
    const type = source.media_type || source.kind;
    const item = normalizedMedia(source, type, source.media_id);
    if ((target === 'first_frame' || target === 'last_frame') && type !== 'image') {
      wx.showToast({ title: '首尾帧只能选择图片', icon: 'none' });
      return;
    }
    if (target === 'first_frame') { this.applyCreationMode(item.media_id, this.data.last_frame_media_id, { first_frame_media_id: item.media_id, firstFrame: item }); return; }
    if (target === 'last_frame') {
      if (!this.data.first_frame_media_id) { wx.showToast({ title: '请先选择首帧图片', icon: 'none' }); return; }
      this.applyCreationMode(this.data.first_frame_media_id, item.media_id, { last_frame_media_id: item.media_id, lastFrame: item }); return;
    }
    if (this.data.references.some(row => row.media_id === item.media_id)) { wx.showToast({ title: '该素材已添加', icon: 'none' }); return; }
    const position = Math.max(0, ...this.data.references.map(row => Number(row.position || 0))) + 1;
    const references = this.decorateReferences(this.data.references.concat([Object.assign({}, item, { purpose: '', position, label: item.name || `参考素材 ${position}` })]));
    const checked = rules.validateReferences(references, this.data.limits);
    if (!checked.ok) { wx.showToast({ title: checked.message, icon: 'none' }); return; }
    this.markEdited({ references });
  },
  removeFrame(event) {
    const target = event.currentTarget.dataset.target;
    if (target === 'last_frame') { this.applyCreationMode(this.data.first_frame_media_id, '', { last_frame_media_id: '', lastFrame: {} }); return; }
    this.applyCreationMode('', '', { first_frame_media_id: '', last_frame_media_id: '', firstFrame: {}, lastFrame: {} });
  },
  removeReference(event) {
    const removed = this.data.references.find(item => item.media_id === event.currentTarget.dataset.id);
    if (removed && removed.media_id === this._audioMediaID) this.stopAudioPreview(true);
    const references = this.decorateReferences(this.data.references.filter(item => item.media_id !== event.currentTarget.dataset.id));
    const notice = removed && this.data.reference_prompt ? '参考编号已更新，请重新核对画面描述中的素材编号' : '';
    this.markEdited({ references });
    if (notice) this.setData({ notice });
  },
  updateReferencePurpose(event) {
    const id = event.currentTarget.dataset.id;
    this.markEdited({ references: this.data.references.map(item => item.media_id === id ? Object.assign({}, item, { purpose: event.detail.value }) : item) });
  },
  mediaPreviewError(event) {
    const id = event.currentTarget.dataset.id;
    this.setData({ references: this.data.references.map(item => item.media_id === id ? Object.assign({}, item, { preview_error: true }) : item), error: '视频预览加载失败，不影响作为参考素材提交' });
  },
  previewFrame(event) {
    const epoch = this._previewEpoch = (this._previewEpoch || 0) + 1;
    const item = event.currentTarget.dataset.target === 'last_frame' ? this.data.lastFrame : this.data.firstFrame;
    const url = String(item && (item.preview_url || item.url || item.media_url) || '');
    if (!url) return;
    wx.previewImage({ current: url, urls: [url], fail: () => { if (this.current() && epoch === this._previewEpoch) this.setData({ error: '图片预览失败，请稍后重试' }); } });
  },
  previewReference(event) {
    const epoch = this._previewEpoch = (this._previewEpoch || 0) + 1;
    const item = this.data.references.find(row => row.media_id === event.currentTarget.dataset.id);
    if (!item) return;
    if (item.media_type === 'image') {
      const images = this.data.references.filter(row => row.media_type === 'image').map(row => row.preview_url || row.url || row.media_url).filter(Boolean);
      const current = item.preview_url || item.url || item.media_url;
      if (current) wx.previewImage({ current, urls: images, fail: () => { if (this.current() && epoch === this._previewEpoch) this.setData({ error: '图片预览失败，请稍后重试' }); } });
      return;
    }
    if (item.media_type === 'video') {
      this.stopAudioPreview(true);
      const url = item.media_url || item.url;
      if (!url || typeof wx.previewMedia !== 'function') { this.setData({ error: '视频暂时无法预览' }); return; }
      wx.previewMedia({ sources: [{ url, type: 'video', poster: item.preview_url || '' }], current: 0, fail: () => { if (this.current() && epoch === this._previewEpoch) this.setData({ error: '视频预览失败，请稍后重试' }); } });
    }
  },
  pauseReferenceVideos() {
    if (typeof wx.createVideoContext !== 'function') return;
    this.data.references.filter(item => item.media_type === 'video' && item.video_dom_id).forEach(item => wx.createVideoContext(item.video_dom_id, this).pause());
  },
  onReferenceVideoPlay() { this.stopAudioPreview(true); },
  stopAudioPreview(destroy) {
    if (this._audioLoadTimer) clearTimeout(this._audioLoadTimer);
    this._audioLoadTimer = null;
    const player = this._audioPlayer;
    this._audioPlayer = null;
    this._audioMediaID = '';
    this.setData({ playingAudioID: '', loadingAudioID: '' });
    if (!player) return;
    try { player.pause(); } catch (_) { /* The native player may already be closed. */ }
    if (destroy) {
      try { player.destroy(); } catch (_) { /* The native player may already be closed. */ }
    }
  },
  toggleReferenceAudio(event) {
    const session = this.session();
    const id = String(event.currentTarget.dataset.id || '');
    const item = this.data.references.find(row => row.media_id === id && row.media_type === 'audio');
    if (!item) return;
    if (this._audioMediaID === id && this._audioPlayer) { this.stopAudioPreview(true); return; }
    this.stopAudioPreview(true);
    this.pauseReferenceVideos();
    const url = String(item.media_url || item.url || '');
    if (!url || typeof wx.createInnerAudioContext !== 'function') { this.setData({ audioPreviewError: '音频暂时无法试听' }); return; }
    if (this.data.inlinePreviewVisible) this.selectComponent?.('#studio-inline-result')?.closeVideoPreview();
    const player = wx.createInnerAudioContext();
    this._audioPlayer = player;
    this._audioMediaID = id;
    this.setData({ playingAudioID: '', loadingAudioID: id, audioPreviewError: '' });
    player.src = url;
    player.onPlay(() => { if (this.ownsSession(session) && this._audioPlayer === player) { if (this._audioLoadTimer) clearTimeout(this._audioLoadTimer); this._audioLoadTimer = null; this.setData({ playingAudioID: id, loadingAudioID: '', audioPreviewError: '' }); } });
    player.onPause(() => { if (this.ownsSession(session) && this._audioPlayer === player) this.setData({ playingAudioID: '', loadingAudioID: '' }); });
    player.onEnded(() => { if (this._audioPlayer === player) this.stopAudioPreview(true); });
    player.onError(() => { if (this.ownsSession(session) && this._audioPlayer === player) { this.setData({ audioPreviewError: '音频试听失败，请稍后重试' }); this.stopAudioPreview(true); } });
    this._audioLoadTimer = setTimeout(() => { if (this.ownsSession(session) && this._audioPlayer === player && this.data.playingAudioID !== id) { this.setData({ audioPreviewError: '音频加载超时，请重试' }); this.stopAudioPreview(true); } }, 8000);
    if (this._audioLoadTimer && this._audioLoadTimer.unref) this._audioLoadTimer.unref();
    player.play();
  },

  changeSetting(event) {
    const field = event.currentTarget.dataset.field;
    const options = this.data[field + 'Options'];
    const index = Number(event.detail.value);
    const value = options?.[index];
    if (value === undefined) return;
    const patch = { [field]: value, [field + 'Index']: index };
    if (field === 'ratio') patch.ratioLabel = this.data.ratioOptionLabels?.[index] || value;
    if (field === 'resolution') Object.assign(patch, this.parameterState(this.data.capabilities, this.data.mode, value, this.data));
    if (field === 'quantity') patch.quantityLabel = `${value}条`;
    this.markEdited(patch);
  },

  previewDuration(event) {
    const durationIndex = Number(event.detail.value);
    const duration = this.data.durationOptions[durationIndex];
    if (duration === undefined) return;
    if (this._quoteTimer) clearTimeout(this._quoteTimer);
    this._quoteTimer = null;
    this._durationDragIndex = durationIndex;
    this.setData({ durationPreviewLabel: `${duration}秒` });
  },
  finishDurationDrag() {
    if (this.data.durationPreviewLabel) this.commitDuration({ detail: { value: this._durationDragIndex } });
  },
  selectPricedDuration() {
    if (this.data.submitting || !this.data.durationRetired || !this.data.durationOptions.length) return;
    this.commitDuration({ detail: { value: this.data.durationIndex } });
  },
  commitDuration(event) {
    this._durationDragIndex = undefined;
    const durationIndex = Number(event.detail.value);
    const duration = this.data.durationOptions[durationIndex];
    if (duration === undefined || duration === this.data.duration) {
      this.setData({ durationPreviewLabel: '' });
      if (!this.data.quoteReady) this.scheduleAutoQuote();
      return;
    }
    this.markEdited({ durationIndex, duration, durationLabel: `${duration}秒`, durationPreviewLabel: '', durationRetired: false, durationReplacementLabel: '' });
  },

  draftInput() {
    const referenceMode = this.data.mode === 'reference';
    return {
      name: String(this.data.name || '').trim() || '未命名创作', mode: this.data.mode,
      prompt: referenceMode ? '' : String(this.data.prompt || '').trim(), reference_prompt: referenceMode ? String(this.data.reference_prompt || '').trim() : '',
      first_frame_media_id: referenceMode ? '' : (this.data.first_frame_media_id || ''), last_frame_media_id: referenceMode ? '' : (this.data.last_frame_media_id || ''),
      references: referenceMode ? this.data.references.map(item => ({ media_id: item.media_id, media_type: item.media_type, purpose: item.purpose || '', position: item.position })) : [],
      ratio: this.data.ratio, resolution: this.data.resolution, duration: Number(this.data.duration), quantity: Number(this.data.quantity),
    };
  },
  validationInput() {
    const input = this.draftInput();
    if (input.mode === 'reference') input.references = this.data.references.map(item => ({
      media_id: item.media_id, media_type: item.media_type, purpose: item.purpose || '', position: item.position,
      duration: Number(item.duration_seconds || item.duration || 0),
    }));
    return input;
  },
  validate() { const checked = rules.validateCreation(this.validationInput(), this.data.capabilities); if (!checked.ok) this.setData({ error: checked.message }); return checked.ok; },
  async persistDraft() {
    if (this.options?.draft_id && !this.data.draft_id) throw new Error('请先恢复原草稿');
    const input = this.draftInput();
    if (this.data.draft_id) return api.updateDraft(this.data.draft_id, Object.assign({}, input, { expected_revision: Number(this.data.revision) }));
    return api.createDraft(input);
  },
  async saveDraft() {
    if (this.data.inlineBatchId || this.data.draftLoading || this.data.draftLoadError || this.data.saving || this.data.quoting || this.data.submitting || this.data.polishing
      || this.data.choosingMedia || this.data.uploadingMedia) return null;
    const session = this.session();
    const version = this._editVersion || 0;
    this.setData({ saving: true, error: '', notice: '' });
    try {
      const saved = await this.persistDraft();
      if (!this.ownsSession(session)) return null;
      const changed = version !== (this._editVersion || 0);
      this._savedEditVersion = version;
      this.setData({ saving: false, draft_id: saved.draft_id, revision: saved.revision, quote: null, quoteReady: false, notice: changed ? '已保存上一版，当前修改尚未保存' : '草稿已保存' });
      this.scheduleAutoQuote();
      return saved;
    } catch (error) {
      if (this.ownsSession(session)) this.setData({ saving: false, error: error.statusCode === 409 ? '草稿已在别处更新，请返回后重新进入' : (error.message || '草稿保存失败') });
      return null;
    }
  },

  pricedParametersAvailable() {
    const { capabilities, resolution, duration } = this.data;
    const durations = capabilities.durations_by_resolution?.[resolution];
    const maxDuration = MAX_DURATION_BY_RESOLUTION[resolution] || 0;
    return Array.isArray(capabilities.resolutions) && capabilities.resolutions.includes(resolution)
      && Number.isSafeInteger(duration) && duration >= MIN_DURATION && duration <= maxDuration
      && Array.isArray(durations) && durations.includes(duration);
  },
  generationReady() {
    return !this.data.inlineBatchId && !this.data.durationPreviewLabel && !this.data.choosingMedia && !this.data.uploadingMedia
      && !!this.data.capabilities.enabled && !!this.data.selectedModeEnabled && this.pricedParametersAvailable()
      && rules.validateCreation(this.validationInput(), this.data.capabilities).ok;
  },
  scheduleAutoQuote() {
    if (this._quoteTimer) clearTimeout(this._quoteTimer);
    this._quoteTimer = null;
    if (this._visible === false || this.data.polishing || this.data.inlineBatchId || this.data.durationPreviewLabel || this.data.draftLoading || this.data.draftLoadError) return;
    if (this.data.submissionUncertain) {
      this.setData({ quote: null, quoteReady: false, quoteStatus: 'disabled', quoteHint: '提交结果待确认，请先查看创作记录' });
      return;
    }
    if (!this.data.capabilities.enabled || !this.data.selectedModeEnabled) {
      const reason = this.data.capabilities.enabled
        ? this.data.modeOptions.find(item => item.code === this.data.mode)?.disabled_reason
        : this.data.capabilities.disabled_reason;
      this.setData({ quote: null, quoteReady: false, quoteStatus: 'disabled', quoteHint: reason || '生成能力尚未开放' });
      return;
    }
    if (!this.pricedParametersAvailable()) {
      this.setData({ quote: null, quoteReady: false, quoteStatus: 'disabled', quoteHint: '当前清晰度或时长暂未开放，可保存草稿' });
      return;
    }
    if (!this.generationReady()) {
      this.setData({ quote: null, quoteReady: false, quoteStatus: 'incomplete', quoteHint: '完善内容后显示预计费用' });
      return;
    }
    this.setData({ quote: null, quoteReady: false, quoteStatus: 'waiting', quoteHint: '正在准备价格…' });
    this._quoteTimer = setTimeout(() => {
      this._quoteTimer = null;
      if (this.data.quoting || this.data.saving || this.data.submitting || this.data.polishing) { this.scheduleAutoQuote(); return; }
      return this.refreshQuote();
    }, 500);
    if (this._quoteTimer && this._quoteTimer.unref) this._quoteTimer.unref();
  },
  async refreshQuote() {
    if (!this.generationReady() || this.data.quoting || this.data.saving || this.data.submitting || this.data.polishing || this._visible === false) return null;
    const session = this.session();
    const quoteEpoch = this._quoteEpoch || 0;
    const request = {};
    this._quoteRequest = request;
    const ownsRequest = () => this.ownsSession(session) && this._quoteRequest === request;
    const finishStale = () => {
      if (!ownsRequest()) return;
      this._quoteRequest = null;
      this.setData({ quoting: false, quote: null, quoteReady: false });
      if (!this.data.choosingMedia && !this.data.uploadingMedia) this.scheduleAutoQuote();
    };
    const version = this._editVersion || 0;
    const frozenInput = this.draftInput();
    const frozenFingerprint = rules.billableFingerprint(frozenInput);
    this.setData({ quoting: true, quoteReady: false, quoteStatus: 'loading', quoteHint: '价格计算中…', error: '' });
    try {
      const saved = await this.persistDraft();
      if (!this.ownsSession(session)) return null;
      this._savedEditVersion = version;
      this.setData({ draft_id: saved.draft_id, revision: saved.revision });
      if (this._quoteRequest !== request || quoteEpoch !== (this._quoteEpoch || 0) || version !== (this._editVersion || 0)) {
        finishStale();
        return null;
      }
      const quote = await api.quote({ draft_id: saved.draft_id, expected_revision: saved.revision });
      if (!this.ownsSession(session)) return null;
      if (this._quoteRequest !== request || quoteEpoch !== (this._quoteEpoch || 0)
        || version !== (this._editVersion || 0) || frozenFingerprint !== rules.billableFingerprint(this.draftInput())) {
        finishStale();
        return null;
      }
      quote.client_fingerprint = frozenFingerprint;
      quote.expires_label = String(quote.expires_at || '').replace('T', ' ').slice(0, 16);
      this._quoteRequest = null;
      this.setData({ quoting: false, draft_id: saved.draft_id, revision: saved.revision, quote, quoteReady: true, quoteStatus: 'ready', quoteHint: `预计 ${quote.total_stones} 灵石` });
      return quote;
    } catch (error) {
      if (quoteEpoch !== (this._quoteEpoch || 0)) {
        finishStale();
        return null;
      }
      if (ownsRequest()) {
        this._quoteRequest = null;
        this.setData({ quoting: false, quote: null, quoteReady: false, quoteStatus: 'error', quoteHint: '价格加载失败，点击重试', error: error.message || '报价获取失败' });
      }
      return null;
    }
  },
  retryQuote() { if (this.data.quoteStatus === 'error') this.refreshQuote(); },
  polishFingerprint() { return rules.billableFingerprint(this.draftInput()); },
  polishPrompt() { return String(this.data.mode === 'reference' ? this.data.reference_prompt : this.data.prompt).trim(); },
  openPolishTask(task, frozen) {
    const taskId = task && (task.task_id || task.id);
    if (!taskId) return;
    const terminal = ['completed', 'failed', 'cancelled'].includes(task.status);
    const { status } = task;
    const statusLabel = ({
      queued: '排队中', submitting: '提交中', running: '润色中', processing: '润色中',
      uncertain: '待核对', failed: '失败', cancelled: '已取消',
    })[status] || '处理中';
    this._inlinePolish = { taskId, frozen, owner: this.session(), serverInputHash: String(task.input_fingerprint || task.input_hash || '') };
    this.setData({ polishTask: {
      ...task, statusLabel, canRefresh: !terminal,
      canAdopt: status === 'completed' && !!task.optimized_prompt && frozen.adoptable !== false,
    } });
  },
  closeInlinePolish() {
    this._inlinePolish = null;
    this.setData({ polishTask: null });
  },
  async refreshInlinePolish() {
    const pending = this._inlinePolish;
    if (!pending || !this.ownsSession(pending.owner)) return;
    try {
      const task = await api.getPolishTask(pending.taskId);
      if (pending !== this._inlinePolish || !this.ownsSession(pending.owner)) return;
      this.openPolishTask(task, pending.frozen);
      this.setData({ polishPending: !['completed', 'failed', 'cancelled'].includes(task.status) });
    } catch (error) {
      if (pending === this._inlinePolish && this.ownsSession(pending.owner)) this.setData({ error: error.message || '润色任务暂不可查询' });
    }
  },
  adoptInlinePolish() {
    const pending = this._inlinePolish;
    const task = this.data.polishTask;
    if (!pending || !task?.canAdopt || !this.ownsSession(pending.owner)) return;
    const { frozen, serverInputHash } = pending;
    const matchingDraft = String(task.draft_id) === String(frozen.taskDraftID || frozen.draftID)
      && Number(task.draft_revision) === Number(frozen.taskRevision || frozen.revision)
      && (!frozen.currentDraftID || String(this.data.draft_id) === String(frozen.currentDraftID));
    if (!matchingDraft || frozen.editVersion !== (this._editVersion || 0) || this.polishFingerprint() !== frozen.fingerprint
      || (serverInputHash && String(task.input_fingerprint || task.input_hash || '') !== serverInputHash)) {
      this.setData({ error: '当前输入已更新，请核对后重新润色' });
      return;
    }
    const prompt = String(task.optimized_prompt || '').trim();
    if (!prompt || Array.from(prompt).length > 7000) return;
    if (this.data.mode === 'reference' && Array.from(rules.providerVisibleReferencePrompt(prompt, this.data.references)).length > 7000) {
      this.setData({ error: '润色结果与素材用途合计超过7000字，请缩短素材用途后再采用' });
      return;
    }
    this.closeInlinePolish();
    this.markEdited({ [this.data.mode === 'reference' ? 'reference_prompt' : 'prompt']: prompt });
    this.setData({ notice: '已采用润色结果，请核对后再生成视频' });
  },
  async startPolish() {
    if (this.data.polishing || this.data.saving || this.data.quoting || this.data.submitting) return;
    if (this.data.choosingMedia || this.data.uploadingMedia) { this.setData({ error: '请等待素材上传完成后再润色' }); return; }
    let pending = false;
    try { pending = !!(api.pendingPolish && api.pendingPolish()); } catch (_) { pending = !!this.data.polishPending; }
    if (this.data.polishPending || pending) { await this.checkPolishPending(); return; }
    if (!this.polishPrompt()) { this.setData({ error: '请先输入一句画面描述' }); return; }
    const capability = this.data.polishCapability || {};
    if (!capability.enabled || Number(capability.total_stones) < 1) { this.setData({ error: capability.disabled_reason || 'AI 润色尚未开放' }); return; }
    if (this._quoteTimer) clearTimeout(this._quoteTimer);
    this._quoteTimer = null;
    const session = this.session(), editVersion = this._editVersion || 0, fingerprint = this.polishFingerprint();
    let stage = 'persist';
    this.setData({ polishing: true, quote: null, quoteReady: false, error: '', notice: '正在保存并核对润色费用…' });
    try {
      const saved = await this.persistDraft();
      if (!this.ownsSession(session)) return;
      this._savedEditVersion = editVersion;
      this.setData({ draft_id: saved.draft_id, revision: saved.revision });
      if (editVersion !== (this._editVersion || 0) || fingerprint !== this.polishFingerprint()) throw Object.assign(new Error('内容已变化，请重新润色'), { stale: true });
      stage = 'quote';
      const quote = await api.polishQuote({ draft_id: saved.draft_id, expected_revision: saved.revision });
      if (!this.ownsSession(session)) return;
      if (editVersion !== (this._editVersion || 0) || fingerprint !== this.polishFingerprint()) throw Object.assign(new Error('内容已变化，请重新润色'), { stale: true });
      if (Number(quote.total_stones) !== Number(capability.total_stones) || Number(quote.quote_version) !== Number(capability.config_version)) {
        this.setData({ polishing: false, quoteStatus: 'waiting', quoteHint: '正在准备价格…', polishCapability: Object.assign({}, capability, { total_stones: Number(quote.total_stones), config_version: Number(quote.quote_version) }), notice: '润色价格已更新，请确认后再次点击' });
        this.scheduleAutoQuote();
        return;
      }
      const frozen = { editVersion, draftID: saved.draft_id, revision: saved.revision, taskDraftID: saved.draft_id, taskRevision: saved.revision, currentDraftID: saved.draft_id, fingerprint, adoptable: true };
      stage = 'create';
      const task = await api.createPolishTask({ quote_id: quote.quote_id, idempotency_key: api.idempotencyKey() });
      if (!this.ownsSession(session)) return;
      frozen.taskDraftID = task.draft_id || frozen.taskDraftID;
      frozen.taskRevision = Number(task.draft_revision || frozen.taskRevision);
      this.setData({ polishing: false, polishPending: !['completed', 'failed', 'cancelled'].includes(task.status), notice: '' });
      this.openPolishTask(task, frozen);
    } catch (error) {
      if (!this.ownsSession(session)) return;
      const uncertain = stage === 'create' && (!!error.networkError || !!error.pendingPolish || Number(error.statusCode) >= 500);
      this.setData({ polishing: false, polishPending: uncertain, quoteStatus: uncertain ? 'disabled' : 'waiting', quoteHint: uncertain ? '润色任务待核对，请先查询' : '正在准备价格…', error: uncertain ? '润色任务结果待核对，请查询原任务，避免重复扣费' : (error.message || '润色失败，原文已保留'), notice: '' });
      if (!uncertain) this.scheduleAutoQuote();
    }
  },
  async checkPolishPending() {
    if (this.data.polishing || typeof api.pendingPolish !== 'function') return;
    const session = this.session();
    let pending;
    try { pending = api.pendingPolish(); } catch (error) { if (this.ownsSession(session)) this.setData({ error: error.message }); return; }
    if (!pending) { this.setData({ polishPending: false }); return; }
    this.setData({ polishing: true, polishPending: true, notice: '正在查询上次润色任务…' });
    try {
      const task = pending.task_id ? await api.getPolishTask(pending.task_id) : await api.getPolishSubmission(pending);
      if (!this.ownsSession(session)) return;
      this.setData({ polishing: false, polishPending: !['completed', 'failed', 'cancelled'].includes(task.status), notice: '' });
      const fingerprint = this.polishFingerprint();
      const snapshotFingerprint = task.input_snapshot && typeof task.input_snapshot === 'object' ? rules.billableFingerprint(task.input_snapshot) : '';
      const adoptable = !!snapshotFingerprint && snapshotFingerprint === fingerprint && String(task.draft_id) === String(this.data.draft_id);
      if (!adoptable && task.status === 'completed') this.setData({ error: '当前草稿内容已变化，可查看润色结果，但不能直接采用' });
      this.openPolishTask(task, { editVersion: this._editVersion || 0, taskDraftID: task.draft_id, taskRevision: task.draft_revision, currentDraftID: this.data.draft_id, fingerprint, adoptable });
    } catch (error) { if (this.ownsSession(session)) this.setData({ polishing: false, error: error.message || '润色任务暂不可查询', notice: '' }); }
  },
  async generateVideo() {
    if (this.data.inlineBatchId) return;
    if (this.data.choosingMedia || this.data.uploadingMedia) { this.setData({ error: '请等待素材上传完成后再生成视频' }); return; }
    if (this.data.submissionUncertain) {
      this.setData({ error: '提交结果待确认，请先到创作记录核对，避免重复扣费。' });
      return;
    }
    if (!this.generationReady()) { this.validate(); return; }
    if (!this.data.quoteReady || !rules.isQuoteUsable(this.data.quote, this.draftInput())) {
      this.setData({ quote: null, quoteReady: false, quoteHint: '价格正在更新，请稍候' });
      this.scheduleAutoQuote();
      return;
    }
    await this.submit();
  },
  async submit() {
    if (this.data.inlineBatchId || this.data.submitting || this.data.choosingMedia || this.data.uploadingMedia || !rules.isQuoteUsable(this.data.quote, this.draftInput())) { this.setData({ quote: null, quoteReady: false, error: '输入或报价已变化，请重新获取报价' }); return; }
    const built = rules.buildBatchRequest({ draft_id: this.data.draft_id, revision: this.data.revision }, this.data.quote, api.idempotencyKey);
    if (!built.ok) { this.setData({ error: built.message }); return; }
    const session = this.session();
    const draftId = this.data.draft_id;
    this.setData({ submitting: true, error: '', notice: '正在安全提交，请勿重复操作…' });
    try {
      const batch = await api.createBatch(built.value);
      if (!this.ownsSession(session)) return;
      this.openSubmittedBatch(batch, session, draftId);
    } catch (error) {
      if (!this.ownsSession(session)) return;
      const uncertain = !!error.networkError || !!error.pendingSubmission || Number(error.statusCode) >= 500;
      this.setData({ submitting: false, submissionUncertain: uncertain, quote: uncertain ? this.data.quote : null, quoteReady: uncertain, error: uncertain ? '提交结果待确认，请先到创作记录核对，避免重复扣费。' : (error.message || '提交失败') });
    }
  },
  openSubmittedBatch(batch, session, submittedDraftId) {
    const owner = session || this.session();
    if (!this.ownsSession(owner)) return;
    const id = String(batch && (batch.batch_id || batch.id) || '');
    if (!id) {
      this.setData({ submitting: false, submissionUncertain: true, quoteReady: false, error: '暂未取得任务编号，请查询本次提交' });
      return;
    }
    this._submittedBatchId = id;
    this._submittedDraftId = String(batch.draft_id || submittedDraftId || '');
    this.showInlineBatch(id);
  },
  showInlineBatch(id) {
    this.stopAudioPreview(true);
    this.setData({
      submitting: false, inlineBatchId: id, inlineResultCollapsed: false, quote: null, quoteReady: false,
      submissionUncertain: this._submittedBatchId !== id && this.data.submissionUncertain,
      error: '', notice: '',
    }, () => {
      if (typeof wx.pageScrollTo === 'function') wx.pageScrollTo({ selector: '#studio-result-anchor', duration: 220 });
    });
  },
  onInlinePreviewChange(event) {
    const visible = !!event.detail.visible;
    if (visible) this.stopAudioPreview(true);
    this.setData({ inlinePreviewVisible: visible });
  },
  collapseInlineResult() { this.setData({ inlineResultCollapsed: true, inlinePreviewVisible: false }); },
  expandInlineResult() {
    this.setData({ inlineResultCollapsed: false }, () => {
      if (typeof wx.pageScrollTo === 'function') wx.pageScrollTo({ selector: '#studio-result-anchor', duration: 220 });
    });
  },
  closeInlineResult() {
    const newDraft = this._submittedBatchId && this._submittedBatchId === this.data.inlineBatchId
      && this._submittedDraftId && this._submittedDraftId === String(this.data.draft_id || '');
    this._submittedBatchId = '';
    this._submittedDraftId = '';
    if (newDraft) {
      this.options = {};
      this._editVersion = (this._editVersion || 0) + 1;
    }
    this.setData(Object.assign({
      inlineBatchId: '', inlineResultCollapsed: false, inlinePreviewVisible: false, quote: null, quoteReady: false, notice: '', error: '',
    }, newDraft ? { draft_id: '', revision: 0 } : {}));
    this.scheduleAutoQuote();
  },
  async checkSubmission() {
    if (this.data.submitting) return;
    const session = this.session();
    let pending;
    try { pending = api.pendingSubmission && api.pendingSubmission(); }
    catch (error) { if (this.ownsSession(session)) this.setData({ error: error.message }); return; }
    if (!pending) return;
    this.setData({ submitting: true, submissionUncertain: true, notice: '正在查询上次提交结果…' });
    try {
      const batch = await api.getSubmission(pending);
      if (this.ownsSession(session)) this.openSubmittedBatch(batch, session);
    } catch (error) {
      if (this.ownsSession(session)) this.setData({ submitting: false, notice: error.statusCode === 404 ? '尚未找到任务；可按原请求恢复，不会重复扣费。' : '提交记录暂不可查询，可稍后重试或查看创作记录。' });
    }
  },
  async recoverSubmission() {
    if (this.data.submitting) return;
    const session = this.session();
    let pending;
    try { pending = api.pendingSubmission && api.pendingSubmission(); }
    catch (error) { if (this.ownsSession(session)) this.setData({ error: error.message }); return; }
    if (!pending) {
      this.setData({ submissionUncertain: false });
      this.scheduleAutoQuote();
      return;
    }
    this.setData({ submitting: true, submissionUncertain: true, error: '', notice: '正在按原请求恢复提交，不会重复扣费…' });
    try {
      const batch = await api.createBatch(pending);
      if (this.ownsSession(session)) this.openSubmittedBatch(batch, session);
    } catch (error) {
      if (!this.ownsSession(session)) return;
      let unresolved = true;
      try { unresolved = !!api.pendingSubmission(); } catch (_) { /* Keep payment blocked until its account can be checked. */ }
      this.setData({ submitting: false, submissionUncertain: unresolved, notice: '', error: unresolved ? '提交结果仍待核对，可稍后恢复原请求或到创作记录查看。' : (error.message || '该请求未创建任务，可重新生成') });
      if (!unresolved) this.scheduleAutoQuote();
    }
  },

  ignoreLibraryTap() {},
  openRecords() {
    this.stopAudioPreview(true);
    const session = this.session();
    const draftID = this.data.draft_id;
    const route = '/pages/aivideostudio/records';
    wx.navigateTo({
      url: draftID ? route + '?return_draft_id=' + encodeURIComponent(draftID) : route,
      fail: () => {
        if (this.ownsSession(session)) this.openLibrary('batches');
      },
    });
  },
  openPrompts() { this.openLibrary('prompts'); },
  openLibrary(tab) {
    this._libraryPage = 0;
    this.setData({ libraryTab: tab, libraryItems: [], libraryError: '', libraryMore: false });
    this.loadLibrary(false);
  },
  changeLibraryTab(event) {
    const tab = event.currentTarget.dataset.tab;
    if (['drafts', 'batches'].includes(tab) && tab !== this.data.libraryTab) this.openLibrary(tab);
  },
  closeLibrary() {
    this._libraryEpoch = (this._libraryEpoch || 0) + 1;
    this.setData({ libraryTab: '', libraryLoading: false });
  },
  async loadLibrary(append) {
    const tab = this.data.libraryTab;
    if (!tab || (append === true && (!this.data.libraryMore || this.data.libraryLoading))) return;
    const session = this.session();
    const epoch = this._libraryEpoch = (this._libraryEpoch || 0) + 1;
    const page = append === true ? this._libraryPage + 1 : 1;
    const query = { page, page_size: 20 };
    const isCurrent = () => this.ownsSession(session) && this.data.libraryTab === tab && this._libraryEpoch === epoch;
    this.setData({ libraryLoading: true, libraryError: '' });
    try {
      const response = tab === 'drafts' ? await api.listDrafts({ ...query, status: 'draft' })
        : tab === 'batches' ? await api.listBatches(query)
        : await api.listPrompts({ ...query, mode: this.data.mode });
      if (!isCurrent()) return;
      const items = append === true ? this.data.libraryItems.slice() : [];
      const seen = new Set(items.map(item => item.id));
      for (const item of response.items || []) {
        const id = item.draft_id || item.batch_id || item.prompt_id;
        if (!id || seen.has(id)) continue;
        seen.add(id);
        items.push({
          id, prompt: item.prompt || '',
          name: item.name || item.title || item.prompt || '未命名创作',
          checkedAt: String(item.updated_at || item.created_at || '').replace('T', ' ').slice(0, 16),
        });
      }
      this._libraryPage = page;
      this.setData({ libraryItems: items, libraryMore: response.has_more ?? page * 20 < Number(response.total || 0) });
    } catch (error) {
      if (isCurrent()) this.setData({ libraryError: error.message || '读取失败，请重试' });
    } finally {
      if (isCurrent()) this.setData({ libraryLoading: false });
    }
  },
  retryLibrary() { return this.loadLibrary(this._libraryPage > 0); },
  moreLibrary() { this.loadLibrary(true); },
  async selectLibraryItem(event) {
    const item = this.data.libraryItems[Number(event.currentTarget.dataset.index)];
    if (!item || !this.current() || this.data.draftLoading || this.data.saving || this.data.quoting || this.data.submitting || this.data.polishing) return;
    const tab = this.data.libraryTab;
    if (tab === 'drafts' && String(item.id) === String(this.data.draft_id || '')) {
      this.closeLibrary();
      return;
    }
    if (tab === 'drafts' && (this._editVersion || 0) !== (this._savedEditVersion || 0)) {
      const owner = this.session();
      const epoch = this._libraryEpoch;
      const discard = await new Promise(resolve => wx.showModal({
        title: '切换草稿',
        content: '当前修改尚未保存。切换后将丢失这些修改。',
        cancelText: '留在本页', confirmText: '切换草稿',
        success: result => resolve(result.confirm), fail: () => resolve(false),
      }));
      if (!discard || !this.ownsSession(owner) || this._libraryEpoch !== epoch ||
        this.data.draftLoading || this.data.saving || this.data.quoting || this.data.submitting || this.data.polishing) return;
    }
    if (tab === 'drafts' || tab === 'batches') this.cancelMediaUpload(true);
    this.closeLibrary();
    if (tab === 'prompts') {
      this.markEdited({ [this.data.activeTab === 'reference' ? 'reference_prompt' : 'prompt']: item.prompt });
      return;
    }
    if (this.data.inlineBatchId) this.closeInlineResult();
    if (tab === 'batches') {
      this.showInlineBatch(String(item.id));
      return;
    }
    if (tab === 'drafts') {
      this.options = { draft_id: item.id };
      this._editVersion = (this._editVersion || 0) + 1;
      const epoch = this._loadEpoch = (this._loadEpoch || 0) + 1;
      this.setData({ draft_id: '', revision: 0, quote: null, quoteReady: false });
      await this.restoreDraft(item.id, epoch);
    }
  },
});
