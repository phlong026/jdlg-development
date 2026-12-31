// @ts-nocheck
'use strict';
const api = require('../../utils/agent-api');
const { generateRequestParams, paramsToHeaders } = require('../../utils/parameter');
const coords = ['x', 'y', 'width', 'height'];
function account() {
  const token = String(wx.getStorageSync('token') || ''), user = wx.getStorageSync('userInfo') || {};
  return token && Number.isSafeInteger(Number(user.id)) && Number(user.id) > 0 && (!user.token || user.token === token)
    ? { token, id: Number(user.id) } : null;
}
function validBox(box) {
  return box && coords.every(k => Number.isFinite(box[k])) && box.x >= 0 && box.y >= 0 && box.width > 0 && box.height > 0
    && box.x + box.width <= 100 && box.y + box.height <= 100;
}
function release(filePath) {
  if (filePath) wx.getFileSystemManager().unlink({filePath, fail: () => console.warn('图纸预览临时文件清理失败')});
}
function confirm(title, content, confirmText) {
  return new Promise(resolve => wx.showModal({ title, content, confirmText, confirmColor: '#744125', cancelColor: '#744125',
    success: result => resolve(result.confirm), fail: () => resolve(false) }));
}
function detailPage() {
  const pages = typeof getCurrentPages === 'function' ? getCurrentPages() : [];
  const previous = pages[pages.length-2];
  return previous?.route === 'pages/agentdetail/agentdetail' ? previous : null;
}
// Palette text and colors come from the style card. Never interpolate a raw
// model value as WXSS or write the presentation fields back to the review.
function colorChip(entry,index) {
  const hex = typeof entry?.hex === 'string' ? entry.hex.trim() : '';
  const valid = hex.startsWith('#') && [4,7].includes(hex.length) &&
    [...hex.slice(1)].every(c => '0123456789abcdef'.includes(c.toLowerCase()));
  return { index, name:entry?.name || '', color:valid ? hex : '' };
}
const emptyPresentation = { styleImage:'', swatches:[], materials:'', sampleLabel:'', samplePrompt:'', sampleIntro:'' };
Page({
  data: { loading: true, error: '', tab: 0, index: 0, roomIndex: 0, preview: '', previewError: '',
    ...emptyPresentation, editingRoom:false, editingStyle:false, scrollTarget:'',
    styleRows:[{key:'materials',label:'主要材质'},{key:'lighting',label:'采光与照明'},
      {key:'furniture_language',label:'家具'},{key:'description',label:'保留条件'}],
    form: null, sampleURL: '', saving: false, fields: [{key:'x',label:'左侧'},{key:'y',label:'顶部'},{key:'width',label:'宽度'},{key:'height',label:'高度'}] },
  current() {
    const now = account();
    return !!now && !this._gone && this._account?.id === now.id && this._account.token === now.token;
  },
  onLoad(options) {
    this._gone = false;
    this._account = account();
    this._task = options.task;
    this._entryTab = options.tab === 'style' ? 1 : 0;
    this._tabStack = [];
    this._serial = 0;
    return this.reload();
  },
  onShow() {
    if (this._account && !this.current()) {
      this.onUnload();
      this.setData({ ...emptyPresentation, form:null, floor:null, room:null, sampleURL:'', preview:'', error:'账号已变化，请返回任务重新打开。' });
    }
  },
  onUnload() {
    this._gone = true;
    this._serial++;
    if (this._download) this._download.abort();
    release(this.data.preview);
  },
  async reload() {
    if (!this.current()) { this.setData({loading:false, error:'请先登录，再核对图纸。'}); return; }
    this.setData({ loading:true, error:'' });
    try {
      const form = await api.reviewPlan(this._task);
      if (!this.current()) return;
      if (!form?.floors?.length) {
        this.setData({loading:false, form:null, error:'暂时没有可核对的图纸。'});
        return;
      }
      const overview = detailPage()?.getBookPresentation?.(this._task);
      const example = overview?.rows.find(r=>r.kind === 'room_render' && r.thumbnail?.startsWith('https://'));
      const presentation = { ...emptyPresentation, styleImage:example?.thumbnail || '',
        materials:(form.style.materials || []).join('、'), swatches:(form.style.palette || []).map(colorChip) };
      let sampleURL = '';
      if (form.sample) {
        const snap = await api.getRun(this._task);
        if (!this.current()) return;
        const item = snap.design_progress?.items?.find(i => i.artifact?.artifact_id === form.sample);
        if (snap.design_progress?.batch_token !== form.token || !item?.artifact?.preview_url?.startsWith('https://')) {
          throw new Error('样图暂不可用，请刷新后再确认。');
        }
        sampleURL = item.artifact.preview_url;
        if (item.kind === 'room_render') presentation.styleImage = sampleURL;
        presentation.sampleLabel = item.floor && item.room ? item.floor+' · '+item.room : item.label || '设计样图';
        if (overview?.rows.some(r=>r.artifactId === form.sample)) presentation.samplePrompt = overview.prompt || '';
        const finishes = (form.style.materials || []).slice(0, 3).join('、');
        presentation.sampleIntro = (item.room || '这张样图') + (form.style.name ? '采用'+form.style.name+'设计' : '已完成') +
          (finishes ? '，主要材质有'+finishes : '') + '。';
      }
      this._planToken = form.token;
      delete form.token;
      this._requiredRooms = form.floors.map(f => f.rooms.length > 0);
      this.setData({ ...presentation, loading:false, form, sampleURL, index:0, roomIndex:0, tab:this._entryTab || (sampleURL ? 2 : 0),
        editingRoom:false, editingStyle:false, scrollTarget:'' });
      this.refresh();
      this.loadPreview();
    } catch (e) {
      if (this.current()) this.setData({ loading:false, error:e.message || '清单暂不可用，请返回重试。' });
    }
  },
  refresh() {
    const {form,index,roomIndex} = this.data;
    const floor = form.floors[index], room = floor.rooms[roomIndex] || null, b = room?.box;
    const count = form.floors.reduce((sum,f) => sum + f.rooms.length, 0);
    const marker = validBox(b) ? 'left:'+b.x+'%;top:'+b.y+'%;width:'+b.width+'%;height:'+b.height+'%;' : '';
    this.setData({form, floor, room, count, marker, error:''});
  },
  loadPreview() {
    if (!this.current()) return;
    const serial = ++this._serial;
    if (this._download) this._download.abort();
    release(this.data.preview);
    this.setData({preview:'',previewError:''});
    const path = '/api/v1/miniprogram/agent/runs/' + this._task + '/design-plan/' + encodeURIComponent(this.data.floor.id);
    const header = paramsToHeaders(generateRequestParams(this._account.token, {}, path, String(wx.getStorageSync('device_fingerprint') || '')));
    const active = () => serial === this._serial && this.current();
    const fail = () => { if (active()) this.setData({previewError:'未能读取原页，点此重试'}); };
    this._download = wx.downloadFile({url:'https://api.jiadilingguang.com'+path, header, timeout:25000,
      success: res => {
        if (!active() || res.statusCode !== 200 || !res.tempFilePath) { release(res.tempFilePath); fail(); return; }
        this.setData({preview:res.tempFilePath});
      }, fail });
  },
  previewFailed() { this.setData({previewError:'图纸预览失效，点此重试'}); },
  showOriginal() {
    const url = [this.data.preview,this.data.styleImage,this.data.sampleURL][this.data.tab];
    if (this.current() && url) wx.previewImage({current:url,urls:[url]});
  },
  styleImageFailed() { this.setData({styleImage:''}); },
  selectTab(e) {
    const tab = Number(e.currentTarget.dataset.index);
    if (this.data.saving || this.data.tab === tab || ![0,1,2].includes(tab) || tab === 2 && !this.data.form.sample) return;
    if (this._tabStack[this._tabStack.length-1] === tab) this._tabStack.pop();
    else this._tabStack.push(this.data.tab);
    this.setData({tab, editingRoom:false, editingStyle:false, scrollTarget:''});
  },
  toggleRoomEditor() {
    if (this.data.saving) return;
    const editingRoom = !this.data.editingRoom;
    this.setData({editingRoom, scrollTarget:editingRoom ? 'room-editor' : ''});
  },
  toggleStyleEditor() {
    if (this.data.saving || this.data.form.style_locked) return;
    const editingStyle = !this.data.editingStyle;
    this.setData({editingStyle, scrollTarget:editingStyle ? 'style-editor' : ''});
  },
  showStyleField(e) {
    if (!this.current() || this.data.saving) return;
    const row = this.data.styleRows.find(r=>r.key===e.currentTarget.dataset.field);
    if (!row) return;
    if (row.key !== 'materials' && !this.data.form.style_locked) {
      this.setData({editingStyle:true, scrollTarget:'style-'+row.key});
      return;
    }
    const value = row.key === 'materials' ? this.data.materials : this.data.form.style[row.key];
    wx.showModal({title:row.label, content:value || '暂未指定', showCancel:false, confirmColor:'#744125'});
  },
  selectFloor(e) {
    const index = Number(e.currentTarget.dataset.index);
    if (this.data.index === index || !this.data.form.floors[index]) return;
    this.setData({index, roomIndex:0, editingRoom:false, scrollTarget:''});
    this.refresh(); this.loadPreview();
  },
  selectRoom(e) {
    this.setData({roomIndex:Number(e.currentTarget.dataset.index),editingRoom:false,scrollTarget:''});
    this.refresh();
  },
  editFloor(e) {
    const floor = this.data.form.floors[this.data.index];
    if (!floor.locked) { floor.name=e.detail.value; this.refresh(); }
  },
  editRoom(e) {
    const {index,field} = e.currentTarget.dataset;
    const room = this.data.form.floors[this.data.index].rooms[index];
    if (!room || room.locked || this.data.saving) return;
    if (field === 'name') room.name = e.detail.value;
    else if (coords.includes(field)) {
      if (!room.box) room.box = {};
      room.box[field] = e.detail.value === '' ? null : Number(e.detail.value);
    }
    this.refresh();
  },
  editStyle(e) {
    const {field}=e.currentTarget.dataset;
    if (this.data.form.style_locked || this.data.saving || !['name','lighting','description','furniture_language'].includes(field)) return;
    this.data.form.style[field]=e.detail.value;
    this.setData({form:this.data.form,error:''});
  },
  addRoom() {
    const {form,index}=this.data;
    if (!form.can_add || this.data.saving) return;
    const rooms=form.floors[index].rooms;
    rooms.push({id:'',name:'',box:{x:40,y:40,width:20,height:20},locked:false});
    this.setData({roomIndex:rooms.length-1, editingRoom:true, scrollTarget:'room-editor'});
    this.refresh();
  },
  async removeRoom(e) {
    const index=Number(e.currentTarget.dataset.index);
    const rooms=this.data.form.floors[this.data.index].rooms;
    if (!rooms[index] || rooms[index].locked || this.data.saving) return;
    if (rooms.length === 1 && this._requiredRooms[this.data.index]) {
      this.setData({error:'每个已识别楼层至少保留一个空间，可以直接改名或调整定位。'});
      return;
    }
    if (rooms[index].name && !await confirm('移除这个空间？','只从本次清单移除，原图纸保留。','移除')) return;
    if (!this.current()) return;
    rooms.splice(index,1);
    this.setData({roomIndex:Math.max(0,index-1),editingRoom:false,scrollTarget:''});
    this.refresh();
  },
  toggleSample() {
    const f=this.data.form;
    if (!f?.sample || !this.data.sampleURL || this.data.saving || !this.current()) return;
    f.accept_sample=f.accept_sample ? '' : f.sample;
    this.setData({form:f,error:''});
  },
  toggleUncertain() {
    const f=this.data.form;
    f.reviewed_uncertain=!f.reviewed_uncertain;
    this.setData({form:f,error:''});
  },
  sampleFailed() {
    const form = this.data.form;
    if (!form?.sample || !this.current()) return;
    form.accept_sample = '';
    this.setData({form, sampleURL:'', styleImage:'', error:'样图加载失败，请返回详情后重试。'});
  },
  editSample() {
    if (!this.current() || this.data.saving) return;
    const detail = detailPage(), task = this._task, id = this.data.form.sample;
    const cancel = id && detail?.getBookPresentation?.(task)?.rows.some(row=>row.artifactId===id)
      ? detail.queueSampleEdit?.(task,id) : null;
    wx.navigateBack({fail:()=>{cancel?.();this.goHome();}});
  },
  goHome() { wx.switchTab({url:'/pages/index/index'}); },
  leaveReview() { wx.navigateBack({fail:()=>this.goHome()}); },
  backToEdit() {
    if (this._tabStack.length) {
      this.setData({tab:this._tabStack.pop(), editingRoom:false, editingStyle:false, scrollTarget:''});
      return;
    }
    this.leaveReview();
  },
  async savePlan() {
    if (this.data.saving || !this.current()) return;
    const form=this.data.form;
    const warn=(error,tab)=>{
      if (this.data.tab !== tab) this._tabStack = [this.data.tab];
      this.setData({error,tab});
    };
    if (form.sample && (!this.data.sampleURL || form.accept_sample!==form.sample)) return warn('请先查看并确认样图，也可以返回详情修改。',2);
    if (form.uncertain?.length && !form.reviewed_uncertain) {
      this.setData({scrollTarget:'uncertain'});
      return warn('请核对待确认空间，并确认哪些需要出图。',0);
    }
    for (const [i,floor] of form.floors.entries()) {
      const ri=floor.rooms.findIndex(r=>!r.name.trim() || !validBox(r.box)
        || r.box.width * (floor.width || 1024) < 1200 || r.box.height * (floor.height || 1024) < 1200);
      if (!floor.name.trim() || ri>=0) {
        this.selectFloor({currentTarget:{dataset:{index:i}}});
        this.setData({roomIndex:Math.max(0,ri), editingRoom:true, scrollTarget:'room-editor'}); this.refresh();
        return warn('请补全名称，定位框需在原页内，宽高至少 12 像素。',0);
      }
    }
    this.setData({saving:true,error:''});
    try {
      const ok=await confirm('保存核对结果？','将按新清单重新报价。已完成的图片保留，本次保存不出图、不扣费。','确认保存');
      if (!ok || !this.current() || this.data.form !== form) return;
      if (form.sample && (!this.data.sampleURL || form.accept_sample !== form.sample)) return warn(this.data.error || '请重新查看并确认样图。',2);
      await api.reviewPlan(this._task,{ ...form, token:this._planToken });
      if (!this.current()) return;
      wx.showToast({title:'已核对，请确认费用',icon:'none'});
      wx.navigateBack();
    } catch(e) {
      if (this.current()) this.setData({error:e.statusCode===409 ? '清单已变化，请返回任务重新核对。' : e.message || '保存失败，请重试。'});
    } finally { if (this.current()) this.setData({saving:false}); }
  }
});
export {};
