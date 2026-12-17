'use strict';
const test=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
const source=fs.readFileSync(path.join(__dirname,'../miniprogram/utils/note-interactions.js'),'utf8');
function deferred(){let resolve,reject;const promise=new Promise((yes,no)=>{resolve=yes;reject=no;});return{promise,resolve,reject};}
function runtime(token='account-a'){
 const storage={token},requests=[],navigations=[],toasts=[];
 const api={request:(suffix,method,body,credential,authenticated,timeout)=>{const pending=deferred();requests.push({suffix,method,body,credential,authenticated,timeout,pending});return pending.promise;}};
 const wx={getStorageSync:key=>storage[key],navigateTo:value=>navigations.push(value),showToast:value=>toasts.push(value)};
 const teamApi={
  teamItemPath:(root,folder,id,version)=>'/api/v1/miniprogram/workbench/project-collections/'+root+'/team/folders/'+folder+'/items/'+id+'/versions/'+version,
  request:(path,method,body,authenticated,headers,timeout)=>api.request(path,method,body,'team',true,timeout),
 };
 const sandbox={module:{exports:{}},require:name=>{if(name==='./project-collections-api')return teamApi;if(name==='./content-moderation-message')return require('../miniprogram/utils/content-moderation-message');assert.equal(name,'./tracking/api');return api;},wx,Promise,Error,Object,String,Number,Array,Boolean,Math,Date,encodeURIComponent};
 vm.runInNewContext(source,sandbox,{filename:'note-interactions.js'});
 const mixin=sandbox.module.exports;
 const page={...mixin.methods,options:{content_id:'content_one',content_version:2},loadSequence:7,pageVisible:true,data:{...mixin.data,contentReady:true},setData(value){Object.assign(this.data,value);}};
 return{page,storage,requests,navigations,toasts,ok(index,data){requests[index].pending.resolve(data);},fail(index,statusCode=503){requests[index].pending.reject(Object.assign(new Error('failed'),{statusCode}));}};
}
const first={comment_id:'comment-one',text:'第一条',created_at:'2026-11-09T10:00:00Z',mine:false,author:{nickname:'访客'}};

test('loads the published fixed-version interaction snapshot with authenticated signing enabled',async()=>{
 const t=runtime();const loading=t.page.loadNoteInteractions();assert.equal(t.requests.length,1);assert.equal(t.requests[0].suffix,'/contents/content_one/versions/2/interactions?limit=20');assert.equal(t.requests[0].method,'GET');assert.equal(t.requests[0].authenticated,true);
 t.ok(0,{like_count:3,favorite_count:2,comment_count:1,liked:true,favorited:false,comments:[first],next_cursor:'next-page'});await loading;
 assert.equal(t.page.data.interactionAvailable,true);assert.equal(t.page.data.likeCount,3);assert.equal(t.page.data.comments[0].comment_id,'comment-one');assert.equal(t.page.data.commentCursor,'next-page');assert.equal(t.page.data.commentHasMore,true);
});

test('a WXML tap event starts a fresh load instead of being mistaken for pagination',async()=>{
 const t=runtime();Object.assign(t.page.data,{interactionAvailable:true,comments:[first],commentCursor:'cursor-one',commentHasMore:true});
 const loading=t.page.loadNoteInteractions({type:'tap',currentTarget:{dataset:{}}});
 assert.equal(t.requests[0].suffix,'/contents/content_one/versions/2/interactions?limit=20');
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
 loading=t.page.loadNoteInteractions(true);t.page.loadNoteInteractions(true);assert.equal(t.requests.length,2,'duplicate load-more is ignored while pending');assert.match(t.requests[1].suffix,/cursor=cursor-one/);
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
 assert.equal(t.requests[0]?.suffix,teamURL+'?limit=20');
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
 assert.equal(t.requests[0]?.suffix,teamURL+'?limit=20');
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
