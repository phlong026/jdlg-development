// @ts-nocheck
'use strict';

// Independent stage switch. The normal build never probes or shows these
// controls; a reviewed stage build still requires the verified server flag.
const STAGE_HISTORY = false;
const STALE_UNRESERVED = 40917;
const validSource = /^(art|att)_[0-9a-f]{32}$/;
let sequence = 0;
function requestID() {
  sequence = (sequence + 1) % 0x1000000;
  const rnd = () => Math.floor(Math.random() * 0x100000000).toString(16).padStart(8, '0');
  return Date.now().toString(16).padStart(12, '0') + sequence.toString(16).padStart(4, '0').slice(-4) + rnd() + rnd();
}
function safeName(value) {
  return typeof value === 'string' && value.trim() === value && value.length > 0 && Array.from(value).length <= 24
    && !/[\\/\u0000-\u001f\u007f]|(?:art|att|run|conv|agt)_[a-f0-9]{20,}|www\./i.test(value);
}
function firstSlots(review) {
  if (!review || review.slots.length < 1 || review.slots.length > 12) return null;
  let floor = '';
  const list = [];
  review.slots.forEach((slot, i) => {
    const name = (review.names[i] || '').trim() || (slot.type === 'floor_plan' ? '楼层 ' : '房间 ') + (i + 1);
    const image_id = slot.artifact_id || slot.attachment_id;
    if (!safeName(name) || !validSource.test(image_id || '')) return;
    const row = { slot_id: slot.slot_id, type: slot.type, name, image_id };
    if (slot.type === 'floor_plan') floor = slot.slot_id;
    else if (slot.type === 'room' && floor) row.floor_slot_id = floor;
    else return;
    list.push(row);
  });
  return list.length === review.slots.length ? list : null;
}
function describeSlots(list) {
  const floors = new Map();
  for (const slot of list) {
    if (slot.type === 'floor_plan') floors.set(slot.slot_id, {name:slot.name,rooms:[]});
    else {
      const floor = floors.get(slot.floor_slot_id);
      if (!floor) return '';
      floor.rooms.push(slot.name);
    }
  }
  return [...floors.values()].map(group => group.name + (group.rooms.length ? '：' + group.rooms.join('、') : '')).join('\n');
}
const initial = {
  versionEnabled: false, versionCanSave: false, versionOpen: false, versionBusy: false, versionRows: [], versionHasOlder: false,
  versionEditing: null, versionSources: [], versionNotice: '', versionPending: false, versionNeedLatest: false,
};
function materialVersionPanel(api, previewFiles, modal, enabled = STAGE_HISTORY) {
  const active = (page, epoch, cv) => enabled && page.current() && page._versionEpoch === epoch && page._conversationID === cv;
  const fmt = (error, edit) => error && error.statusCode === 409
    ? edit ? '已有更新或保存尚待确认，请先查看最新版本。' : '方案来源待核或权限已变化，暂不能查看 PDF。'
    : edit ? '尚未确认保存。可在本会话继续用同一请求重试。'
    : '暂时无法读取方案版本，请稍后再试。';
  const receive = (page, data, append) => {
    const rows = append ? page.data.versionRows.slice() : [];
    for (const row of data.versions) if (!rows.some(item => item.version === row.version)) {
      rows.push({version:row.version,date:row.created_at.slice(0,16).replace('T',' '),sourceHeld:!!(page._versionHeld && page._versionHeld.has(row.version))});
    }
    // A restricted success receipt is safe metadata, not a capability.
    // Retain it even if a lagging list response has not included it yet.
    const receipt=page._versionReceipt;
    if (receipt && !rows.some(row=>row.version===receipt.version)) {
      rows.push(receipt);
      rows.sort((a,b)=>b.version-a.version);
    }
    rows.sort((a,b)=>b.version-a.version);
    const staleBase=page._versionStaleBase;
    if (typeof staleBase==='number' && data.versions.some(row=>row.version>staleBase)) page._versionStaleBase=null;
    const prior = page._versionCursor || '';
    page._versionCursor = data.next_cursor || '';
    page.setData({versionEnabled:true,versionCanSave:data.can_save===true,versionRows:rows,
      versionHasOlder:!!page._versionCursor && page._versionCursor!==prior,versionNotice:'',versionNeedLatest:typeof page._versionStaleBase==='number'});
  };
  const holdVersion = (page, version) => {
    if (!page._versionHeld) page._versionHeld=new Set();
    page._versionHeld.add(version);
    page.setData({versionRows:page.data.versionRows.map(row=>row.version===version?{...row,sourceHeld:true}:row),versionEditing:null});
  };
  const submit = async page => {
    const pending = page._versionPending;
    if (!pending || !enabled || !page.current() || !page.data.versionCanSave || page.data.versionBusy
      || pending.conversation !== page._conversationID || !page.sameAccount(pending.actor)) return;
    const command=pending.command, epoch=page._versionEpoch, cv=page._conversationID;
    page.setData({versionBusy:true,versionNotice:'正在确认是否保存成功…'});
    try {
      const saved = await api.saveMaterialVersion(cv,command);
      if (!active(page,epoch,cv)) return;
      if (!saved || saved.version!==command.base_version+1) throw new Error('invalid saved version');
      const held=saved.source_status==='needs_review';
      if (held && (typeof saved.created_at!=='string' || saved.created_at.length>48 || !Array.isArray(saved.slots) || saved.slots.length!==0)) {
        throw new Error('invalid restricted version');
      }
      page._versionPending=null; page._versionCursor='';
      if (held) {
        holdVersion(page,saved.version);
        const receipt={version:saved.version,date:saved.created_at.slice(0,16).replace('T',' '),sourceHeld:true};
        page._versionReceipt=receipt;
        page.setData({versionRows:[receipt,...page.data.versionRows.filter(row=>row.version!==receipt.version)].sort((a,b)=>b.version-a.version)});
      }
      page.closeMaterials();
      page.setData({versionBusy:false,versionOpen:true,versionEditing:null,versionPending:false});
      await page.loadEarlierVersions(true);
      if (active(page,epoch,cv)) page.setData({versionNotice:held?'版本已存在，来源待核，暂不能查看。':'已保存版本 '+saved.version});
    } catch (error) {
      if (active(page,epoch,cv)) {
        const notReserved = error && error.statusCode===409 && error.code===STALE_UNRESERVED;
        if (notReserved) {
          page._versionPending=null;
          page._versionStaleBase=command.base_version;
          page.closeMaterials();
          page.setData({versionOpen:true,versionEditing:null,versionPending:false,versionNeedLatest:true,versionBusy:false});
          await page.loadEarlierVersions(true);
          if (active(page,epoch,cv)) page.setData({versionNotice:page.data.versionNeedLatest
            ? '本次修改未保存。请先读取最新版本。'
            : '本次修改未保存。请点“从最新版修改”，重新确认要修改的内容。'});
        } else {
          // A generic rejection may follow a prior reservation or an unknown
          // reply. It is not enough evidence to discard the original ID.
          page.setData({versionPending:true,versionOpen:true,versionNotice:fmt(error,true)});
          page.closeMaterials();
        }
      }
    } finally { if (active(page,epoch,cv)) page.setData({versionBusy:false}); }
  };
  const confirm = async (page,slots,changes,base) => {
    if (!enabled || !page.current() || !page.data.versionCanSave || page.data.versionBusy || page.data.versionNeedLatest || page._versionPending) return;
    const groupText = describeSlots(slots);
    if (!groupText) { page.setData({versionNotice:'请先核对楼层及对应房间。'}); return; }
    const epoch=page._versionEpoch, cv=page._conversationID;
    page.setData({versionBusy:true});
    let ok=false;
    try { ok=await modal({
      title:base ? '保存为新版本' : '保存方案版本',
      content:groupText+'\n仅本人可见。保存已选图片与名称，不带原始文案、不扣费、不分享。',
      confirmText:'确认保存',
    }); } finally { if (active(page,epoch,cv)) page.setData({versionBusy:false}); }
    if (!ok || !active(page,epoch,cv) || !page.data.versionCanSave) return;
    const body={save:true,request_id:requestID(),base_version:base};
    if (base) body.changes=changes; else body.slots=slots;
    page._versionPending={command:body,actor:page._identity,conversation:cv};
    await submit(page);
  };
  return {
    async probeMaterialVersions() {
      if (!enabled || !this.current() || !this._conversationID || this._versionProbed) return;
      this._versionProbed=true; this._versionEpoch=(this._versionEpoch||0)+1;
      const epoch=this._versionEpoch,cv=this._conversationID;
      if (this._versionPending && (this._versionPending.conversation!==cv || !this.sameAccount(this._versionPending.actor))) {
        this._versionPending=null; this.setData({versionPending:false});
      }
      try { const data=await api.listMaterialVersions(cv); if (active(this,epoch,cv)) receive(this,data,false); }
      catch (_) { if (active(this,epoch,cv)) this.setData({versionEnabled:false,versionCanSave:false}); }
    },
    resetMaterialVersions() {
      if (!enabled) return;
      this._versionEpoch=(this._versionEpoch||0)+1;this._versionProbed=false;this._versionCursor='';this._versionHeld=null;this._versionReceipt=null;this._versionStaleBase=null;
      // A short background/resume on this same page may keep the exact
      // idempotency command, but never saves it to disk or sends on resume.
      const held=this._versionPending;
      if (!held || this._destroyed || this._conversationID!==held.conversation || !this.sameAccount(held.actor)) this._versionPending=null;
      this.setData({...initial,versionPending:!!this._versionPending});
    },
    openMaterialVersions() {
      if (!enabled || !this.current() || !this.data.versionEnabled) return;
      this.setData({versionOpen:true,...(this._versionPending ? {versionNotice:"上次保存尚待确认。可用同一请求手动确认，不会再次创建版本。"}:{})});
    },
    closeMaterialVersions() {
      if (!enabled || this.data.versionBusy) return;
      this.setData({versionOpen:false,versionEditing:null});
    },
    async loadEarlierVersions(reset=false) {
      if (!enabled || !this.current() || !this.data.versionOpen || this.data.versionBusy || (!reset && !this.data.versionHasOlder)) return;
      const epoch=this._versionEpoch,cv=this._conversationID;
      this.setData({versionBusy:true});
      try { const data=await api.listMaterialVersions(cv,reset ? '' : this._versionCursor); if (active(this,epoch,cv)) receive(this,data,!reset); }
      catch (e) { if (active(this,epoch,cv)) this.setData({versionNotice:fmt(e,false)}); }
      finally { if (active(this,epoch,cv)) this.setData({versionBusy:false}); }
    },
    moreMaterialVersions() { return this.loadEarlierVersions(); },
    refreshMaterialVersions() { return this.loadEarlierVersions(true); },
    async readMaterialVersion(e) {
      if (!enabled || !this.current() || !this.data.versionOpen || this.data.versionBusy) return;
      const epoch=this._versionEpoch,cv=this._conversationID,actor=this._identity;
      const version=Number(e.currentTarget.dataset.version);
      if (!this.data.versionRows.some(item=>item.version===version && !item.sourceHeld)) return;
      this.setData({versionBusy:true,versionNotice:''});
      let lease;
      try {
        const bytes=await api.getMaterialVersionPDF(cv,version);
        if (!active(this,epoch,cv)) return;
        this.releasePreview();
        lease=this._materialFile=previewFiles.reserve();
        await lease.open(bytes,()=>active(this,epoch,cv));
        if (!this.sameAccount(actor) && this._materialFile===lease) this.releasePreview();
      } catch (e) {
        if (lease && this._materialFile===lease) this.releasePreview();
        if (active(this,epoch,cv)) {
          if (e && e.statusCode===409) holdVersion(this,version);
          this.setData({versionNotice:fmt(e,false)});
        }
      } finally { if (active(this,epoch,cv)) this.setData({versionBusy:false}); }
    },
    saveReviewedMaterialVersion() {
      if (!enabled || !this.data.materialOpen || this.data.materialBusy || this.data.versionRows.length || this._versionPending) return;
      const rows=firstSlots(this._materialReview);
      if (!rows) { this.setData({materialNotice:'先核对图片，并把每个房间列在所属楼层下面。'}); return; }
      return confirm(this,rows,[],0);
    },
    retryMaterialVersionSave() { return submit(this); },
    async editLatestMaterialVersion() {
      if (!enabled || !this.current() || !this.data.versionOpen || !this.data.versionCanSave || this.data.versionBusy || this.data.versionNeedLatest || this._versionPending) return;
      const latest=this.data.versionRows[0];
      if (!latest || latest.sourceHeld) return;
      const epoch=this._versionEpoch,cv=this._conversationID;
      this.setData({versionBusy:true,versionNotice:''});
      try {
        const current=await api.getMaterialVersion(cv,latest.version);
        if (!active(this,epoch,cv)) return;
        if (current.source_status==='needs_review') {holdVersion(this,latest.version);this.setData({versionNotice:'版本仍保留，来源待核，暂不能显示图片或编辑。'});return;}
        const sources=[{id:'',label:'保留原图'}], loaded=new Set();
        const add=(id,label)=>{
          if (validSource.test(id||'') && !loaded.has(id)) {
            loaded.add(id);sources.push({id,label:String(label||'任务图片').replace(/https?:\/\/\S+/gi,'').slice(0,36)});
          }
        };
        (this.data.attachments||[]).filter(a=>a.file_kind==='image').forEach(a=>add(a.attachment_id,a.file_name));
        (this.data.artifacts||[]).forEach(a=>add(a.artifact_id,a.title));
        this.setData({versionSources:sources,versionEditing:{version:current.version,slots:current.slots.map(s=>({...s,originalName:s.name,replacement:0}))}});
      } catch (e) { if (active(this,epoch,cv)) this.setData({versionNotice:fmt(e,false)}); }
      finally { if (active(this,epoch,cv)) this.setData({versionBusy:false}); }
    },
    editMaterialVersionSlot(e) {
      if (!enabled || !this.current() || this.data.versionBusy || this._versionPending || !this.data.versionEditing) return;
      const {id,field}=e.currentTarget.dataset;
      const value=field==='replacement' ? Number(e.detail.value) : String(e.detail.value||'');
      if (field!=='name' && (field!=='replacement' || !Number.isSafeInteger(value) || !this.data.versionSources[value])) return;
      const edit=this.data.versionEditing;
      this.setData({versionEditing:{version:edit.version,slots:edit.slots.map(s=>s.slot_id===id ? {...s,[field]:value} : s)}});
    },
    async saveEditedMaterialVersion() {
      const edit=this.data.versionEditing;
      if (!enabled || !edit || !this.data.versionCanSave) return;
      const changes=[],slots=[];
      for (const s of edit.slots) {
        const name=s.name.trim(), source=this.data.versionSources[s.replacement];
        if (!safeName(name) || !source) { this.setData({versionNotice:'请检查房间及楼层的名称和图片。'}); return; }
        const patch={slot_id:s.slot_id};
        if (name!==s.originalName) patch.name=name;
        if (source.id && source.id!==s.image_id) patch.image_id=source.id;
        if (Object.keys(patch).length>1) changes.push(patch);
        slots.push({...s,name});
      }
      if (changes.length) return confirm(this,slots,changes,edit.version);
      this.setData({versionNotice:'尚未修改名称或选用其他图片。'});
    },
  };
}
module.exports={materialVersionPanel,initial};

export {};
