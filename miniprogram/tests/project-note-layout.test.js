'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const path = require('node:path');
const { articleBody } = require(path.join(__dirname, '../miniprogram/utils/article-editor.js'));
const layout = require(path.join(__dirname, '../miniprogram/utils/project-note-layout.js'));

const image = (media_id, caption = '') => ({ media_id, kind: 'image', caption });
const document = media_id => ({ media_id, kind: 'document', title: media_id + '.pdf' });
const video = media_id => ({ media_id, kind: 'video' });
const doc = (presentation, blocks) => JSON.stringify({ schema: 1, presentation, blocks });
const structured = (presentation, blocks) => ({ body_format: 'article_v2', body: doc(presentation, blocks) });

test('plain notes open in the gallery layout when they only hold images and files', () => {
  assert.equal(layout.noteLayoutOf({ body_format: 'plain', body: '说明' }, []), 'gallery');
  assert.equal(layout.noteLayoutOf({ body_format: 'plain', body: '说明' }, [image('a'), document('d')]), 'gallery');
  assert.equal(layout.noteLayoutOf({ body_format: 'plain_text', body: '说明' }, [image('a')]), 'gallery');
  assert.equal(layout.noteLayoutOf({ body: '没写格式的旧笔记' }, undefined), 'gallery');
});

test('plain notes with exactly one video and nothing else open in the video layout', () => {
  assert.equal(layout.noteLayoutOf({ body_format: 'plain', body: '说明' }, [video('v')]), 'video');
});

test('mixed or unrecognized plain notes stay on the legacy editor', () => {
  const note = { body_format: 'plain', body: '说明' };
  assert.equal(layout.noteLayoutOf(note, [video('v'), image('a')]), 'legacy', '视频加图片');
  assert.equal(layout.noteLayoutOf(note, [video('v1'), video('v2')]), 'legacy', '多个视频');
  assert.equal(layout.noteLayoutOf(note, [video('v'), document('d')]), 'legacy', '视频加文件');
  assert.equal(layout.noteLayoutOf(note, [{ media_id: 'x', kind: 'private' }]), 'legacy', '类型未知的素材');
});

test('structured notes follow their presentation only when the blocks are simple', () => {
  assert.equal(layout.noteLayoutOf(structured('gallery', [{ kind: 'image', media_id: 'a' }, { kind: 'paragraph', text: '说明' }]), [image('a')]), 'gallery');
  assert.equal(layout.noteLayoutOf(structured('gallery', [{ kind: 'paragraph', text: '只有文字' }]), []), 'gallery');
  assert.equal(layout.noteLayoutOf(structured('video', [{ kind: 'video', media_id: 'v' }, { kind: 'paragraph', text: '说明' }]), [video('v')]), 'video');
  assert.equal(layout.noteLayoutOf(structured('video', [{ kind: 'paragraph', text: '视频删掉后保存的笔记' }]), []), 'video', '视频删掉后保存的笔记仍回到视频布局');
  assert.equal(layout.noteLayoutOf(structured('gallery', [{ kind: 'heading', level: 2, text: '小标题' }, { kind: 'image', media_id: 'a' }]), [image('a')]), 'legacy', '带小标题');
  assert.equal(layout.noteLayoutOf(structured('video', [{ kind: 'video', media_id: 'v1' }, { kind: 'video', media_id: 'v2' }]), [video('v1'), video('v2')]), 'legacy', '两个视频');
  assert.equal(layout.noteLayoutOf(structured('gallery', [{ kind: 'image', media_id: 'a' }, { kind: 'paragraph', text: '说明' }, { kind: 'image', media_id: 'b' }]), [image('a'), image('b')]), 'legacy', '图文穿插，新布局表达不了');
  assert.equal(layout.noteLayoutOf(structured('video', [{ kind: 'paragraph', text: '说明' }, { kind: 'video', media_id: 'v' }]), [video('v')]), 'legacy', '说明之后才出现视频');
  assert.equal(layout.noteLayoutOf(structured('gallery', [{ kind: 'video', media_id: 'v' }, { kind: 'paragraph', text: '说明' }]), [video('v')]), 'legacy', '图文布局里混进了视频');
  assert.equal(layout.noteLayoutOf(structured('article', [{ kind: 'image', media_id: 'a' }, { kind: 'paragraph', text: '说明' }]), [image('a')]), 'legacy', '文章式排版');
});

test('the description of a saved note is its paragraphs, or the body of a plain note', () => {
  assert.equal(layout.noteDescription({ body_format: 'plain', body: '旧说明' }), '旧说明');
  assert.equal(layout.noteDescription(structured('gallery', [{ kind: 'image', media_id: 'a' }, { kind: 'paragraph', text: '第一段' }, { kind: 'paragraph', text: '第二段' }])), '第一段\n\n第二段');
  assert.equal(layout.noteDescription(null), '');
});

test('layouts that cannot be edited as blocks, and other formats, stay on the legacy editor', () => {
  const fixed = { body_format: 'article_v2', body: JSON.stringify({ schema: 1, presentation: 'gallery', layout_html: '<p>固定排版</p>', blocks: [{ kind: 'paragraph', text: '说明' }] }) };
  assert.equal(layout.noteLayoutOf(fixed, []), 'legacy');
  assert.equal(layout.noteLayoutOf(structured('gallery', [{ kind: 'paragraph', text: '说明', style: { align: 'center' } }]), []), 'legacy', '带自定义样式');
  assert.equal(layout.noteLayoutOf({ body_format: 'rich_text', body: '<p>富文本</p>' }, []), 'legacy');
  assert.equal(layout.noteLayoutOf({ body_format: 'article_v2', body: '不是文档' }, []), 'legacy');
  assert.equal(layout.noteLayoutOf(null, []), 'gallery');
});

test('gallery blocks put images first with their captions and the description last', () => {
  const media = [image('a', '一层平面布置图'), document('d'), image('b')];
  assert.deepEqual(layout.layoutBlocks('gallery', media, '  一层说明  '), [
    { kind: 'image', media_id: 'a', caption: '一层平面布置图' },
    { kind: 'image', media_id: 'b', caption: '' },
    { kind: 'paragraph', text: '一层说明' },
  ], '文件不进内容块，图片保持展示顺序');
  assert.deepEqual(layout.layoutBlocks('gallery', [], '   '), [], '没有图片也没有说明时不产生空段落');
});

test('video blocks are one video followed by the description', () => {
  const media = [video('v'), Object.assign(image('c'), { note_role: 'cover' })];
  assert.deepEqual(layout.layoutBlocks('video', media, '漫游说明'), [{ kind: 'video', media_id: 'v', caption: '' }, { kind: 'paragraph', text: '漫游说明' }], '封面图不进内容块');
  assert.deepEqual(layout.layoutBlocks('video', [], '说明'), [{ kind: 'paragraph', text: '说明' }]);
});

test('a gallery note without pictures is saved as plain text and becomes a document once a picture is added', () => {
  // 服务端要求「图文」正文里至少有一张图：没有图片时存纯文字，重新打开仍是图文布局。
  assert.deepEqual(layout.layoutDocument('gallery', [], ' 一层说明 '), { body_format: 'plain', body: '一层说明' });
  assert.deepEqual(layout.layoutDocument('gallery', [document('d')], '一层说明'), { body_format: 'plain', body: '一层说明' }, '只有文件也一样');
  assert.equal(layout.noteLayoutOf({ body_format: 'plain', body: '一层说明' }, []), 'gallery');
  const saved = layout.layoutDocument('gallery', [image('a', '说明')], '正文');
  assert.equal(saved.body_format, 'article_v2');
  assert.deepEqual(JSON.parse(saved.body), { schema: 1, blocks: [{ kind: 'image', media_id: 'a', caption: '说明' }, { kind: 'paragraph', text: '正文' }], presentation: 'gallery' });
  assert.equal(saved.body, articleBody(layout.layoutBlocks('gallery', [image('a', '说明')], '正文'), 'gallery', true), '与内容创作是同一个文档函数');
});

test('a video note without its video is saved as an unfinished draft and opens in the video layout again', () => {
  // 服务端只给没有主视频的视频正文留了「未完成草稿」这一种存法，和内容创作相同。
  const cover = Object.assign(image('c'), { note_role: 'cover' });
  const draft = layout.layoutDocument('video', [cover], '漫游说明');
  assert.equal(draft.body_format, 'article_v2');
  assert.deepEqual(JSON.parse(draft.body), { schema: 1, presentation: 'video', blocks: [{ kind: 'paragraph', text: '漫游说明' }], draft_only: true });
  assert.equal(layout.noteLayoutOf(draft, [cover]), 'video');
  const complete = JSON.parse(layout.layoutDocument('video', [video('v')], '漫游说明').body);
  assert.equal(complete.presentation, 'video');
  assert.equal('draft_only' in complete, false, '有了视频就存回正式正文');
});

test('description joins paragraphs with a blank line and ignores everything else', () => {
  const blocks = [{ kind: 'image', media_id: 'a' }, { kind: 'paragraph', text: ' 第一段 ' }, { kind: 'paragraph', text: '' }, { kind: 'paragraph', text: '第二段' }];
  assert.equal(layout.layoutDescription(blocks), '第一段\n\n第二段');
});

test('send is blocked with a reason for each missing piece', () => {
  const ready = { kind: 'gallery', title: '标题', description: '说明', media: [image('a')] };
  assert.equal(layout.layoutSendBlocked(ready), '');
  assert.equal(layout.layoutSendBlocked({ ...ready, title: ' ' }), '写个标题才能发送');
  assert.equal(layout.layoutSendBlocked({ ...ready, description: '' }), '写点说明才能发送');
  assert.equal(layout.layoutSendBlocked({ ...ready, media: [document('d')] }), '至少加 1 张图才能发送', '文件不算图');
  assert.equal(layout.layoutSendBlocked({ ...ready, kind: 'video', media: [image('a')] }), '加 1 个视频才能发送');
  assert.equal(layout.layoutSendBlocked({ ...ready, kind: 'video', media: [video('v')] }), '');
});

test('media ids follow display order with the cover last and without duplicates', () => {
  const cover = Object.assign(image('c'), { note_role: 'cover' });
  assert.deepEqual(layout.layoutMediaIds([cover, video('v'), { id: 'legacy-id', kind: 'document' }, video('v')]), ['v', 'legacy-id', 'c']);
  assert.deepEqual(layout.layoutMediaIds([]), []);
});

test('the cover is the first gallery image, or the chosen cover of a video note', () => {
  assert.equal(layout.layoutCoverId('gallery', [image('a'), image('b')]), 'a');
  assert.equal(layout.layoutCoverId('gallery', [document('d')]), '');
  assert.equal(layout.layoutCoverId('video', [video('v'), Object.assign(image('c'), { note_role: 'cover' })]), 'c');
  assert.equal(layout.layoutCoverId('video', [video('v')]), '');
});

test('loading a structured note restores captions and keeps files after the content', () => {
  const note = structured('gallery', [{ kind: 'image', media_id: 'b', caption: '南立面' }, { kind: 'paragraph', text: '说明' }, { kind: 'image', media_id: 'a' }]);
  const media = [image('a'), document('d'), image('b'), Object.assign(image('c'), { note_role: 'cover' })];
  const loaded = layout.layoutMedia(note, media);
  assert.deepEqual(loaded.map(item => item.media_id), ['b', 'a', 'd', 'c'], '按内容块顺序，文件和封面在后');
  assert.equal(loaded[0].caption, '南立面');
  assert.equal(loaded[1].caption, '', '没有说明的图片不沿用旧说明');
  assert.equal(layout.layoutDescription(layout.editableBlocksOf(note)), '说明');
  assert.notEqual(loaded[0], media[2], '返回的是新对象，不改原素材');
});

test('loading a video note marks the saved cover, while a gallery note never marks one', () => {
  const note = structured('video', [{ kind: 'video', media_id: 'v' }, { kind: 'paragraph', text: '说明' }]);
  const media = [{ media_id: 'c', kind: 'image' }, { media_id: 'v', kind: 'video' }];
  const loaded = layout.layoutMedia({ ...note, cover_media_id: 'c' }, media, 'video');
  assert.deepEqual(loaded.map(item => [item.media_id, item.note_role || '']), [['v', ''], ['c', 'cover']]);
  assert.equal(media[0].note_role, undefined, '不改原素材');
  assert.equal(layout.layoutCoverId('video', loaded), 'c');
  const gallery = layout.layoutMedia({ ...structured('gallery', [{ kind: 'image', media_id: 'a' }, { kind: 'paragraph', text: '说明' }]), cover_media_id: 'a' }, [image('a')], 'gallery');
  assert.equal(gallery[0].note_role, undefined, '图文笔记的封面就是第一张图，不打封面标记');
  assert.deepEqual(layout.layoutMedia(note, media).map(item => [item.media_id, item.note_role || '']), [['v', ''], ['c', '']], '不传布局种类时只整理顺序');
});

test('loading a plain note keeps its media order untouched', () => {
  const media = [document('d'), video('v')];
  const loaded = layout.layoutMedia({ body_format: 'plain', body: '说明' }, media);
  assert.deepEqual(loaded.map(item => item.media_id), ['d', 'v']);
  assert.deepEqual(layout.layoutMedia(null, undefined), []);
});
