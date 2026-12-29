'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const path = require('node:path');
const fs = require('node:fs');
const vm = require('node:vm');
const patch = require('./apply-page-data');
const dir = path.resolve(__dirname, '../miniprogram/pages/template');
const image = i => 'https://static.jiadilingguang.com/derived_images/templates/public/key-' + i + '_list_thumb.jpg';
const tick = () => new Promise(resolve => setTimeout(resolve, 20));
const columns=['leftColumnCards','rightColumnCards'];
const mountedCards=page=>columns.flatMap(k=>page.data[k]);
const cards = (at = 0, main = 'home') => ({
  page: 1, page_size: 12, view: 'cards', main_tab: main, snapshot_id: '769', has_more: true, total: 36,
  list: Array.from({length:12}, (_,i) => ({id:at+i+1, main_tab:main, name:'案例',thumbnail:image(at+i+1),image_width:480,image_height:320})),
});
function samePairs(){
  const data=cards();
  data.list.slice(6).forEach((c,i)=>c.thumbnail=image(30+i%3));
  return data;
}
function exercise(config = {}, opts = {}) {
  const calls=[], images=[], patches=[], globalData={designerTemplateEntry:opts.jump};
  let page;
  const wx={
    getStorageSync(){return '';},showToast(){},
    getNetworkType: opts.network === null ? undefined : opts.network || (o => o.success({networkType:'wifi',weakNet:!!opts.weak})),
    getImageInfo(o){images.push(o);},
    request(o) {
      calls.push(o);
      const data = o.url.endsWith('tab-config') ? {main_tabs:[{label:'乡墅',value:'home'},{label:'庭院',value:'yard'}],square_exact:true,...config} :
        {...cards(o.data.page===2 ? 12:0,o.data.main_tab),page:o.data.page};
      o.success({statusCode:200,data:{code:0,data}});
    },
  };
  vm.runInNewContext(fs.readFileSync(path.join(dir,'template.js'),'utf8'),{
    wx, console, getApp:()=>({globalData}),exports:{},Page:d=>{page=d;},setTimeout,clearTimeout,
    require:name=>require(path.resolve(dir,name)),
  });
  page.setData=(p,cb)=>{patches.push(p);patch(page.data,p);cb?.();};
  page.onShow();
  return {page,calls,images,patches};
}
test('默认入口使用同一条分类响应的12张卡片，下一页沿用原快照',async()=>{
  const {page,calls}=exercise({first_cards:cards()});
  await page.initializePage();
  assert.equal(calls.length,1);
  assert.equal(calls[0].data.first_cards,1);
  assert.equal(page.data.displayCards.length,12);
  assert.equal(page.data.page,2);
  await page.onReachBottom();
  assert.equal(calls.length,2);
  assert.equal(calls[1].data.snapshot_id,'769');
  assert.equal(page.data.displayCards.length,24);
  page.onUnload();
});
test('旧版本、分类不符、缺失快照和不匹配的卡片均只按当前条件补拉一次',async()=>{
  const wrong=cards(50);wrong.list[3].main_tab='other';
  for(const value of [undefined,cards(50,'yard'),{...cards(50),snapshot_id:'0'},wrong,{...cards(50),page:2},{...cards(50),view:'full'}]){
    const {page,calls}=exercise({first_cards:value});
    await page.initializePage();
    assert.equal(calls.length,2);
    assert.equal(page.data.displayCards[0].id,1);
    assert.equal(page.data.listRetryMode,'');
    page.onUnload?.();
  }
});
test('有定向入口时不额外请求默认卡片，分类响应中意外附带的默认页也不覆盖它',async()=>{
  const {page,calls}=exercise({first_cards:cards(80)},{jump:'yard'});
  await page.initializePage();await tick();
  assert.equal(calls.length,2);
  assert.ok(!calls[0].data?.first_cards);
  assert.equal(calls[1].data.main_tab,'yard');
  assert.equal(page.data.displayCards[0].id,1);
  page.onUnload?.();
});
test('分类正常但首批查询繁忙时保留分类，只在用户重试后发起新请求',async()=>{
  const {page,calls}=exercise({first_cards_error:503});
  await page.initializePage();
  assert.equal(calls.length,1);assert.equal(page.data.listRetryMode,'first');
  assert.equal(page.data.mainTabs[0].value,'home');
  await page.retryTemplateList();
  assert.equal(calls.length,2);assert.equal(page.data.displayCards.length,12);
  page.onUnload();
});
const onlinePrefix='https://static.jiadilingguang.com/ai_assets/derived_images/templates/album_upload/';
const onlineThumb=i=>onlinePrefix+i.toString(16).padStart(40,'0')+'_list_thumb.jpg';
function onlineCards() {
  const list=cards();
  list.list.forEach((c,i)=>c.thumbnail=onlineThumb(i));
  return list;
}
function firstImageLoaded(page,override={}) {
  const column=columns[0];
  const card=page.data[column][0];
  page.onCardImageLoad({currentTarget:{dataset:{column,index:0,key:card.cardKey,src:card.image,...override}},
    detail:{width:480,height:320}});
}
test('优先让首屏取得带宽，可信首图回调只释放一次，无回调也不会卡住',async()=>{
  const {page,patches}=exercise({first_cards:onlineCards()});
  await page.initializePage();
  await tick();
  const pending=()=>mountedCards(page).filter(c=>c.thumbPending).length;
  assert.equal(pending(),6);
  firstImageLoaded(page,{key:'old'});
  firstImageLoaded(page,{src:image(99)});
  assert.equal(pending(),6);
  const before=patches.length;
  firstImageLoaded(page);
  firstImageLoaded(page);
  assert.equal(pending(),0);
  assert.equal(patches.length,before+1);
  page.syncWaterfallCards(page.data.displayCards);
  assert.equal(pending(),6);
  await new Promise(resolve=>setTimeout(resolve,200));
  assert.equal(pending(),0);
  page.onUnload();
});
test('线上路径网络检测晚回时，首张就绪前不主动争抢带宽，离场会取消',async()=>{
  for(const hide of [true,false]){
    let wifi;
    const {page}=exercise({first_cards:onlineCards()},{network:o=>{wifi=o;}});
    await page.initializePage();
    wifi.success({networkType:'wifi'});
    assert.ok(mountedCards(page).every(c=>!c.thumbEager&&!c.thumbPending));
    if(hide)page.onHide();
    firstImageLoaded(page);
    assert.equal(mountedCards(page).filter(c=>c.thumbEager).length,hide?0:6);
    page.onUnload();
  }
});
test('线上 ai_assets 已有的缩略图沿用首屏调度，查询、错层和其他资源保持懒加载',async()=>{
  for (const kind of ['online','weak','other']) {
    const list=cards();
    list.list.forEach((c,i)=>{
      const url=onlineThumb(i);
      c.thumbnail=kind==='other'?[
        url+'?sig=x',url+'#fragment',url.replace('album_upload/', 'nested/album/'),
        url.replace('album_upload', '%2e%2e'),url.replace('album_upload', 'a.b'),
        url.replace('_list_thumb.jpg','_detail_preview.jpg'),
      ][i%6]:url;
    });
    const {page,images}=exercise({first_cards:list},{weak:kind==='weak'});
    await page.initializePage();
    firstImageLoaded(page);
    await tick();
    const direct=mountedCards(page).filter(c=>c.thumbEager);
    assert.equal(direct.length,kind==='online'?6:0,kind);
    assert.equal(images.length,0);
    assert.ok(direct.every(c=>c.image===onlineThumb(c.id-1)));
    page.onUnload();
  }
});
test('独立缩略图在首批六张挂载后一次更新，免去额外探测、临时文件和逐张回写',async()=>{
  const {page,images,patches}=exercise({first_cards:cards()});
  await page.initializePage();
  const extra=columns.flatMap(k=>page.data[k].slice(3,6));
  assert.equal(extra.length,6);
  assert.ok(extra.every(c=>c.thumbPending));
  const before=patches.length;
  await tick();
  assert.equal(images.length,0);
  assert.equal(patches.length-before,1);
  assert.ok(extra.every(c=>!c.thumbPending&&c.thumbEager&&!c.thumbPath));
  assert.ok(columns.flatMap(k=>page.data[k].slice(0,3)).every(c=>!c.thumbEager&&!c.thumbPending));
  const column='leftColumnCards',index=3,card=page.data[column][index];
  const fail=src=>page.onThumbnailError({currentTarget:{dataset:{column,index,key:card.cardKey,src,eager:true}}});
  fail(image(95));assert.equal(card.thumbEager,true);
  fail(card.image);
  assert.ok(!card.thumbEager&&!card.thumbPending);
  const after=patches.length;
  fail(card.image);assert.equal(patches.length,after);
  await page.onReachBottom();await tick();
  assert.equal(mountedCards(page).length,24);
  assert.ok(columns.flatMap(k=>page.data[k].slice(6)).every(c=>!c.thumbEager));
  assert.equal(images.length,6);
  page.onUnload();
});
test('后六张中重复的公开缩略图共用临时路径，临时文件损坏可回退',async()=>{
  const {page,images,patches}=exercise({first_cards:samePairs()});
  await page.initializePage();await tick();
  const extra=columns.flatMap(k=>page.data[k].slice(3,6));
  assert.equal(images.length,3);
  assert.deepEqual(images.map(o=>o.src).sort(),[...new Set(extra.map(c=>c.image))].sort());
  assert.ok(extra.every(c=>c.thumbPending));
  const src=images[0].src;
  const column=columns.find(k=>page.data[k].some(c=>c.image===src));
  const index=page.data[column].findIndex(c=>c.image===src);
  const local='wxfile://tmp/ready.jpg';
  const count=patches.length;
  images[0].success({path:local,width:480,height:320});
  images.slice(1).forEach(o=>o.fail({errMsg:'offline'}));
  await tick();
  assert.equal(page.data[column][index].thumbPath,local);
  assert.ok(patches.slice(count).every(p=>!p.displayCards&&!p.leftColumnCards&&!p.rightColumnCards));
  const card=page.data[column][index];
  const fire=tmp=>page.onThumbnailError({currentTarget:{dataset:{column,index,key:card.cardKey,src,local:tmp}}});
  fire('wxfile://expired');assert.equal(card.thumbPath,local);
  fire(local);assert.equal(card.thumbPath,'');assert.equal(card.image,src);
  assert.ok(columns.every(k=>page.data[k].every(c=>!c.thumbPending)));
  page.onUnload();
});
test('弱网、外站、付费原图路径和带凭据的 URL 不触发主动加载',async()=>{
  for(const weak of [true,false]){
    const data=cards();
    if(!weak)data.list.forEach((c,i)=>c.thumbnail=['https://external.example/x_list_thumb.jpg',image(i)+'?sig=x','https://static.jiadilingguang.com/private/image.jpg','https://static.jiadilingguang.com/derived_images/templates/file_detail_preview.jpg'][i%4]);
    const {page,images}=exercise({first_cards:data},{weak});
    await page.initializePage();await tick();
    assert.equal(images.length,0);
    assert.ok(mountedCards(page).every(c=>!c.thumbPending&&!c.thumbEager));
    page.onUnload?.();
  }
});
test('隐藏、重新展示与换分类后不接收旧缩略图，原生回调缺席时仍能加载',async()=>{
  const {page,images}=exercise({first_cards:samePairs()});
  await page.initializePage();await tick();
  assert.equal(images.length,3);
  page.onHide();page.onShow();
  for (const req of images)req.success({path:'wxfile://stale'});
  const restored=()=>[...page.data.leftColumnCards,...page.data.rightColumnCards].every(c=>!c.thumbPath&&!c.thumbPending);
  assert.ok(restored());
  page.syncWaterfallCards(page.data.displayCards);
  await tick();
  const stale=images.slice(3);
  assert.equal(stale.length,3);
  page.syncWaterfallCards(page.data.displayCards);
  stale.forEach(o=>o.success({path:'wxfile://stale'}));
  await new Promise(resolve=>setTimeout(resolve,1100));
  assert.ok(restored());
  page.onUnload();
});

test('缺少网络检测、网络未知或离场的页面不启动主动加载',async()=>{
  for(const network of [null,()=>{},o=>o.success({networkType:'unknown'})]){
    const {page,images}=exercise({first_cards:cards()},{network});
    await page.initializePage();await tick();
    assert.equal(images.length,0);
    assert.ok(mountedCards(page).every(c=>!c.thumbPending&&!c.thumbEager));
    page.onUnload();
  }
  for(const action of ['onHide','onUnload']){
    const {page,images,patches}=exercise({first_cards:cards()});
    await page.initializePage();page[action]();
    const count=patches.length;
    await tick();
    assert.equal(images.length,0);
    assert.equal(patches.length,count);
    if(action==='onHide')assert.ok(mountedCards(page).every(c=>!c.thumbPending&&!c.thumbEager));
  }
});
test('后半页不抢先重取首屏已经挂载的同一张图，切页也不再回写旧卡片',async()=>{
  const data=cards();
  data.list[6].thumbnail=data.list[0].thumbnail;
  const {page,images}=exercise({first_cards:data});
  await page.initializePage();await tick();
  assert.equal(images.length,0);
  assert.ok(mountedCards(page).filter(c=>c.image===image(1)).every(c=>!c.thumbPending&&!c.thumbEager));
  assert.equal(mountedCards(page).filter(c=>c.thumbEager).length,5);
  page.syncWaterfallCards(page.data.displayCards);
  page.syncWaterfallCards([]);
  await tick();
  assert.equal(mountedCards(page).length,0);
  page.onUnload();
});
test('卸载后才返回的分类配置不能重新挂载卡片或发起请求',async()=>{
  const {page,calls,patches}=exercise();
  const start=page.initializePage();
  page.onUnload();
  await start;
  assert.equal(calls.length,1);
  assert.equal(patches.length,0);
});

test('网络检测未完成和上次入场的迟到结果不会开启弱网预取',async()=>{
  const profiles=[];
  const {page,images}=exercise({first_cards:cards()},{network:o=>profiles.push(o)});
  await page.initializePage();await tick();
  assert.equal(images.length,0);
  page.onHide();
  page.onShow();
  profiles[1].success({networkType:'3g'});
  profiles[0].success({networkType:'wifi'});
  page.syncWaterfallCards(page.data.displayCards);
  await tick();
  assert.equal(images.length,0);
  page.onUnload();
});

test('后半页多卡片复用同一张缩略图时仅准备一次，所有对应卡片可展示',async()=>{
  const data=cards();
  data.list.slice(6).forEach(c=>c.thumbnail=image(21));
  const {page,images}=exercise({first_cards:data});
  await page.initializePage();await tick();
  assert.equal(images.length,1);
  images[0].success({path:'wxfile://tmp/same.jpg'});
  for(const col of [page.data.leftColumnCards,page.data.rightColumnCards]){
    assert.ok(col.slice(3).every(c=>!c.thumbPending&&c.thumbPath==='wxfile://tmp/same.jpg'));
  }
  page.onUnload();
});

const wcc=process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
test('微信编译后的两列先挂载前六张，后六张独立图直接加载，重复图等待临时路径',{skip:!fs.existsSync(wcc)},async()=>{
  const file='miniprogram/pages/template/template.wxml';
  const ctx={window:{},console};
  vm.runInNewContext(require('node:child_process').execFileSync(wcc,[file],{encoding:'utf8',cwd:path.resolve(__dirname,'..')}),ctx);
  const {page,images}=exercise({first_cards:cards()});
  await page.initializePage();
  function mounted(source=page){
    const tree=ctx.$gwx(file)({...source.data,__profileAccessMounted:true});
    const srcs=[];
    function walk(node){
      if(node.attr?.class==='template-card-image')srcs.push(node.attr);
      for(const child of node.children||[])walk(child);
    }
    walk(tree);
    return srcs;
  }
  const first=mounted();
  assert.equal(first.length,6);
  await tick();
  const next=mounted();
  assert.equal(next.length,12);
  assert.equal(images.length,0);
  const firstSrcs=first.map(a=>a.src);
  assert.deepEqual(next.filter(a=>a.lazyLoad).map(a=>a.src),firstSrcs);
  const direct=next.filter(a=>a.lazyLoad===false);
  assert.equal(direct.length,6);
  assert.ok(direct.every(a=>a['data-eager']===true&&a.src===a['data-src']));
  const slot=direct[0];
  page.onThumbnailError({currentTarget:{dataset:{column:slot['data-column'],index:slot['data-index'],key:slot['data-key'],src:slot.src,eager:true}}});
  const fallback=mounted().find(a=>a.src===slot.src);
  assert.ok(fallback.lazyLoad&&!fallback['data-eager']);
  const repeated=exercise({first_cards:samePairs()});
  await repeated.page.initializePage();await tick();
  assert.deepEqual(mounted(repeated.page).map(a=>a.src),firstSrcs);
  const local=repeated.images.map((_,i)=>'wxfile://tmp/'+i+'.jpg');
  repeated.images.forEach((o,i)=>o.success({path:local[i]}));
  assert.deepEqual(mounted(repeated.page).map(a=>a.src).sort(),[...firstSrcs,...local,...local].sort());
  repeated.page.onUnload();
  let wifi;
  const late=exercise({first_cards:cards()},{network:o=>{wifi=o;}});
  await late.page.initializePage();
  const lazy=mounted(late.page);
  assert.ok(lazy.length===12 && lazy.every(a=>a.lazyLoad));
  wifi.success({networkType:'wifi'});
  await tick();
  const promoted=mounted(late.page);
  assert.deepEqual(promoted.map(a=>a.src),lazy.map(a=>a.src));
  assert.equal(promoted.filter(a=>a.lazyLoad===false).length,6);
  late.page.onUnload();
  page.onUnload();
});

test('网络信息晚于列表时仅就地调整独立缩略图的懒加载，已挂载地址不重取',async()=>{
  for(const kind of ['wifi','4g','5g','3g','unknown','hidden','weak','duplicates']){
    let pending;
    const {page,images,patches}=exercise({first_cards:kind==='duplicates'?samePairs():cards()},{network:o=>{pending=o;}});
    await page.initializePage();
    const count=patches.length;
    const before=mountedCards(page).map(card=>card.image);
    if(kind==='hidden')page.onHide();
    pending.success({networkType:['weak','hidden','duplicates'].includes(kind)?'wifi':kind,weakNet:kind==='weak'});
    await tick();
    const active=['wifi','4g','5g'].includes(kind);
    assert.equal(images.length,0);
    assert.equal(patches.length,count+(active?1:0),kind);
    if(active)assert.ok(Object.keys(patches.at(-1)).every(key=>key.endsWith('.thumbEager')));
    assert.deepEqual(mountedCards(page).map(card=>card.image),before);
    assert.ok(mountedCards(page).every(card=>!card.thumbPending));
    assert.deepEqual(mountedCards(page).filter(card=>card.thumbEager).map(card=>card.image).sort(),active?cards().list.slice(6).map(card=>card.thumbnail).sort():[]);
    page.onUnload();
  }
});
