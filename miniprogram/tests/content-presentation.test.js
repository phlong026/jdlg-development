'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const root = path.join(__dirname, '../miniprogram');
const { inferContentPresentation, buildContentPresentation } = require(path.join(root, 'utils/content-presentation'));

const image = (id, caption = '') => ({ media_id: id, kind: 'image', url: `https://example.test/${id}.jpg`, width: 900, height: 1200, caption });
const video = (id, width = 1920, height = 1080) => ({ media_id: id, kind: 'video', url: `https://example.test/${id}.mp4`, width, height });
const article = blocks => ({ title: '乡墅日记', body_format: 'article_v2', body: JSON.stringify({ schema: 1, blocks }) });

test('presentation inference keeps rich layouts and interleaved article blocks as articles', () => {
  assert.equal(inferContentPresentation({ ...article([{ kind: 'heading', level: 2, text: '户型' }, { kind: 'image', media_id: 'image-a' }]) }), 'article');
  assert.equal(inferContentPresentation(article([{ kind: 'paragraph', text: '居中文案', style: { align: 'center' } }, { kind: 'image', media_id: 'image-a' }])), 'article');
  assert.equal(inferContentPresentation({ ...article([{ kind: 'image', media_id: 'image-a' }, { kind: 'paragraph', text: '图间说明' }, { kind: 'image', media_id: 'image-b' }]) }), 'article');
  assert.equal(inferContentPresentation({ title: '原排版', body_format: 'article_v2', body: JSON.stringify({ schema: 1, presentation: 'gallery', layout_html: '<p>原排版</p>', blocks: [{ kind: 'paragraph', text: '兼容' }] }) }), 'article');
  assert.equal(inferContentPresentation({ title: '指定文章', body_format: 'article_v2', body: JSON.stringify({ schema: 1, presentation: 'article', blocks: [{ kind: 'image', media_id: 'image-a' }] }) }), 'article');
  assert.equal(inferContentPresentation({ title: '冲突呈现', presentation: 'gallery', body_format: 'article_v2', body: JSON.stringify({ schema: 1, presentation: 'article', blocks: [{ kind: 'image', media_id: 'image-a' }] }) }), 'article');
});

test('presentation inference recognizes explicit and safe legacy gallery or video notes', () => {
  assert.equal(inferContentPresentation(article([{ kind: 'paragraph', text: '整套方案' }, { kind: 'image', media_id: 'image-a' }, { kind: 'image', media_id: 'image-b' }])), 'gallery');
  assert.equal(inferContentPresentation(article([{ kind: 'paragraph', text: '建造过程' }, { kind: 'video', media_id: 'video-a' }])), 'video');
  assert.equal(inferContentPresentation(article([{ kind: 'image', media_id: 'image-a' }, { kind: 'paragraph', text: '图间说明' }, { kind: 'video', media_id: 'video-a' }])), 'article');
  assert.equal(inferContentPresentation({ ...article([{ kind: 'image', media_id: 'image-a' }]), presentation: 'video' }), 'video');
});

test('gallery view shows one note body and only keeps genuinely distinct image captions', () => {
  const content = article([
    { kind: 'paragraph', text: '村里第一栋现代别墅。' },
    { kind: 'image', media_id: 'image-a', caption: '全屋实景' },
    { kind: 'image', media_id: 'image-b', caption: '全屋实景' },
  ]);
  const source = [image('image-a', '全屋实景'), image('image-b', '全屋实景')];
  const before = JSON.stringify({ content, source });
  const view = buildContentPresentation(content, source, { windowWidth: 390, windowHeight: 844 });
  assert.equal(view.kind, 'gallery');
  assert.equal(view.bodyText, '村里第一栋现代别墅。\n\n全屋实景');
  assert.deepEqual(view.media.map(item => item.caption), ['', '']);
  assert.equal(view.media.length, 2);
  assert.deepEqual(buildContentPresentation(content, source.slice().reverse(), { windowWidth: 390, windowHeight: 844 }).media.map(item => item.media_id), ['image-a', 'image-b'], '图集顺序必须跟随正文而不是素材接口');
  assert.equal(view.galleryIndex, 0);
  assert.equal(JSON.stringify({ content, source }), before, 'builder must not mutate saved content or authenticated media');

  const distinct = buildContentPresentation(article([
    { kind: 'paragraph', text: '方案细节' },
    { kind: 'image', media_id: 'image-a', caption: '南立面' },
    { kind: 'image', media_id: 'image-b', caption: '室内' },
  ]), [image('image-a'), image('image-b')], { windowWidth: 390, windowHeight: 844 });
  assert.deepEqual(distinct.media.map(item => item.caption), ['南立面', '室内']);
  const mixedRatios = buildContentPresentation(article([{ kind: 'image', media_id: 'wide' }, { kind: 'image', media_id: 'tall' }]), [image('wide'), { ...image('tall'), width: 900, height: 1600 }], { windowWidth: 390, windowHeight: 844 });
  const tallSelected = buildContentPresentation(article([{ kind: 'image', media_id: 'wide' }, { kind: 'image', media_id: 'tall' }]), [image('wide'), { ...image('tall'), width: 900, height: 1600 }], { windowWidth: 390, windowHeight: 844 }, { galleryIndex: 1 });
  assert.equal(tallSelected.galleryHeight, mixedRatios.galleryHeight, '图集切换横竖图时，标题所在位置保持稳定');
  assert.deepEqual(tallSelected.galleryDots, [0, 1]);
  assert.equal(buildContentPresentation(article([{ kind: 'image', media_id: 'wide' }]), [image('wide')], { windowWidth: 390, windowHeight: 844 }).galleryDots.length, 0);
});

test('media geometry preserves extreme aspect ratios without artificial letterboxing', () => {
  const content = article([{ kind: 'image', media_id: 'ultra-wide' }, { kind: 'image', media_id: 'ultra-tall' }]);
  const view = buildContentPresentation(content, [
    { ...image('ultra-wide'), width: 4000, height: 300 },
    { ...image('ultra-tall'), width: 300, height: 4000 },
  ], { windowWidth: 390, windowHeight: 844 });
  const [wide, tall] = view.media;
  assert.ok(wide.height < 120, '超宽图不应被强制撑到固定最小高度');
  assert.ok(Math.abs(wide.width / wide.height - wide.intrinsicWidth / wide.intrinsicHeight) < 0.25);
  assert.ok(tall.width < view.frameWidth, '超高图限高后应等比缩小宽度');
  assert.ok(Math.abs(tall.width / tall.height - tall.intrinsicWidth / tall.intrinsicHeight) < 0.01);
});

test('media geometry adapts to viewport changes and late video metadata', () => {
  const content = article([{ kind: 'video', media_id: 'video-a' }]);
  const unknown = buildContentPresentation(content, [{ media_id: 'video-a', kind: 'video', url: 'https://example.test/video-a.mp4' }], { windowWidth: 390, windowHeight: 844 });
  assert.equal(unknown.media[0].intrinsicWidth / unknown.media[0].intrinsicHeight, 16 / 9, '元数据未到时使用稳定的视频回退比例');
  const portrait = buildContentPresentation(content, [video('video-a', 1080, 1920)], { windowWidth: 390, windowHeight: 844 });
  assert.notDeepEqual([portrait.media[0].width, portrait.media[0].height], [unknown.media[0].width, unknown.media[0].height], '元数据到达后必须重建真实比例');
  assert.equal(portrait.media[0].intrinsicWidth / portrait.media[0].intrinsicHeight, 1080 / 1920);
  assert.equal(portrait.media[0].fitMode, 'cover');

  const landscapeWindow = buildContentPresentation(article([{ kind: 'image', media_id: 'wide' }]), [{ ...image('wide'), width: 1920, height: 1080 }], { windowWidth: 844, windowHeight: 390 });
  assert.equal(landscapeWindow.frameWidth, 808);
  assert.ok(landscapeWindow.media[0].height <= Math.round(390 * 0.68), '横屏时媒体高度跟随可用视口');
  assert.ok(Math.abs(landscapeWindow.media[0].width / landscapeWindow.media[0].height - 1920 / 1080) < 0.01);

  const unknownImage = buildContentPresentation(article([{ kind: 'image', media_id: 'image-a' }]), [{ media_id: 'image-a', kind: 'image', url: 'https://example.test/image-a.jpg' }], { windowWidth: 390, windowHeight: 844 });
  const loadedImage = buildContentPresentation(article([{ kind: 'image', media_id: 'image-a' }]), [{ media_id: 'image-a', kind: 'image', url: 'https://example.test/image-a.jpg', width: 1920, height: 1080 }], { windowWidth: 390, windowHeight: 844 });
  assert.equal(unknownImage.media[0].intrinsicWidth / unknownImage.media[0].intrinsicHeight, 3 / 4, '图片未加载时使用稳定的回退比例');
  assert.notDeepEqual([loadedImage.media[0].width, loadedImage.media[0].height], [unknownImage.media[0].width, unknownImage.media[0].height], '图片load宽高到达后必须重建真实比例');
});

test('video view preserves native player identity and caps portrait and landscape media to the viewport', () => {
  const content = { ...article([{ kind: 'paragraph', text: '建造全过程' }, { kind: 'video', media_id: 'video-a' }]), cover: { url: 'wxfile://cover.jpg' } };
  const landscape = buildContentPresentation(content, [video('video-a')], { windowWidth: 390, windowHeight: 844 }, { prefix: 'reader' });
  assert.equal(landscape.kind, 'video');
  assert.equal(landscape.videoLayout, 'channels');
  assert.equal(landscape.poster, 'wxfile://cover.jpg');
  assert.equal(landscape.nativePoster, '', 'wxfile cover must not be passed to the native video poster attribute');
  assert.equal(landscape.media[0].height, 199);
  assert.equal(landscape.media[0].domId, 'reader-media-0');
  assert.equal(landscape.media[0].playerKey, 'reader-player-0');
  assert.equal(landscape.media[0].errorKey, 'readerMedia0');

  const portrait = buildContentPresentation(content, [video('video-a', 1080, 1920)], { windowWidth: 390, windowHeight: 600 }, { prefix: 'reader' });
  assert.ok(portrait.media[0].height <= 360, 'portrait video must reserve navigation, copy and dock space instead of using a blanket viewport percentage');
  assert.equal(portrait.media[0].width, portrait.frameWidth, 'portrait video should fill preview width');
  assert.equal(portrait.media[0].fitMode, 'cover');
  const square = buildContentPresentation(content, [video('video-a', 1080, 1080)], { windowWidth: 390, windowHeight: 844 });
  assert.equal(square.media[0].width, square.media[0].height, 'square video remains square without stretching');
  const remote = buildContentPresentation({ ...content, cover: { url: 'https://example.test/cover.jpg' } }, [video('video-a')], { windowWidth: 390, windowHeight: 844 });
  assert.equal(remote.nativePoster, 'https://example.test/cover.jpg');
});

test('video document supplies layout and channel-specific share copy without changing article or gallery defaults', () => {
  const content = {
    title: '三层新中式乡村别墅',
    body_format: 'article_v2',
    body: JSON.stringify({
      schema: 1,
      presentation: 'video',
      video_layout: 'douyin',
      share_copy: '哥/姐，给你看这套方案。',
      moments_copy: '今天分享一套好房子。',
      blocks: [{ kind: 'paragraph', text: '竖屏看房更沉浸' }, { kind: 'video', media_id: 'video-a' }],
    }),
  };
  const view = buildContentPresentation(content, [video('video-a', 1080, 1920)], { windowWidth: 390, windowHeight: 844 });
  assert.equal(view.videoLayout, 'douyin');
  assert.ok(view.media[0].height <= 844 - 150 - 160, 'dark video must reserve visible title and description space above the fixed action bar');
  assert.equal(view.shareCopy, '哥/姐，给你看这套方案。');
  assert.equal(view.momentsCopy, '今天分享一套好房子。');
  assert.equal(view.bodyExpandable, false);
  const expanded = buildContentPresentation({ ...content, body: JSON.stringify({ schema: 1, presentation: 'video', blocks: [{ kind: 'paragraph', text: '长文案'.repeat(50) }, { kind: 'video', media_id: 'video-a' }] }) }, [video('video-a')], { windowWidth: 390, windowHeight: 844 }, { descriptionExpanded: true });
  assert.equal(expanded.bodyExpandable, true);
  assert.equal(expanded.descriptionExpanded, true);
  assert.equal(buildContentPresentation(article([{ kind: 'image', media_id: 'image-a' }]), [image('image-a')], { windowWidth: 390, windowHeight: 844 }).videoLayout, 'channels');
});

test('article view preserves original mixed layout and excludes an unrelated cover', () => {
  const content = { ...article([{ kind: 'image', media_id: 'image-a' }, { kind: 'paragraph', text: '图间说明' }, { kind: 'image', media_id: 'image-b' }]), cover: { media_id: 'cover-a', kind: 'image' } };
  const view = buildContentPresentation(content, [image('cover-a'), image('image-a'), image('image-b')], { windowWidth: 390, windowHeight: 844 });
  assert.equal(view.kind, 'article');
  assert.deepEqual(view.blocks.map(block => block.kind), ['image', 'paragraph', 'image']);
  assert.deepEqual(view.media.map(item => item.media_id), ['image-a', 'image-b']);
  assert.ok(view.media.every(item => item.height <= Math.round(844 * 0.68)));

  const sharedCover = { ...article([{ kind: 'image', media_id: 'image-a' }]), cover: { media_id: 'image-a', kind: 'image' } };
  assert.deepEqual(buildContentPresentation(sharedCover, [image('image-a')], { windowWidth: 390, windowHeight: 844 }).media.map(item => item.media_id), ['image-a'], '被设为封面的正文图仍属于正文');
});

test('presentation shows only the server author projection without mutating content', () => {
  const content = { ...article([{ kind: 'image', media_id: 'image-a' }]), author: { display_name: '  李设计师  ', avatar: 'https://cdn.example.com/avatar.png' } };
  const before = JSON.stringify(content);
  const view = buildContentPresentation(content, [image('image-a')], { windowWidth: 390, windowHeight: 844 });
  assert.deepEqual(view.author, { displayName: '李设计师', avatar: 'https://cdn.example.com/avatar.png' });
  assert.equal(JSON.stringify(content), before);
  assert.equal(buildContentPresentation({ ...content, author: { ...content.author, designer_user_id: '9007199254740993' } }, [image('image-a')], { windowWidth: 390, windowHeight: 844 }).author.designerID, '9007199254740993');
  assert.equal(buildContentPresentation({ ...content, author: { display_name: '' } }, [image('image-a')], { windowWidth: 390, windowHeight: 844 }).author, null);
  assert.deepEqual(buildContentPresentation({ ...content, author: { display_name: '真实作者', avatar: 'file:///private/avatar.png' } }, [image('image-a')], { windowWidth: 390, windowHeight: 844 }).author, { displayName: '真实作者', avatar: '' });
});

test('shared presentation template keeps swiper, video tracking hooks and profile gate placement', () => {
  const template = fs.readFileSync(path.join(root, 'components/content-presentation/content-presentation.wxml'), 'utf8');
  assert.match(template, /<template name="content-presentation">/);
  assert.match(template, /<swiper[^>]*bindchange="onContentGalleryChange"/);
  assert.match(template, /presentation-gallery-dots[^>]*>[\s\S]*view\.galleryDots/);
  assert.match(template, /presentation-gallery-image[^>]*mode="aspectFill"/);
  assert.match(template, /src="\{\{readerGallery \? item\.reader_url : item\.url\}\}"/);
  assert.match(template, /data-gallery-index="\{\{index\}\}"/);
  assert.match(template, /\{\{view\.galleryIndex \+ 1\}\}\/\{\{view\.media\.length\}\}/);
  assert.match(template, /<article-video-player wx:if[^>]*autoplay="\{\{videoStarted\[view\.media\[0\]\.playerKey\]\}\}"[^>]*bindplay="videoState"[^>]*bindfullscreenchange="videoFullscreen"/s);
  assert.match(template, /poster="\{\{view\.nativePoster\}\}"/);
  assert.match(template, /wx:if="\{\{\(view\.poster \|\| view\.media\[0\]\.playback_source && !view\.media\[0\]\.url\) && \(!videoStarted\[view\.media\[0\]\.playerKey\] \|\| readerStage && !videoFrameReady\)\}\}"[^>]*bindtap="playContentVideo"[\s\S]*<article-video-player wx:if/);
  assert.match(template, /<button wx:elif="\{\{item\.playback_source && !item\.url\}\}"[^>]*bindtap="playContentVideo"/);
  assert.match(template, /presentation-video-shell" style="width:\{\{view\.media\[0\]\.width\}\}px;height:\{\{view\.media\[0\]\.height\}\}px"/);
  assert.match(template, /<image[^>]*src="\{\{view\.poster\}\}"[^>]*mode="aspectFill"/s);
  assert.match(template, /presentation-article-image[^>]*style="width:\{\{item\.width\}\}px;height:\{\{item\.height\}\}px"/s);
  assert.match(template, /presentation-article-image-placeholder[^>]*data-media-id="\{\{item\.media_id\}\}"[^>]*bindtap="openImage"/);
  assert.match(template, /presentation-article-video[^>]*style="width:\{\{item\.width\}\}px;height:\{\{item\.height\}\}px"/s);
  assert.equal((template.match(/<image[^>]*bindload="onContentVideoMetadata"/g) || []).length, 2, '图集与文章图片应在load后复用元数据重建契约');
  assert.match(template, /content-video-\{\{view\.videoLayout\}\}/);
  assert.match(template, /bindtap="toggleContentDescription"/);
  assert.match(template, /<article-layout-part[^>]*bindopenimage="openImage"[^>]*bindoriginalimage="openImage"/);
  assert.match(template, /<block wx:if="\{\{view\.kind === 'article'\}\}">/);
  assert.match(template, /data-tracking="\{\{tracking\}\}"/);
  assert.match(template, /class="presentation-author"/);
  assert.match(template, /\{\{view\.author\.displayName\}\}/);
  assert.match(template, /binderror="presentationAuthorAvatarError"/);

  const reader = fs.readFileSync(path.join(root, 'pages/contentreader/contentreader.wxml'), 'utf8');
  assert.match(reader.split(/\r?\n/)[0], /^<block wx:if=/);
  assert.match(reader, /<block wx:if="{{__profileAccessMounted}}">/);
  assert.ok(reader.includes(template.trim()), 'reader ships the canonical template definition');
  const binding = reader.split('<template is="content-presentation"')[1].split('/>')[0];
  for (const field of ['view: presentationView', 'tracking: !managementPreview && !workbenchPreview', 'mediaErrors: mediaErrors',
    'videoStarted: videoStarted', 'videoLoading: videoLoading', 'hideAuthor: true', "readerGallery: presentationView.kind === 'gallery'",
    "readerStage: presentationView.kind === 'video'", 'compact: videoCommentsOpen']) assert.ok(binding.includes(field), field);
  for (const page of ['contentreader', 'contentedit']) {
    const source = fs.readFileSync(path.join(root, `pages/${page}/${page}.ts`), 'utf8');
    assert.match(source, /presentationAuthorAvatarError\(event(?::\s*WechatMiniprogram\.CustomEvent)?\)/);
    assert.match(source, /author\.avatar !== failedAvatar/);
  }
});

test('reader keeps native layout foreground images in body order and leaves backgrounds out of the gallery', () => {
  const content = { title: '原排版相册', body_format: 'article_v2', body: JSON.stringify({
    schema: 1,
    layout_html: '<p>图前</p><img data-media-id="image-second"><section data-background-media-id="image-background"><p>叠字</p><img data-media-id="image-inside"><p>叠字后</p></section><jd-video data-media-id="video-inline"></jd-video><img data-media-id="image-first">',
    blocks: [{ kind: 'paragraph', text: '兼容正文' }],
  }) };
  const media = [
    image('image-first'), image('image-inside'), video('video-inline'), image('image-second'), image('image-background'),
  ];
  const view = buildContentPresentation(content, media, { windowWidth: 390, windowHeight: 844 }, { prefix: 'reader' });
  assert.equal(view.kind, 'article');
  assert.deepEqual(view.blocks.map(block => block.kind), ['layout', 'image', 'layout', 'video', 'image']);
  assert.deepEqual(view.media.map(item => item.media_id), ['image-second', 'image-inside', 'video-inline', 'image-first']);
  assert.ok(view.media.every(item => item.media_id !== 'image-background'), '背景层不能作为相册图片');
  assert.deepEqual((view.blocks[2].galleryImages || []).map(item => item.media_id), ['image-inside']);

  const legacy = buildContentPresentation(content, media, { windowWidth: 390, windowHeight: 844 }, { prefix: 'note-preview' });
  assert.deepEqual(legacy.blocks.map(block => block.kind), ['layout', 'video', 'layout']);
  assert.deepEqual(legacy.media.map(item => item.media_id), ['video-inline'], '未启用的调用保持原排版富文本与视频行为');
});

test('editor preview enables native layout images while project notes keep the shared template unchanged', () => {
  const content = { title: '草稿预览', body_format: 'article_v2', body: JSON.stringify({
    schema: 1,
    layout_html: '<figure><img data-media-id="image-second"><figcaption>图注</figcaption></figure><img data-media-id="image-first">',
    blocks: [{ kind: 'paragraph', text: '兼容正文' }],
  }) };
  const media = [image('image-first'), image('image-second')];
  const editor = buildContentPresentation(content, media, { windowWidth: 390, windowHeight: 844 }, { prefix: 'contentedit-preview' });
  assert.deepEqual(editor.blocks.map(block => block.kind), ['image', 'layout', 'image']);
  assert.deepEqual(editor.media.map(item => item.media_id), ['image-second', 'image-first']);
  assert.match(editor.blocks[1].html, /<figcaption>图注<\/figcaption>/);

  const notes = buildContentPresentation(content, media, { windowWidth: 390, windowHeight: 844 }, { prefix: 'note-preview' });
  assert.deepEqual(notes.blocks.map(block => block.kind), ['layout']);
  assert.deepEqual(notes.media.map(item => item.media_id), []);
});

test('native layout images can be explicitly disabled even for reader prefixes', () => {
  const content = { ...article([]), body: JSON.stringify({ schema: 1, layout_html: '<img data-media-id="image-first">', blocks: [{ kind: 'paragraph', text: '兼容正文' }] }) };
  const view = buildContentPresentation(content, [image('image-first')], { windowWidth: 390 }, { prefix: 'reader', nativeLayoutImages: false });
  assert.deepEqual(view.blocks.map(block => block.kind), ['layout']);
  assert.deepEqual(view.media.map(item => item.media_id), []);
});

test('video keeps legacy full captions without duplicating body copy', () => {
 const build = (text, caption) => buildContentPresentation(article([...(text ? [{kind:'paragraph',text}] : []), {kind:'video',media_id:'video-a',caption}]), [video('video-a')], {windowWidth:390,windowHeight:844});
 assert.equal(build('', '完整旧视频文案').bodyText, '完整旧视频文案');
 assert.equal(build('完整文案', '完整文案').bodyText, '完整文案');
 assert.equal(build('完整文案', '补充说明').bodyText, '完整文案\n\n补充说明');
 });

test('article view keeps images referenced exclusively as backgrounds', () => {
  const content = { ...article([]), body: JSON.stringify({
    schema: 1, layout_html: '<section data-background-media-id="background-image"><p>叠字</p></section>',
    blocks: [{ kind: 'paragraph', text: '正文' }]
  }) };
  const view = buildContentPresentation(content, [image('background-image'), image('unused-image')], { windowWidth: 390 });
  assert.equal(view.kind, 'article');
  assert.match(view.blocks[0].html, /background-image:url.*example\.test\/background-image\.jpg.*叠字/);
  assert.doesNotMatch(view.blocks[0].html, /unused-image/);
});

test('original-layout article uses the available viewport and keeps its video inline', () => {
  const content = { ...article([{ kind: 'video', media_id: 'video-one' }]), body: JSON.stringify({
    schema: 1,
    layout_html: '<p>开篇</p><jd-video data-media-id="video-one"></jd-video><p>结尾</p>',
    blocks: [{ kind: 'video', media_id: 'video-one' }],
  }) };
  const asset = video('video-one', 576, 1024);
  const narrow = buildContentPresentation(content, [asset], { windowWidth: 220, windowHeight: 320 });
  const landscape = buildContentPresentation(content, [asset], { windowWidth: 844, windowHeight: 210 });
  assert.equal(narrow.frameWidth, 184);
  assert.deepEqual(narrow.blocks.map(block => block.kind), ['layout', 'video', 'layout']);
  assert.equal(narrow.media[0].inlineArticle, true);
  assert.deepEqual([narrow.media[0].width, narrow.media[0].height], [123, 218]);
  assert.deepEqual([landscape.media[0].width, landscape.media[0].height], [80, 143]);

  const separateVideo = buildContentPresentation(article([{ kind: 'video', media_id: 'video-one' }]), [asset], { windowWidth: 390, windowHeight: 844 });
  assert.equal(separateVideo.kind, 'video');
  assert.equal(separateVideo.media[0].inlineArticle, undefined);
});
