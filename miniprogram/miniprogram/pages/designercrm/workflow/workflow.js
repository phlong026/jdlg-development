'use strict';
const api = require('../api');
const { localTime, stages } = require('../presentation');
const titles={pool:'本机构公海',requests:'我的申请',approvals:'业务审批',deal:'申请成交',archive:'申请归档'};
const kinds={report:'共号核实',archive:'归档申请',deal:'成交申请'};
const statuses={pending:'待核实',approved:'已批准',rejected:'已驳回',cancelled:'已撤销',revoked:'已撤回'};
const initial={ready:false,rows:[],selected:null,more:false,total:0,error:'',saving:false,failed:false,
  reason:'',proofName:'',preview:'',customerName:'',status:'',busy:false};
const idOK=id=>typeof id==='string' && id && id.length<=128 && !/[/\\%;?#\r\n]/.test(id) && id!=='.' && id!=='..';
const data=e=>e.currentTarget.dataset;
const sheet = (title,content,confirmColor) => new Promise(resolve=>wx.showModal({
  title,content,confirmText:'确认',confirmColor,cancelColor:'#5f564e',success:r=>resolve(r.confirm),fail:()=>resolve(false)
}));
const MAX_FILE=2*1024*1024;
// 只保留本模块已释放的路径。删除中不重复发起，失败的路径在下一次清理时仍可重试。
const retiredProofs = new Map();
const MAX_RETIRED_PROOFS = 3;
let proofSequence = 0;
function discardProof(filePath, retry=true) {
  if(retiredProofs.get(filePath)) return;
  retiredProofs.set(filePath,true);
  const done=()=>retiredProofs.delete(filePath);
  const failed=err=>{
    const message=String(err?.errMsg || '').toLowerCase();
    if(message.includes('no such file') || message.includes('enoent') || message.includes('file not found')) return done();
    retiredProofs.set(filePath,false);
    if(retry) discardProof(filePath,false);
    else console.warn('临时凭证暂未清理');
  };
  try { wx.getFileSystemManager().unlink({filePath,success:done,fail:failed}); }
  catch(err) { failed(err); }
}
function item(row, view) {
  return {id:String(row.id),kind:row.kind,label:kinds[row.kind],stage:stages[row.stage],status:row.status,
    statusText:statuses[row.status] || '待核对',time:localTime(view==='pool' ? row.poolAt : row.createdAt),
    files:Array.isArray(row.attachmentIds)?row.attachmentIds.filter(idOK):[],version:row.version,number:row.kind==='report' ? '' : row.customerNumber};
}

// 分组只反映当前已读回的页面，去重后再计数，保留组内原顺序。
function requestRows(rows, more) {
  const open=[], closed=[];
  for (const row of rows) {
    const done=['approved','rejected','cancelled','revoked'].includes(row.status);
    (done ? closed : open).push(row);
  }
  const group=(items,label)=>items.map((row,i)=>({...row,
    groupTitle:i===0 ? label + ' · ' + (more?'已加载 ':'') + items.length + ' 项' : ''}));
  return group(open,'进行中').concat(group(closed,'已处理'));
}

Page({
  data:{...initial,view:'requests',loading:true},
  onLoad(options={}) {
    const view=Object.prototype.hasOwnProperty.call(titles,options.view)?options.view:'requests';
    this._id=idOK(options.id)?options.id:'';
    this.setData({view});
    wx.setNavigationBarTitle({title:titles[view]});
  },
  onShow() {
    wx.hideShareMenu();this._visible=true;
    const token=wx.getStorageSync('token');
    if (this._token && this._token!==token) {this._id='';this._pendingFile=null;this._draft=null;}
    this._token=token;
    return this.load(true);
  },
  // The profile gate may unload and reinitialize this same visible page on
  // account changes. Its wrapped onHide must only run for actual hides.
  onHide() { this.clearVisibleState(); },
  clearVisibleState() {
    this._visible=false;this._epoch++;
    if(this.data.saving) this._uncertain=true;
    if(this.data.preview) this.cleanProof();
    if(!this._picking) {this._pendingFile=null;this._draft=null;this._proof=null;}
    this.setData({...initial,loading:true});
  },
  onUnload() { this.clearVisibleState();this.cleanProof(); },
  current(epoch=this._epoch) { return this._visible && this._epoch===epoch && this._token && this._token===wx.getStorageSync('token'); },
  onPullDownRefresh() { return this.reload().finally(()=>wx.stopPullDownRefresh()); },
  reload() { if(this.data.saving) return Promise.resolve();return this.load(true); },
  onReachBottom() { if(this.data.more && !this.data.selected && !this.data.loading && !this.data.saving) return this.load(false); },
  async load(reset) {
    const epoch=this._epoch=(this._epoch || 0)+1;
    const {view}=this.data;
    if(reset) { this.cleanProof();this.setData({...initial,loading:true}); }
    else this.setData({loading:true});
    if(!this.current(epoch)) {this.setData({error:'请重新登录',loading:false});return;}
    try {
      const approvals=view==='approvals';
      const access=await (approvals?api.teamAccess():api.access());
      if(!this.current(epoch)) return;
      if(access?.allowed!==true || (approvals && !(Array.isArray(access.permissions)&&access.permissions.includes('approve')))) {
        throw Error('当前账号没有此项办理权限');
      }
      this._grant=access.version;
      if(view==='deal' || view==='archive') {
        if(!this._id) throw Error('请从个人档案重新提交');
        const detail=await api.detail(this._id);
        if(!this.current(epoch)) return;
        const c=detail.customer;
        if(c?.id!==this._id || !['new','following','paused'].includes(c.stage)) throw Error('归属或状态已变化，请返回核对');
        const draft=this._draft;
        const keep=draft && draft.version===c.version;
        this._version=c.version; this._proof=keep?draft.proof:null;
        this.setData({loading:false,ready:true,reason:keep?draft.reason:'',proofName:this._proof?.name || '',customerName:c.name,
          failed:!!this._uncertain, error:this._uncertain?'结果未确认，请先核对我的申请':'',busy:false});
        if(this._pendingFile && keep) this.upload(this._pendingFile);
        this._draft=this._pendingFile=null;
        return;
      }
      const page=reset?1:this._page+1;
      const result=await api[view]({page,size:20},this._grant);
      if(!this.current(epoch)) return;
      if (!Array.isArray(result.content) || !Number.isSafeInteger(result.totalElements)) throw Error('没有取得完整数据，请刷新');
      const rows=(reset?[]:this.data.rows).concat(result.content.map(row=>item(row,view)));
      const unique=Array.from(new Map(rows.map(x=>[x.id,x])).values());
      const more=result.content.length>0 && page*20<result.totalElements;
      this._page=page;
      this.setData({loading:false,ready:true,rows:view==='requests'?requestRows(unique,more):unique,
        more,total:result.totalElements,
        status:this._uncertain?'上次操作结果未确认，请核对最新记录':''});
      this._uncertain=false;
    } catch(e) {
      if(!this.current(epoch)) return;
      this._draft=this._pendingFile=this._proof=null;
      this.setData({...initial,loading:false,error:e.message || '暂时无法加载'});
    }
  },
  editReason(e) { if(this.available()) this.setData({reason:e.detail.value}); },
  available() { return this.current() && this.data.ready && !this.data.saving && !this.data.busy && !this.data.failed && !this.data.loading; },
  async send(title,body,action,confirmColor='#744125') {
    if(!this.available()) return;
    const epoch=this._epoch;
    this.setData({busy:true,error:''});
    const confirmed=await sheet(title,body,confirmColor);
    if(!this.current(epoch)) return;
    this.setData({busy:false});
    if (!confirmed || !this.available()) return;
    this.setData({saving:true});
    try {
      const result=await action();
      if(!this.current(epoch)) return;
      if(!result?.id) throw Error('结果未确认');
      this.setData({saving:false});
      if(['deal','archive'].includes(this.data.view)) {
        this.setData({...initial,status:'已提交申请 #'+result.id+'，可在我的申请查看处理进度'});
        return;
      }
      await this.load(true);
      if(this.current() && this.data.ready) wx.showToast({title:'操作已完成',icon:'success'});
    } catch(e) {
      if(!this.current(epoch)) return;
      if([401,403,404].includes(e.statusCode)) {this.setData({...initial,error:'权限或归属已变化，请返回核对'});return;}
      const invalid=[400,422].includes(e.statusCode);
      this.setData({saving:false,failed:!invalid,error:invalid ? e.message || '请核对后再提交'
        : e.statusCode===409?'状态已变化，请刷新核实后再操作':'提交结果未确认，先核对记录，请勿重复操作'});
      if(!invalid && e.statusCode!==409) this._uncertain=true;
    }
  },
  claim(e) {
    const row=this.data.rows.find(r=>r.id===data(e).id);
    if(!row || this.data.view!=='pool' || !Number.isSafeInteger(row.version)) return;
    return this.send('认领客户','确认认领 '+(row.number || '此客户')+'？认领后由你负责跟进。',()=>api.claim(row.id,row.version));
  },
  selectCase(e) {
    if(this.data.view!=='approvals' || !this.available()) return;
    const row=this.data.rows.find(r=>r.id===String(data(e).id));
    if(row?.status==='pending') {
      this.cleanProof();
      this.setData({selected:row,preview:'',reason:'',error:''});
    }
  },
  cancelCase() {
    if(!this.available() && !(this.current() && this._openingProof===this._epoch)) return;
    this._epoch++;
    this.cleanProof();
    this.setData({selected:null,preview:'',busy:false,reason:'',error:''});
  },
  decide(e) {
    const {selected:r,reason,view}=this.data, decision=data(e).decision;
    if(!this.available() || view!=='approvals' || !r || !Number.isSafeInteger(r.version) || !['approve','reject'].includes(decision)) return;
    this.cleanProof();
    const approve=decision==='approve';
    if(approve && r.kind==='deal' && !r.files.length) return this.setData({error:'缺少成交凭证，请驳回后补齐'});
    if(!reason.trim()) return this.setData({error:'请填写审批意见'});
    return this.send('确认'+(approve?'批准':'驳回'),r.label+' #'+r.id,()=>api.decision(r.id,{version:r.version,approve,reason:reason.trim()},this._grant),
      approve?'#744125':'#963729');
  },
  submit() {
    const {view,reason}=this.data;
    if(!this._id || !['deal','archive'].includes(view)) return;
    if(!reason.trim()) return this.setData({error:'请填写申请说明'});
    if(view==='deal' && !this._proof) return this.setData({error:'请先上传成交凭证'});
    const body={kind:view,content:reason.trim(),attachmentIds:this._proof?[this._proof.id]:[]};
    return this.send(titles[view],'确认提交 '+this.data.customerName+' 的申请？',()=>api.newRequest(this._id,body));
  },
  myRequests() { if(this.current()) wx.redirectTo({url:'/pages/designercrm/workflow/workflow?view=requests'}); },
  chooseProof() {
    if(!this.available() || !this._id) return;
    this._picking=true;
    this._draft={version:this._version,reason:this.data.reason,proof:this._proof};
    const account=this._token;
    wx.chooseMessageFile({count:1,type:'file',extension:['png','jpg','jpeg','pdf'],
      success:res=>{
        const file=res.tempFiles[0];
        if(!file || account!==wx.getStorageSync('token')) return;
        if(this.available()) this.upload(file);else this._pendingFile=file;
      },complete:()=>{this._picking=false;}});
  },
  async upload(file) {
    if(!this.available()) return;
    if(!file.size || file.size>MAX_FILE || !/\.(jpg|jpeg|png|pdf)$/i.test(file.name)) return this.setData({error:'请选择 2 MB 以内的 JPG、PNG 或 PDF'});
    const epoch=this._epoch;
    this.setData({busy:true,error:''});
    try {
      const raw=await new Promise((resolve,reject)=>wx.getFileSystemManager().readFile({
        filePath:file.path,encoding:'base64',success:r=>resolve(r.data),fail:reject}));
      if(!this.current(epoch)) return;
      const proof=await api.uploadProof(this._id,file.name,raw);
      if(!this.current(epoch)) return;
      if(!idOK(proof?.id)) throw Error('凭证保存结果未确认');
      this._proof={id:proof.id,name:file.name};
      this.setData({proofName:file.name,busy:false});
    } catch(e) {
      if(!this.current(epoch)) return;
      if([401,403,404].includes(e.statusCode)) this.setData({...initial,error:'权限已变化，请重新核实'});
      else this.setData({busy:false,error:e.message || '凭证上传失败，请核对'});
    }
  },
  cleanProof() {
    if(this._localFile) {
      retiredProofs.set(this._localFile,false);
      this._localFile=null;
    }
    for(const [filePath,removing] of retiredProofs) if(!removing) discardProof(filePath);
  },
  closeProof() { this.cleanProof();this.setData({preview:''}); },
  previewFailed() { this.closeProof();this.setData({error:'无法预览该凭证'}); },
  async openProof(e) {
    const {selected:r}=this.data, file=data(e).id;
    if(!this.available() || this.data.preview || !r?.files.includes(file)) return;
    const epoch=this._epoch;
    this.cleanProof();
    this._openingProof=epoch;
    let filePath;
    this.setData({busy:true,error:''});
    try {
      const proof=await api.proof(r.id,file,this._grant);
      if(!this.current(epoch)) return;
      const ext={'application/pdf':'pdf','image/jpeg':'jpg','image/png':'png'}[proof.mime];
      if(!ext || !proof.data || proof.data.length>Math.ceil(MAX_FILE/3)*4) throw Error('不支持该凭证格式');
      if(retiredProofs.size>=MAX_RETIRED_PROOFS) throw Error('临时凭证尚未清理，请稍后重试');
      filePath=wx.env.USER_DATA_PATH+'/crm-proof-'+Date.now()+'-'+(++proofSequence)+'.'+ext;
      const fs=wx.getFileSystemManager();
      await new Promise((resolve,reject)=>fs.writeFile({filePath,data:proof.data,encoding:'base64',success:resolve,fail:reject}));
      if (!this.current(epoch)) {
        discardProof(filePath);
        return;
      }
      this._localFile=filePath;
      this.setData({busy:false,preview:ext==='pdf'?'':filePath});
      // 系统阅读器打开时页面可能隐藏，等返回或申请结束再释放。
      if(ext==='pdf') wx.openDocument({filePath,showMenu:false,fail:()=>{
        if(this._localFile!==filePath) return;
        if(this.current(epoch)) this.previewFailed();
        else this.cleanProof();
      }});
    } catch(e) {
      if(filePath) {
        if(this._localFile===filePath) this._localFile=null;
        discardProof(filePath);
      }
      if(!this.current(epoch)) return;
      if([401,403,404].includes(e.statusCode)) this.setData({...initial,error:'审批权限或申请状态已变化，请重新核实'});
      else this.setData({busy:false,error:filePath?'无法预览该凭证':e.message || '暂时无法查看凭证'});
    } finally {
      if(this._openingProof===epoch) this._openingProof=null;
    }
  },
});
