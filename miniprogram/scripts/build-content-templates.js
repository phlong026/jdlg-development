'use strict';
// Bare WXML imports can disappear from a separately compiled page package.
// Keep one editable template, but ship its definition with every consuming page.
const fs = require('node:fs');
const path = require('node:path');
const root = path.resolve(__dirname, '../miniprogram');
const templates = {
  'content-presentation': 'components/content-presentation/content-presentation.wxml',
  'note-document': 'components/project-note-document/note-document.wxml',
};
const pageTemplates = {
  contentreader: ['content-presentation'],
  contentedit: ['content-presentation'],
  projectnotes: ['content-presentation', 'note-document'],
  projectnoteview: ['note-document'],
  projectpackageview: ['note-document'],
};

function insertTemplate(source, file, name, template) {
  const start = '<!-- ' + name + ':generated:start -->';
  const end = '<!-- ' + name + ':generated:end -->';
  const page = source.split('\n')
    .filter(line => !line.trimStart().startsWith('<import ') || !line.includes(templates[name]))
    .join('\n').trimEnd();
  const startAt = page.indexOf(start);
  const endAt = page.indexOf(end);
  const generated = start + '\n' + template + '\n' + end;
  if (startAt >= 0 || endAt >= 0) {
    if (startAt < 0 || endAt <= startAt) throw new Error('生成模板标记不完整：' + file);
    return page.slice(0, startAt) + generated + page.slice(endAt + end.length) + '\n';
  }
  const gateEnd = page.lastIndexOf('\n</block>');
  if (gateEnd < 0) throw new Error('页面缺少外层门禁：' + file);
  return page.slice(0, gateEnd).trimEnd() + '\n\n' + generated + page.slice(gateEnd) + '\n';
}

try {
  const definitions = Object.fromEntries(Object.entries(templates)
    .map(([name, file]) => [name, fs.readFileSync(path.join(root, file), 'utf8').trim()]));
  for (const [page, names] of Object.entries(pageTemplates)) {
    const file = path.join(root, 'pages', page, `${page}.wxml`);
    const source = fs.readFileSync(file, 'utf8');
    const output = names.reduce((current, name) => insertTemplate(current, file, name, definitions[name]), source);
    if (process.argv.includes('--check')) {
      if (source !== output) throw new Error(`页面模板未同步：${file}`);
    } else if (source !== output) fs.writeFileSync(file, output);
  }
} catch (error) {
  console.error('内容模板构建失败：', error.message);
  process.exitCode = 1;
}
