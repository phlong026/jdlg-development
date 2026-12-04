'use strict';

const LAYOUT_TAG=/^<\/?(?:section|div|p|span|strong|b|em|i|u|s|br|h[1-6]|blockquote|ul|ol|li|figure|figcaption|table|thead|tbody|tfoot|tr|td|th|hr|code|pre)(?: (?:style="[^"]*"|colspan="\d+"|rowspan="\d+"))*?>$/;
const LAYOUT_BACKGROUND=/<(section|div) data-background-media-id="([A-Za-z0-9_-]{8,128})"(?: style="([^"]*)")?>/;
const LAYOUT_IMAGE=/<img data-media-id="([A-Za-z0-9_-]{8,128})"( alt="[^"]*")?(?: style="([^"]*)")?>/;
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
function meaningfulLayout(html){return /<img\b|data-background-media-id=/.test(html)||html.replace(/<[^>]*>/g,'').trim()!=='';}
function balancedLayoutParts(layout){
 const tokens=layout.match(/<[^>]*>|[^<]+/g)||[],parts=[];let fragment=[],videoOpen=false;
 const stack=[];
 const pushHTML=tokens=>{
  const html=tokens.join('');
  if(meaningfulLayout(html))parts.push({kind:'layout',html,tokens});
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
  if(/^<\//.test(token)){
   const tag=layoutTagName(token),top=stack[stack.length-1];if(!top||top.tag!==tag)throw new Error('原排版正文布局无效');
   fragment.push(token);stack.pop();continue;
  }
  if(/^</.test(token)){
   const tag=layoutTagName(token);
   const style=layoutStyle(token);
   const fixedLayoutWidth=tag!=='img'&&HAS_LAYOUT_WIDTH.test(style)&&LAYOUT_BACKGROUND.exec(token)?.[0]!==token;
   const open=fixedLayoutWidth?token.replace(/ style="[^"]*"/,()=> ' style="'+responsiveWidth(style)+'"'):token;
   fragment.push(open);
   if(tag&&!VOID_LAYOUT_TAGS.has(tag))stack.push({tag,open,style});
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
 return {tag,open,region:{kind:'background',style:nativeStyle.join(';'),url,
  intrinsicWidth:dimension(asset&&asset.width),intrinsicHeight:dimension(asset&&asset.height),...attrs}};
}
const BACKGROUND_OUTER_STYLE=/^(?:text-align|justify-content|align-items|display|width|max-width|margin(?:-(?:top|right|bottom|left))?|padding(?:-(?:top|right|bottom|left))?|box-sizing|font-size|font-style|font-weight|letter-spacing|line-height|color):/;
function renderBackgroundRegions(part,assets,key){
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
  if(replacement?.region.url&&!background){
   pushLayout();
   const outerStyle=stack.flatMap(item=>item.style.split(';')).filter(rule=>BACKGROUND_OUTER_STYLE.test(rule)).join(';');
   background={depth:stack.length,contents:[],region:{...replacement.region,outerStyle,key:key+'-'+regions.length}};
  }else if(closing&&background&&stack.length===background.depth+1){
   regions.push({...background.region,html:background.contents.join('')});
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
function layoutBlocks(document,assets,width,prefix,windowHeight){
 const layout=String(document.layout_html||'');safeLayout(layout);
 const privateReader=prefix==='private-note';
 // T5.3：媒体下载失败只降级为占位，不让整篇原排版分享失败。
 const usableUrl=asset=>{const url=asset&&(asset.local_path||asset.url);return url&&(asset.local_path||/^https:\/\//.test(url))?url:'';};
 const missingImage='<span class="article-media-missing">素材加载失败，可重试</span>';
 const missingVideo='<span class="article-media-missing">视频加载失败，可重试</span>';
 const withImages=layout.replace(new RegExp(LAYOUT_IMAGE.source,'g'),(_,id,alt='',style='')=>{
  const asset=assets.get(id);
  if(!asset)return missingImage;
  if(asset.kind!=='image')throw new Error('原排版正文媒体类型无效');
  const url=usableUrl(asset);
  if(!url)return privateReader?'<span class="article-media-missing" data-reader-image-id="'+escapeAttribute(id)+'">'+(asset.preview_error?'图片加载失败':'待加载图片')+'</span>':missingImage;
  return '<img src="'+escapeAttribute(url)+'"'+alt+' style="'+responsiveWidth(style,true)+'">';
 });
 return balancedLayoutParts(withImages).map((part,index)=>{
  if(part.kind==='layout'){
   const block=renderBackgroundRegions(part,assets,prefix+'-'+index);
   if(privateReader){
    const ids=[];
    for(const match of part.html.matchAll(/data-(?:reader-image-id|background-media-id)="([^"]+)"/g)){
     const asset=assets.get(match[1]);
     if(asset&&asset.kind==='image'&&!asset.local_path)ids.push(asset.media_id);
    }
    block.readerMediaIDs=Array.from(new Set(ids));
   }
   return block;
  }
  const asset=assets.get(part.media_id);
  if(!asset)return {kind:'layout',html:missingVideo,key:prefix+'-'+index};
  if(asset.kind!=='video')throw new Error('原排版正文媒体类型无效');
  const url=usableUrl(asset);
  if(!url&&!privateReader&&!asset.playback_source)return {kind:'layout',html:missingVideo,key:prefix+'-'+index};
  return {...asset,...articleMediaSize(asset,width,windowHeight),url,kind:'video',inlineArticle:true,key:prefix+'-'+index,domId:prefix+'-media-'+index,playerKey:prefix+'-player-'+index,errorKey:prefix+'Media'+index,style:part.style,className:part.className};
 });
}

function renderArticleDocument(body, media, width, prefix='article-layout', windowHeight=667) {
 const document=JSON.parse(body);
 if(document.schema!==1||!Array.isArray(document.blocks)||!document.blocks.length)throw new Error('原排版正文无效');
 const assets=new Map((media||[]).map(asset=>[asset.media_id,asset]));
 if(document.layout_html)return layoutBlocks(document,assets,width,prefix,windowHeight);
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
