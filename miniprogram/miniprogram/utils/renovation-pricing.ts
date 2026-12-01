// @ts-nocheck
const { resolveRenovationGeometry } = require('./renovation-geometry');

const { buildBaseSpaces, buildItemizedSpaces, firstFloorFinishQuantities } = require('./renovation-itemized');

const { resolveRenovationQuota } = require('./renovation-quota');

const PRICING_VERSION = 'renovation-dynamic-v2';
const ROOM_IDS = ['bedroom', 'living', 'kitchen', 'bathroom', 'balcony'];
const MAX_QUANTITY = 1000000;

function createDefaultRenovationInput() {
  return {
    province: '福建',
    city: '泉州',
    area: 100,
    width: 10,
    depth: 10,
    floorCount: 1,
    height: 3,
    houseType: 'new',
    standard: 'standard',
    style: '现代简约',
    rooms: { bedroom: 3, living: 2, kitchen: 1, bathroom: 2, balcony: 1 },
  };
}

function invalid(name) {
  throw new RangeError(`装修报价参数不正确：${name}`);
}

function finiteNumber(value, name, min, max) {
  if (typeof value !== 'number' || !Number.isFinite(value) || value < min || value > max) invalid(name);
  return value;
}

function integer(value, name, min, max) {
  finiteNumber(value, name, min, max);
  if (!Number.isInteger(value)) invalid(name);
  return value;
}

function optionalRecordedNumber(value, name, min, max) {
  if (value === null || value === undefined || value === '') return null;
  return finiteNumber(value, name, min, max);
}

function cloneValue(value) {
  if (Array.isArray(value)) return value.map(cloneValue);
  if (value && typeof value === 'object') {
    const output = {};
    for (const key of Object.keys(value)) output[key] = cloneValue(value[key]);
    return output;
  }
  return value;
}

function cloneFloorValue(value) {
  if (typeof value === 'number' && !Number.isFinite(value)) invalid('楼层信息');
  if (Array.isArray(value)) return value.map(cloneFloorValue);
  if (value && typeof value === 'object') {
    const output = {};
    for (const key of Object.keys(value)) output[key] = cloneFloorValue(value[key]);
    return output;
  }
  if (!['string', 'number', 'boolean', 'undefined'].includes(typeof value) && value !== null) invalid('楼层信息');
  return value;
}

function normalizeInput(input, quota) {
  if (!input || typeof input !== 'object' || Array.isArray(input)) invalid('输入数据');
  const rooms = input.rooms;
  if (!rooms || typeof rooms !== 'object' || Array.isArray(rooms)) invalid('房间数量');
  const normalizedRooms = {};
  const roomNames = { bedroom: '卧室数', living: '客餐厅数', kitchen: '厨房数', bathroom: '卫生间数', balcony: '阳台数' };
  for (const id of ROOM_IDS) normalizedRooms[id] = integer(rooms[id], roomNames[id], 0, 50);
  if (!Object.prototype.hasOwnProperty.call(quota.pricing.materialStandardMultipliers, input.standard)) invalid('装修档次');
  if (!Object.prototype.hasOwnProperty.call(quota.pricing.houseMultipliers, input.houseType)) invalid('房屋类型');
  if (typeof input.province !== 'string' || typeof input.city !== 'string' || typeof input.style !== 'string') invalid('地区或风格');
  if (input.floors !== undefined && !Array.isArray(input.floors)) invalid('楼层信息');

  const normalized = {
    province: input.province,
    city: input.city,
    area: finiteNumber(input.area, '面积', 1, 100000),
    width: optionalRecordedNumber(input.width, '面宽', 0.1, 10000),
    depth: optionalRecordedNumber(input.depth, '进深', 0.1, 10000),
    floorCount: integer(input.floorCount, '层数', 1, 20),
    height: input.height === null || input.height === undefined || input.height === ''
      ? quota.geometry.defaultHeight
      : finiteNumber(input.height, '层高', 0.1, 100),
    houseType: input.houseType,
    standard: input.standard,
    style: input.style,
    rooms: normalizedRooms,
  };
  if (input.villaScope !== undefined) {
    if (!input.villaScope || typeof input.villaScope !== 'object' || Array.isArray(input.villaScope)) invalid('施工范围');
    normalized.villaScope = cloneValue(input.villaScope);
  }
  if (input.quotaId !== undefined) {
    normalized.quotaId = quota.id;
    normalized.villaScope = { ...quota.defaults.scope, ...normalized.villaScope };
    if (normalized.villaScope.calibrationVersion !== quota.defaults.scope.calibrationVersion) invalid('定额与施工范围版本不一致');
  }
  if (input.floors !== undefined) normalized.floors = cloneFloorValue(input.floors);
  if (input.measurement !== undefined) normalized.measurement = cloneFloorValue(input.measurement);
  return normalized;
}

function roundMoney(value) {
  return Math.round((value + Number.EPSILON) * 100) / 100;
}

function effectiveUnitPrice(value, multiplier) {
  return Math.round(value * multiplier * 1000000) / 1000000;
}

function normalizeSelections(selections, knownIds, quota) {
  const value = selections === undefined ? {} : selections;
  if (!value || typeof value !== 'object' || Array.isArray(value)) invalid('报价选项');
  const excludedItems = value.excludedItems === undefined ? [] : value.excludedItems;
  const quantities = value.quantities === undefined ? {} : value.quantities;
  const fees = value.fees === undefined ? {} : value.fees;
  if (!Array.isArray(excludedItems) || !quantities || typeof quantities !== 'object' || Array.isArray(quantities) || !fees || typeof fees !== 'object' || Array.isArray(fees)) invalid('报价选项');
  for (const id of excludedItems) {
    if (typeof id !== 'string' || !knownIds.has(id)) throw new RangeError(`未知装修报价项目：${String(id)}`);
  }
  for (const id of Object.keys(quantities)) {
    if (!knownIds.has(id)) throw new RangeError(`未知装修报价项目：${id}`);
    finiteNumber(quantities[id], `工程量.${id}`, 0, MAX_QUANTITY);
  }
  for (const id of Object.keys(fees)) {
    if (!['management', 'design', 'tax'].includes(id) || typeof fees[id] !== 'boolean') invalid(`费用选项.${id}`);
  }
  return {
    excludedItems: new Set(excludedItems),
    quantities,
    fees: { ...quota.defaults.fees, ...fees },
  };
}

function calculationBasis(input) {
  const geometry = resolveRenovationGeometry(input);
  const quota = resolveRenovationQuota(geometry.input.quotaId);
  const normalizedInput = normalizeInput(geometry.input, quota);
  const base = buildBaseSpaces(quota);
  const definitions = normalizedInput.villaScope
    ? buildItemizedSpaces(base, normalizedInput, geometry.metrics, quota) : base;
  return { geometry, normalizedInput, definitions, quota };
}

// Derive edit permission from the same scope switches as the estimate. An excluded
// row can be re-enabled, whereas a row outside the chosen construction scope cannot.
function renovationItemEditOptions(input, id) {
  if (!input || (!input.villaScope && input.quotaId === undefined)) return { quantityLocked: false };
  const { normalizedInput, definitions } = calculationBasis(input);
  for (const space of definitions) {
    for (const group of space.groups) {
      const row = group.items.find(item => item.id === id);
      if (!row) continue;
      if (!space.count(normalizedInput)) return { issue: '请先在表单设置' + space.name + '数量' };
      if (row.available === false) return { issue: '请先在表单调整此项施工范围' };
      return { quantityLocked: row.quoted === true };
    }
  }
  return { issue: '当前报价中没有此项目' };
}

function estimateRenovation(input, selections) {
  const { geometry, normalizedInput, definitions, quota } = calculationBasis(input);
  const knownIds = new Set();
  for (const space of definitions) for (const group of space.groups) for (const definition of group.items) knownIds.add(definition.id);
  const normalizedSelections = normalizeSelections(selections, knownIds, quota);
  const finishes = firstFloorFinishQuantities(normalizedInput, geometry.metrics, normalizedSelections, quota);
  const { pricing } = quota;
  const houseMultiplier = pricing.houseMultipliers[normalizedInput.houseType];
  const pinned = normalizedInput.quotaId !== undefined;
  const materialGrades = pinned ? pricing.materialStandardMultipliers : pricing.legacyStandardMultipliers;
  const laborGrades = pinned ? pricing.laborAuxStandardMultipliers : pricing.legacyStandardMultipliers;
  const materialMultiplier = materialGrades[normalizedInput.standard] * houseMultiplier;
  const laborMultiplier = laborGrades[normalizedInput.standard] * houseMultiplier;

  const calculated = [];
  for (const spaceDefinition of definitions) {
    const active = spaceDefinition.count(normalizedInput) > 0;
    for (const groupDefinition of spaceDefinition.groups) {
      for (const definition of groupDefinition.items) {
        const defaultQuantity = definition.quantity(normalizedInput, geometry.metrics);
        const selectedQuantity = !definition.quoted && Object.prototype.hasOwnProperty.call(normalizedSelections.quantities, definition.id)
          ? normalizedSelections.quantities[definition.id]
          : defaultQuantity;
        const quantity = finishes[definition.id] ?? selectedQuantity;
        finiteNumber(quantity, `工程量.${definition.id}`, 0, MAX_QUANTITY);
        const included = active && definition.available !== false && !normalizedSelections.excludedItems.has(definition.id);
        const materialUnitPrice = effectiveUnitPrice(definition.materialUnitPrice, definition.quoted ? 1 : materialMultiplier);
        const laborAuxUnitPrice = effectiveUnitPrice(definition.laborAuxUnitPrice, definition.quoted ? 1 : laborMultiplier);
        const amount = active && included ? Math.round(quantity * (materialUnitPrice + laborAuxUnitPrice)) : 0;
        const materialAmount = active && included ? Math.round(quantity * materialUnitPrice) : 0;
        calculated.push({
          spaceDefinition, groupDefinition, definition, quantity, included,
          materialUnitPrice, laborAuxUnitPrice, amount, materialAmount,
        });
      }
    }
  }

  const spaces = [];
  let cursor = 0;
  for (const spaceDefinition of definitions) {
    const groups = [];
    for (const groupDefinition of spaceDefinition.groups) {
      const items = groupDefinition.items.map(definition => {
        const entry = calculated[cursor];
        const output = {
          id: definition.id,
          name: definition.name,
          unit: definition.unit,
          quantity: entry.quantity,
          materialUnitPrice: entry.materialUnitPrice,
          laborAuxUnitPrice: entry.laborAuxUnitPrice,
          amount: entry.amount,
          included: entry.included,
        };
        cursor += 1;
        return output;
      });
      groups.push({ id: groupDefinition.id, name: groupDefinition.name, amount: items.reduce((sum, output) => sum + output.amount, 0), items });
    }
    spaces.push({
      id: spaceDefinition.id,
      name: spaceDefinition.name,
      count: spaceDefinition.count(normalizedInput),
      amount: groups.reduce((sum, group) => sum + group.amount, 0),
      groups,
    });
  }

  const engineeringAmount = calculated.reduce((sum, entry) => sum + entry.amount, 0);
  const materialAmount = calculated.reduce((sum, entry) => sum + entry.materialAmount, 0);
  const nonMaterialAmount = engineeringAmount - materialAmount;
  const auxiliaryAmount = Math.round(nonMaterialAmount * quota.pricing.auxiliaryReference / (quota.pricing.auxiliaryReference + quota.pricing.laborReference));
  const laborAmount = nonMaterialAmount - auxiliaryAmount;
  const fees = quota.pricing.fees.map(fee => {
    const included = normalizedSelections.fees[fee.id];
    return { ...fee, amount: included ? Math.round(engineeringAmount * fee.rate) : 0, included };
  });
  const totalAmount = engineeringAmount + fees.reduce((sum, fee) => sum + fee.amount, 0);
  return {
    pricingVersion: normalizedInput.villaScope ? 'renovation-itemized-v3' : PRICING_VERSION,
    input: cloneValue(normalizedInput),
    geometrySummary: cloneValue(geometry.summary),
    spaces,
    engineeringAmount,
    materialAmount,
    auxiliaryAmount,
    laborAmount,
    fees,
    totalAmount,
    unitAmount: roundMoney(totalAmount / normalizedInput.area),
  };
}

module.exports = { createDefaultRenovationInput, estimateRenovation, renovationItemEditOptions };
