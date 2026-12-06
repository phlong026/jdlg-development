'use strict';
const api = require('../../utils/project-collections-api');
const model = require('../../utils/note-organization');
const recent = { account: '', ids: [] };
const titles = { add: '加入合集', remove: '移出合集', membership: '加入合集', 'tags-add': '添加标签', 'tags-remove': '移除标签', 'tags-manage': '标签管理' };

Component({
  properties: { visible: Boolean, mode: { type: String, value: 'add' }, items: { type: Array, value: [] }, scopeOwner: { type: String, value: '' } },
  data: { title: '', loading: false, busy: false, error: '', collections: [], rows: [], tags: [], assignments: [], selectedIDs: [], selectedCount: 0, expanded: {}, keyword: '', creating: false, createName: '', parentChoices: [], parentIndex: 0, isTags: false, managing: false, isRemoval: false, recentRows: [], actionText: '' },
  observers: { 'visible,mode,items': function(visible) { if (visible) this.open(); else this.invalidate(); } },
  lifetimes: { detached() { this.invalidate(); } },
  pageLifetimes: { hide() { this.invalidate(); this.triggerEvent('close'); } },
  methods: {
    invalidate() { this.generation = (this.generation || 0) + 1; },
    current(generation) { return this.properties.visible && generation === this.generation && this.account === String(wx.getStorageSync('token') || ''); },
    async open() {
      const generation = this.generation = (this.generation || 0) + 1;
      this.account = String(wx.getStorageSync('token') || '');
      this.createIntent = null;
      const mode = this.properties.mode, isTags = mode.startsWith('tags-');
      this.notes = (this.properties.items || []).map(item => ({ ...item }));
      this.owner = this.properties.scopeOwner || this.notes[0]?.owner_id || '';
      this.setData({ title: titles[mode] || '整理笔记', loading: true, busy: false, error: '', collections: [], rows: [], tags: [], assignments: [], selectedIDs: [], selectedCount: 0, expanded: {}, keyword: '', creating: false, createName: '', isTags, managing: mode === 'tags-manage', isRemoval: mode === 'remove' || mode === 'tags-remove', recentRows: [], actionText: '' });
      try {
        if (!this.account) throw new Error('请先登录后整理笔记');
        if (mode !== 'tags-manage' && (!this.notes.length || this.notes.length > 100)) throw new Error('每次请选择1至100篇笔记');
        if (!isTags && this.notes.some(item => item.owner_id !== this.owner)) throw new Error('请先选择同一内容归属下的笔记');
        if (isTags) {
          const [tags, assignments] = await Promise.all([api.listContentTags(), this.notes.length ? api.contentTagAssignments(this.notes.map(item => item.content_id)) : Promise.resolve({ items: [] })]);
          if (!this.current(generation)) return;
          this.setData({ tags: tags.items || [], assignments: assignments.items || [], loading: false });
        } else {
          const page = await api.listAllCollections();
          if (!this.current(generation)) return;
          const collections = (page.items || []).filter(item => item.owner_id === this.owner && item.status !== 'deleted');
          const ids = new Set(this.notes.map(item => item.content_id));
          const selectedIDs = mode === 'membership' ? collections.filter(item => item.status !== 'revoked' && (item.items || []).some(note => ids.has(note.content_id))).map(item => item.collection_id) : [];
          const expanded = {};
          collections.filter(item => item.parent_id && selectedIDs.includes(item.collection_id)).forEach(item => { expanded[item.parent_id] = true; });
          this.setData({ collections, selectedIDs, expanded, loading: false });
        }
        this.renderRows();
      } catch (error) { if (this.current(generation)) this.fail(error); }
    },
    fail(error) {
      const denied = error.statusCode === 401 || error.statusCode === 403;
      this.setData({ loading: false, busy: false, error: error.message || '操作失败，请重试', ...(denied ? { collections: [], rows: [], tags: [], assignments: [], selectedIDs: [], recentRows: [], selectedCount: 0 } : {}) });
    },
    renderRows() {
      const selected = new Set(this.data.selectedIDs), mode = this.properties.mode;
      const notes = this.notes || [], ids = new Set(notes.map(item => item.content_id));
      let rows;
      if (this.data.isTags) {
        rows = model.tagRows(this.data.tags, this.data.assignments, notes).filter(tag => tag.name.toLocaleLowerCase().includes(this.data.keyword.trim().toLocaleLowerCase()));
        if (mode === 'tags-remove') rows = rows.filter(tag => tag.existing_count > 0);
        rows = rows.map(row => ({ ...row, checked: selected.has(row.tag_id) || mode === 'tags-add' && row.existing_count === notes.length, disabled: mode === 'tags-add' && row.existing_count === notes.length }));
      } else {
        let collections = this.data.collections;
        if (mode === 'remove') {
          const eligible = collections.filter(item => (item.items || []).some(note => ids.has(note.content_id)));
          const parents = new Set(eligible.map(item => item.parent_id));
          collections = collections.filter(item => eligible.includes(item) || parents.has(item.collection_id));
        }
        rows = model.collectionRows(collections, this.data.expanded, this.data.keyword, this.owner).map(row => ({ ...row, checked: selected.has(row.collection_id), existing_count: notes.filter(note => (row.items || []).some(item => item.content_id === note.content_id)).length }));
        rows = rows.map(row => ({ ...row, disabled: row.disabled || mode === 'remove' && !row.existing_count }));
      }
      const count = this.data.selectedIDs.length;
      let actionText = mode === 'remove' ? '从所选合集移出笔记' : '保存到' + count + '个合集';
      if (mode === 'tags-add') actionText = '为' + notes.length + '篇添加' + count + '个标签';
      if (mode === 'tags-remove') actionText = '从' + notes.length + '篇移除' + count + '个标签';
      const parentChoices = [{ collection_id: '', title: '无（创建主合集）' }].concat(this.data.collections.filter(item => !item.parent_id && item.status !== 'revoked'));
      const allExpanded = {};
      this.data.collections.forEach(item => { if (!item.parent_id) allExpanded[item.collection_id] = true; });
      const recentOptions = model.collectionRows(this.data.collections, allExpanded, '', this.owner);
      const recentRows = !this.data.isTags && !this.data.isRemoval && recent.account === this.account ? recent.ids.map(id => recentOptions.find(row => row.collection_id === id && !row.disabled)).filter(Boolean).slice(0, 2) : [];
      this.setData({ rows, selectedCount: count, actionText, parentChoices, recentRows });
    },
    setKeyword(event) { this.setData({ keyword: event.detail.value }); this.renderRows(); },
    expand(event) {
      const id = event.currentTarget.dataset.id;
      this.setData({ expanded: { ...this.data.expanded, [id]: !this.data.expanded[id] } }); this.renderRows();
    },
    selectRecent(event) {
      if (this.data.busy) return;
      const item = this.data.collections.find(collection => collection.collection_id === event.currentTarget.dataset.id);
      if (!item || item.status === 'revoked') return;
      this.setData({ keyword: '', expanded: { ...this.data.expanded, ...(item.parent_id ? { [item.parent_id]: true } : {}) } });
      this.renderRows(); this.toggleCollection(event);
    },
    toggleCollection(event) {
      if (this.data.busy) return;
      const id = event.currentTarget.dataset.id, row = this.data.rows.find(item => item.collection_id === id);
      if (!row || row.disabled) return;
      const selected = new Set(this.data.selectedIDs);
      if (selected.has(id)) selected.delete(id); else selected.add(id);
      if (this.properties.mode !== 'membership' && selected.size > 20) { this.setData({ error: '每次最多调整20个合集' }); return; }
      this.setData({ selectedIDs: Array.from(selected), error: '' }); this.renderRows();
    },
    toggleTag(event) {
      if (this.data.busy) return;
      const id = event.currentTarget.dataset.id, row = this.data.rows.find(item => item.tag_id === id);
      if (!row || row.disabled) return;
      const selected = new Set(this.data.selectedIDs);
      if (selected.has(id)) selected.delete(id); else selected.add(id);
      if (selected.size > 20) { this.setData({ error: '每次最多操作20个标签' }); return; }
      this.setData({ selectedIDs: Array.from(selected), error: '' }); this.renderRows();
    },
    onTagRow(event) { return this.data.managing ? this.manageTag(event) : this.toggleTag(event); },
    startCreate(event) {
      if (this.data.busy) return;
      const parent = event?.currentTarget?.dataset?.parent || '';
      this.createIntent = null;
      this.setData({ creating: true, createName: '', parentIndex: Math.max(0, this.data.parentChoices.findIndex(item => item.collection_id === parent)), error: '' });
    },
    cancelCreate() { if (!this.data.busy) this.setData({ creating: false, error: '' }); },
    setCreateName(event) { this.setData({ createName: event.detail.value }); this.createIntent = null; },
    setParent(event) { this.setData({ parentIndex: Number(event.detail.value) || 0 }); this.createIntent = null; },
    async saveCreated() {
      const name = this.data.createName.trim(), generation = this.generation;
      if (this.data.busy || !this.current(generation)) return;
      if (!name || Array.from(name).length > (this.data.isTags ? 20 : 80)) { this.setData({ error: this.data.isTags ? '标签名称须为1至20个字' : '合集名称须为1至80个字' }); return; }
      if (!this.data.isTags && !this.owner) { this.setData({ error: '请先选择内容归属' }); return; }
      if (!this.data.managing) {
        let validation = '';
        if (this.data.isTags) {
          const existing = this.data.tags.find(tag => tag.name === name);
          const selectedIDs = Array.from(new Set(this.data.selectedIDs.concat(existing?.tag_id || '__new_tag__')));
          validation = model.validateTagAddition(selectedIDs, this.data.assignments, this.notes);
        } else {
          const prospective = { collection_id: '__new_collection__', owner_id: this.owner, revision: 1, items: [] };
          const collections = this.data.collections.concat(prospective);
          const selectedIDs = this.data.selectedIDs.concat(prospective.collection_id);
          validation = this.properties.mode !== 'membership' && selectedIDs.length > 20 ? '每次最多调整20个合集' : model.validateCollectionMutation(model.collectionMutation(collections, this.notes, selectedIDs, this.properties.mode), collections);
        }
        if (validation) { this.setData({ error: validation }); return; }
      }
      const key = this.createIntent || (this.createIntent = api.mutationKey(this.data.isTags ? 'tag-create' : 'collection-create'));
      this.setData({ busy: true, error: '' });
      try {
        if (this.data.isTags) {
          const tag = await api.createContentTag({ name, idempotency_key: key });
          if (!this.current(generation)) return;
          const tags = this.data.tags.filter(item => item.tag_id !== tag.tag_id).concat(tag);
          this.setData({ tags, selectedIDs: this.data.managing ? [] : Array.from(new Set(this.data.selectedIDs.concat(tag.tag_id))), creating: false, keyword: '', busy: false });
        } else {
          const parent = this.data.parentChoices[this.data.parentIndex];
          const collection = await api.saveCollection({ title: name, owner_id: this.owner, parent_id: parent?.collection_id || '', items: [], idempotency_key: key });
          if (!this.current(generation)) return;
          this.setData({ collections: this.data.collections.filter(item => item.collection_id !== collection.collection_id).concat(collection), selectedIDs: Array.from(new Set(this.data.selectedIDs.concat(collection.collection_id))), expanded: { ...this.data.expanded, ...(collection.parent_id ? { [collection.parent_id]: true } : {}) }, creating: false, keyword: '', busy: false });
        }
        this.createIntent = null; this.renderRows();
      } catch (error) { if (this.current(generation)) this.fail(error); }
    },
    async apply() {
      const generation = this.generation, mode = this.properties.mode;
      if (this.data.busy || this.data.loading || !this.current(generation)) return;
      this.setData({ busy: true, error: '' });
      try {
        let result;
        if (this.data.isTags) {
          if (!this.data.selectedIDs.length) throw new Error('请选择要操作的标签');
          const validation = mode === 'tags-add' ? model.validateTagAddition(this.data.selectedIDs, this.data.assignments, this.notes) : this.data.selectedIDs.length > 20 ? '每次最多操作20个标签' : '';
          if (validation) throw new Error(validation);
          result = await api.batchContentTags({ content_ids: this.notes.map(item => item.content_id), tag_ids: this.data.selectedIDs, operation: mode === 'tags-remove' ? 'remove' : 'add' });
        } else {
          const input = model.collectionMutation(this.data.collections, this.notes, this.data.selectedIDs, mode);
          const validation = model.validateCollectionMutation(input, this.data.collections);
          if (validation) throw new Error(validation);
          if (!input.changes.length) { this.setData({ busy: false }); this.triggerEvent('close'); return; }
          result = await api.organizeCollections(input);
        }
        if (!this.current(generation)) return;
        if (!this.data.isTags && mode !== 'remove') { recent.account = this.account; recent.ids = this.data.selectedIDs.slice(); }
        this.setData({ busy: false });
        this.triggerEvent('complete', { mode, result });
      } catch (error) { if (this.current(generation)) this.fail(error); }
    },
    manageTag(event) {
      const tag = this.data.tags.find(item => item.tag_id === event.currentTarget.dataset.id), generation = this.generation;
      if (!tag || this.data.busy || !this.current(generation)) return;
      wx.showActionSheet({ itemList: ['重命名', '删除标签'], success: choice => {
        if (!this.current(generation)) return;
        if (choice.tapIndex === 0) wx.showModal({ title: '重命名标签', editable: true, content: tag.name, success: result => {
          if (result.confirm && this.current(generation)) this.changeTag(tag, String(result.content || '').trim(), false, generation);
        } });
        if (choice.tapIndex === 1) wx.showModal({ title: '删除标签？', content: '将移除这个标签，笔记仍然保留。', success: result => {
          if (result.confirm && this.current(generation)) this.changeTag(tag, '', true, generation);
        } });
      } });
    },
    async changeTag(tag, name, remove, generation) {
      if (!remove && (!name || Array.from(name).length > 20)) { this.setData({ error: '标签名称须为1至20个字' }); return; }
      this.setData({ busy: true, error: '' });
      try {
        const updated = remove ? await api.deleteContentTag(tag.tag_id, tag.revision) : await api.renameContentTag(tag.tag_id, { name, expected_revision: tag.revision });
        if (!this.current(generation)) return;
        this.setData({ tags: remove ? this.data.tags.filter(item => item.tag_id !== tag.tag_id) : this.data.tags.map(item => item.tag_id === tag.tag_id ? updated : item), busy: false });
        this.renderRows(); this.triggerEvent('changed');
      } catch (error) { if (this.current(generation)) this.fail(error); }
    },
    close() { if (this.data.busy) return; this.invalidate(); this.triggerEvent('close'); },
    noop() {},
  },
});
