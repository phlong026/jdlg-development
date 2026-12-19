'use strict';
const api=require('./tracking/api');
const {contentModerationMessage}=require('./content-moderation-message');
const {formatNoteTime}=require('./note-time');

const COMMENT_UNAVAILABLE='原评论已不可用，请刷新';
const noReply={commentReplyId:'',commentReplyName:''};
const data={
 interactionAvailable:false,interactionLoading:false,interactionError:'',comments:[],commentCount:null,
 commentThreads:false,commentRows:[],...noReply,
 likeCount:null,favoriteCount:null,liked:false,favorited:false,commentText:'',commentSubmitting:false,
 interactionBusy:false,likePending:false,favoritePending:false,commentCursor:'',commentHasMore:false,commentComposerOpen:false
};

function sessionToken(){return String(wx.getStorageSync('token')||'');}
function contentRef(page){
 const options=page.options||{};
 const id=String(options.content_id||''),version=Number(options.content_version);
 if(options.team_root_id!==undefined){
  const team=page.teamEntry;
  if(!team||!sessionToken()||team.root!==options.team_root_id||team.folder!==options.team_folder_id||team.id!==id||team.version!==version)return null;
  const api=require('./project-collections-api');
  return{path:api.teamItemPath(team.root,team.folder,id,version)+'/interactions',team:true};
 }
 if(!/^[A-Za-z0-9_-]{8,128}$/.test(id)||!Number.isInteger(version)||version<1)return null;
 return{path:'/contents/'+encodeURIComponent(id)+'/versions/'+version+'/interactions'};
}
function request(proof,suffix,method,body={}){
 const path=proof.path+suffix;
 // Only new comments wait for the server's 20s moderation scan.
 const timeout=method==='POST'&&suffix==='/comments'?30000:undefined;
 return proof.team?require('./project-collections-api').request(path,method,body,true,{},timeout):api.request(path,method,body,undefined,true,timeout);
}
// Older readers cannot distinguish replies from top-level comments.
function readInteractions(proof,limit,cursor=''){
 const suffix='?limit='+limit+'&comment_threads=1'+(cursor?'&cursor='+encodeURIComponent(cursor):'');
 return request(proof,suffix,'GET');
}
function capture(page){
 const ref=contentRef(page);if(!ref)return null;
 const token=sessionToken();
 return{...ref,token,identity:JSON.stringify([ref.path,token]),loadSequence:page.loadSequence,generation:page._noteInteractionGeneration||0};
}
function isCurrent(page,proof){
 const ref=contentRef(page);
 return !!proof&&page.pageVisible!==false&&page.data&&page.data.contentReady===true&&!!ref&&
  ref.path===proof.path&&sessionToken()===proof.token&&
  page.loadSequence===proof.loadSequence&&(page._noteInteractionGeneration||0)===proof.generation;
}
function usesLoadedIdentity(page,proof){return !page._noteInteractionLoadedKey||page._noteInteractionLoadedKey===proof.identity;}
function count(value){if(value===null||value===undefined||value==='')return null;const number=Number(value);return Number.isInteger(number)&&number>=0?number:null;}
function commentID(item){return String(item&&item.comment_id||'');}
function tappedID(event){return String(event&&event.currentTarget&&event.currentTarget.dataset&&event.currentTarget.dataset.commentId||commentID(event));}
function mergeComments(current,incoming){
 const result=[],seen=new Set();
 (current||[]).concat(incoming||[]).forEach(item=>{const id=commentID(item);if(!id||seen.has(id))return;seen.add(id);result.push(item);});
 return result;
}
function commentTime(item,today,yesterday){
 if(item.created_label)return item.created_label;
 const stamp=formatNoteTime(item.created_at);
 if(stamp.length<16)return stamp;
 const day=stamp.slice(0,10);
 if(day===today.slice(0,10)){
  const minutes=value=>Number(value.slice(11,13))*60+Number(value.slice(14,16));
  const elapsed=minutes(today)-minutes(stamp);
  if(elapsed<1)return '刚刚';
  return elapsed<60?elapsed+' 分钟前':Math.floor(elapsed/60)+' 小时前';
 }
 if(day===yesterday)return '昨天';
 return day.slice(0,4)===today.slice(0,4)?day.slice(5):day;
}

// Replies can cross a page boundary. Keep the flat list for cursors and writes;
// only indent rows whose parent is present, so deleting a parent hides no replies.
function groupComments(page,comments,commentThreads){
 if(!comments.length)return [];
 const now=new Date(),today=formatNoteTime(now);
 now.setDate(now.getDate()-1);
 const yesterday=formatNoteTime(now).slice(0,10);
 const rows=[],byID=new Map();
 for(const item of comments){
  const id=commentID(item);
  byID.set(id,{...item,created_label:commentTime(item,today,yesterday),
   replies:[],expanded:!!page._expandedThreads&&page._expandedThreads.has(id)});
 }
 for(const item of byID.values()){
  const parent=commentThreads&&byID.get(item.parent_id);
  if(parent&&!parent.parent_id)parent.replies.push(item);
  else rows.push(item);
 }
 return rows;
}
function commentView(page,comments,commentThreads=page.data.commentThreads){
 const patch={comments,commentThreads,commentRows:groupComments(page,comments,commentThreads)};
 if(page.data.commentReplyId&&(!commentThreads||!comments.some(item=>commentID(item)===page.data.commentReplyId))){
  Object.assign(patch,noReply,{commentComposerOpen:false});
 }
 return patch;
}

// Keep each setData call bounded even if all the loaded pages belong to one thread.
// A fresh first page fits in one update. For pagination, only send the added rows.
function setCommentData(page,patch){
 const batchSize=40;
 if(patch.comments.length<=batchSize){page.setData(patch);return;}
 const {comments,commentRows,...meta}=patch;
 const append=page.data.comments.every((item,i)=>item===comments[i])&&
  page.data.commentRows.every((row,i)=>row.comment_id===commentRows[i]?.comment_id);
 if(!append)page.setData({comments:[],commentRows:[]});
 const previous=page.data.commentRows.slice();
 let updates=meta,fields=0;
 function flush(){
  if(Object.keys(updates).length)page.setData(updates);
  updates={};fields=0;
 }
 function put(path,value){
  updates[path]=value;
  if(++fields===batchSize)flush();
 }
 for(let i=page.data.comments.length;i<comments.length;i++)put('comments['+i+']',comments[i]);
 commentRows.forEach((row,i)=>{
  const path='commentRows['+i+']';
  if(!previous[i])put(path,{...row,replies:[]});
  else if(previous[i].expanded!==row.expanded)put(path+'.expanded',row.expanded);
 });
 flush();
 // Assign children only after their root array exists in the view.
 commentRows.forEach((row,i)=>{
  for(let j=previous[i]?.replies.length||0;j<row.replies.length;j++){
   put('commentRows['+i+'].replies['+j+']',row.replies[j]);
  }
 });
 flush();
}
function visibleCommentPath(rows,id){
 for(let i=0;i<rows.length;i++){
  const path='commentRows['+i+']';
  if(commentID(rows[i])===id)return path;
  const reply=rows[i].replies.findIndex(item=>commentID(item)===id);
  if(reply>=0)return path+'.replies['+reply+']';
 }
 return '';
}
function errorStatus(error){return Number(error&&error.statusCode)||Number(error&&error.code)||0;}
async function teamAccessLost(page,proof,error){
 const current=()=>isCurrent(page,proof);
 return proof.team&&[401,403,404,410,428].includes(errorStatus(error))
  &&typeof page.handleGalleryMediaError==='function'&&await page.handleGalleryMediaError(error,current);
}
function requireSession(){
 if(sessionToken())return true;
 wx.navigateTo({url:'/pages/login/login'});return false;
}
function notifyFailure(message){if(wx.showToast)wx.showToast({title:message,icon:'none'});}
function clippedText(event){
 const value=String(event&&event.detail&&event.detail.value||'');
 return Array.from(value).slice(0,500).join('');
}

const methods={
 invalidateNoteInteractions(){
  this._noteInteractionGeneration=(this._noteInteractionGeneration||0)+1;
  this._noteInteractionLoadID=(this._noteInteractionLoadID||0)+1;
  this._noteInteractionActionID=(this._noteInteractionActionID||0)+1;
  this._noteInteractionCommentID=(this._noteInteractionCommentID||0)+1;
  const pendingReactions=this._noteReactionRequests||{};
  this._noteReactionRequests={};
  if(this.pageVisible===false||(this._noteInteractionLoadedKey&&this._noteInteractionLoadedKey!==capture(this)?.identity)){
   this._noteInteractionLoadedKey='';
   this._expandedThreads=new Set();
   this.setData({...data});
   return;
  }
  if(this.data&&(this.data.interactionLoading||this.data.interactionBusy||this.data.commentSubmitting||this.data.likePending||this.data.favoritePending)){
   this.setData({interactionLoading:false,interactionBusy:false,commentSubmitting:false,likePending:false,favoritePending:false,
    ...(pendingReactions.like && pendingReactions.like.previous),
    ...(pendingReactions.favorite && pendingReactions.favorite.previous)});
  }
 },
 async loadNoteInteractions(more=false){
  const proof=capture(this);
  if(!proof){
   if(this._noteInteractionLoadedKey)this.invalidateNoteInteractions();
   return;
  }
  if(!this.data||this.data.contentReady!==true||this.pageVisible===false)return;
  const changedIdentity=this._noteInteractionLoadedKey!==proof.identity;
  more=more===true&&!changedIdentity;
  if(!changedIdentity&&(this.data.interactionBusy||this.data.commentSubmitting||Object.keys(this._noteReactionRequests||{}).length))return;
  if(more&&(!this.data.commentHasMore||this.data.interactionLoading))return;
  const requestID=(this._noteInteractionLoadID||0)+1;this._noteInteractionLoadID=requestID;
  const cursor=more?String(this.data.commentCursor||''):'';
  if(changedIdentity){
   this._noteInteractionActionID=(this._noteInteractionActionID||0)+1;
   this._noteInteractionCommentID=(this._noteInteractionCommentID||0)+1;
   this._noteReactionRequests={};
   this._expandedThreads=new Set();
  }
  this.setData(changedIdentity?{...data,interactionLoading:true}:{interactionLoading:true,interactionError:''});
  try{
   const result=await readInteractions(proof,20,cursor);
   if(requestID!==this._noteInteractionLoadID||!isCurrent(this,proof))return;
   const nextCursor=String(result&&result.next_cursor||''),incoming=Array.isArray(result&&result.comments)?result.comments:[];
   this._noteInteractionLoadedKey=proof.identity;
   setCommentData(this,{
    interactionAvailable:true,interactionError:'',
    ...commentView(this,mergeComments(more?this.data.comments:[],incoming),result?.comment_threads===true),
    commentCount:count(result&&result.comment_count),likeCount:count(result&&result.like_count),favoriteCount:count(result&&result.favorite_count),
    liked:result&&result.liked===true,favorited:result&&result.favorited===true,
    commentCursor:nextCursor,commentHasMore:!!nextCursor
   });
  }catch(error){
   if(requestID!==this._noteInteractionLoadID)return;
   if(!isCurrent(this,proof)){
    // A public page may lose an expired session before wx delivers its 401.
    // Load the guest's snapshot only if the same note and page are still active.
    if(!proof.team&&errorStatus(error)===401&&proof.token&&isCurrent(this,{...proof,token:''})&&!this.managementPreview&&!this.data.workbenchPreview){
     return this.loadNoteInteractions();
    }
    return;
   }
   if(proof.team&&(await teamAccessLost(this,proof,error)||!isCurrent(this,proof)))return;
   if(errorStatus(error)===404){
    const {commentText,commentComposerOpen}=this.data;
    this.setData({...data,commentText,commentComposerOpen,interactionError:'互动功能暂不可用'});
   }else this.setData({interactionError:'互动加载失败，请重试'});
  }finally{
   if(requestID===this._noteInteractionLoadID)this.setData({interactionLoading:false});
  }
 },
 setCommentText(event){this.setData({commentText:clippedText(event)});},
 openCommentComposer(){
  if(!requireSession())return;
  const proof=capture(this);
  if(!isCurrent(this,proof)||!usesLoadedIdentity(this,proof)){notifyFailure('暂时无法评论，请刷新');return;}
  // Media loads first. Associate an early draft with this note and account before the deferred GET.
  this._noteInteractionLoadedKey=proof.identity;
  this.setData({commentComposerOpen:true,interactionError:this.data.interactionAvailable?'':this.data.interactionError});
 },
 closeCommentComposer(){if(this.data.commentSubmitting)return;this.setData({commentComposerOpen:false,...noReply});},
 cancelCommentReply(){if(!this.data.commentSubmitting)this.setData({...noReply});},
 replyToComment(event){
  if(!this.data.commentThreads||this.data.commentSubmitting||!requireSession())return;
  const proof=capture(this),id=tappedID(event);
  if(!isCurrent(this,proof)||!usesLoadedIdentity(this,proof))return;
  const target=this.data.comments.find(item=>commentID(item)===id);
  if(!target)return;
  this.setData({commentComposerOpen:true,commentReplyId:id,commentReplyName:target.author?.nickname||'微信用户',interactionError:''});
 },
 toggleCommentReplies(event){
  const id=tappedID(event),i=this.data.commentRows.findIndex(item=>commentID(item)===id);
  const row=this.data.commentRows[i];
  if(!row||!row.replies.length)return;
  const expanded=this._expandedThreads||(this._expandedThreads=new Set());
  if(row.expanded)expanded.delete(id);else expanded.add(id);
  this.setData({['commentRows['+i+'].expanded']:!row.expanded});
 },
 async submitNoteComment(){
  if(!requireSession())return;
  if(this.data.commentSubmitting||this.data.interactionBusy)return;
  const text=Array.from(String(this.data.commentText||'').trim()).slice(0,500).join('');
  if(!text){notifyFailure('请输入评论内容');return;}
  const proof=capture(this);if(!isCurrent(this,proof)||!usesLoadedIdentity(this,proof))return;
  // A write invalidates pending reads. Wait for the first cursor and counts before accepting one.
  if(!this.data.interactionAvailable){notifyFailure(this.data.interactionError||'评论加载中，请稍后发送');return;}
  const body={text},replyID=this.data.commentReplyId;
  if(replyID){
   const target=this.data.comments.find(item=>commentID(item)===replyID);
   if(!this.data.commentThreads||!target){notifyFailure(COMMENT_UNAVAILABLE);return;}
   body.parent_id=replyID;
   // The server flattens nested replies into the same thread after validating the target.
   if(target.parent_id){
    const prefix='回复 @'+this.data.commentReplyName+'：';
    body.text=prefix+text;
    if(Array.from(body.text).length>500){notifyFailure('回复最多输入'+(500-Array.from(prefix).length)+'字');return;}
   }
  }
  const requestID=(this._noteInteractionCommentID||0)+1;this._noteInteractionCommentID=requestID;
  this._noteInteractionLoadedKey=proof.identity;
  this._noteInteractionLoadID=(this._noteInteractionLoadID||0)+1;
  this.setData({commentSubmitting:true,interactionLoading:false,interactionError:''});
  try{
   const comment=await request(proof,'/comments','POST',body);
   if(requestID!==this._noteInteractionCommentID||!isCurrent(this,proof)||!commentID(comment))return;
   const knownCount=count(this.data.commentCount);
   if(comment.parent_id)(this._expandedThreads||(this._expandedThreads=new Set())).add(comment.parent_id);
   const previous=this.data.comments;
   const comments=this.data.commentThreads&&!comment.parent_id?mergeComments([comment],previous):mergeComments(previous,[comment]);
   setCommentData(this,{interactionAvailable:true,...commentView(this,comments),commentCount:knownCount===null?null:knownCount+(comments.length-previous.length),commentText:'',commentComposerOpen:false,...noReply});
  }catch(error){
   if(requestID!==this._noteInteractionCommentID||!isCurrent(this,proof))return;
   if(proof.team&&(await teamAccessLost(this,proof,error)||!isCurrent(this,proof)))return;
   const uncertain=error&&(error.networkError||[408,502,504].includes(errorStatus(error)));
   const message=replyID&&errorStatus(error)===404?COMMENT_UNAVAILABLE:
    uncertain?'评论结果未确认，请刷新核对':contentModerationMessage(errorStatus(error))||'评论发布失败，请重试';
   this.setData({interactionError:message});notifyFailure(message);
  }finally{
   if(requestID===this._noteInteractionCommentID)this.setData({commentSubmitting:false});
  }
 },
 async toggleCommentLike(event){
  if(!this.data.commentThreads||!requireSession())return;
  const proof=capture(this),id=tappedID(event);
  if(!isCurrent(this,proof)||!usesLoadedIdentity(this,proof))return;
  const target=this.data.comments.find(item=>commentID(item)===id);
  const requests=this._noteReactionRequests||(this._noteReactionRequests={}),key='comment:'+id;
  if(!target||requests[key])return;
  requests[key]=true;
  const current=()=>this._noteReactionRequests===requests&&isCurrent(this,proof);
  this._noteInteractionLoadID=(this._noteInteractionLoadID||0)+1;
  this.setData({interactionLoading:false,interactionError:''});
  try{
   const result=await request(proof,'/comments/'+encodeURIComponent(id)+'/like','POST',{active:!target.liked});
   if(!current())return;
   const likes=count(result?.count);
   if(typeof result?.active!=='boolean'||likes===null)throw Object.assign(new Error('互动响应无效'),{unknownOutcome:true});
   const index=this.data.comments.findIndex(item=>commentID(item)===id),row=visibleCommentPath(this.data.commentRows,id);
   if(index<0||!row)return;
   const flat='comments['+index+']';
   this.setData({[flat+'.liked']:result.active,[flat+'.like_count']:likes,[row+'.liked']:result.active,[row+'.like_count']:likes});
  }catch(error){
   if(!current())return;
   if(proof.team&&(await teamAccessLost(this,proof,error)||!current()))return;
   const uncertain=error&&(error.networkError||error.unknownOutcome||[408,502,504].includes(errorStatus(error)));
   const message=errorStatus(error)===404?COMMENT_UNAVAILABLE:
    uncertain?'点赞结果未确认，请刷新核对':'评论点赞失败，请重试';
   this.setData({interactionError:message});notifyFailure(message);
  }finally{
   delete requests[key];
  }
 },
 async toggleNoteLike(){return this._setNoteReaction('like','liked','likeCount');},
 async toggleNoteFavorite(){return this._setNoteReaction('favorite','favorited','favoriteCount');},
 async _setNoteReaction(resource,stateKey,countKey){
  if(!requireSession())return;
  const proof=capture(this);
  if(!proof||!this.data.interactionAvailable||!isCurrent(this,proof)||!usesLoadedIdentity(this,proof))return;
  const pendingKey=resource+'Pending',requests=this._noteReactionRequests||(this._noteReactionRequests={});
  if(requests[resource])return;

  const active=this.data[stateKey]!==true,previousCount=count(this.data[countKey]);
  const previous={[stateKey]:!active,[countKey]:previousCount};
  const action={previous};
  requests[resource]=action;
  const ownsRequest=()=>this._noteReactionRequests===requests&&requests[resource]===action;
  const current=()=>ownsRequest()&&isCurrent(this,proof);
  this._noteInteractionLoadedKey=proof.identity;
  this._noteInteractionLoadID=(this._noteInteractionLoadID||0)+1;
  this.setData({[pendingKey]:true,[stateKey]:active,[countKey]:previousCount===null?null:Math.max(0,previousCount+(active?1:-1)),interactionLoading:false,interactionError:''});
  try{
   const result=await request(proof,'/'+resource,'POST',{active});
   if(!current())return;
   const authoritativeCount=count(result&&result.count);
   if(typeof(result&&result.active)!=='boolean'||authoritativeCount===null)throw Object.assign(new Error('互动响应无效'),{unknownOutcome:true});
   this.setData({[stateKey]:result.active,[countKey]:authoritativeCount});
  }catch(error){
   if(!current())return;
   if(proof.team&&(await teamAccessLost(this,proof,error)||!current()))return;
   this.setData(previous);
   let message='操作失败，请重试';
   const uncertain=error&&(error.networkError||error.unknownOutcome||[408,502,504].includes(errorStatus(error)));
   if(uncertain){
    message='暂未确认，请刷新重试';
    // A response can be lost after commit. Refresh only this reaction so the other write can finish independently.
    try{
     const result=await readInteractions(proof,1);
     if(!current())return;
     const savedCount=count(result&&result[resource+'_count']),savedState=result&&result[stateKey];
     if(typeof savedState==='boolean'&&savedCount!==null){
      this.setData({[stateKey]:savedState,[countKey]:savedCount});
      if(savedState===active)return;
      message='操作失败，请重试';
     }
    }catch(_){
     // Keep the rolled-back display and surface that the server outcome is still unknown.
     if(!current())return;
    }
   }
   this.setData({interactionError:message});notifyFailure(message);
  }finally{
   if(ownsRequest()){
    delete requests[resource];
    this.setData({[pendingKey]:false});
   }
  }
 },
 async deleteNoteComment(event){
  if(!requireSession())return;
  const id=tappedID(event);
  if(!id||this.data.interactionBusy||this.data.commentSubmitting)return;
  const proof=capture(this);if(!isCurrent(this,proof)||!usesLoadedIdentity(this,proof))return;
  const requestID=(this._noteInteractionActionID||0)+1;this._noteInteractionActionID=requestID;
  this._noteInteractionLoadedKey=proof.identity;
  this._noteInteractionLoadID=(this._noteInteractionLoadID||0)+1;
  this.setData({interactionBusy:true,interactionLoading:false,interactionError:''});
  try{
   const result=await request(proof,'/comments/'+encodeURIComponent(id),'DELETE');
   if(requestID!==this._noteInteractionActionID||!isCurrent(this,proof)||!result||result.deleted!==true)return;
   const comments=this.data.comments.filter(item=>commentID(item)!==id).map(item=>item.parent_id===id?{...item,parent_id:''}:item);
   const knownCount=count(this.data.commentCount);
   setCommentData(this,{...commentView(this,comments),commentCount:knownCount===null?null:Math.max(0,knownCount-1)});
  }catch(error){
   if(requestID!==this._noteInteractionActionID||!isCurrent(this,proof))return;
   if(proof.team&&(await teamAccessLost(this,proof,error)||!isCurrent(this,proof)))return;
   this.setData({interactionError:'评论删除失败，请重试'});notifyFailure('评论删除失败，请重试');
  }finally{
   if(requestID===this._noteInteractionActionID)this.setData({interactionBusy:false});
  }
 }
};

module.exports={data,methods};
