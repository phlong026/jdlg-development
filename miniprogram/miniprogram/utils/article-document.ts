// @ts-nocheck
'use strict';

const LAYOUT_TAG=/^<\/?(?:section|div|p|span|strong|b|em|i|u|s|br|h[1-6]|blockquote|ul|ol|li|figure|figcaption|table|thead|tbody|tfoot|tr|td|th|hr|code|pre)(?: (?:style="[^"]*"|colspan="\d+"|rowspan="\d+"))*?>$/;
const LAYOUT_BACKGROUND=/<(section|div) data-background-media-id="([A-Za-z0-9_-]{8,128})"(?: style="([^"]*)")?>/;
const LAYOUT_IMAGE=/<img data-media-id="([A-Za-z0-9_-]{8,128})"( alt="[^"]*")?(?: style="([^"]*)")?>/;
const LAYOUT_NATIVE_IMAGE=/<img\b([^>]*)>/;
const LAYOUT_VIDEO_TAG=/^(?:<jd-video data-media-id="[A-Za-z0-9_-]{8,128}"(?: style="[^"]*")?>|<\/jd-video>)$/;

function safeLayout(layout) {
 if(/(?:\b(?:src|href|on[a-z]+)=|<\/?(?:script|style|iframe|object|embed|svg|audio|link|meta)\b|url\s*\(|expression\s*\(|@import|\\|(?:^|[^a-z0-9_-])(?:position|z-index|transform|filter|visibility|opacity|content|behavior)\s*:)/i.test(layout))throw new Error('原排版正文含不安全内容');
 const tokens=layout.match(/<[^>]*>/g)||[];
 for(const token of tokens){if(!LAYOUT_TAG.test(token)&&LAYOUT_IMAGE.exec(token)?.[0]!==token&&!LAYOUT_VIDEO_TAG.test(token)&&LAYOUT_BACKGROUND.exec(token)?.[0]!==token)throw new Error('原排版正文布局无效');}
}
function escapeAttribute(value){return String(value).replace(/&/g,'&amp;').replace(/"/g,'&quot;').replace(/</g,'&lt;').replace(/>/g,'&gt;');}
const VOID_LAYOUT_TAGS=new Set(['br','hr','img']);
function layoutTagName(token){const match=/^<\/?([a-z0-9-]+)/.exec(token);return match&&match[1];}
function layoutStyle(token){const match=/\sstyle="([^"]*)"/.exec(token);return match?match[1]:'';}
const HAS_LAYOUT_WIDTH=/(?:^|;)(?:width|max-width):/;
const LAYOUT_LENGTH=/^(?:0|\d+(?:\.\d+)?(?:px|em|rem|%))$/;
function responsiveWidth(style, image=false){
 const declarations=[];
 let authoredMax='';
 for(const declaration of style.split(';')){
  const property=declaration.split(':',1)[0];
  if(property==='max-width'){
   authoredMax=declaration.slice('max-width:'.length);
   continue;
  }
  if(!property||property==='box-sizing'||image&&['height','min-height','max-height'].includes(property))continue;
  declarations.push(declaration);
 }
 const maxPercent=authoredMax.endsWith('%')&&Number(authoredMax.slice(0,-1))<=100;
 declarations.push('max-width:'+(maxPercent?authoredMax:'100%'));
 // Keep a smaller absolute author constraint when CSS min() is available.
 if(LAYOUT_LENGTH.test(authoredMax)&&!authoredMax.endsWith('%'))declarations.push('max-width:min(100%,'+authoredMax+')');
 declarations.push('box-sizing:border-box');
 if(image)declarations.push('height:auto');
 return declarations.join(';');
}
function articleMediaSize(asset, width, windowHeight){
 let intrinsicWidth=Number(asset.width), intrinsicHeight=Number(asset.height);
 if(!(intrinsicWidth>0&&intrinsicHeight>0&&Number.isFinite(intrinsicWidth)&&Number.isFinite(intrinsicHeight))){
  [intrinsicWidth,intrinsicHeight]=asset.kind==='video'?[16,9]:[3,4];
 }
 const availableWidth=Math.max(1,Math.round(Number(width)||375));
 const maxHeight=Math.max(1,Math.round((Number(windowHeight)||667)*0.68));
 const scale=Math.min(availableWidth/intrinsicWidth,maxHeight/intrinsicHeight);
 return {width:Math.max(1,Math.round(intrinsicWidth*scale)),height:Math.max(1,Math.round(intrinsicHeight*scale)),intrinsicWidth,intrinsicHeight};
}
function layoutImageWidth(style, width, intrinsicWidth){
 const available=Math.max(1,Math.round(Number(width)||375));
 let authored=null,maximum=available;
 for(const declaration of String(style||'').split(';')){
  const [rawProperty,rawValue]=declaration.split(':',2);
  const property=String(rawProperty||'').trim(),value=String(rawValue||'').trim();
  if(property!=='width'&&property!=='max-width')continue;
  const match=/^(\d+(?:\.\d+)?)(px|%)$/.exec(value);
  if(!match)continue;
  const pixels=match[2]==='%'?available*Number(match[1])/100:Number(match[1]);
  if(property==='width')authored=Math.min(authored===null?pixels:authored,pixels);
  else maximum=Math.min(maximum,pixels);
 }
 // 与富文本一致：没有显式宽度时按原图尺寸展示，不把小编图放大到整栏。
 if(authored===null)authored=Number(intrinsicWidth)>0?Number(intrinsicWidth):available;
 return Math.max(1,Math.min(available,Math.round(Math.min(authored,maximum))));
}
// 原排版内的前景图跟随作者宽度，只按原图比例推导高度，不套用整块媒体的视口限高。
function inlineImageSize(asset,width){
 let intrinsicWidth=Number(asset.width),intrinsicHeight=Number(asset.height);
 if(!(intrinsicWidth>0&&intrinsicHeight>0&&Number.isFinite(intrinsicWidth)&&Number.isFinite(intrinsicHeight))){intrinsicWidth=3;intrinsicHeight=4;}
 const displayWidth=Math.max(1,Math.round(Number(width)||375));
 return {width:displayWidth,height:Math.max(1,Math.round(displayWidth*intrinsicHeight/intrinsicWidth)),intrinsicWidth,intrinsicHeight};
}
function usableAssetURL(asset){const url=asset&&(asset.local_path||asset.url);return url&&(asset.local_path||/^https:\/\//.test(url))?url:'';}
const MISSING_IMAGE='<span class="article-media-missing">素材加载失败，可重试</span>';
function replaceLayoutImages(html,assets,privateReader,nativeForeground=false){
 return String(html).replace(new RegExp(LAYOUT_IMAGE.source,'g'),(_,id,alt='',style='')=>{
  const asset=assets.get(id);
  if(!asset)return MISSING_IMAGE;
  if(asset.kind!=='image')throw new Error('原排版正文媒体类型无效');
  const url=usableAssetURL(asset);
  if(!url){
   if(nativeForeground)return '<img data-media-id="'+escapeAttribute(id)+'"'+alt+' style="'+responsiveWidth(style,true)+'">';
   return privateReader?'<span class="article-media-missing" data-reader-image-id="'+escapeAttribute(id)+'">'+(asset.preview_error?'图片加载失败':'待加载图片')+'</span>':MISSING_IMAGE;
  }
  return '<img src="'+escapeAttribute(url)+'"'+alt+(nativeForeground?' data-media-id="'+escapeAttribute(id)+'"':'')+' style="'+responsiveWidth(style,true)+'">';
 });
}
function meaningfulLayout(html){return /<img\b|data-background-media-id=/.test(html)||html.replace(/<[^>]*>/g,'').trim()!=='';}
function balancedLayoutParts(layout,options={}){
 const tokens=layout.match(/<[^>]*>|[^<]+/g)||[],parts=[];let fragment=[],fragmentImages=[],videoOpen=false;
 const stack=[];
 const pushHTML=tokens=>{
  const html=tokens.join('');
  if(meaningfulLayout(html))parts.push({kind:'layout',html,tokens,images:fragmentImages});
  fragmentImages=[];
 };
 for(const token of tokens){
  const video=/^<jd-video data-media-id="([A-Za-z0-9_-]{8,128})"(?: style="([^"]*)")?>$/.exec(token);
  if(video){
   if(videoOpen)throw new Error('原排版正文布局无效');
   pushHTML(fragment.concat(stack.slice().reverse().map(item=>'</'+item.tag+'>')));
   const style=[...stack.map(item=>item.style),video[2]||''].filter(Boolean).join(';');
   parts.push({kind:'video-ref',media_id:video[1],style:HAS_LAYOUT_WIDTH.test(style)?responsiveWidth(style):style,className:['article-layout-native',...stack.map(item=>'article-layout-native-'+item.tag)].join(' ')});
   fragment=stack.map(item=>item.open);videoOpen=true;continue;
  }
  if(token==='</jd-video>'){if(!videoOpen)throw new Error('原排版正文布局无效');videoOpen=false;continue;}
  const imageMatch=options.nativeImages?LAYOUT_IMAGE.exec(token):null;
  const image=imageMatch&&imageMatch[0]===token?imageMatch:null;
  if(image&&!videoOpen&&!stack.some(item=>item.background)&&(!options.splitImage||options.splitImage(image[1]))){
   pushHTML(fragment.concat(stack.slice().reverse().map(item=>'</'+item.tag+'>')));
   parts.push({kind:'image-ref',media_id:image[1],alt:image[2]?image[2].slice(6,-1):'',style:stack.map(item=>item.style).filter(Boolean).join(';'),imageStyle:image[3]||''});
   fragment=stack.map(item=>item.open);continue;
  }
  if(/^<\//.test(token)){
   const tag=layoutTagName(token),top=stack[stack.length-1];if(!top||top.tag!==tag)throw new Error('原排版正文布局无效');
   fragment.push(token);stack.pop();continue;
  }
  if(/^</.test(token)){
   const tag=layoutTagName(token);
   const style=layoutStyle(token);
   const background=LAYOUT_BACKGROUND.exec(token)?.[0]===token;
   const fixedLayoutWidth=tag!=='img'&&HAS_LAYOUT_WIDTH.test(style)&&!background;
   const open=fixedLayoutWidth?token.replace(/ style="[^"]*"/,()=> ' style="'+responsiveWidth(style)+'"'):token;
   fragment.push(open);
   if(image)fragmentImages.push({media_id:image[1],alt:image[2]?image[2].slice(6,-1):''});
   if(tag&&!VOID_LAYOUT_TAGS.has(tag))stack.push({tag,open,style,background});
   continue;
  }
  fragment.push(token);
 }
 if(videoOpen||stack.length)throw new Error('原排版正文布局无效');
 pushHTML(fragment);return parts;
}
function backgroundURL(asset){
 if(asset&&asset.kind!=='image')throw new Error('原排版正文媒体类型无效');
 const local=String(asset&&asset.local_path||'');
 const url=String(local||asset&&asset.url||'');
 const allowed=local ? /^(?:wxfile:\/\/[^/]|http:\/\/tmp\/\S|\/(?!\/))/.test(url)
  : /^https:\/\/[a-z0-9]+(?:[.-][a-z0-9]+)*(?::[0-9]+)?(?:[/?#]|$)/i.test(url);
 return allowed&&!/[\u0000-\u0020\u007f"'\\<>()]/.test(url)?url:'';
}
function articleBackground(match,assets){
 const [,tag,id,originalStyle='']=match;
 const style=HAS_LAYOUT_WIDTH.test(originalStyle)?responsiveWidth(originalStyle):originalStyle;
 const asset=assets.get(id),url=backgroundURL(asset);
 const attrs={backgroundSize:'auto',backgroundPosition:'0% 0%',backgroundRepeat:'repeat'};
 const nativeStyle=[];
 for(const rule of style.split(';')){
  const [property,value]=rule.split(':',2);
  if(property==='background-size')attrs.backgroundSize=value;
  else if(property==='background-position')attrs.backgroundPosition=value;
  else if(property==='background-repeat')attrs.backgroundRepeat=value;
  else if(rule)nativeStyle.push(rule);
 }
 const imageRule=url?'background-image:url(&quot;'+escapeAttribute(url)+'&quot;)':'';
 const compatStyle=[style,imageRule].filter(Boolean).join(';');
 const open='<'+tag+(compatStyle?' style="'+compatStyle+'"':'')+'>';
 const dimension=value=>Number.isFinite(Number(value))&&Number(value)>0?Number(value):0;
 return {tag,open,region:{kind:'background',media_id:id,style:nativeStyle.join(';'),url,
  intrinsicWidth:dimension(asset&&asset.width),intrinsicHeight:dimension(asset&&asset.height),...attrs}};
}
const BACKGROUND_OUTER_STYLE=/^(?:text-align|justify-content|align-items|display|width|max-width|margin(?:-(?:top|right|bottom|left))?|padding(?:-(?:top|right|bottom|left))?|box-sizing|font-size|font-style|font-weight|letter-spacing|line-height|color):/;
// 背景叠层内的前景图必须变成真正可点的原生节点，同时保持前后文字和容器层级的顺序。
// 以图片为界把同一背景内容切成若干段平衡的富文本，外层标签在每段重新开合。
function foregroundSegments(tokens,assets,key,width){
 const segments=[],stack=[];
 let fragment=[];
 const pushLayout=()=>{
  const html=fragment.concat(stack.slice().reverse().map(item=>'</'+item.tag+'>')).join('');
  if(meaningfulLayout(html)||/<(?:br|hr)\b/.test(html))segments.push({kind:'layout',key:key+'-foreground-'+segments.length,html});
  fragment=stack.map(item=>item.open);
 };
 for(const token of tokens){
  const match=LAYOUT_NATIVE_IMAGE.exec(token);
  const image=match&&match[0]===token?match:null;
  if(image){
   const attributes=image[1]||'';
   const mediaIDmatch=/\bdata-media-id="([A-Za-z0-9_-]{8,128})"/.exec(attributes);
   const mediaID=mediaIDmatch?mediaIDmatch[1]:'';
   if(!mediaID)throw new Error('原排版正文布局无效');
   const asset=assets.get(mediaID);
   if(!asset||asset.kind!=='image')throw new Error('原排版正文媒体类型无效');
   pushLayout();
   const altMatch=/\balt="([^"]*)"/.exec(attributes);
   const styleMatch=/\bstyle="([^"]*)"/.exec(attributes);
   const imageStyle=styleMatch?styleMatch[1]:'';
   const url=usableAssetURL(asset);
   const displayWidth=layoutImageWidth(imageStyle,width,asset.width);
   const size=inlineImageSize(asset,displayWidth);
   let style=responsiveWidth(imageStyle,true);
   if(!/(?:^|;)width:/.test(style))style='width:'+displayWidth+'px;'+style;
   segments.push({kind:'image',key:key+'-foreground-'+segments.length,media_id:mediaID,alt:altMatch?altMatch[1]:'',url,local_path:String(asset.local_path||''),deferred_image:!url,width:size.width,height:size.height,intrinsicWidth:size.intrinsicWidth,intrinsicHeight:size.intrinsicHeight,style});
   continue;
  }
  if(/^<\//.test(token)){
   const tag=layoutTagName(token),top=stack[stack.length-1];
   if(!top||top.tag!==tag)throw new Error('原排版正文布局无效');
   fragment.push(token);stack.pop();continue;
  }
  if(/^</.test(token)){
   const tag=layoutTagName(token);
   fragment.push(token);
   if(tag&&!VOID_LAYOUT_TAGS.has(tag))stack.push({tag,open:token});
   continue;
  }
  fragment.push(token);
 }
 pushLayout();
 return segments;
}
function renderBackgroundRegions(part,assets,key,options={}){
 if(!part.html.includes('data-background-media-id='))return {kind:'layout',key,html:part.html};
 const all=[],regions=[],stack=[];
 let pending=[],inheritedOpeners=0,background=null;
 const pushLayout=()=>{
  let end=pending.length,depth=stack.length;
  // The background region renders these otherwise empty ancestors itself.
  while(depth&&end&&pending[end-1]===stack[depth-1].open){end--;depth--;}
  const html=pending.slice(0,end).concat(stack.slice(0,depth).reverse().map(item=>'</'+item.tag+'>')).join('');
  if(meaningfulLayout(html)||/<(?:br|hr)\b/.test(html))regions.push({kind:'layout',key:key+'-'+regions.length,html});
 };
 for(const token of part.tokens){
  const match=LAYOUT_BACKGROUND.exec(token);
  const replacement=match?.[0]===token?articleBackground(match,assets):null;
  const tag=replacement?replacement.tag:layoutTagName(token);
  const value=replacement?replacement.open:token;
  const closing=token.startsWith('</');
  all.push(value);
  if(replacement&&(replacement.region.url||options.nativeForeground)&&!background){
   pushLayout();
   const outerStyle=stack.flatMap(item=>item.style.split(';')).filter(rule=>BACKGROUND_OUTER_STYLE.test(rule)).join(';');
   background={depth:stack.length,contents:[],region:{...replacement.region,outerStyle,key:key+'-'+regions.length}};
  }else if(closing&&background&&stack.length===background.depth+1){
   const region={...background.region,html:background.contents.join('')};
   if(options.nativeForeground){
    const foreground=foregroundSegments(background.contents,assets,region.key,options.width);
    if(foreground.some(segment=>segment.kind==='image'))region.foreground=foreground;
   }
   regions.push(region);
   background=null;
   pending=stack.slice(0,-1).map(item=>item.open);
   inheritedOpeners=pending.length;
  }else if(closing&&!background&&inheritedOpeners&&pending.length===inheritedOpeners){
   pending.pop();
   inheritedOpeners--;
  }else{
   (background?background.contents:pending).push(value);
  }
  if(closing)stack.pop();
  else if(tag&&!VOID_LAYOUT_TAGS.has(tag))stack.push({tag,open:value,style:layoutStyle(token)});
 }
 pushLayout();
 const block={kind:'layout',key,html:all.join('')};
 if(regions.some(region=>region.kind==='background'))block.regions=regions;
 return block;
}
function layoutBlocks(document,assets,width,prefix,windowHeight,options={}){
 const layout=String(document.layout_html||'');safeLayout(layout);
 const privateReader=prefix==='private-note';
 const nativeImages=!!options.nativeImages;
 // T5.3：媒体下载失败只降级为占位，不让整篇原排版分享失败。
 const missingVideo='<span class="article-media-missing">视频加载失败，可重试</span>';
 const parts=nativeImages
  ? balancedLayoutParts(layout,{nativeImages:true,splitImage:mediaID=>{const asset=assets.get(mediaID);return !!(asset&&asset.kind==='image');}})
  : balancedLayoutParts(replaceLayoutImages(layout,assets,privateReader));
 return parts.map((part,index)=>{
  if(part.kind==='image-ref'){
   const asset=assets.get(part.media_id);
   if(!asset||asset.kind!=='image')return {kind:'layout',html:MISSING_IMAGE,key:prefix+'-'+index};
   const url=usableAssetURL(asset);
   const displayWidth=layoutImageWidth(part.imageStyle,width,asset.width);
   return {...asset,...articleMediaSize(asset,displayWidth,windowHeight),url,kind:'image',inlineLayout:true,deferred_image:!url,key:prefix+'-'+index,domId:prefix+'-media-'+index,errorKey:prefix+'Media'+index,style:part.style,className:'article-block article-image article-layout-image'};
  }
  if(part.kind==='video-ref'){
   const asset=assets.get(part.media_id);
   if(!asset)return {kind:'layout',html:missingVideo,key:prefix+'-'+index};
   if(asset.kind!=='video')throw new Error('原排版正文媒体类型无效');
   const url=usableAssetURL(asset);
   if(!url&&!privateReader&&!asset.playback_source)return {kind:'layout',html:missingVideo,key:prefix+'-'+index};
   return {...asset,...articleMediaSize(asset,width,windowHeight),url,kind:'video',inlineArticle:true,key:prefix+'-'+index,domId:prefix+'-media-'+index,playerKey:prefix+'-player-'+index,errorKey:prefix+'Media'+index,style:part.style,className:part.className};
  }
  let layoutPart=part;
  if(nativeImages){
   const replaced=replaceLayoutImages(part.html,assets,privateReader,true);
   layoutPart={...part,html:replaced,tokens:replaced.match(/<[^>]*>|[^<]+/g)||[]};
  }
  const block=renderBackgroundRegions(layoutPart,assets,prefix+'-'+index,{nativeForeground:nativeImages,width,windowHeight});
  if(privateReader){
   const ids=[];
   for(const match of layoutPart.html.matchAll(/data-(?:reader-image-id|background-media-id)="([^"]+)"/g)){
    const asset=assets.get(match[1]);
    if(asset&&asset.kind==='image'&&!asset.local_path)ids.push(asset.media_id);
   }
   block.readerMediaIDs=Array.from(new Set(ids));
  }
  const gallery=[];
  for(const image of part.images||[]){
   const asset=assets.get(image.media_id);
   if(!asset||asset.kind!=='image')continue;
   const url=usableAssetURL(asset);
   gallery.push({...asset,kind:'image',media_id:asset.media_id,url,deferred_image:!url,alt:image.alt||'',intrinsicWidth:Number(asset.width)||0,intrinsicHeight:Number(asset.height)||0});
  }
  if(gallery.length)block.galleryImages=gallery;
  return block;
 });
}

function renderArticleDocument(body, media, width, prefix='article-layout', windowHeight=667, options={}) {
 const document=JSON.parse(body);
 if(document.schema!==1||!Array.isArray(document.blocks)||!document.blocks.length)throw new Error('原排版正文无效');
 const assets=new Map((media||[]).map(asset=>[asset.media_id,asset]));
 if(document.layout_html)return layoutBlocks(document,assets,width,prefix,windowHeight,options);
 return document.blocks.map((block,index)=>{
  const style=block.style||{},classes=['article-block'];
  if(block.kind==='heading')classes.push('article-heading','article-heading-'+block.level);
  else classes.push('article-'+block.kind);
  if(style.align)classes.push('article-align-'+style.align);
  if(style.font_size)classes.push('article-size-'+style.font_size);
  if(style.border&&style.border!=='none')classes.push('article-border-'+style.border);
  const spacing=[];
  if(style.spacing_before)spacing.push('margin-top:'+style.spacing_before+'px');
  if(style.spacing_after)spacing.push('margin-bottom:'+style.spacing_after+'px');
  const rendered={...block,key:'article-block-'+index,className:classes.join(' '),style:spacing.join(';')};
  if(block.kind==='image'||block.kind==='video'){
   const asset=assets.get(block.media_id);
   if(!asset||asset.kind!==block.kind)throw new Error('原排版正文媒体不完整');
   Object.assign(rendered,asset,articleMediaSize(asset,width,windowHeight),{caption:block.caption||'',domId:'article-media-'+index,playerKey:'article-player-'+index,errorKey:'articleMedia'+index});
  }
  return rendered;
 });
}

function preserveLayoutBody(body,fallback){try{const document=JSON.parse(body);if(document.schema===1&&typeof document.layout_html==='string'&&document.layout_html)return body;}catch(_){ }return fallback;}

module.exports={renderArticleDocument,preserveLayoutBody};
