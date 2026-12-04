'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const root = path.join(__dirname, '../miniprogram');
const { renderArticleDocument, preserveLayoutBody } = require(path.join(root, 'utils/article-document'));

test('article renderer keeps text and repeated media in document order on a narrow screen', () => {
  const body = JSON.stringify({ schema: 1, blocks: [
    { kind: 'heading', level: 2, text: '户型说明', style: { align: 'center', spacing_after: 12 } },
    { kind: 'image', media_id: 'asset-0001', caption: '一层平面图' },
    { kind: 'paragraph', text: '中间的解说' },
    { kind: 'image', media_id: 'asset-0001' },
    { kind: 'video', media_id: 'asset-0002' },
    { kind: 'video', media_id: 'asset-0002' },
  ] });
  const media = [
    { media_id: 'asset-0001', kind: 'image', url: 'https://example.test/image', width: 1200, height: 800 },
    { media_id: 'asset-0002', kind: 'video', url: 'https://example.test/video', width: 1280, height: 720 },
  ];
  const blocks = renderArticleDocument(body, media, 280);
  assert.deepEqual(blocks.map(block => block.kind), ['heading', 'image', 'paragraph', 'image', 'video', 'video']);
  assert.equal(blocks[1].height, 187);
  assert.equal(blocks[3].domId, 'article-media-3');
  assert.equal(blocks[4].domId, 'article-media-4');
  assert.notEqual(blocks[4].domId, blocks[5].domId);
  assert.notEqual(blocks[4].playerKey, blocks[5].playerKey);
  assert.notEqual(blocks[4].errorKey, blocks[5].errorKey);
  assert.equal(blocks[4].media_id, blocks[5].media_id);
  assert.match(blocks[0].className, /(?:^| )article-heading(?: |$)/);
  assert.match(blocks[0].className, /article-align-center/);
  assert.equal(blocks[0].style, 'margin-bottom:12px');
});

test('native layout images follow the body instead of the media registration order', () => {
  const ids = ['image-second', 'image-fourth', 'image-sixth', 'image-eighth', 'image-tenth', 'image-first', 'image-third', 'image-fifth', 'image-seventh'];
  const layout = '<section style="padding:8px">' + ids.map((id, index) => '<img data-media-id="' + id + '" alt="第' + (index + 1) + '张" style="width:' + (40 + index * 5) + '%">' + (index % 2 ? '<p>图后说明' + index + '</p>' : '')).join('') + '</section>';
  const body = JSON.stringify({ schema: 1, layout_html: layout, blocks: [{ kind: 'paragraph', text: '兼容正文' }] });
  const media = ids.slice().reverse().map((id, index) => ({ media_id: id, kind: 'image', url: 'https://example.test/' + id + '.jpg', width: 800 + index, height: 1200 }));
  const blocks = renderArticleDocument(body, media, 320, 'reader', 640, { nativeImages: true });
  assert.deepEqual(blocks.filter(block => block.kind === 'image').map(block => block.media_id), ids);
  const first = blocks.find(block => block.kind === 'image');
  assert.equal(first.domId, 'reader-media-0');
  assert.equal(first.errorKey, 'readerMedia0');
  assert.match(first.url, /image-second\.jpg$/);
  assert.equal(first.width, Math.round(320 * 0.4));
  assert.equal(first.deferred_image, false);

  const legacy = renderArticleDocument(body, media, 320, 'reader', 640);
  assert.deepEqual(legacy.map(block => block.kind), ['layout']);
  for (const id of ids) assert.match(legacy[0].html, new RegExp('src="https:\\/\\/example\\.test\\/' + id + '\\.jpg"'));
  assert.doesNotMatch(legacy[0].html, /data-media-id/);
});

test('native layout images keep backgrounds as layers and preserve overlay stacking', () => {
  const layout = '<p>图前</p><img data-media-id="image-outside"><section data-background-media-id="image-background" style="background-size:146.503%;background-position:40% 20%"><p>叠字</p><img data-media-id="image-inside" style="width:50%"><p>叠字后</p></section><jd-video data-media-id="video-inline"></jd-video><img data-media-id="image-after">';
  const body = JSON.stringify({ schema: 1, layout_html: layout, blocks: [{ kind: 'paragraph', text: '兼容正文' }] });
  const media = [
    { media_id: 'image-after', kind: 'image', url: 'https://example.test/after.jpg', width: 900, height: 600 },
    { media_id: 'video-inline', kind: 'video', url: 'https://example.test/inline.mp4', width: 1280, height: 720 },
    { media_id: 'image-inside', kind: 'image', url: 'https://example.test/inside.jpg', width: 600, height: 800 },
    { media_id: 'image-background', kind: 'image', url: 'https://example.test/background.jpg', width: 800, height: 450 },
    { media_id: 'image-outside', kind: 'image', url: 'https://example.test/outside.jpg', width: 900, height: 600 },
  ];
  const blocks = renderArticleDocument(body, media, 320, 'reader', 640, { nativeImages: true });
  assert.deepEqual(blocks.map(block => block.kind), ['layout', 'image', 'layout', 'video', 'image']);
  assert.deepEqual(blocks.filter(block => block.kind === 'image').map(block => block.media_id), ['image-outside', 'image-after']);
  const background = blocks[2];
  const region = background.regions.find(item => item.kind === 'background');
  assert.ok(region, '背景仍由独立层渲染');
  assert.match(region.html, /叠字/);
  assert.match(region.html, /<img src="https:\/\/example\.test\/inside\.jpg"/);
  assert.equal(region.backgroundSize, '146.503%');
  assert.equal(region.backgroundPosition, '40% 20%');
  assert.deepEqual((background.galleryImages || []).map(item => item.media_id), ['image-inside']);
  assert.doesNotMatch(JSON.stringify(background.galleryImages || []), /image-background/);
  assert.ok(region.html.indexOf('<img') > region.html.indexOf('<p>叠字</p>'), '前景图保留在背景叠层中的原顺序');
  assert.ok(region.html.indexOf('<p>叠字后</p>') > region.html.indexOf('<img'), '背景内文字仍在前景图之后');
});

test('native layout foreground images inside a background keep their in-place slots and tappable media ids', () => {
  const layout = '<p>图前</p><img data-media-id="image-second" style="width:50%;max-width:110px"><section data-background-media-id="image-background" style="border-radius:8px;background-size:146.503%;background-position:40% 20%;background-repeat:no-repeat"><p>叠字前</p><img data-media-id="image-inside" style="width:64px"><p>叠字后</p></section><jd-video data-media-id="video-inline"></jd-video><img data-media-id="image-first" style="max-width:130px"><img data-media-id="image-second">';
  const body = JSON.stringify({ schema: 1, layout_html: layout, blocks: [{ kind: 'paragraph', text: '兼容正文' }] });
  const media = [
    { media_id: 'image-first', kind: 'image', url: 'https://example.test/first.jpg', width: 900, height: 600 },
    { media_id: 'video-inline', kind: 'video', url: 'https://example.test/inline.mp4', width: 1280, height: 720 },
    { media_id: 'image-inside', kind: 'image', local_path: 'wxfile://team/inside', url: 'https://example.test/inside.jpg', width: 600, height: 800 },
    { media_id: 'image-background', kind: 'image', url: 'https://example.test/background.jpg', width: 800, height: 450 },
    { media_id: 'image-second', kind: 'image', url: 'https://example.test/second.jpg', width: 900, height: 600 },
  ];
  const blocks = renderArticleDocument(body, media, 320, 'team', 640, { nativeImages: true });
  assert.deepEqual(blocks.map(block => block.kind), ['layout', 'image', 'layout', 'video', 'image', 'image']);
  assert.deepEqual(blocks.filter(block => block.kind === 'image').map(block => block.media_id), ['image-second', 'image-first', 'image-second']);
  const background = blocks[2];
  const region = background.regions.find(item => item.kind === 'background');
  assert.ok(region, '背景层仍是独立区域');
  assert.equal(region.url, 'https://example.test/background.jpg');
  assert.equal(region.backgroundSize, '146.503%');
  assert.equal(region.backgroundPosition, '40% 20%');
  assert.equal(region.style, 'border-radius:8px');
  assert.deepEqual(region.foreground.map(item => item.kind), ['layout', 'image', 'layout']);
  assert.equal(region.foreground[0].html, '<p>叠字前</p>');
  assert.equal(region.foreground[2].html, '<p>叠字后</p>');
  const inside = region.foreground[1];
  assert.equal(inside.media_id, 'image-inside');
  assert.equal(inside.url, 'wxfile://team/inside');
  assert.equal(inside.width, 64);
  assert.equal(inside.height, 85);
  assert.match(inside.style, /^width:64px;max-width:100%/);
  assert.match(region.html, /<img src="wxfile:\/\/team\/inside" data-media-id="image-inside"/);
  assert.deepEqual(background.galleryImages.map(item => item.media_id), ['image-inside']);
  assert.doesNotMatch(JSON.stringify(background.galleryImages), /image-background|video-inline/);
});

test('cold background foreground images expose an empty but tappable native slot', () => {
  const layout = '<section data-background-media-id="image-background"><p>叠字前</p><img data-media-id="image-inside" style="width:64px"><p>叠字后</p></section>';
  const body = JSON.stringify({ schema: 1, layout_html: layout, blocks: [{ kind: 'paragraph', text: '兼容正文' }] });
  const media = [
    { media_id: 'image-background', kind: 'image', width: 800, height: 450 },
    { media_id: 'image-inside', kind: 'image', width: 600, height: 800 },
  ];
  const blocks = renderArticleDocument(body, media, 320, 'team', 640, { nativeImages: true });
  const region = blocks[0].regions.find(item => item.kind === 'background');
  assert.ok(region, '背景地址未到时仍保留可点前景槽位');
  assert.equal(region.url, '');
  assert.equal(region.media_id, 'image-background');
  assert.deepEqual(region.foreground.map(item => item.kind), ['layout', 'image', 'layout']);
  assert.equal(region.foreground[1].media_id, 'image-inside');
  assert.equal(region.foreground[1].url, '');
  assert.equal(region.foreground[1].deferred_image, true);
  assert.equal(region.foreground[1].width, 64);
  assert.equal(region.foreground[1].height, 85);
  assert.match(region.html, /<img data-media-id="image-inside"[^>]*style="width:64px/);
  assert.doesNotMatch(JSON.stringify(blocks), /example\.test\/inside/);
});

test('native layout images degrade to tappable placeholders without leaking unauthorized urls', () => {
  const layout = '<p>前</p><img data-media-id="image-denied"><img data-media-id="image-remote">';
  const body = JSON.stringify({ schema: 1, layout_html: layout, blocks: [{ kind: 'paragraph', text: '兼容正文' }] });
  const blocks = renderArticleDocument(body, [
    { media_id: 'image-denied', kind: 'image', url: 'http://example.test/denied.jpg' },
    { media_id: 'image-remote', kind: 'image', url: 'https://example.test/remote.jpg', width: 800, height: 600 },
  ], 320, 'reader', 640, { nativeImages: true });
  assert.deepEqual(blocks.filter(block => block.kind === 'image').map(block => block.media_id), ['image-denied', 'image-remote']);
  assert.equal(blocks[1].url, '');
  assert.equal(blocks[1].deferred_image, true);
  assert.equal(blocks[2].url, 'https://example.test/remote.jpg');
  assert.doesNotMatch(JSON.stringify(blocks), /denied\.jpg/);
});

test('article renderer rejects missing media instead of silently dropping part of the article', () => {
  const body = JSON.stringify({ schema: 1, blocks: [{ kind: 'image', media_id: 'asset-0001' }] });
  assert.throws(() => renderArticleDocument(body, [], 320), /媒体/);
});

test('article renderer keeps sanitized layout and splits nested video into a native segment', () => {
  const body = JSON.stringify({ schema: 1, layout_html: '<section style="padding:12px"><p>前文</p><img data-media-id="asset-0001"><table style="width:100%"><tbody><tr><td style="background-color:#fff"><blockquote style="border-left:2px solid #ddd">引用<jd-video data-media-id="asset-0002" style="margin:8px"></jd-video>后文</blockquote></td></tr></tbody></table></section>', blocks: [{ kind: 'paragraph', text: '兼容正文' }] });
  const media = [
    { media_id: 'asset-0001', kind: 'image', url: 'https://example.test/image?a=1&b=2', width: 1200, height: 800 },
    { media_id: 'asset-0002', kind: 'video', url: 'https://example.test/video', width: 1280, height: 720 },
  ];
  const blocks = renderArticleDocument(body, media, 280);
  assert.deepEqual(blocks.map(block => block.kind), ['layout', 'video', 'layout']);
  assert.match(blocks[0].html, /<img src="https:\/\/example\.test\/image\?a=1&amp;b=2"(?: style="[^"]*")?>/);
  assert.match(blocks[0].html, /前文/);
  assert.equal(blocks[1].media_id, 'asset-0002');
  assert.match(blocks[1].style, /padding:12px/);
  assert.match(blocks[1].style, /background-color:#fff/);
  assert.match(blocks[1].style, /border-left:2px solid #ddd/);
  assert.match(blocks[1].style, /margin:8px/);
  for (const tag of ['section', 'table', 'tbody', 'tr', 'td', 'blockquote']) assert.match(blocks[1].className, new RegExp(`article-layout-native-${tag}`));
  assert.match(blocks[2].html, /后文/);
  assert.doesNotMatch(blocks.map(block => block.html || '').join(''), /data-media-id|jd-video/);
  const balanced = html => {
    const stack = [];
    for (const token of html.match(/<[^>]*>/g) || []) {
      const match = /^<\/?([a-z0-9-]+)/.exec(token); if (!match || ['img', 'br', 'hr'].includes(match[1])) continue;
      if (token.startsWith('</')) assert.equal(stack.pop(), match[1], `unbalanced fragment: ${html}`); else stack.push(match[1]);
    }
    assert.deepEqual(stack, [], `unclosed fragment: ${html}`);
  };
  blocks.filter(block => block.kind === 'layout').forEach(block => balanced(block.html));
  assert.match(blocks[0].html, /<section[^>]*>.*<blockquote[^>]*>引用<\/blockquote><\/td><\/tr><\/tbody><\/table><\/section>/);
  assert.match(blocks[2].html, /^<section[^>]*><table[^>]*><tbody><tr><td[^>]*><blockquote[^>]*>后文<\/blockquote>/);
});

test('article renderer rejects unsafe layout and degrades missing media at the client boundary', () => {
  const media = [{ media_id: 'asset-0001', kind: 'image', url: 'https://example.test/image' }];
  for (const layout of ['<script>alert(1)</script>', '<img src="https://evil.test/x">']) {
    const body = JSON.stringify({ schema: 1, layout_html: layout, blocks: [{ kind: 'paragraph', text: '兼容正文' }] });
    assert.throws(() => renderArticleDocument(body, media, 320), /排版|媒体/);
  }
  const missing = JSON.stringify({ schema: 1, layout_html: '<img data-media-id="asset-missing">', blocks: [{ kind: 'paragraph', text: '兼容正文' }] });
  const blocks = renderArticleDocument(missing, media, 320);
  assert.ok(blocks.some(block => block.html && /素材加载失败/.test(block.html)), '缺失媒体降级为占位');
});

test('article editor save keeps the complete imported layout body byte-for-byte', () => {
  const original = JSON.stringify({ schema: 1, layout_html: '<p>原排版</p>', blocks: [{ kind: 'paragraph', text: '兼容正文' }] });
  const rebuilt = JSON.stringify({ schema: 1, blocks: [{ kind: 'paragraph', text: '被扁平化' }] });
  assert.equal(preserveLayoutBody(original, rebuilt), original);
  assert.equal(preserveLayoutBody(rebuilt, rebuilt), rebuilt);
});

test('reader delegates all presentation kinds to the shared template', () => {
  const wxml = fs.readFileSync(path.join(root, 'pages/contentreader/contentreader.wxml'), 'utf8');
  const presentation = fs.readFileSync(path.join(root, 'components/content-presentation/content-presentation.wxml'), 'utf8');
  assert.match(wxml, /template is="content-presentation"/);
  assert.match(presentation, /view\.kind === 'gallery'/);
  assert.match(presentation, /data-player-key="\{\{item\.playerKey\}\}"/);
  assert.match(presentation, /item\.kind === 'layout'/);
	const editor = fs.readFileSync(path.join(root, 'pages/contentedit/contentedit.js'), 'utf8');
	const editorView = fs.readFileSync(path.join(root, 'pages/contentedit/contentedit.wxml'), 'utf8');
	assert.match(editor, /preserveLayoutBody\(this\.data\.layoutBody/);
	assert.match(editor, /layoutMediaIDs/);
	assert.match(editorView, /正文保留原排版/);
});

test('article renderer binds an authorized background image without moving overlaid text', () => {
  const body = JSON.stringify({ schema: 1, layout_html: '<section data-background-media-id="asset-0001" style="background-size:cover;background-position:40.1407% 9.69496%"><p>正文叠字</p></section>', blocks: [{ kind: 'paragraph', text: '兼容正文' }] });
  const asset = { media_id: 'asset-0001', kind: 'image', url: 'https://example.test/image?a=1&b=2' };
  const render = media => renderArticleDocument(body, media, 280)[0].html;
  assert.match(render([asset]), /background-image:url\(&quot;https:\/\/example\.test\/image\?a=1&amp;b=2&quot;\).*<p>正文叠字<\/p>/);
  assert.match(render([{ ...asset, local_path: 'wxfile://tmp_background' }]), /wxfile:\/\/tmp_background/);
  for (const url of ['http://example.test/image', 'https://example.test/image")bad', 'https://name@example.test/image']) {
    assert.doesNotMatch(render([{ ...asset, url }]), /background-image/);
  }
  assert.doesNotMatch(render([]), /background-image|data-background-media-id/);
  assert.throws(() => render([{ ...asset, kind: 'video' }]), /媒体类型/);
  assert.throws(() => renderArticleDocument(body.replace('background-position:','position:'), [asset], 280), /不安全/);
});

test('article rich text constrains large fixed dimensions and preserves proportional authored styles', () => {
  const body = JSON.stringify({
    schema: 1,
    blocks: [{ kind: 'paragraph', text: '图文' }],
    layout_html: '<section style="width:680px"><img data-media-id="image-wide" alt="宽幅图片" style="width:600px;min-height:200px"><img data-media-id="image-long" style="width:80%;max-width:95%"><div data-background-media-id="image-bg" style="width:600px;background-size:146.503%;background-position:40.1407% 9.69496%;min-height:145px"><p>背景叠字</p></div></section>',
  });
  const media = [
    { kind: 'image', media_id: 'image-wide', url: 'https://example.test/wide', width: 1200, height: 450 },
    { kind: 'image', media_id: 'image-long', url: 'https://example.test/long', width: 220, height: 2300 },
    { kind: 'image', media_id: 'image-bg', url: 'https://example.test/background' },
  ];
  const html = renderArticleDocument(body, media, 260)[0].html;
  assert.match(html, /<section style="[^"]*width:680px[^"]*max-width:100%/);
  assert.match(html, /<img src="https:\/\/example\.test\/wide" alt="宽幅图片" style="[^"]*width:600px[^"]*max-width:100%[^"]*height:auto/);
  assert.match(html, /<img src="https:\/\/example\.test\/long" style="[^"]*width:80%[^"]*max-width:95%[^"]*height:auto/);
  assert.doesNotMatch(html, /<img[^>]*min-height:200px/);
  assert.match(html, /<div style="[^"]*background-size:146\.503%;background-position:40\.1407% 9\.69496%;min-height:145px[^"]*max-width:100%[^"]*background-image:url.*背景叠字/);
});

test('article background regions keep surrounding text balanced and expose native dimensions and styling', () => {
  const body = JSON.stringify({schema:1,blocks:[{kind:'paragraph',text:'正文'}],layout_html:
    '<section style="font-size:15px"><p>前</p><section style="text-align:center;justify-content:center;display:flex;margin:10px 0%"><div data-background-media-id="image-bg" style="border-radius:10px;background-size:146.503%;background-position:40% 20%;background-repeat:no-repeat"><p>叠字</p></div></section><p>中</p><div data-background-media-id="image-empty"></div><p>后</p></section>'});
  const media = [
    {kind:'image',media_id:'image-bg',url:'https://example.test/background',local_path:'wxfile://private-bg',width:800,height:450},
    {kind:'image',media_id:'image-empty',url:'https://example.test/empty'},
  ];
  const [block] = renderArticleDocument(body, media, 320);
  assert.match(block.html, /background-image:url/);
  const [before, first, middle, empty, after] = block.regions;
  assert.deepEqual(block.regions.map(region => region.kind), ['layout','background','layout','background','layout']);
  assert.equal(new Set(block.regions.map(region => region.key)).size, 5);
  assert.equal(before.html, '<section style="font-size:15px"><p>前</p></section>');
  assert.equal(middle.html, '<section style="font-size:15px"><p>中</p></section>');
  assert.equal(after.html, '<section style="font-size:15px"><p>后</p></section>');
  assert.equal(first.html, '<p>叠字</p>');
  assert.equal(first.style, 'border-radius:10px');
  assert.match(first.outerStyle, /font-size:15px.*text-align:center.*justify-content:center.*display:flex.*margin:10px 0%/);
  assert.deepEqual([first.url,first.intrinsicWidth,first.intrinsicHeight,first.backgroundSize,first.backgroundPosition,first.backgroundRepeat], ['wxfile://private-bg',800,450,'146.503%','40% 20%','no-repeat']);
  assert.equal(empty.html, '');
  assert.equal(empty.url, 'https://example.test/empty');

  const withoutSafeBackground = renderArticleDocument(body, media.map(asset => ({...asset,local_path:'',url:'http://example.test/untrusted'})), 320)[0];
  assert.equal(withoutSafeBackground.regions, undefined);
  assert.match(withoutSafeBackground.html, /叠字/);
  assert.doesNotMatch(withoutSafeBackground.html, /untrusted|data-background-media-id/);
});

test('nested backgrounds stay within their overlay instead of escaping the outer region', () => {
  const body = JSON.stringify({schema:1,blocks:[{kind:'paragraph',text:'正文'}],layout_html:
    '<div data-background-media-id="outer-bg"><section data-background-media-id="inner-bg"><p>叠字</p></section></div><p>后</p>'});
  const media = [
    {kind:'image',media_id:'outer-bg',url:'https://example.test/outer'},
    {kind:'image',media_id:'inner-bg',url:'https://example.test/inner'},
  ];
  const [block] = renderArticleDocument(body, media, 300);
  assert.deepEqual(block.regions.map(region => region.kind), ['background','layout']);
  assert.match(block.regions[0].html, /^<section style="background-image:url\(&quot;https:\/\/example\.test\/inner&quot;\)"><p>叠字<\/p><\/section>$/);
  assert.equal(block.regions[1].html, '<p>后</p>');
});

test('native article video defers missing metadata to a 16:9 ratio and fits short windows', () => {
  const body = JSON.stringify({
    schema: 1,
    blocks: [{ kind: 'paragraph', text: '图文' }],
    layout_html: '<p>视频前</p><jd-video data-media-id="video-portrait"></jd-video><jd-video data-media-id="video-wide"></jd-video><jd-video data-media-id="video-later"></jd-video><p>视频后</p>',
  });
  const media = [
    { kind: 'video', media_id: 'video-portrait', url: 'https://example.test/portrait', width: 576, height: 1024 },
    { kind: 'video', media_id: 'video-wide', url: 'https://example.test/wide', width: 1920, height: 480 },
    { kind: 'video', media_id: 'video-later', url: 'https://example.test/later', width: 1280 },
  ];
  const blocks = renderArticleDocument(body, media, 210, 'draft', 280);
  assert.deepEqual(blocks.map(block => block.kind), ['layout', 'video', 'video', 'video', 'layout']);
  assert.deepEqual(blocks.slice(1, 4).map(({width,height}) => [width, height]), [[107, 190], [210, 53], [210, 118]]);
  assert.deepEqual(blocks.slice(1, 4).map(({intrinsicWidth,intrinsicHeight}) => [intrinsicWidth, intrinsicHeight]), [[576, 1024], [1920, 480], [16, 9]]);
});
