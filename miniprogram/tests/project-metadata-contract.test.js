'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram');
const cases = JSON.parse(fs.readFileSync(path.join(__dirname, '../../service/tracking/testdata/project_metadata_lengths.json'), 'utf8'));

function projectPage(api = {}) {
  let definition;
  const storage = { token: 'session-token', userInfo: { id: 7 } };
  const wx = {
    getStorageSync: key => storage[key] || '', setStorageSync: (key, value) => { storage[key] = value; }, removeStorageSync: key => { delete storage[key]; },
    hideShareMenu() {}, getWindowInfo: () => ({ windowWidth: 375 }),
  };
  const context = { Page(value) { definition = value; }, wx, require(id) {
    if (id === '../../utils/phase3-api') return api;
    if (id === '../../utils/ai-stream') return { startAIStream: () => ({ abort() {} }) };
    return require(path.resolve(root, 'pages/projectnotes', id + '.js'));
  }, Promise, JSON, Object, String, Number, Date, Map, Set, Error, console, setTimeout, clearTimeout };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes-core.js'), 'utf8'), context);
  const page = Object.assign({ data: JSON.parse(JSON.stringify(definition.data)), setData(values, done) { Object.assign(this.data, values); if (done) done(); } }, definition);
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.confirmDiscardChanges = async () => true;
  page.applyProjectDetail = () => {};
  page.startNewNote = async () => {};
  page.setData({ loading: false, busy: false });
  return page;
}

for (const tc of cases) {
  const value = tc.text.repeat(tc.repeat) + tc.suffix;
  test(`project creation uses the shared UTF-16 contract: ${tc.name}`, async () => {
    assert.equal(value.length, tc.units);
    const calls = [];
    const page = projectPage({ createProjectNoteProject: async input => { calls.push(input); return { project_id: 'project-one', revision: 1, ...input }; } });
    page.setData({ owners: ['owner-a'] });
    page.openProjectCreation();
    await page.createNoteWithKind({ currentTarget: { dataset: { kind: 'gallery' } } });
    page.setProjectName({ detail: { value } });
    assert.equal(page.data.noteTitle, Array.from(value.trim()).slice(0, 80).join(''));
    assert.equal(page.data.projectNameTitleLimited, Array.from(value.trim()).length > 80);
    await page.createProjectNoteProject();
    assert.equal(calls.length, tc.units <= 100 ? 1 : 0);
    if (tc.units > 100) {
      assert.match(page.data.error, /项目名称/);
      assert.equal(page.data.projectName, value, 'validation must preserve input');
      assert.equal(page.data.busy, false);
    } else {
      assert.equal(calls[0].name, value);
    }
  });
  for (const [field, limit, label] of [['name', 100, '项目名称'], ['location', 200, '项目地点'], ['style', 100, '建筑风格']]) {
    test(`project update uses the shared UTF-16 contract: ${field}/${tc.name}`, async () => {
      const calls = [];
      const page = projectPage();
      page.updateProjectDetails = async patch => { calls.push(patch); };
      page.setData({ selectedProject: { project_id: 'project-one', revision: 1 }, projectEdit: { name: '项目', [field]: value } });
      await page.saveProjectDetails();
      assert.equal(calls.length, tc.units <= limit ? 1 : 0);
      if (tc.units > limit) {
        assert.ok(page.data.error.includes(label), page.data.error);
        assert.equal(page.data.projectEdit[field], value, 'validation must preserve input');
        assert.equal(page.data.busy, false);
      } else {
        assert.equal(calls[0][field], value);
      }
    });
  }
}
