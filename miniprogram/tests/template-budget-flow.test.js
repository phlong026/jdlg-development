const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const base = path.join(__dirname, '../miniprogram');
const read = name => fs.readFileSync(path.join(base, name), 'utf8');
const reference = { version: 3, rates: {}, master: {
  id: 'new-cn', name: '新中式', footprintArea: 142, buildingArea: 380, floorCount: 3,
  basementType: '全地下室', roofType: '坡屋顶', facadeStyle: '真石漆', windowStandard: '标准型',
} };
const publicDetail = { id: 987, name: '合院', preview_url: 'https://test.local/front.jpg',
  images: JSON.stringify([{ image: 'https://test.local/side.jpg' }, 'https://test.local/front.jpg']),
  budget_reference: reference, price: 20 };

test('广场显示主要工程和图册两种口径，不使用灵石或不完整的计价条件', () => {
  const b = require('../miniprogram/utils/templateBudget');
  assert.deepEqual(b.budgetBadge(reference), { amount: '80.99', label: '参考价', hint: '地上380㎡ · 全地下室' });
  assert.deepEqual(b.budgetBadge({ ...reference, master: { ...reference.master, catalogPrice: 3960000 } }),
    { amount: '396', label: '图册价', hint: '精装交付' });
  for (const invalid of [undefined, {price: 20}, {...reference, version: 0}, {...reference, rates: { 全地下室: -1 }},
    ...[{roofType: '未知'}, {catalogPrice: 0}, {buildingArea: 12}, {floorCount: 0}, {footprintArea: 100.001}].map(o =>
      ({...reference, master:{...reference.master,...o}}))]) assert.equal(b.budgetBadge(invalid), null);
  const c = b.templateBudgetContext(publicDetail, 1);
  assert.equal(c.image, 'https://test.local/side.jpg');
  assert.equal(c.templateId, 987);
  assert.equal(b.templateBudgetContext(publicDetail, 2), null);
  assert.equal(b.templateBudgetContext({...publicDetail, budget_reference:undefined}, 0), null);
  const input = b.referenceInput(c);
  assert.ok(b.isTemplateEstimateInput(input));
  for (const o of [{foundationType:'独立基础'}, {structureType:'砖混结构'}, {buildingArea:100001}, {floorCount:21}])
    assert.equal(b.isTemplateEstimateInput({...input,...o}), false);
});

test('不同账号、模板、发布版本不串用试算，事件通道之外不携带预算或个人资料', () => {
  const b = require('../miniprogram/utils/templateBudget');
  const store = {token:'a',userInfo:{id:7,token:'a'}};
  let nav;
  global.wx = {getStorageSync:k=>store[k],navigateTo(opts){nav=opts}};
  try {
    const c = b.templateBudgetContext(publicDetail, 0);
    const input = {...b.referenceInput(c), buildingArea:400,city:'泉州'};
    b.rememberTemplateEstimate(c, input);
    assert.deepEqual(b.savedTemplateEstimate(c), input);
    assert.equal(b.savedTemplateEstimate({...c,templateId:188}),undefined);
    assert.equal(b.savedTemplateEstimate({...c,reference:{...reference,version:4}}),undefined);
    b.adjustTemplateBudget(c);
    assert.equal(nav.url,'/pages/aicost/aicost?source=template_budget');
    b.consultTemplate(c,input);
    assert.equal(nav.url,'/pages/customerservice/customerservice?source=template_budget');
    const events = {};
    const channel = {once(k,fn){events[k]=fn},emit(k,v){events[k]?.(v)}};
    nav.success({eventChannel:channel});
    store.token='b'; store.userInfo={id:9,token:'b'};
    assert.equal(b.savedTemplateEstimate(c),undefined);
    let received = 'pending';
    b.receiveTemplateConsultation({getOpenerEventChannel:()=>channel}, data=>{received=data});
    assert.equal(received,null);
  } finally { delete global.wx; }
});

test('双列价格单独点击，详情保留原操作，并按当前公开图发起咨询', () => {
  const list = read('pages/template/template.wxml');
  assert.equal(list.split('catchtap="onBudgetTap"').length-1,2);
  const detail = read('pages/templatesquaredetails/templatesquaredetails.wxml');
  assert.ok(detail.indexOf('bindtap="onBudgetTap"')>detail.indexOf('class="headline-top"'));
  assert.ok(detail.indexOf('bindtap="onTemplateConsult"')<detail.indexOf('class="template-desc-block"'));
  for (const text of ['另存为图文笔记','onMakeSame','下载','分享','收藏','点赞']) assert.ok(detail.includes(text),text);
  let page, nav;
  global.wx = { getStorageSync(){return ''},navigateTo(o){nav=o} };
  try {
    const b = require('../miniprogram/utils/templateBudget');
    for(const [name,idx] of [['template',0],['templatesquaredetails',1]]){
      vm.runInNewContext(read('pages/'+name+'/'+name+'.js'),{
        exports:{},Page(o){page=o},wx:global.wx,console,
        require(id){return id.endsWith('/templateBudget')?b:id.endsWith('/asset')?require('../miniprogram/utils/asset'):{}},
      });
      const context = b.templateBudgetContext(publicDetail,idx);
      Object.assign(page.data,{templateId:987, currentImageIndex:idx, template:publicDetail,
        publicShareImages:[publicDetail.preview_url, context.image],imageList:[publicDetail.preview_url,context.image],
        budget:b.budgetBadge(reference),displayCards:[{id:987,targetType:'template',budget:b.budgetBadge(reference)}]});
      page.publicTemplate=publicDetail;
      page.onBudgetTap({currentTarget:{dataset:{id:987}}});
      assert.equal(nav.url,'/pages/aicost/reference?id=987&imageIndex='+idx);
      if(idx){
        page.onTemplateConsult();
        const events={};
        const channel={once(k,f){events[k]=f},emit(k,v){events[k]?.(v)}};
        nav.success({eventChannel:channel});
        b.receiveTemplateConsultation({getOpenerEventChannel:()=>channel}, value=>{
          assert.equal(value.context.image,context.image);
          assert.equal(value.input,undefined);
        });
      }
    }
  } finally {delete global.wx;}
});

const compiler = process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
test('微信编译的两列仅对已发布的主要工程价说明未计范围，图册不混价', {skip:!fs.existsSync(compiler)},()=>{
  const file='miniprogram/pages/template/template.wxml';
  const ctx={window:{},console};
  vm.runInNewContext(require('node:child_process').execFileSync(compiler,[file],{encoding:'utf8',cwd:path.dirname(base)}),ctx);
  let p;
  vm.runInNewContext(read('pages/template/template.js'),{exports:{},console,Page(o){p=o},require(){return {}}});
  p.setData=function(data){Object.assign(this.data,data)};
  p.scheduleImageSizeProbe=()=>{};
  const b = require('../miniprogram/utils/templateBudget');
  const card=(id,ref)=>({id,cardKey:String(id),displayTitle:'新中式',tags:[],targetType:'template',image:'a.jpg',budget:b.budgetBadge(ref)});
  const render=cards=>{
    p.syncWaterfallCards(cards);
    const tree=ctx.$gwx(file)({...p.data,__profileAccessMounted:true});
    const text=n=>typeof n==='string'?n:(n.children||[]).map(text).join('');
    return text(tree);
  };
  const catalog=card(188,{...reference,master:{...reference.master,catalogPrice:3960000}});
  const plain=card(66,null);
  const mixed=render([card(987,reference),catalog,plain]);
  for(const msg of ['80.99万','396万','精装交付','桩基','庭院']) assert.ok(mixed.includes(msg),msg);
  assert.ok(!render([catalog,plain]).includes('桩基'));
  assert.ok(!render([plain]).includes('参考价'));
});

test('旧相对图地址、COS 域名和图片对象按服务器顺序解析，非法图片不影响下一张',()=>{
  const b=require('../miniprogram/utils/templateBudget');
  assert.deepEqual(b.templateGallery({
    preview_url:' /cover.jpg ',thumbnail:'thumb.jpg',
    images:[{image:'data:invalid',url:'//static.jiadilingguang.com/side.jpg'},
      'cover.jpg','./a.jpg','http://a@host/secret',false,'','a b.jpg','///img.jpg','?empty',
      {image:'//jiadilingguangcos-1393500756.cos.ap-chongqing.myqcloud.com/side.jpg'}, {preview_url:'/back.jpg'}]
  }),['https://api.jiadilingguang.com/cover.jpg','https://static.jiadilingguang.com/side.jpg',
      'https://api.jiadilingguang.com/./a.jpg','https://api.jiadilingguang.com/back.jpg']);
  assert.deepEqual(b.templateGallery({preview_url:'file://foo',thumbnail:'abc.jpg'}),['https://api.jiadilingguang.com/abc.jpg']);
  const badge=b.budgetBadge({...reference,master:{...reference.master,footprintArea:100,buildingArea:270}});
  assert.equal(badge.amount,'57.40');
});

test('广场在下拉刷新后清理旧的公开详情，保留当前筛选，已解绑的条目恢复原样',async t=>{
  const b=require('../miniprogram/utils/templateBudget'),perf=require('../miniprogram/utils/perf');
  const cacheKey='template-detail:public:987';
  let page,requestCount=0,stopped=0;
  const wx={request(o){
    requestCount++;
    assert.equal(o.data.main_tab,'villa');
    o.success({statusCode:200,data:{code:0,data:{total:2,list:[{...publicDetail,main_tab:'villa',
      budget_reference:requestCount===1?reference:null},{id:5,main_tab:'villa',price:3960000}]}}});
  },stopPullDownRefresh(){stopped++}};
  vm.runInNewContext(read('pages/template/template.js'),{exports:{},wx,console,Page(o){page=o},
    require(id){return id.endsWith('/templateBudget')?b:id.endsWith('/perf')?perf:id.endsWith('/asset')?
      require('../miniprogram/utils/asset'):{}},
  });
  Object.assign(page,{setData(o){Object.assign(this.data,o)},scheduleImageSizeProbe(){},warmLeadingCards(){}});
  Object.assign(page.data,{mainTabs:[{label:'乡墅',value:'villa'}],currentMainTabIndex:0,loading:false,subTabs:[],thirdTabs:[]});
  await page.loadTemplates(true);
  assert.equal(page.data.displayCards[0].budget.amount,'80.99');
  assert.equal(page.data.displayCards[1].budget,null);
  assert.equal(page.data.displayCards[0].budget_reference,undefined);
  perf.setPageCache(cacheKey,publicDetail,60000);
  perf.setPageCache(cacheKey+':pending',Promise.resolve(publicDetail),60000);
  t.after(()=>perf.clearPageCache(cacheKey+':pending'));
  t.after(()=>perf.clearPageCache(cacheKey));
  await page.onPullDownRefresh();
  assert.equal(stopped,1);
  assert.equal(requestCount,2);
  assert.equal(perf.getPageCache(cacheKey),null);
  assert.equal(perf.getPageCache(cacheKey+':pending'),null);
  assert.equal(page.data.displayCards[0].budget,null);
  assert.equal(page.data.hasBuildingBudget,false);
  assert.equal(page.getCurrentMainTab().value,'villa');
});

test('瀑布流跨页追加首次出现的工程参考价，不重发已渲染列，也不因追加图册价丢失范围说明', () => {
  let page;
  vm.runInNewContext(read('pages/template/template.js'), { exports:{}, console, Page(o){page=o}, require(){return {}} });
  const patches = [];
  page.setData = function(data) {
    patches.push(data);
    for (const [key,value] of Object.entries(data)) {
      const i = key.indexOf('[');
      if (i > 0) this.data[key.slice(0,i)][Number(key.slice(i+1,-1))] = value;
      else this.data[key] = value;
    }
  };
  const card = (id, label) => ({id,cardKey:String(id),displayTitle:'新中式',tags:[],targetType:'template',image:'a.jpg',budget:label ? {label} : null});
  page.syncWaterfallCards([card(1,'图册价'),card(2,null)]);
  assert.equal(page.data.hasBuildingBudget,false);
  const first = page.data.leftColumnCards[0];
  page.syncWaterfallCards([card(3,'参考价')],true);
  assert.equal(page.data.hasBuildingBudget,true);
  page.syncWaterfallCards([card(4,'图册价')],true);
  assert.equal(page.data.hasBuildingBudget,true);
  assert.equal(page.data.leftColumnCards[0],first);
  assert.deepEqual(Array.from(page.data.displayCards, x=>x.id),[1,2,3,4]);
  for (const patch of patches.slice(1)) {
    for (const key of ['displayCards','leftColumnCards','rightColumnCards']) assert.equal(Object.hasOwn(patch,key),false);
  }
  page.syncWaterfallCards([]);
  assert.equal(page.data.hasBuildingBudget,false);
});

test('账号解锁的私有图不进入预算或咨询，改用公开封面之前二次核验模板并取得确认', t => {
  const b = require('../miniprogram/utils/templateBudget');
  let page, confirmation;
  const nav = [];
  const wx = { getStorageSync(){return 'fixture'}, showToast(){}, showModal(o){confirmation=o}, navigateTo(o){nav.push(o)} };
  global.wx = wx;
  t.after(() => { delete global.wx; });
  vm.runInNewContext(read('pages/templatesquaredetails/templatesquaredetails.js'), {
    exports:{}, console, wx, Page(o){page=o},
    require(id){return id.endsWith('/templateBudget')?b:id.endsWith('/asset')?require('../miniprogram/utils/asset'):{}},
  });
  page.publicTemplate=publicDetail;
  const privateImage='https://test.local/private.jpg';
  Object.assign(page.data,{templateId:987, template:{...publicDetail,preview_url:privateImage},
    budget:b.budgetBadge(reference),currentImageIndex:0,imageList:[privateImage],publicShareImages:[publicDetail.preview_url]});
  assert.equal(page.selectedPublicSource(),null);
  page.onBudgetTap();
  assert.equal(nav[0].url,'/pages/aicost/reference?id=987&imageIndex=0');
  page.onTemplateConsult();
  assert.equal(nav.length,1);
  confirmation.success({confirm:false});
  assert.equal(nav.length,1);
  page.onTemplateConsult();
  page.publicTemplate=null;
  confirmation.success({confirm:true});
  assert.equal(nav.length,1);
});
