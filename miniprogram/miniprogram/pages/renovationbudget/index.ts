// @ts-nocheck
const { cityOptionsMap } = require('../../utils/costRegions');
const { estimateRenovation } = require('../../utils/renovation-pricing');
const { createMeasurementDraft, resolveRenovationGeometry } = require('../../utils/renovation-geometry');
const { getBudgetAccountId, requestBudgetLogin, writeRenovationReport, readRenovationReport } = require('../../utils/renovation-report');
const { renovationInviteChatShare, renovationInviteTimelineShare } = require('./invite-share');

const { createV3Input, estimateRange, quickRenovationLayout, quotaReferenceCaption } = require('../../utils/renovation-v3');
const { DEFAULT_RENOVATION_QUOTA_ID, resolveRenovationQuota } = require('../../utils/renovation-quota');
const initialQuota = resolveRenovationQuota(DEFAULT_RENOVATION_QUOTA_ID);
const scopeOptions = [
  { value: 'pending', name: '待确认' }, { value: 'yes', name: '计入' }, { value: 'no', name: '不计' },
];
const scopeRows = [
  { id: 'ceiling', name: '干区顶面', options: [{ value: 'shaped', name: '局部吊顶' }, { value: 'flat', name: '平顶' }] },
  { id: 'water', name: '水电承包', options: [
    { value: 'full', name: '含主材和工辅' }, { value: 'labor', name: '仅计工辅' },
    { value: 'off', name: '不计' }, { value: 'pending', name: '待确认' },
  ] },
  { id: 'firstFloorWallTile', name: '首层客餐厅墙面贴砖', options: scopeOptions, calibrated: true },
  { id: 'entranceDoor', name: '入户门', options: scopeOptions, requiresQuota: true },
  ...[['stairwall', '楼梯墙贴砖'], ['rail', '栏杆及基座'], ['plaster', '墙顶砂浆批荡'],
    ['slab', '首层混凝土垫层'], ['fill', '首层土方回填'], ['art', '艺术漆升级'],
    ['window', '全屋配套外窗'], ['baldoor', '阳台推拉门']].map(([id, name]) => ({ id, name, options: scopeOptions })),
];
const quantityFields = [
  ['plasterArea', '批荡单面面积', '㎡', 'plaster'], ['slabArea', '首层垫层面积', '㎡', 'slab'],
  ['fillArea', '回填施工面积', '㎡', 'fill'], ['artArea', '艺术漆墙面面积', '㎡', 'art'],
  ['windowArea', '窗总面积', '㎡', 'window'], ['sashes', '开启扇数', '扇', 'window'],
  ['windowQuote', '供应商外窗整包价', '元', 'window'], ['baldoorArea', '阳台推拉门面积', '㎡', 'baldoor'],
].map(([id, name, unit, scope]) => ({ id, name, unit, scope }));

function createVillaScope(overrides, quotaId) {
  const defaults = { ...createV3Input(), ...(quotaId ? resolveRenovationQuota(quotaId).defaults.scope : {}) };
  if (!overrides || overrides.calibrationVersion === defaults.calibrationVersion) {
    return Object.fromEntries(Object.entries(defaults).map(([key, value]) => [key, overrides?.[key] ?? value]));
  }
  const legacyFields = ['spans', ...scopeRows.filter(row => !row.calibrated && !row.requiresQuota).map(row => row.id), ...quantityFields.map(field => field.id)];
  return Object.fromEntries(legacyFields.map(key => [key, overrides[key] ?? defaults[key]]));
}
function countPending(scope) {
  return scope ? scopeRows.filter(row => scope[row.id] === 'pending').length : 0;
}
function areaRange({ area: value, province, city, houseType, quotaId }) {
  const area = Number(value);
  if (!quotaId || !province || !city || !Number.isFinite(area) || area < 1 || area > 100000) return null;
  const { low, central, high } = estimateRange({ area, province, city, houseType, quotaId });
  const money = amount => amount.toLocaleString('zh-CN');
  return { low: money(low), high: money(high), central: money(central), basis: quotaReferenceCaption(province, city, quotaId) };
}

const provinceOptions = Object.keys(cityOptionsMap);
const roomFields = ['bedroom', 'living', 'kitchen', 'bathroom', 'balcony'];
const roomLabels = { bedroom: '卧室', living: '客餐厅', kitchen: '厨房', bathroom: '卫生间', balcony: '阳台' };
const floorCountOptions = Array.from({ length: 20 }, (_, index) => `${index + 1}层`);
const styleOptions = ['现代简约', '新中式', '意式轻奢', '中古风', '原木风', '法式静奢', '奶油风', '轻奢', '其他'];
const customStylePrefix = '其他：';
const standardOptions = [
  { id: 'economy', name: '经济型' },
  { id: 'standard', name: '标准型' },
  { id: 'quality', name: '品质型' },
];

function cities(province) { return cityOptionsMap[province] || cityOptionsMap['福建']; }
function regionIndexFor(options, value) {
  return options.findIndex(name => name === value || encodeURIComponent(name) === value);
}
function numeric(value) {
  const result = Number(String(value === undefined ? '' : value).trim());
  return Number.isFinite(result) ? result : 0;
}
function optionalNumeric(value) {
  if (value === null || value === undefined || String(value).trim() === '') return null;
  const result = Number(String(value).trim());
  return Number.isFinite(result) ? result : NaN;
}
function positiveInteger(value) {
  const result = numeric(value);
  return Number.isInteger(result) && result > 0 && result <= 20 ? result : 0;
}
function clone(value) { return JSON.parse(JSON.stringify(value)); }
function storeStyle(style, customStyle) {
  if (style !== '其他') return style;
  const description = Array.from(customStyle).filter((character) => {
    const code = character.charCodeAt(0);
    return code >= 32 && (code < 127 || code > 159);
  }).join('').trim();
  const brief = Array.from(description).slice(0, 30).join('').trim();
  return brief ? customStylePrefix + brief : '其他';
}
function defaultSelections(quotaId) {
  const fees = quotaId ? resolveRenovationQuota(quotaId).defaults.fees : { management: true, design: true, tax: false };
  return { excludedItems: [], quantities: {}, fees: { ...fees } };
}
function makeFloors(count, area, rooms) {
  const floorCount = Math.max(1, count || 1);
  const totalArea = numeric(area);
  const baseArea = totalArea ? Number((totalArea / floorCount).toFixed(2)) : '';
  const floors = [];
  const floorRooms = Array.from({ length: floorCount }, () => ({}));
  let offset = 0;
  for (const field of roomFields) {
    const total = Math.max(0, Number(rooms[field] || 0));
    for (let index = 0; index < floorCount; index += 1) {
      floorRooms[(offset + index) % floorCount][field] = Math.floor(total / floorCount) + (index < total % floorCount ? 1 : 0);
    }
    offset = (offset + total) % floorCount;
  }
  for (let index = 0; index < floorCount; index += 1) {
    const floorArea = totalArea && index === floorCount - 1 ? Number((totalArea - Number(baseArea) * (floorCount - 1)).toFixed(2)) : baseArea;
    floors.push({ index, name: `${index + 1}层`, area: floorArea, height: null, rooms: floorRooms[index] });
  }
  return floors;
}
function collectRooms(floors) {
  return Object.fromEntries(roomFields.map(field => [
    field, floors.reduce((total, floor) => total + numeric(floor.rooms[field]), 0),
  ]));
}
function sumFloorAreas(floors) {
  return floors.reduce((total, floor) => total + numeric(floor.area), 0);
}
function floorSummary(data) {
  const sum = sumFloorAreas(data.floors);
  const difference = numeric(data.area) - sum;
  return {
    floorAreaSum: Number(sum.toFixed(2)),
    floorAreaDifference: Math.abs(difference) <= 0.01 + 1e-9 ? 0 : Number(difference.toFixed(2)),
  };
}
function checkFloors(data) {
  const { floors } = data;
  const count = positiveInteger(data.floorCount);
  if (!count) return { message: '请选择1至20层' };
  if (floors.length !== count) return { message: `已选${count}层，现有${floors.length}层明细` };
  const invalidArea = floors.findIndex(floor => !(numeric(floor.area) > 0));
  if (invalidArea >= 0) return { index: invalidArea, message: `第${invalidArea + 1}层面积需大于0` };
  const invalidHeight = floors.findIndex(floor => {
    const height = optionalNumeric(floor.height);
    return height !== null && !(height >= 0.1 && height <= 100);
  });
  if (invalidHeight >= 0) return { index: invalidHeight, message: `第${invalidHeight + 1}层层高需在0.1至100m之间` };
  const { floorAreaSum, floorAreaDifference } = floorSummary(data);
  if (floorAreaDifference) {
    return { message: `分层合计${floorAreaSum}㎡，差${Math.abs(floorAreaDifference)}㎡` };
  }
  const rooms = collectRooms(floors);
  const overLimit = roomFields.find(field => rooms[field] > 50);
  if (overLimit) return { message: `${roomLabels[overLimit]}合计不能超过50间` };
  const hasRooms = roomFields.some(field => rooms[field] > 0);
  const emptyFloor = hasRooms ? floors.findIndex(floor => roomFields.every(field => !numeric(floor.rooms[field]))) : -1;
  if (emptyFloor >= 0) return { index: emptyFloor, message: `第${emptyFloor + 1}层请至少设置一个空间` };
  return null;
}
function resizeFloorAreas(floors, count, area, rooms) {
  if (!Array.isArray(floors) || floors.length !== count) return makeFloors(count, area, rooms);
  const totalArea = numeric(area); const oldTotal = floors.reduce((sum, floor) => sum + numeric(floor.area), 0); let used = 0;
  return floors.map((floor, index) => {
    if (!totalArea) return { ...clone(floor), area: '' };
    const nextArea = index === count - 1 ? Number((totalArea - used).toFixed(2)) : Number((oldTotal > 0 ? totalArea * numeric(floor.area) / oldTotal : totalArea / count).toFixed(2));
    used += nextArea; return { ...clone(floor), area: nextArea };
  });
}
function restoredData(record) {
  if (!record || !record.input || !record.selections) throw new Error('报价记录不完整');
  const input = record.input; const provinceIndex = provinceOptions.indexOf(input.province); const availableCities = provinceIndex >= 0 ? cities(input.province) : cities('福建');
  const cityIndex = availableCities.indexOf(input.city); const safeProvinceIndex = provinceIndex >= 0 ? provinceIndex : provinceOptions.indexOf('福建'); const safeCityIndex = cityIndex >= 0 ? cityIndex : availableCities.indexOf('泉州');
  const floorCount = positiveInteger(input.floorCount) || 1;
  const rooms = clone(input.rooms);
  const floors = Array.isArray(input.floors) && input.floors.length === floorCount
    ? rawFloorsFromResolved(input) : makeFloors(floorCount, input.area, rooms);
  const storedStyle = typeof input.style === 'string' ? input.style : '';
  const hasDescription = storedStyle.startsWith(customStylePrefix);
  const style = hasDescription ? '其他' : storedStyle;
  return {
    province: provinceOptions[safeProvinceIndex], city: availableCities[Math.max(0, safeCityIndex)], cityOptions: availableCities,
    regionOptions: [provinceOptions, availableCities], regionIndex: [safeProvinceIndex, Math.max(0, safeCityIndex)],
    houseType: input.houseType, area: String(input.area), width: input.width == null ? '' : String(input.width), depth: input.depth == null ? '' : String(input.depth),
    floorCount: String(floorCount), height: String(input.height), rooms, style, standard: input.standard,
    customStyle: hasDescription ? storedStyle.slice(customStylePrefix.length) : '',
    styleOptions: style && !styleOptions.includes(style) ? [...styleOptions, style] : styleOptions,
    floors, manualFloors: true, measurement: input.measurement ? clone(input.measurement) : null, selections: clone(record.selections),
  };
}

function rawInput(data, measurement = data.measurement) {
  const floorCount = positiveInteger(data.floorCount);
  const floors = data.floors.map(floor => ({ ...floor, area: numeric(floor.area), height: optionalNumeric(floor.height) }));
  return {
    province: data.province, city: data.city, area: numeric(data.area),
    ...(data.quotaId ? { quotaId: data.quotaId } : {}),
    width: optionalNumeric(data.width), depth: optionalNumeric(data.depth), floorCount,
    height: numeric(data.height), houseType: data.houseType, standard: data.standard,
    style: storeStyle(data.style, data.customStyle), rooms: clone(data.rooms), floors: clone(floors), measurement: measurement ? clone(measurement) : null,
  };
}

function rawFloorsFromResolved(input) {
  const floors = clone(input.floors);
  floors.forEach((floor, index) => {
    const measuredHeight = input.measurement?.floors?.[index]?.height;
    floor.height = measuredHeight === null || measuredHeight === undefined || measuredHeight === '' ? (floor.height == null ? null : floor.height) : measuredHeight;
  });
  return floors;
}

Page({
  data: {
    __profileAccessMounted: true,
    quotaId: DEFAULT_RENOVATION_QUOTA_ID, useDefaultLayout: true,
    villaScope: createVillaScope(undefined, DEFAULT_RENOVATION_QUOTA_ID), villaScopeOpen: false,
    villaPending: countPending(createVillaScope(undefined, DEFAULT_RENOVATION_QUOTA_ID)), villaRange: null,
    scopeRows, quantityFields,
    province: '福建', city: '泉州', provinceOptions,
    cityOptions: cities('福建'), regionOptions: [provinceOptions, cities('福建')], regionIndex: [provinceOptions.indexOf('福建'), cities('福建').indexOf('泉州')],
    houseType: initialQuota.quick.houseType, area: '', width: '', depth: '', floorCount: '1', height: String(initialQuota.quick.height),
    rooms: { bedroom: 3, living: 2, kitchen: 1, bathroom: 2, balcony: 1 },
    roomFields, roomLabels, floorCountOptions, style: '', customStyle: '', styleOptions,
    standard: initialQuota.quick.standards.central, standardOptions,
    selections: defaultSelections(DEFAULT_RENOVATION_QUOTA_ID),
    floors: makeFloors(1, '', { bedroom: 3, living: 2, kitchen: 1, bathroom: 2, balcony: 1 }),
    floorDrawerVisible: false, floorIssue: '', manualFloors: false, floorAreaSum: 0, floorAreaDifference: 0,
    measurement: null, activeFloor: 0, generating: false,
  },

  onShareAppMessage: renovationInviteChatShare,
  getTimelineSharePayload: renovationInviteTimelineShare,
  onShareTimeline: renovationInviteTimelineShare,

  onLoad(options = {}) {
    if (options.restore === 'report') {
      try { this.applyReportRecord(readRenovationReport()); return; }
      catch (error) { console.error('恢复装修报价失败:', error); wx.showToast({ title: '报价恢复失败，请重新填写', icon: 'none' }); }
    }
    if (options.source !== 'home_quick_estimate') return;
    const provinceIndex = regionIndexFor(provinceOptions, options.province);
    const province = provinceOptions[provinceIndex];
    const availableCities = province ? cities(province) : [];
    const cityIndex = regionIndexFor(availableCities, options.city);
    if (provinceIndex >= 0 && cityIndex >= 0) {
      this.setData({
        province, city: availableCities[cityIndex], cityOptions: availableCities,
        regionOptions: [provinceOptions, availableCities], regionIndex: [provinceIndex, cityIndex],
      });
    }
    if (numeric(options.area) > 0) this.onAreaInput({ detail: { value: String(options.area) } });
  },

  applyReportRecord(record) {
    const data = restoredData(record);
    const quotaId = record.input.quotaId || '';
    const villaScope = record.input.villaScope ? createVillaScope(record.input.villaScope, quotaId) : null;
    this.setData({ ...data, ...floorSummary(data), quotaId, useDefaultLayout: false, villaScope, villaScopeOpen: false,
      villaPending: countPending(villaScope), villaRange: areaRange({ ...data, quotaId }) });
  },

  toggleVillaScope() { this.setData({ villaScopeOpen: !this.data.villaScopeOpen }); },
  onVillaChoice(e) {
    const { field, value } = e.currentTarget.dataset;
    const villaScope = { ...this.data.villaScope, [field]: value };
    const updates = { villaScope, villaPending: countPending(villaScope) };
    const rowId = field === 'firstFloorWallTile' ? 'living.wall.first_floor_tile'
      : field === 'entranceDoor' ? 'common.openings.entrance_door' : null;
    if (rowId && value === 'yes') {
      const selections = this.data.selections;
      updates.selections = { ...selections, excludedItems: (selections.excludedItems || []).filter(id => id !== rowId) };
    }
    this.setData(updates);
  },
  onVillaQuantity(e) {
    const { field } = e.currentTarget.dataset;
    const updates = { villaScope: { ...this.data.villaScope, [field]: e.detail.value } };
    if (field === 'firstFloorWallTileArea') {
      const selections = this.data.selections;
      const quantities = { ...selections.quantities };
      delete quantities['living.wall.first_floor_tile'];
      updates.selections = { ...selections, quantities };
    }
    this.setData(updates);
  },
  onProfileAccessGranted() { this.setData({ __profileAccessMounted: true }); },
  onProfileAccessBlocked() { this.setData({ __profileAccessMounted: true }); },
  onRegionColumnChange(e) {
    const column = Number(e.detail.column); const value = Number(e.detail.value);
    const index = this.data.regionIndex.slice(); index[column] = value;
    if (column === 0) {
      const nextCities = cities(provinceOptions[value]);
      this.setData({ cityOptions: nextCities, regionOptions: [provinceOptions, nextCities], regionIndex: [value, 0] });
    } else this.setData({ regionIndex: index });
  },
  onRegionChange(e) {
    const index = e.detail.value || [0, 0];
    const province = provinceOptions[index[0]] || '福建'; const cityOptions = cities(province);
    const city = cityOptions[index[1]] || cityOptions[0];
    this.setData({ province, city, cityOptions, regionOptions: [provinceOptions, cityOptions], regionIndex: index,
      villaRange: areaRange({ ...this.data, province, city }) });
  },
  onHouseTypeTap(e) {
    const houseType = e.currentTarget.dataset.value;
    this.setData({ houseType, villaRange: areaRange({ ...this.data, houseType }) });
  },
  onChooseFloorCount(e) {
    this.onFloorCountInput({ detail: { value: String(Number(e.detail.value) + 1) } });
  },
  onFloorCountInput(e) {
    if (this.data.measurement?.mode === 'measured') return;
    const floorCount = e.detail.value; const count = positiveInteger(floorCount);
    if (!count) { this.setData({ floorCount }); return; }
    const floors = this.data.manualFloors
      ? makeFloors(count, '', {}).map((floor, index) => this.data.floors[index] || floor)
      : makeFloors(count, this.data.area, this.data.rooms);
    this.applyStructureUpdate({ useDefaultLayout: false, floorCount, floors, rooms: collectRooms(floors) });
  },
  onAreaInput(e) {
    if (this.data.measurement?.mode === 'measured') return;
    const area = e.detail.value; const count = positiveInteger(this.data.floorCount);
    const villaRange = areaRange({ ...this.data, area });
    if (villaRange && this.data.useDefaultLayout && !this.data.manualFloors && !this.data.measurement) {
      const layout = quickRenovationLayout(Number(area), this.data.quotaId);
      this.applyStructureUpdate({ area, villaRange, floorCount: String(layout.floorCount), height: String(layout.height),
        floors: layout.floors, rooms: collectRooms(layout.floors) });
      return;
    }
    this.applyStructureUpdate({ area, villaRange, ...(count && !this.data.manualFloors ? { floors: resizeFloorAreas(this.data.floors, count, area, this.data.rooms) } : {}) });
  },
  onRoomChange(e) {
    if (this.data.manualFloors) return;
    const field = e.currentTarget.dataset.field; const delta = Number(e.currentTarget.dataset.delta);
    const current = Number(this.data.rooms[field] || 0); if ((delta > 0 && current >= 50) || (delta < 0 && current <= 0)) return;
    const rooms = { ...this.data.rooms, [field]: current + delta };
    const distributed = makeFloors(this.data.floors.length, this.data.area, rooms);
    const floors = this.data.floors.map((floor, index) => ({ ...floor, rooms: distributed[index].rooms }));
    this.applyStructureUpdate({ useDefaultLayout: false, rooms, floors });
  },
  onStyleTap(e) {
    const next = e.currentTarget.dataset.value;
    if (!this.data.styleOptions.includes(next)) return;
    this.setData({ style: this.data.style === next ? '' : next });
  },
  onCustomStyleInput(e) { this.setData({ customStyle: e.detail.value }); },
  onStandardTap(e) { this.setData({ standard: e.currentTarget.dataset.value }); },
  applyStructureUpdate(updates) {
    const next = { ...this.data, ...updates };
    if (this.data.measurement) {
      try {
        updates.measurement = createMeasurementDraft(rawInput(next, this.data.measurement), this.data.measurement);
        if (Array.isArray(updates.floors)) updates.floors.forEach((floor, index) => {
          const measurementFloor = updates.measurement.floors[index];
          if (measurementFloor && measurementFloor.height !== null && measurementFloor.height !== undefined && measurementFloor.height !== '') floor.height = measurementFloor.height;
        });
      }
      catch (error) { console.warn('同步空间尺寸结构失败:', error); }
    }
    this.setData({ ...updates, ...floorSummary(next) });
  },
  openFloorDrawer() {
    const count = positiveInteger(this.data.floorCount);
    if (!count) { wx.showToast({ title: '请先填写1至20层', icon: 'none' }); return; }
    this.floorDrawerSnapshot = clone(this.data.floors);
    this.setData({ floorDrawerVisible: true, activeFloor: 0, floorIssue: '', ...floorSummary(this.data) });
  },
  closeFloorDrawer() {
    const floors = this.floorDrawerSnapshot ? clone(this.floorDrawerSnapshot) : this.data.floors;
    this.floorDrawerSnapshot = null;
    this.setData({ floorDrawerVisible: false, floorIssue: '', floors, ...floorSummary({ ...this.data, floors }) });
  },
  stopPropagation() {},
  selectFloor(e) { this.setData({ activeFloor: Number(e.currentTarget.dataset.index) }); },
  onFloorAreaInput(e) {
    if (this.data.measurement?.mode === 'measured') return;
    const floors = clone(this.data.floors);
    floors[this.data.activeFloor].area = e.detail.value;
    this.setData({ floors, floorIssue: '', ...floorSummary({ ...this.data, floors }) });
  },
  onDistributeFloorAreas() {
    if (this.data.measurement?.mode === 'measured' || !(numeric(this.data.area) > 0)) return;
    const even = makeFloors(this.data.floors.length, this.data.area, {});
    const floors = this.data.floors.map((floor, index) => ({ ...floor, area: even[index].area }));
    this.setData({ floors, floorIssue: '', ...floorSummary({ ...this.data, floors }) });
  },
  onFloorHeightInput(e) {
    const floors = clone(this.data.floors); floors[this.data.activeFloor].height = e.detail.value; this.setData({ floors, floorIssue: '' });
  },
  onFloorRoomChange(e) {
    if (this.data.measurement?.mode === 'measured') return;
    const floors = clone(this.data.floors); const field = e.currentTarget.dataset.field; const delta = Number(e.currentTarget.dataset.delta);
    const floor = floors[this.data.activeFloor]; floor.rooms[field] = Math.max(0, Math.min(50, Number(floor.rooms[field] || 0) + delta));
    this.setData({ floors, floorIssue: '' });
  },
  confirmFloors() {
    const issue = checkFloors(this.data);
    if (issue) { this.showFloorIssue(issue); return; }
    const { floors } = rawInput(this.data);
    const rooms = collectRooms(floors);
    const next = { ...this.data, rooms, floors };
    const measurement = createMeasurementDraft(rawInput(next), this.data.measurement || null);
    measurement.floors.forEach((floor, index) => { floor.height = floors[index].height; });
    this.floorDrawerSnapshot = null;
    this.setData({ rooms, floors, manualFloors: true, measurement, floorDrawerVisible: false, floorIssue: '', ...floorSummary(next) });
  },
  showFloorIssue(issue) {
    if (!this.data.floorDrawerVisible && this.data.floors.length) this.openFloorDrawer();
    this.setData({ floorIssue: issue.message, ...(issue.index === undefined ? {} : { activeFloor: issue.index }) });
    wx.showToast({ title: issue.message, icon: 'none' });
  },
  validate() {
    if (!this.data.province || !this.data.city) return '请选择所在地区';
    const area = numeric(this.data.area);
    if (area < 1 || area > 100000) return '装修面积需在1至100000㎡之间';
    if (optionalNumeric(this.data.width) !== null && !(optionalNumeric(this.data.width) > 0)) return '面宽需填写大于0的数字';
    if (optionalNumeric(this.data.depth) !== null && !(optionalNumeric(this.data.depth) > 0)) return '进深需填写大于0的数字';
    if (!positiveInteger(this.data.floorCount)) return '楼层数请填写1至20的整数';
    const height = numeric(this.data.height);
    if (height < 0.1 || height > 100) return '层高需在0.1至100m之间';
    return '';
  },
  buildInput() {
    const base = rawInput(this.data);
    const measurement = createMeasurementDraft(base, this.data.measurement || null);
    const input = resolveRenovationGeometry({ ...base, measurement }).input;
    return this.data.villaScope ? { ...input, villaScope: clone(this.data.villaScope) } : input;
  },
  async onGenerateReport() {
    if (this.data.generating) return;
    const error = this.validate(); if (error) { wx.showToast({ title: error, icon: 'none' }); return; }
    const issue = checkFloors(this.data);
    if (issue) { this.showFloorIssue(issue); return; }
    if (!getBudgetAccountId()) { requestBudgetLogin(); return; }
    this.setData({ generating: true });
    try {
      const selections = clone(this.data.selections || defaultSelections(this.data.quotaId));
      const input = this.buildInput();
      const estimate = estimateRenovation(input, selections);
      await writeRenovationReport(estimate, selections);
      this.setData({ measurement: clone(input.measurement), area: String(input.area), floorCount: String(input.floorCount), rooms: clone(input.rooms), floors: rawFloorsFromResolved(input), ...floorSummary(input) });
      wx.navigateTo({ url: '/pages/renovationbudget/result', fail: () => wx.showToast({ title: '报价报告打开失败', icon: 'none' }) });
    } catch (error) {
      console.error('生成装修报价失败:', error);
      const message = String(error && error.message || '');
      wx.showToast({ title: (message.startsWith('装修测量参数不正确：') || error instanceof RangeError) ? message : '报价生成失败，请重试', icon: 'none' });
    } finally { this.setData({ generating: false }); }
  },
});
