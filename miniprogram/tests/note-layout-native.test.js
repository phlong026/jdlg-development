'use strict';
const test=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path'),vm=require('node:vm'),{execFileSync}=require('node:child_process');
const root=path.join(__dirname,'../miniprogram');
const compiler=process.env.WXML_COMPILER||'/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
test('current reader WXML compiles note actions without bypassing the access gate',{skip:!process.env.WXML_COMPILER&&!fs.existsSync(compiler)?'Set WXML_COMPILER to an installed WeChat compiler':false},()=>{
 const file='./pages/contentreader/contentreader.wxml',source=execFileSync(compiler,[file],{cwd:root,encoding:'utf8',timeout:10000,maxBuffer:4*1024*1024});
 const runtime={window:{},console};vm.createContext(runtime);vm.runInContext(source,runtime);const render=runtime.$gwx(file);
 const base={__profileAccessMounted:true,contentReady:true,loading:false,content:{title:'原木住宅'},presentationView:{kind:'gallery',title:'原木住宅',bodyText:'完整正文',media:[{media_id:'image-one',url:'wxfile://one',width:340,height:300}],galleryHeight:300,galleryIndex:0},comments:[],interactionAvailable:true,commentCount:0,noteMenuOpen:false};
 base.presentationView.author={displayName:'设计师小林',avatar:''};
 base.presentationView.publishedAt='2026-11-09 13:25';
 const output=JSON.stringify(render(base));
 assert.match(output,/note-top/);assert.match(output,/完整正文/);assert.match(output,/note-interaction-dock/);assert.match(output,/note-comments/);
 assert.equal((output.match(/设计师小林/g)||[]).length,1);
 assert.ok(output.indexOf('presentation-gallery') < output.indexOf('完整正文'));
 assert.ok(output.indexOf('设计师小林') < output.indexOf('presentation-gallery'));
 assert.ok(output.indexOf('完整正文') < output.indexOf('openNoteMore'));
 assert.match(output,/2026-11-09 13:25/);
 assert.doesNotMatch(output,/分享笔记|还没有评论，来说说你的想法/);
 const shared=JSON.stringify(render({...base,content:{...base.content,requires_login:true}}));
 assert.doesNotMatch(shared,/笔记详情/);
 assert.equal((shared.match(/设计师小林/g)||[]).length,1);
 assert.ok(shared.indexOf('设计师小林') < shared.indexOf('presentation-gallery'));
 assert.ok(shared.indexOf('设计师小林') < shared.indexOf('完整正文'));
 assert.ok(shared.indexOf('完整正文') < shared.indexOf('openNoteMore'));
 const menu=JSON.stringify(render({...base,noteMenuOpen:true,noteMenu:[{key:'edit',label:'编辑笔记'},{key:'delete',label:'删除笔记'}]}));
 assert.match(menu,/编辑笔记/);assert.match(menu,/删除笔记/);
 assert.match(menu,/分享给好友/);
 for (const kind of ['article', 'gallery', 'video']) {
  const preview=JSON.stringify(render({...base,managementPreview:true,presentationView:{...base.presentationView,kind}}));
  assert.ok(preview.includes('article-paper-'+kind));
  assert.doesNotMatch(preview,/管理预览|不计入客户浏览|management-preview-badge|note-comments|video-reader-actions/);
  const workbench=JSON.stringify(render({
   ...base,workbenchPreview:true,trackedFriendReady:true,presentationView:{...base.presentationView,kind,blocks:kind==='article' ? [{kind:'paragraph',text:'完整正文'}] : []},
   noteMenuOpen:true,commentComposerOpen:true
  }));
  for(const control of ['设计师小林','openType":"share','toggleNoteLike','toggleNoteFavorite','setCommentText','submitNoteComment','scrollToNoteComments']) {
   assert.ok(workbench.includes(control),kind+' '+control);
  }
  assert.doesNotMatch(workbench,/管理预览|不计入客户浏览|management-preview-badge/);
  assert.match(workbench, /openNoteMore/);
  assert.match(workbench, /完整正文/);
  assert.equal(workbench.indexOf('完整正文') < workbench.indexOf('设计师小林'), kind === 'article', kind+' byline');
  if(kind!=='video')assert.match(workbench,/note-comments/);
  else assert.match(JSON.stringify(render({...base,workbenchPreview:true,presentationView:{...base.presentationView,kind},videoCommentsOpen:true})),/video-comment-sheet/);
 }
 const pending=JSON.stringify(render({...base,trackedFriendReady:false,trackedFriendPending:true,noteMenuOpen:true}));
 assert.match(pending,/retryTrackedSharing/);
 assert.doesNotMatch(pending,/openType":"share|准备追踪卡片|普通分享/);
 const hidden=JSON.stringify(render({...base,__profileAccessMounted:false}));assert.doesNotMatch(hidden,/完整正文|编辑笔记/);
 const template=fs.readFileSync(path.join(root,'pages/contentreader/contentreader.wxml'),'utf8');
 assert.match(template,/<note-organization[^>]+mode="membership"[^>]+items="{{noteOrganizationItems}}"/);
});

test('note action CSS defines layers and every static native icon',()=>{
 const css=fs.readFileSync(path.join(root,'pages/contentreader/contentreader.wxss'),'utf8');
 assert.match(css,/\.note-interaction-dock\s*\{[^}]*position:\s*fixed[^}]*z-index:\s*25/s);
 assert.match(css,/\.note-menu\s*\{[^}]*position:\s*fixed[^}]*bottom:/s);
 assert.match(css,/\.note-modal-mask\s*\{[^}]*position:\s*fixed[^}]*z-index:\s*40/s);
 const iconCSS=fs.readFileSync(path.join(root,'components/mini-icon/mini-icon.wxss'),'utf8');
 const actions=fs.readFileSync(path.join(root,'utils/note-reader-actions.js'),'utf8');
 const wxml=fs.readFileSync(path.join(root,'pages/contentreader/contentreader.wxml'),'utf8');
 const names=new Set([...actions.matchAll(/icon:\s*'([^']+)'/g),...wxml.matchAll(/<mini-icon[^>]+name="([^"{]+)"/g)].map(match=>match[1]));
 for(const name of names)assert.ok(iconCSS.includes('.mi-'+name+' {'),name+' icon missing');
});

test('shared notes use a plain back arrow and keep the fixed actions above the scrolling toolbar', () => {
 const nav = path.join(root, 'components/navigation-bar/navigation-bar');
 for (const ext of ['scss', 'wxss']) {
  const css = fs.readFileSync(nav + '.' + ext, 'utf8');
  assert.match(css, /\.uni-nav--note \.uni-nav-back\s*\{[^}]*background:\s*transparent/);
 }
 const css = fs.readFileSync(path.join(root, 'pages/contentreader/contentreader.wxss'), 'utf8');
 assert.match(css, /\.reader-shared \.note-toolbar\s*\{[^}]*z-index:\s*auto/);
});

test('four reference views keep a single top author and reuse the playing video when commenting',{skip:!fs.existsSync(compiler)},()=>{
 const file='./pages/contentreader/contentreader.wxml';
 const runtime={window:{},console};vm.createContext(runtime);
 vm.runInContext(execFileSync(compiler,[file],{cwd:root,encoding:'utf8',timeout:10000}),runtime);
 const render=runtime.$gwx(file);
 const author={displayName:'庭院设计师',avatar:'wxfile://avatar'};
 const base={__profileAccessMounted:true,contentReady:true,content:{},videoCanFollow:true,mediaErrors:{},interactionAvailable:true,commentCount:26,commentThreads:true,videoStarted:{clip:true},
   commentRows:[{comment_id:'parent',text:'有台阶吗',author:{nickname:'山间清风'},replies:[{comment_id:'child',text:'留了缓坡',is_author:true,author:{nickname:'设计师'}},{comment_id:'later',text:'其他回复'}]}]};
 const media=[{media_id:'view',domId:'reader-media-0',playerKey:'clip',reader_url:'wxfile://garden',url:'wxfile://clip',height:230,width:400}];
 for(const kind of ['gallery','video']) for(const landscape of [false,true]) {
  const view={kind,landscape,media,title:'标题原文',author,bodyText:'设计说明',galleryIndex:0,topics:['#庭院'],poster:'wxfile://cover',immersiveVideo:true};
  const show=(extras={})=>JSON.stringify(render({...base,presentationView:view,...extras}));
  const body=show();
  assert.equal(body.split('庭院设计师').length,2);
  assert.ok(body.indexOf('庭院设计师')<body.indexOf(kind==='gallery'?'presentation-gallery':'presentation-video-shell'));
  for(const action of ['toggleVideoAuthorFollow','toggleNoteLike','toggleNoteFavorite','scrollToNoteComments','openNoteMore']) assert.ok(body.includes(action),action);
  if(kind==='gallery'){
   for(const label of ['#庭院','有台阶吗','留了缓坡','toggleCommentLike','replyToComment','toggleCommentReplies'])assert.ok(body.includes(label),label);
   assert.doesNotMatch(body,/其他回复|video-comment-sheet/);
  }else{
   assert.match(body,/"noteStage":true/);
   assert.equal(body.includes('"noteLandscape":true'),landscape);
   assert.equal(body.includes('stage-caption-wide'),landscape,'横屏视频单独为两行简介预留空间');
   assert.doesNotMatch(body,/有台阶吗|video-comment-sheet/);
   const sheet=show({videoCommentsOpen:true});
   assert.ok(sheet.includes('庭院设计师'));
   for(const label of ['有台阶吗','留了缓坡','video-comment-sheet','closeVideoComments','"noteCompact":true','reader-media-0'])assert.ok(sheet.includes(label),label);
   assert.equal(sheet.split('"tag":"wx-article-video-player"').length,2);
   assert.doesNotMatch(sheet,/标题原文|设计说明|toggleNoteFavorite/);
  }
  assert.doesNotMatch(show({__profileAccessMounted:false}),/庭院设计师|设计说明/);
 }
});
