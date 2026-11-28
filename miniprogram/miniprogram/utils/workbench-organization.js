'use strict';
const api = require('./project-collections-api');
const model = require('./note-organization');
const defaults = () => ({ organizing: false, organizeMode: 'add', selectedNoteIDs: [], selectedNoteCount: 0, organizationEligibleCount: 0, organizationVisible: false, organizationItems: [], organizationScopeOwner: '', organizationCatalogReady: false, organizationMetadataError: '', organizationMetadataLoading: false, unassignedOnly: false, tagFilter: '', tagFilterIndex: 0, organizationTags: [{ tag_id: '', name: '全部标签' }] });
module.exports = {
  data: defaults(),
  methods: {
    resetOrganization() {
      this._organizationRequest = (this._organizationRequest || 0) + 1;
      this._organizationMembership = null; this._organizationTagsByNote = null;
      this.setData(defaults());
    },
    closeOrganizationForHide() {
      this._organizationRequest = (this._organizationRequest || 0) + 1;
      this.setData({ organizing: false, selectedNoteIDs: [], selectedNoteCount: 0, organizationVisible: false, organizationItems: [] });
    },
    async loadOrganizationMetadata(epoch) {
      if (typeof api.listAllCollections !== 'function' || typeof api.listContentTags !== 'function') return;
      const request = this._organizationRequest = (this._organizationRequest || 0) + 1;
      const current = () => this.current(epoch) && request === this._organizationRequest;
      const notes = this.data.items.filter(model.canOrganize);
      const batches = [];
      for (let offset = 0; offset < notes.length; offset += 100) batches.push(notes.slice(offset, offset + 100).map(item => item.content_id));
      this.setData({ organizationMetadataError: '', organizationMetadataLoading: true });
      try {
        const [collections, tags, assignments] = await Promise.all([api.listAllCollections(), api.listContentTags(), Promise.all(batches.map(ids => api.contentTagAssignments(ids)))]);
        if (!current()) return;
        const membership = new Map();
        for (const collection of collections.items || []) {
          if (collection.status === 'deleted' || collection.status === 'revoked') continue;
          for (const note of collection.items || []) {
            if (!membership.has(note.content_id)) membership.set(note.content_id, []);
            membership.get(note.content_id).push(collection.collection_id);
          }
        }
        const names = new Map((tags.items || []).map(tag => [tag.tag_id, tag.name])), labels = new Map();
        assignments.forEach(batch => (batch.items || []).forEach(item => labels.set(item.content_id, (item.tag_ids || []).filter(id => names.has(id)).map(id => ({ tag_id: id, name: names.get(id) })))));
        this._organizationMembership = membership; this._organizationTagsByNote = labels;
        const organizationTags = [{ tag_id: '', name: '全部标签' }].concat(tags.items || []);
        const tagFilterIndex = Math.max(0, organizationTags.findIndex(tag => tag.tag_id === this.data.tagFilter));
        this.setData({ organizationCatalogReady: true, organizationMetadataLoading: false, organizationTags, tagFilterIndex, tagFilter: organizationTags[tagFilterIndex].tag_id });
        this.filterItems();
      } catch (error) {
        if (!current()) return;
        // Do not present an unknown membership as an empty collection or tag list.
        this.setData({ organizationCatalogReady: false, organizationMetadataLoading: false, organizationMetadataError: error.message || '分类信息加载失败，请重试' });
        this.filterItems();
      }
    },
    decorateOrganizationRows(rows) {
      const selected = new Set(this.data.selectedNoteIDs);
      const visible = rows.filter(item => {
        if (!this.data.organizationCatalogReady) return !this.data.unassignedOnly && !this.data.tagFilter;
        if (this.data.unassignedOnly && !model.canOrganize(item)) return false;
        if (this.data.unassignedOnly && this._organizationMembership?.get(item.content_id)?.length) return false;
        return !this.data.tagFilter || (this._organizationTagsByNote?.get(item.content_id) || []).some(tag => tag.tag_id === this.data.tagFilter);
      }).map(item => ({ ...item, organization_selected: selected.has(item.content_id), can_organize: model.canOrganize(item), note_tags: this.data.organizationCatalogReady ? this._organizationTagsByNote?.get(item.content_id) || [] : [] }));
      this.setData({ organizationEligibleCount: visible.filter(model.canOrganize).length });
      return visible;
    },
    startOrganization(event) {
      if (!this.current(this._epoch) || !this.data.context?.can_manage) return;
      const mode = event?.currentTarget?.dataset?.mode || 'manage';
      this.setData({ organizing: true, organizeMode: mode, selectedNoteIDs: [], selectedNoteCount: 0, organizationVisible: false, organizationItems: [], createMenuOpen: false, moreFiltersOpen: false });
      this.filterItems();
    },
    cancelOrganization() {
      this.setData({ organizing: false, selectedNoteIDs: [], selectedNoteCount: 0, organizationVisible: false, organizationItems: [] }); this.filterItems();
    },
    toggleOrganizationNote(id) {
      if (!this.data.organizing || !this.current(this._epoch)) return;
      const item = this.data.items.find(note => note.content_id === id);
      if (!model.canOrganize(item)) return;
      const selected = new Set(this.data.selectedNoteIDs);
      if (selected.has(id)) selected.delete(id);
      else {
        if (selected.size >= 100) { wx.showToast({ title: '每次最多整理100篇笔记', icon: 'none' }); return; }
        const first = this.data.items.find(note => selected.has(note.content_id));
        if (['add', 'remove'].includes(this.data.organizeMode) && first && first.owner_id !== item.owner_id) { wx.showToast({ title: '请选择同一内容归属的笔记', icon: 'none' }); return; }
        selected.add(id);
      }
      this.setData({ selectedNoteIDs: Array.from(selected), selectedNoteCount: selected.size }); this.filterItems();
    },
    selectAllOrganizationNotes() {
      if (!this.current(this._epoch)) return;
      let eligible = this.data.visibleItems.filter(model.canOrganize);
      if (['add', 'remove'].includes(this.data.organizeMode)) {
        const first = this.data.items.find(note => this.data.selectedNoteIDs.includes(note.content_id)) || eligible[0];
        eligible = eligible.filter(note => note.owner_id === first?.owner_id);
      }
      if (eligible.length > 100) { wx.showToast({ title: '每次最多100篇，请缩小筛选范围', icon: 'none' }); return; }
      const selected = new Set(this.data.selectedNoteIDs), all = eligible.length && eligible.every(item => selected.has(item.content_id));
      eligible.forEach(item => { if (all) selected.delete(item.content_id); else selected.add(item.content_id); });
      if (selected.size > 100) { wx.showToast({ title: '每次最多整理100篇笔记', icon: 'none' }); return; }
      this.setData({ selectedNoteIDs: Array.from(selected), selectedNoteCount: selected.size }); this.filterItems();
    },
    continueOrganization(event) {
      const mode = event?.currentTarget?.dataset?.mode || this.data.organizeMode;
      const items = this.data.items.filter(item => this.data.selectedNoteIDs.includes(item.content_id) && model.canOrganize(item));
      if (!items.length || !this.current(this._epoch)) return;
      if (['add', 'remove'].includes(mode) && items.some(item => item.owner_id !== items[0].owner_id)) { wx.showToast({ title: '请选择同一内容归属的笔记', icon: 'none' }); return; }
      this.setData({ organizationMode: mode, organizationItems: items.map(item => ({ ...model.noteReference(item), owner_id: item.owner_id })), organizationScopeOwner: items[0].owner_id, organizationVisible: true });
    },
    openSingleNoteOrganization(item) {
      if (!model.canOrganize(item) || !this.current(this._epoch)) return;
      this.setData({ organizationMode: 'membership', organizationItems: [{ ...model.noteReference(item), owner_id: item.owner_id }], organizationScopeOwner: item.owner_id, organizationVisible: true });
    },
    closeNoteOrganization() { this.setData({ organizationVisible: false, organizationItems: [] }); },
    async organizationComplete() {
      if (!this.current(this._epoch)) return;
      const epoch = this._epoch;
      this.cancelOrganization();
      wx.showToast({ title: '分类已保存', icon: 'success' });
      if (this.data.sort === 'collection') return this.load(true, undefined, true);
      await this.loadOrganizationMetadata(epoch);
    },
    retryOrganizationMetadata() { return this.loadOrganizationMetadata(this._epoch); },
    toggleUnassignedFilter() {
      if (this.data.organizing) this.cancelOrganization();
      this.setData({ unassignedOnly: !this.data.unassignedOnly });
      if (!this.data.organizationCatalogReady) return this.loadOrganizationMetadata(this._epoch);
      this.filterItems();
    },
    setTagFilter(event) {
      const index = Number(event.detail.value), tag = this.data.organizationTags[index];
      if (!tag) return;
      if (this.data.organizing) this.cancelOrganization();
      this.setData({ tagFilter: tag.tag_id, tagFilterIndex: index }); this.filterItems();
    },
  },
};
