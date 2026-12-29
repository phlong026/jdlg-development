'use strict';
const assert = require('node:assert/strict');
const test = require('node:test');
const path = require('node:path');
const fs = require('node:fs');
const vm = require('node:vm');

function pageAt(route, wx) {
  let page;
  const source = fs.readFileSync(path.join(__dirname,'../miniprogram/pages', route+'.js'),'utf8');
  vm.runInNewContext(source,{wx, exports:{}, require:()=>({normalizeCosUrl:url=>url}), Page(value){page = value;}});
  page.setData = patch => Object.assign(page.data,patch);
  return page;
}

test('模板尺寸已知时不再请求图片信息，缺尺寸时旧回包不能覆盖当前预览',()=>{
  const requests = [];
  const page = pageAt('templatepreview/templatepreview', {getWindowInfo:()=>({windowWidth:375}), getImageInfo:request=>requests.push(request)});
  page.data.imageUrl = 'https://example.test/wide';
  page.updatePreviewImageHeight(page.data.imageUrl);
  page.data.imageUrl = 'https://example.test/tall';
  page.updatePreviewImageHeight(page.data.imageUrl,300,600);
  const height = page.data.imageHeight;
  assert.equal(requests.length,1);
  requests[0].success({width:600,height:300});
  assert.equal(page.data.imageHeight,height);
});

test('发布作品浏览大图只打开有效图片，不改变用户选定的封面',()=>{
  const previews=[];
  const page = pageAt('release/designerworkpublish',{previewImage:value=>previews.push(value)});
  page.data.imageUrls=['wxfile://a','wxfile://b','wxfile://c'];
  page.onSetCover({currentTarget:{dataset:{index:1}}});
  page.onPreviewImage({currentTarget:{dataset:{url:'wxfile://c'}}});
  page.onPreviewImage({currentTarget:{dataset:{url:'wxfile://removed'}}});
  assert.equal(previews.length,1);
  assert.equal(previews[0].current,'wxfile://c');
  assert.equal(page.data.coverIndex,1);
});
