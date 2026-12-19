'use strict';
const test=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
const source=fs.readFileSync(path.join(__dirname,'../miniprogram/utils/note-interactions.js'),'utf8');
function deferred(){let resolve,reject;const promise=new Promise((yes,no)=>{resolve=yes;reject=no;});return{promise,resolve,reject};}
function runtime(token='account-a',clock=Date){
 const storage={token},requests=[],navigations=[],toasts=[];
 const api={request:(suffix,method,body,credential,authenticated,timeout)=>{const pending=deferred();requests.push({suffix,method,body,credential,authenticated,timeout,pending});return pending.promise;}};
 const wx={getStorageSync:key=>storage[key],navigateTo:value=>navigations.push(value),showToast:value=>toasts.push(value)};
 const teamApi={
  teamItemPath:(root,folder,id,version)=>'/api/v1/miniprogram/workbench/project-collections/'+root+'/team/folders/'+folder+'/items/'+id+'/versions/'+version,
  request:(path,method,body,authenticated,headers,timeout)=>api.request(path,method,body,'team',true,timeout),
 };
 const sandbox={module:{exports:{}},require:name=>{if(name==='./project-collections-api')return teamApi;if(name==='./note-time')return require('../miniprogram/utils/note-time');if(name==='./content-moderation-message')return require('../miniprogram/utils/content-moderation-message');assert.equal(name,'./tracking/api');return api;},wx,Promise,Error,Object,String,Number,Array,Boolean,Math,Date:clock,encodeURIComponent};
 vm.runInNewContext(source,sandbox,{filename:'note-interactions.js'});
 const mixin=sandbox.module.exports;
 const page={...mixin.methods,options:{content_id:'content_one',content_version:2},loadSequence:7,pageVisible:true,data:{...mixin.data,contentReady:true},setData(value){
  for(const [key,next] of Object.entries(value)){
   const parts=key.split('[').join('.').split(']').join('').split('.');
   const field=parts.pop();
   parts.reduce((target,part)=>target[part],this.data)[field]=next;
  }
 }};
 return{page,storage,requests,navigations,toasts,ok(index,data){requests[index].pending.resolve(data);},fail(index,statusCode=503){requests[index].pending.reject(Object.assign(new Error('failed'),{statusCode}));}};
}
const first={comment_id:'comment-one',text:'第一条',created_at:'2026-11-09T10:00:00Z',mine:false,author:{nickname:'访客'}};

test('loads the published fixed-version interaction snapshot with authenticated signing enabled',async()=>{
 const t=runtime();const loading=t.page.loadNoteInteractions();assert.equal(t.requests.length,1);assert.equal(t.requests[0].suffix,'/contents/content_one/versions/2/interactions?limit=20&comment_threads=1');assert.equal(t.requests[0].method,'GET');assert.equal(t.requests[0].authenticated,true);
 t.ok(0,{like_count:3,favorite_count:2,comment_count:1,liked:true,favorited:false,comments:[first],next_cursor:'next-page'});await loading;
 assert.equal(t.page.data.interactionAvailable,true);assert.equal(t.page.data.likeCount,3);assert.equal(t.page.data.comments[0].comment_id,'comment-one');assert.equal(t.page.data.commentCursor,'next-page');assert.equal(t.page.data.commentHasMore,true);
});

test('a WXML tap event starts a fresh load instead of being mistaken for pagination',async()=>{
 const t=runtime();Object.assign(t.page.data,{interactionAvailable:true,comments:[first],commentCursor:'cursor-one',commentHasMore:true});
 const loading=t.page.loadNoteInteractions({type:'tap',currentTarget:{dataset:{}}});
 assert.equal(t.requests[0].suffix,'/contents/content_one/versions/2/interactions?limit=20&comment_threads=1');
 t.ok(0,{like_count:0,favorite_count:0,comment_count:0,comments:[]});await loading;
 assert.equal(t.page.data.comments.length,0);assert.equal(t.page.data.commentHasMore,false);
});

for(const boundary of ['account','version','sequence','hidden'])test('discards a late interaction response after '+boundary,async()=>{
 const t=runtime();const loading=t.page.loadNoteInteractions();
 if(boundary==='account')t.storage.token='account-b';
 if(boundary==='version')t.page.options.content_version=3;
 if(boundary==='sequence')t.page.loadSequence=8;
 if(boundary==='hidden')t.page.pageVisible=false;
 t.ok(0,{like_count:99,favorite_count:99,comment_count:1,liked:true,favorited:true,comments:[first]});await loading;
 assert.equal(t.page.data.interactionAvailable,false);assert.equal(t.page.data.likeCount,null);assert.equal(t.page.data.comments.length,0);
});

test('pagination is single-flight, de-duplicates comments and remains retryable after failure',async()=>{
 const t=runtime();let loading=t.page.loadNoteInteractions();t.ok(0,{like_count:1,favorite_count:0,comment_count:3,comments:[first],next_cursor:'cursor-one'});await loading;
 loading=t.page.loadNoteInteractions(true);t.page.loadNoteInteractions(true);assert.equal(t.requests.length,2,'duplicate load-more is ignored while pending');assert.ok(t.requests[1].suffix.endsWith('?limit=20&comment_threads=1&cursor=cursor-one'));
 t.fail(1);await loading;assert.equal(t.page.data.interactionLoading,false);assert.equal(t.page.data.commentHasMore,true);assert.match(t.page.data.interactionError,/重试/);
 loading=t.page.loadNoteInteractions(true);assert.equal(t.requests.length,3);t.ok(2,{like_count:1,favorite_count:0,comment_count:2,comments:[first,{...first,comment_id:'comment-two',text:'第二条'}]});await loading;
 assert.equal(t.page.data.comments.map(item=>item.comment_id).join(','),'comment-one,comment-two');assert.equal(t.page.data.commentHasMore,false);assert.equal(t.page.data.interactionError,'');
});

test('a missing interaction service hides the capability without changing content readiness',async()=>{
 const t=runtime();const loading=t.page.loadNoteInteractions();t.fail(0,404);await loading;
 assert.equal(t.page.data.contentReady,true);assert.equal(t.page.data.interactionAvailable,false);assert.match(t.page.data.interactionError,/暂不可用/);
});

test('a public reader reloads comments once after the expired login is cleared', async () => {
 const t=runtime();
 let reading=t.page.loadNoteInteractions();
 t.ok(0,{like_count:1,favorite_count:0,comment_count:1,liked:true,comments:[{...first,mine:true}]});
 await reading;
 reading=t.page.loadNoteInteractions();
 delete t.storage.token; // The installed profile-request guard clears this before delivering the 401.
 t.fail(1,401);
 await new Promise(setImmediate);
 assert.equal(t.requests.length,3);
 assert.equal(t.requests[2].suffix,t.requests[1].suffix);
 assert.equal(t.requests[2].method,'GET');
 assert.equal(t.page.data.liked,false);
 assert.equal(t.page.data.comments.length,0);
 t.ok(2,{like_count:1,favorite_count:0,comment_count:1,liked:false,comments:[first]});
 await reading;
 assert.equal(t.page.data.comments[0].mine,false);
 assert.equal(t.page.data.interactionAvailable,true);
 assert.equal(t.navigations.length,0);
});

test('anonymous read failures and late failures after a note switch do not trigger a guest retry', async () => {
 for(const mode of ['anonymous','different-version','different-account','hidden','forbidden']){
  const t=runtime(mode==='anonymous'?'':'expired');
  const reading=t.page.loadNoteInteractions();
  delete t.storage.token;
  if(mode==='different-version')t.page.options.content_version++;
  if(mode==='different-account')t.storage.token='account-b';
  if(mode==='hidden')t.page.pageVisible=false;
  t.fail(0,mode==='forbidden'?403:401);
  await reading;
  assert.equal(t.requests.length,1,mode);
  if(mode==='anonymous'){
   assert.equal(t.page.data.interactionAvailable,false);
   assert.match(t.page.data.interactionError,/重试/);
  }
 }
});

test('a new account request clears prior personal state and wins over the older response',async()=>{
 const t=runtime();let loading=t.page.loadNoteInteractions();t.ok(0,{like_count:8,favorite_count:4,comment_count:1,liked:true,favorited:true,comments:[first]});await loading;
 t.storage.token='account-b';const old=t.page.loadNoteInteractions();assert.equal(t.page.data.liked,false);assert.equal(t.page.data.likeCount,null);assert.equal(t.page.data.comments.length,0);
 t.storage.token='account-c';const current=t.page.loadNoteInteractions();t.ok(2,{like_count:1,favorite_count:0,comment_count:0,liked:false,favorited:false,comments:[]});await current;
 t.ok(1,{like_count:99,favorite_count:99,comment_count:1,liked:true,favorited:true,comments:[first]});await old;
 assert.equal(t.page.data.likeCount,1);assert.equal(t.page.data.liked,false);assert.equal(t.page.data.comments.length,0);
});

test('anonymous writes navigate to login and never replay the intended write',async()=>{
 const t=runtime('');t.page.data.commentText='不会自动提交';
 await t.page.submitNoteComment();await t.page.toggleNoteLike();await t.page.toggleNoteFavorite();
 assert.equal(t.requests.length,0);assert.equal(t.navigations.length,3);assert.ok(t.navigations.every(item=>item.url==='/pages/login/login'));
});

test('comment submission trims to 500 characters and appends the authoritative server comment',async()=>{
 const t=runtime();Object.assign(t.page.data,{interactionAvailable:true,commentCount:0});t.page.setCommentText({detail:{value:'字'.repeat(510)}});assert.equal(t.page.data.commentText.length,500);
 const writing=t.page.submitNoteComment();assert.equal(t.requests[0].suffix,'/contents/content_one/versions/2/interactions/comments');assert.equal(t.requests[0].body.text.length,500);assert.equal(t.requests[0].authenticated,true);
 const mine={...first,comment_id:'mine-one',text:t.requests[0].body.text,mine:true};t.ok(0,mine);await writing;
 assert.equal(t.page.data.comments.at(-1).comment_id,'mine-one');assert.equal(t.page.data.commentCount,1);assert.equal(t.page.data.commentText,'');assert.equal(t.page.data.commentComposerOpen,false);
});

test('like and favorite update separately before the server replies and one failure only rolls back its own state',async()=>{
 const t=runtime();Object.assign(t.page.data,{interactionAvailable:true,liked:false,favorited:false,likeCount:4,favoriteCount:5});
 const like=t.page.toggleNoteLike(),favorite=t.page.toggleNoteFavorite();
 assert.equal(t.page.data.liked,true);assert.equal(t.page.data.likeCount,5);assert.equal(t.page.data.likePending,true);
 assert.equal(t.page.data.favorited,true);assert.equal(t.page.data.favoriteCount,6);assert.equal(t.page.data.favoritePending,true);
 await t.page.toggleNoteLike();await t.page.toggleNoteFavorite();
 assert.deepEqual(t.requests.map(r=>[r.suffix.split('/').at(-1),r.body.active]),[['like',true],['favorite',true]]);
 t.ok(1,{active:true,count:8});await favorite;
 assert.equal(t.page.data.favoritePending,false);assert.equal(t.page.data.likePending,true);
 t.fail(0);await like;
 assert.equal(t.page.data.liked,false);assert.equal(t.page.data.likeCount,4);
 assert.equal(t.page.data.favorited,true);assert.equal(t.page.data.favoriteCount,8);assert.equal(t.page.data.likePending,false);
});

test('checks the saved reaction when a network failure makes the write outcome unknown',async()=>{
 const t=runtime();Object.assign(t.page.data,{interactionAvailable:true,liked:true,likeCount:4,favoriteCount:1});
 const writing=t.page.toggleNoteLike();
 assert.equal(t.page.data.liked,false);assert.equal(t.page.data.likeCount,3);
 t.requests[0].pending.reject(Object.assign(new Error('timeout'),{networkError:true}));
 await new Promise(setImmediate);
 assert.equal(t.requests.length,2);assert.equal(t.requests[1].method,'GET');
 assert.ok(t.requests[1].suffix.endsWith('?limit=1&comment_threads=1'));
 assert.equal(t.page.data.likePending,true);
 t.ok(1,{liked:false,like_count:6,favorited:true,favorite_count:99});await writing;
 assert.equal(t.page.data.liked,false);assert.equal(t.page.data.likeCount,6);assert.equal(t.page.data.favoriteCount,1);
 assert.equal(t.page.data.likePending,false);assert.equal(t.toasts.length,0);
});

test('leaves the previous state in place when the saved reaction cannot be checked',async()=>{
 const t=runtime();Object.assign(t.page.data,{interactionAvailable:true,favoriteCount:3});
 const writing=t.page.toggleNoteFavorite();
 t.requests[0].pending.reject(Object.assign(new Error('timeout'),{networkError:true}));
 await new Promise(setImmediate);
 t.fail(1);await writing;
 assert.equal(t.page.data.favorited,false);assert.equal(t.page.data.favoriteCount,3);
 assert.equal(t.page.data.favoritePending,false);assert.match(t.toasts[0].title,/暂未确认/);
});

test('ignores a timed out reaction confirmation after switching accounts',async()=>{
 const t=runtime();Object.assign(t.page.data,{interactionAvailable:true,likeCount:4});
 const old=t.page.toggleNoteLike();
 t.requests[0].pending.reject(Object.assign(new Error('timeout'),{networkError:true}));
 await new Promise(setImmediate);
 t.storage.token='account-b';const loading=t.page.loadNoteInteractions();
 t.ok(2,{liked:false,like_count:9,favorited:false,favorite_count:2,comments:[]});await loading;
 const current=t.page.toggleNoteLike();
 t.ok(1,{liked:true,like_count:100});await old;
 assert.equal(t.page.data.likePending,true);assert.equal(t.page.data.likeCount,10);
 t.ok(3,{active:true,count:11});await current;assert.equal(t.page.data.likePending,false);
});

test('an older request finally block cannot unlock a newer request',async()=>{
 const t=runtime();const old=t.page.loadNoteInteractions();t.page.invalidateNoteInteractions();const current=t.page.loadNoteInteractions();assert.equal(t.requests.length,2);t.ok(0,{comments:[]});await old;assert.equal(t.page.data.interactionLoading,true);t.ok(1,{like_count:0,favorite_count:0,comment_count:0,comments:[]});await current;assert.equal(t.page.data.interactionLoading,false);
});

test('an account change cancels an old reaction without its finally unlocking the new account action',async()=>{
 const t=runtime();let loading=t.page.loadNoteInteractions();t.ok(0,{like_count:4,favorite_count:2,comment_count:0,liked:false,favorited:false,comments:[]});await loading;
 const old=t.page.toggleNoteLike();assert.equal(t.page.data.likePending,true);
 t.storage.token='account-b';loading=t.page.loadNoteInteractions();assert.equal(t.page.data.likePending,false);t.ok(2,{like_count:1,favorite_count:3,comment_count:0,liked:false,favorited:false,comments:[]});await loading;
 const current=t.page.toggleNoteFavorite();assert.equal(t.page.data.favoritePending,true);
 t.ok(1,{active:true,count:5});await old;assert.equal(t.page.data.favoritePending,true);assert.equal(t.page.data.liked,false);assert.equal(t.page.data.likeCount,1);
 t.ok(3,{active:true,count:4});await current;assert.equal(t.page.data.favoritePending,false);assert.equal(t.page.data.favorited,true);assert.equal(t.page.data.favoriteCount,4);
});

test('cannot toggle based on the previous account status before loading the new account',async()=>{
 const t=runtime();const initial=t.page.loadNoteInteractions();
 t.ok(0,{like_count:4,favorite_count:2,comment_count:0,liked:true,favorited:false,comments:[]});await initial;
 t.storage.token='account-b';const writing=t.page.toggleNoteLike();
 assert.equal(t.requests.length,1);
 await writing;
});

test('a late GET cannot overwrite a newer successful reaction',async()=>{
 const t=runtime();const initial=t.page.loadNoteInteractions();
 t.ok(0,{like_count:4,favorite_count:0,comment_count:0,liked:false,favorited:false,comments:[]});await initial;
 const reading=t.page.loadNoteInteractions(),writing=t.page.toggleNoteLike();
 assert.equal(t.requests.length,3);assert.equal(t.page.data.interactionLoading,false);
 t.ok(2,{active:true,count:5});await writing;assert.equal(t.page.data.liked,true);assert.equal(t.page.data.likeCount,5);
 t.ok(1,{like_count:4,favorite_count:0,comment_count:0,liked:false,favorited:false,comments:[]});await reading;
 assert.equal(t.page.data.liked,true);assert.equal(t.page.data.likeCount,5);
});

test('comment and reaction writes can overlap without permitting overlapping comment mutations',async()=>{
 const t=runtime();
 Object.assign(t.page.data,{interactionAvailable:true,commentCount:1,commentText:'新评论',comments:[{...first,mine:true}]});
 const writing=t.page.submitNoteComment();
 const reaction=t.page.toggleNoteLike();
 await t.page.loadNoteInteractions();await t.page.deleteNoteComment({currentTarget:{dataset:{commentId:first.comment_id}}});
 assert.equal(t.requests.length,2);
 t.ok(1,{active:true,count:1});await reaction;
 t.ok(0,{...first,comment_id:'mine-two',mine:true});await writing;
 assert.equal(t.page.data.commentCount,2);assert.equal(t.page.data.liked,true);
 const deleting=t.page.deleteNoteComment({currentTarget:{dataset:{commentId:'mine-two'}}});
 const favoriting=t.page.toggleNoteFavorite();
 t.page.data.commentText='另一条';await t.page.submitNoteComment();
 assert.equal(t.requests.length,4);
 t.ok(2,{deleted:true});await deleting;t.ok(3,{active:true,count:1});await favoriting;
 assert.equal(t.page.data.comments.length,1);assert.equal(t.page.data.commentCount,1);assert.equal(t.page.data.favorited,true);
});


const teamURL='/api/v1/miniprogram/workbench/project-collections/team-root/team/folders/team-folder/items/content_one/versions/0/interactions';
function setTeamReader(t) {
 t.page.options={content_id:'content_one',content_version:0,team_root_id:'team-root',team_folder_id:'team-folder'};
 t.page.teamEntry={id:'content_one',version:0,root:'team-root',folder:'team-folder'};
}
test('team draft loads, comments, likes and collects through the same interaction UI and a scoped workbench route',async()=>{
 const t=runtime();setTeamReader(t);
 const pending=t.page.loadNoteInteractions();
 assert.equal(t.requests[0]?.suffix,teamURL+'?limit=20&comment_threads=1');
 assert.equal(t.requests[0].credential,'team');
 t.ok(0,{like_count:1,favorite_count:0,comment_count:0,comments:[]});await pending;
 t.page.data.commentText='团队讨论';
 const writing=t.page.submitNoteComment();assert.equal(t.requests[1].suffix,teamURL+'/comments');
 t.ok(1,{...first,mine:true,text:'团队讨论'});await writing;
 const like=t.page.toggleNoteLike();const favorite=t.page.toggleNoteFavorite();
 assert.equal(t.requests[2].suffix,teamURL+'/like');assert.equal(t.requests[3].suffix,teamURL+'/favorite');
 t.ok(2,{active:true,count:2});t.ok(3,{active:true,count:1});await Promise.all([like,favorite]);
 assert.equal(t.page.data.liked,true);assert.equal(t.page.data.favorited,true);
 assert.equal(t.page.data.comments[0].text,'团队讨论');
});
test('team interactions discard an identical note response after changing its collection context',async()=>{
 const t=runtime();setTeamReader(t);
 const loading=t.page.loadNoteInteractions();
 assert.equal(t.requests[0]?.suffix,teamURL+'?limit=20&comment_threads=1');
 t.page.teamEntry={...t.page.teamEntry,root:'other-root'};
 t.page.options.team_root_id='other-root';
 t.ok(0,{like_count:15,liked:true,comments:[first]});await loading;
 assert.equal(t.page.data.liked,false);assert.equal(t.page.data.comments.length,0);
});
test('team entries with no authenticated context never load public interactions',async()=>{
 const t=runtime('');setTeamReader(t);await t.page.loadNoteInteractions();assert.equal(t.requests.length,0);
 t.storage.token='account-a';delete t.page.teamEntry;t.page.options.content_version=1;
 await t.page.loadNoteInteractions();assert.equal(t.requests.length,0);
});

test('public and team comment rejection keep the composer open with a safe explanation', async () => {
 for(const team of [false,true])for(const [statusCode,message] of [
  [422,'内容含违规信息，请修改后重试'],[503,'内容审核暂不可用，请稍后重试'],
 ]){
  const t=runtime();
  if(team){
   t.page.options.team_root_id='root';
   t.page.options.team_folder_id='folder';
   t.page.teamEntry={root:'root',folder:'folder',id:'content_one',version:2};
  }
  Object.assign(t.page.data,{interactionAvailable:true,commentCount:0,commentText:'评论草稿',commentComposerOpen:true});
  const writing=t.page.submitNoteComment();
  t.fail(0,statusCode);await writing;
  assert.equal(t.page.data.commentText,'评论草稿');
  assert.equal(t.page.data.commentComposerOpen,true);
  assert.equal(t.page.data.commentCount,0);
  assert.equal(t.page.data.commentSubmitting,false);
  assert.equal(t.page.data.interactionError,message);
  assert.equal(t.toasts[0].title,message);
 }
});

test('public and team comments keep the draft and never resubmit or report success on timeout', async () => {
 for(const team of [false,true]){
  const t=runtime();
  if(team)setTeamReader(t);
  Object.assign(t.page.data,{interactionAvailable:true,commentCount:0,commentText:'保留我的评论',commentComposerOpen:true});
  const pending=t.page.submitNoteComment();
  await t.page.submitNoteComment();
  assert.equal(t.requests.length,1);
  assert.equal(t.requests[0].timeout,30000);
  t.requests[0].pending.reject(Object.assign(new Error('request:fail timeout'),{networkError:true}));
  await pending;
  assert.equal(t.page.data.commentText,'保留我的评论');
  assert.equal(t.page.data.commentCount,0);
  assert.equal(t.page.data.commentSubmitting,false);
  assert.equal(t.page.data.commentComposerOpen,true);
  assert.match(t.page.data.interactionError,/结果未确认/);
  assert.equal(t.requests.length,1);
 }
});

test('only moderated writes outlast the shared 20s server scan; reads and unrelated writes keep their budgets', async () => {
 const calls=[];
 const wx={getStorageSync:()=> 'test-user',request(opts){calls.push(opts);opts.success({statusCode:200,data:{code:0,data:{}}});}};
 const signer={generateRequestParams:()=>({}),paramsToHeaders:()=>({})};
 function load(name,deps={}){
  const module={exports:{}};
  vm.runInNewContext(fs.readFileSync(path.join(__dirname,'../miniprogram/utils/'+name+'.js'),'utf8'),{
   module,wx,require:id=>deps[id]||signer
  });
  return module.exports;
 }
 const api=load('phase3-api'), collections=load('project-collections-api');
 const delivery=load('project-packages-api',{'./phase3-api':api}), tracking=load('tracking/api');
 await api.publishContent('note-one',1,'preview','key');
 await api.resolveProjectNoteFeedback('feedback-1','回复','key');
 await api.addSharedProjectNoteFeedback('share-token','正文','key');
 await delivery.addSharedProjectPackageFeedback('token','v1','交付反馈','','key');
 await collections.publishCollection('album-one',1,'preview','key');
 await collections.publishCollectionChapters('album-one',1,'preview','key');
 assert.deepEqual(calls.map(o=>o.timeout),Array(6).fill(30000));
 assert.ok(calls.every(o=>o.method==='POST'&&o.data.idempotency_key==='key'));
 calls.length=0;
 await api.previewContent('note-one',1);
 await api.request('/api/v1/miniprogram/project-notes/shared/token/views','POST',{});
 await delivery.confirmSharedProjectPackageVersion('token','v1','key');
 await collections.previewCollection('album-one',1);
 await tracking.request('/contents/note-one/versions/1/interactions','GET');
 assert.deepEqual(calls.map(o=>o.timeout),[10000,10000,10000,10000,8000]);
});

const question={...first,mine:true,like_count:2,liked:false};
const answer={...first,comment_id:'answer-id',parent_id:first.comment_id,author:{nickname:'设计师',avatar:'avatar.png'},is_author:true,text:'留了缓坡',like_count:8,liked:false};
const tapComment=comment=>({currentTarget:{dataset:{commentId:comment.comment_id}}});
async function snapshot(t,comments,extra={},more=false){
 const index=t.requests.length;
 const loading=t.page.loadNoteInteractions(more);
 t.ok(index,{comment_threads:true,comment_count:comments.length,comments:comments.map(item=>({...item})),...extra});
 await loading;
}

test('comment rows group by ID across pages, retain expansion and display orphan replies',async()=>{
 const now=new Date(2026,11,18,14,30);
 const t=runtime('account-a',class extends Date {constructor(){super(now);}}),{page:p}=t;
 const dated={...question,created_at:now.toISOString()};
 const orphan={...answer,comment_id:'unlinked',parent_id:'missing',created_at:'invalid'};
 await snapshot(t,[dated,answer,orphan],{next_cursor:'cursor-1'});
 assert.equal(p.data.commentThreads,true);
 const [row,loose]=p.data.commentRows;
 assert.equal(row.created_label,'刚刚');
 assert.equal(row.expanded,false);
 assert.equal(row.replies.length,1);
 assert.equal(row.replies[0].author.avatar,'avatar.png');
 assert.equal(row.replies[0].is_author,true);
 assert.equal(row.replies[0].like_count,8);
 assert.equal(loose.comment_id,'unlinked');
 assert.equal(loose.created_label,'');
 p.toggleCommentReplies(tapComment(question));
 assert.equal(p.data.commentRows[0].expanded,true);
 const extra={...answer,comment_id:'second-answer'};
 await snapshot(t,[answer,extra],{comment_count:4},true);
 assert.equal(p.data.comments.length,4);
 assert.equal(p.data.commentRows.length,2);
 assert.equal(p.data.commentRows[0].replies.length,2);
 assert.equal(p.data.commentRows[0].expanded,true);
 await snapshot(t,[dated,answer,extra]);
 assert.equal(p.data.commentRows[0].expanded,true);
 p.toggleCommentReplies(tapComment(question));
 assert.equal(p.data.commentRows[0].expanded,false);
 const times=[new Date(2026,11,18,11,30),new Date(2026,11,17,15,10),new Date(2025,11,18)];
 await snapshot(t,times.map((date,i)=>({...first,comment_id:'stamp-'+i,created_at:date.toISOString()})));
 assert.equal(p.data.commentRows.map(item=>item.created_label).join('|'),'3 小时前|昨天|2025-12-18');
});

test('legacy snapshots still permit flat comments without sending unsupported fields or votes',async()=>{
 const t=runtime(),{page:p}=t;
 await snapshot(t,[first],{comment_threads:undefined});
 assert.equal(p.data.commentThreads,false);
 assert.equal(p.data.commentRows[0].text,first.text);
 p.replyToComment(tapComment(first));
 await p.toggleCommentLike(tapComment(first));
 assert.equal(t.requests.length,1);
 assert.equal(p.data.commentComposerOpen,false);
 p.openCommentComposer();
 p.data.commentText='普通评论';
 const pending=p.submitNoteComment();
 assert.deepEqual({...t.requests[1].body},{text:'普通评论'});
 t.ok(1,{...first,comment_id:'new',text:'普通评论'});await pending;
 assert.equal(p.data.commentRows.length,2);
});

for(const team of [false,true])test((team?'team':'published')+' reply targets the chosen comment and opens its thread after moderation',async()=>{
 const t=runtime(),{page:p}=t;
 if(team)setTeamReader(t);
 await snapshot(t,[question,answer]);
 p.replyToComment(tapComment(question));
 assert.equal(p.data.commentComposerOpen,true);
 assert.equal(p.data.commentReplyId,first.comment_id);
 assert.equal(p.data.commentReplyName,'访客');
 p.cancelCommentReply();
 assert.equal(p.data.commentReplyName,'');
 p.replyToComment(tapComment(question));
 p.closeCommentComposer();
 assert.equal(p.data.commentReplyId,'');
 p.replyToComment(tapComment(question));
 p.data.commentText='  门口无障碍  ';
 let pending=p.submitNoteComment();
 assert.equal(t.requests[1].suffix,(team?teamURL:'/contents/content_one/versions/2/interactions')+'/comments');
 assert.deepEqual({...t.requests[1].body},{text:'门口无障碍',parent_id:first.comment_id});
 assert.equal(t.requests[1].timeout,30000);
 t.fail(1,422);await pending;
 assert.equal(p.data.commentReplyId,first.comment_id);
 assert.equal(p.data.commentText,'  门口无障碍  ');
 p.replyToComment(tapComment(answer));
 pending=p.submitNoteComment();
 assert.equal(t.requests[2].body.parent_id,answer.comment_id);
 assert.match(t.requests[2].body.text,/设计师.*门口无障碍/);
 t.ok(2,{...answer,comment_id:'saved',mine:true,text:t.requests[2].body.text});await pending;
 assert.equal(p.data.commentReplyName,'');
 assert.equal(p.data.commentReplyId,'');
 assert.equal(p.data.commentComposerOpen,false);
 assert.equal(p.data.commentRows[0].expanded,true);
 assert.equal(p.data.commentRows[0].replies.at(-1).comment_id,'saved');
 assert.equal(p.data.commentCount,3);
});

for(const team of [false,true])test((team?'team':'published')+' comment votes use server counts, ignore double taps and stale reads, and retain counts on rejection',async()=>{
 const t=runtime(),{page:p}=t;
 if(team)setTeamReader(t);
 await snapshot(t,[question,answer]);
 const read=p.loadNoteInteractions();
 const pending=p.toggleCommentLike(tapComment(answer));
 await p.toggleCommentLike(tapComment(answer));
 await p.loadNoteInteractions();
 assert.equal(t.requests.length,3);
 assert.equal(t.requests[2].suffix,(team?teamURL:'/contents/content_one/versions/2/interactions')+'/comments/answer-id/like');
 assert.equal(t.requests[2].method,'POST');
 assert.deepEqual({...t.requests[2].body},{active:true});
 t.ok(2,{active:true,count:15});await pending;
 t.ok(1,{comments:[]});await read;
 assert.equal(p.data.commentRows[0].replies[0].like_count,15);
 assert.equal(p.data.comments[1].liked,true);
 assert.equal(p.data.commentRows[0].like_count,2);
 const undo=p.toggleCommentLike(tapComment(answer));
 assert.equal(t.requests[3].body.active,false);
 t.fail(3,503);await undo;
 assert.equal(p.data.commentRows[0].replies[0].liked,true);
 assert.equal(p.data.comments[1].like_count,15);
 assert.ok(t.toasts.length);
 const retry=p.toggleCommentLike(tapComment(answer));
 t.ok(4,{active:false,count:14});await retry;
 assert.equal(p.data.commentRows[0].replies[0].liked,false);
 assert.equal(p.data.comments[1].like_count,14);
});

test('deleting a parent keeps its replies visible and clears a stale reply target',async()=>{
 const t=runtime(),{page:p}=t;
 await snapshot(t,[question,answer]);
 p.replyToComment(tapComment(question));
 const removing=p.deleteNoteComment(tapComment(question));
 t.ok(1,{deleted:true});await removing;
 assert.equal(p.data.commentReplyId,'');
 assert.equal(p.data.commentCount,1);
 assert.equal(p.data.commentRows[0].comment_id,answer.comment_id);
 assert.equal(p.data.commentRows[0].replies.length,0);
});

test('changed account never reuses reply state, comment votes or pagination cursor',async()=>{
 const t=runtime(),{page:p}=t;
 await snapshot(t,[question,answer],{next_cursor:'account-a-cursor'});
 p.replyToComment(tapComment(answer));
 p.data.commentText='private draft';
 p.toggleCommentReplies(tapComment(question));
 const like=p.toggleCommentLike(tapComment(answer));
 t.storage.token='other';
 const read=p.loadNoteInteractions(true);
 assert.equal(t.requests[2].suffix,'/contents/content_one/versions/2/interactions?limit=20&comment_threads=1');
 assert.equal(p.data.commentRows.length,0);
 assert.equal(p.data.commentReplyId,'');
 assert.equal(p.data.commentText,'');
 t.ok(2,{comment_threads:true,comments:[question,answer]});await read;
 t.ok(1,{active:true,count:77});await like;
 assert.equal(p.data.commentRows[0].expanded,false);
 assert.equal(p.data.commentRows[0].replies[0].like_count,8);
});

test('logged out readers cannot leave votes or staged replies and late responses after hide stay invisible',async()=>{
 const guest=runtime('');
 await snapshot(guest,[question,answer]);
 guest.page.replyToComment(tapComment(answer));
 await guest.page.toggleCommentLike(tapComment(question));
 assert.equal(guest.requests.length,1);
 assert.equal(guest.navigations.length,2);
 assert.equal(guest.page.data.commentReplyId,'');
 const t=runtime(),{page:p}=t;
 await snapshot(t,[question,answer]);
 p.replyToComment(tapComment(answer));
 const old=p.toggleCommentLike(tapComment(question));
 p.pageVisible=false;p.invalidateNoteInteractions();
 t.ok(1,{active:true,count:98});await old;
 assert.equal(p.data.commentReplyId,'');
 assert.equal(p.data.commentRows.length,0);
});

test('a new root follows the server order and overlong nested replies retain their full draft',async()=>{
 const t=runtime(),{page:p}=t;
 await snapshot(t,[question,answer]);
 p.replyToComment(tapComment(answer));
 const draft='🏡'.repeat(500);
 p.data.commentText=draft;
 await p.submitNoteComment();
 assert.equal(t.requests.length,1);
 assert.equal(p.data.commentText,draft);
 assert.equal(p.data.commentReplyId,answer.comment_id);
 assert.ok(t.toasts[0].title.includes('最多'));
 p.cancelCommentReply();
 const post=p.submitNoteComment();
 assert.deepEqual({...t.requests[1].body},{text:draft});
 t.ok(1,{...first,text:draft,comment_id:'new-comment'});await post;
 assert.equal(p.data.commentRows[0].comment_id,'new-comment');
 assert.equal(p.data.commentRows[1].replies[0].comment_id,answer.comment_id);
});

test('comment votes preserve other votes and replies across out-of-order acknowledgements',async()=>{
 const t=runtime(),{page:p}=t;
 await snapshot(t,[question,answer]);
 const one=p.toggleCommentLike(tapComment(question)),two=p.toggleCommentLike(tapComment(answer));
 p.replyToComment(tapComment(question));
 p.data.commentText='新的回复';
 const post=p.submitNoteComment();
 t.ok(2,{active:true,count:10});await two;
 t.ok(3,{...answer,text:'新的回复',comment_id:'saved'});await post;
 t.ok(1,{active:true,count:4});await one;
 const root=p.data.commentRows[0];
 assert.equal(root.like_count,4);
 assert.equal(root.replies[0].like_count,10);
 assert.equal(root.replies[1].comment_id,'saved');
 assert.equal(root.expanded,true);
});

test('team session loss clears the open reply and the cached private conversation',async()=>{
 const t=runtime(),{page:p}=t;
 setTeamReader(t);
 await snapshot(t,[question,answer],{next_cursor:'team-cursor'});
 p.replyToComment(tapComment(answer));
 p.data.commentText='内部讨论';
 delete t.storage.token;
 await p.loadNoteInteractions(true);
 assert.equal(t.requests.length,1);
 assert.equal(p.data.commentRows.length,0);
 assert.equal(p.data.comments.length,0);
 assert.equal(p.data.commentThreads,false);
 assert.equal(p.data.commentReplyId,'');
 assert.equal(p.data.commentText,'');
});

test('a missing team comment rechecks the note access and keeps a recoverable draft',async()=>{
 const t=runtime(),{page:p}=t;
 setTeamReader(t);
 await snapshot(t,[question,answer]);
 let checks=0;
 p.handleGalleryMediaError=async(error,current)=>{
  assert.equal(error.statusCode,404);
  assert.equal(current(),true);
  checks++;
  return false;
 };
 p.replyToComment(tapComment(answer));
 p.data.commentText='能看看图纸吗';
 const posting=p.submitNoteComment();
 t.fail(1,404);await posting;
 assert.equal(p.data.commentText,'能看看图纸吗');
 assert.ok(p.data.interactionError.includes('原评论'));
 const vote=p.toggleCommentLike(tapComment(answer));
 t.fail(2,404);await vote;
 assert.equal(checks,2);
 assert.equal(p.data.commentRows[0].replies[0].liked,false);
 assert.ok(p.data.interactionError.includes('原评论'));
 assert.equal(p.data.contentReady,true);
});

test('the deferred initial comment fetch does not close a composer opened while the video is loading',async()=>{
 const t=runtime(),{page:p}=t;
 p.openCommentComposer();
 p.setCommentText({detail:{value:'面宽多少？'}});
 await snapshot(t,[question,answer]);
 assert.equal(p.data.commentText,'面宽多少？');
 assert.equal(p.data.commentComposerOpen,true);
 assert.equal(p.data.commentRows.length,1);
});

for(const started of [false,true])test('sending '+(started?'during':'before')+' the initial GET leaves the snapshot and draft intact',async()=>{
 const t=runtime(),{page:p}=t;
 const reading=started?p.loadNoteInteractions():null;
 p.openCommentComposer();
 p.setCommentText({detail:{value:'能看到庭院吗？'}});
 const blocked=p.submitNoteComment();
 assert.equal(t.requests.length,started?1:0);
 await blocked;
 assert.equal(p.data.commentComposerOpen,true);
 assert.equal(p.data.commentText,'能看到庭院吗？');
 assert.equal(p.data.commentSubmitting,false);
 assert.ok(t.toasts[0].title.includes('稍后'));
 const initial=reading||p.loadNoteInteractions();
 t.ok(0,{comment_threads:true,comment_count:24,like_count:32,comments:[question,answer],next_cursor:'next-id'});
 await initial;
 assert.equal(t.requests.length,1,'never replay an early submit automatically');
 assert.equal(p.data.commentText,'能看到庭院吗？');
 assert.equal(p.data.commentRows[0].replies[0].comment_id,answer.comment_id);
 assert.equal(p.data.commentCount,24);
 assert.equal(p.data.likeCount,32);
 assert.equal(p.data.commentThreads,true);
 assert.equal(p.data.commentCursor,'next-id');
 const posting=p.submitNoteComment();
 assert.equal(t.requests.length,2);
 t.ok(1,{...first,comment_id:'new-root',text:'能看到庭院吗？'});await posting;
 assert.equal(p.data.commentCount,25);
 assert.equal(p.data.comments.length,3);
 assert.equal(p.data.commentCursor,'next-id');
});

test('first snapshot failure does not discard an open draft or allow unsupported posts',async()=>{
 const t=runtime(),{page:p}=t;
 const loading=p.loadNoteInteractions();
 p.openCommentComposer();
 p.setCommentText({detail:{value:'待发评论'}});
 t.fail(0,404);await loading;
 assert.equal(p.data.commentComposerOpen,true);
 assert.equal(p.data.commentText,'待发评论');
 const sending=p.submitNoteComment();
 assert.equal(t.requests.length,1);
 await sending;
 assert.ok(t.toasts.at(-1).title.includes('暂不可用'));
});

for(const nested of [false,true])test((nested?'long conversation':'long comment list')+' updates stay within the WeChat setData budget',async()=>{
 const t=runtime(),{page:p}=t;
 const sizes=[],set=p.setData;
 p.setData=changes=>{sizes.push(Buffer.byteLength(JSON.stringify(changes)));set.call(p,changes);};
 const items=Array.from({length:320},(_,i)=>({...question,comment_id:'comment-'+i,text:'字'.repeat(500),parent_id:nested&&i?'comment-0':''}));
 for(let i=0;i<items.length;i+=20){
  await snapshot(t,items.slice(i,i+20),{comment_count:items.length,next_cursor:'next-'+i},i>0);
 }
 assert.equal(p.data.comments.length,320);
 assert.equal(p.data.commentRows.length,nested?1:320);
 if(nested)assert.equal(p.data.commentRows[0].replies.length,319);
 assert.ok(Math.max(...sizes)<1024*1024,'loading pages must not resend the entire conversation');
 sizes.length=0;
 if(nested)p.toggleCommentReplies(tapComment(items[0]));
 const voting=p.toggleCommentLike(tapComment(items.at(-1)));
 t.ok(16,{active:true,count:36});await voting;
 assert.equal(p.data.comments.at(-1).like_count,36);
 assert.equal((nested?p.data.commentRows[0].replies:p.data.commentRows).at(-1).like_count,36);
 assert.ok(Math.max(...sizes)<1024,'voting and expanding should update individual fields only');
 sizes.length=0;
 p.openCommentComposer();
 p.data.commentText='新评论';
 const posting=p.submitNoteComment();
 t.ok(17,{...first,comment_id:'newest-id'});await posting;
 assert.equal(p.data.commentRows[0].comment_id,'newest-id');
 const removing=p.deleteNoteComment(tapComment(items[0]));
 t.ok(18,{deleted:true});await removing;
 assert.equal(p.data.commentRows.length,320);
 assert.equal(p.data.commentRows.at(-1).like_count,36);
 assert.ok(Math.max(...sizes)<1024*1024,'long conversations can be rebuilt after insertion or removal');
});
