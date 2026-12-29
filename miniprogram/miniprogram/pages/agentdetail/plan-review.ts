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
  return new Promise(resolve => wx.showModal({ title, content, confirmText, confirmColor: '#8b532e',
    success: result => resolve(result.confirm), fail: () => resolve(false) }));
}
Page({
  data: { loading: true, error: '', tab: 0, index: 0, roomIndex: 0, preview: '', previewError: '',
    form: null, sampleURL: '', saving: false, fields: [{key:'x',label:'左侧'},{key:'y',label:'顶部'},{key:'width',label:'宽度'},{key:'height',label:'高度'}] },
  current() {
    const now = account();
    return !!now && !this._gone && this._account?.id === now.id && this._account.token === now.token;
  },
  onLoad(options) {
    this._gone = false;
    this._account = account();
    this._task = options.task;
    this._serial = 0;
    return this.reload();
  },
  onShow() {
    if (this._account && !this.current()) {
      this.onUnload();
      this.setData({ form:null, floor:null, room:null, sampleURL:'', preview:'', error:'账号已变化，请返回任务重新打开。' });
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
      let sampleURL = '';
      if (form.sample) {
        const snap = await api.getRun(this._task);
        if (!this.current()) return;
        const item = snap.design_progress?.items?.find(i => i.artifact?.artifact_id === form.sample);
        if (snap.design_progress?.batch_token !== form.token || !item?.artifact?.preview_url?.startsWith('https://')) {
          throw new Error('样图暂不可用，请刷新后再确认。');
        }
        sampleURL = item.artifact.preview_url;
      }
      this._planToken = form.token;
      delete form.token;
      this._requiredRooms = form.floors.map(f => f.rooms.length > 0);
      this.setData({ loading:false, form, sampleURL, index:0, roomIndex:0, tab:sampleURL ? 1 : 0,
        materials:(form.style.materials || []).join('、'), palette:(form.style.palette || []).map(c=>c.name).join('、') });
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
    const url = this.data.tab === 1 ? this.data.sampleURL : this.data.preview;
    if (this.current() && url) wx.previewImage({current:url,urls:[url]});
  },
  selectTab(e) { this.setData({tab:Number(e.currentTarget.dataset.index)}); },
  selectFloor(e) {
    const index = Number(e.currentTarget.dataset.index);
    if (this.data.index === index || !this.data.form.floors[index]) return;
    this.setData({index, roomIndex:0});
    this.refresh(); this.loadPreview();
  },
  selectRoom(e) { this.setData({roomIndex:Number(e.currentTarget.dataset.index)}); this.refresh(); },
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
    this.setData({roomIndex:rooms.length-1});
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
    this.setData({roomIndex:Math.max(0,index-1)});
    this.refresh();
  },
  toggleSample() {
    const f=this.data.form;
    f.accept_sample=f.accept_sample ? '' : f.sample;
    this.setData({form:f,error:''});
  },
  toggleUncertain() {
    const f=this.data.form;
    f.reviewed_uncertain=!f.reviewed_uncertain;
    this.setData({form:f,error:''});
  },
  sampleFailed() {
    if (this.data.form.sample) this.setData({sampleURL:'', error:'样图加载失败，请返回详情后重试。'});
  },
  goHome() { wx.switchTab({url:'/pages/index/index'}); },
  backToEdit() { wx.navigateBack({fail:()=>this.goHome()}); },
  async savePlan() {
    if (this.data.saving || !this.current()) return;
    const form=this.data.form;
    const warn=(error,tab)=>this.setData({error,tab});
    if (form.sample && (!this.data.sampleURL || form.accept_sample!==form.sample)) return warn('请先查看并确认样图，也可以返回详情修改。',1);
    if (form.uncertain?.length && !form.reviewed_uncertain) return warn('请核对待确认空间，并确认哪些需要出图。',0);
    for (const [i,floor] of form.floors.entries()) {
      const ri=floor.rooms.findIndex(r=>!r.name.trim() || !validBox(r.box)
        || r.box.width * (floor.width || 1024) < 1200 || r.box.height * (floor.height || 1024) < 1200);
      if (!floor.name.trim() || ri>=0) {
        this.selectFloor({currentTarget:{dataset:{index:i}}});
        this.setData({roomIndex:Math.max(0,ri)}); this.refresh();
        return warn('请补全名称，定位框需在原页内，宽高至少 12 像素。',0);
      }
    }
    this.setData({saving:true,error:''});
    try {
      const ok=await confirm('保存核对结果？','将按新清单重新报价。已完成的图片保留，本次保存不出图、不扣费。','确认保存');
      if (!ok || !this.current()) return;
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
