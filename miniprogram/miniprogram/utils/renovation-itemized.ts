// 四份别墅装修报价的实物工程量与同项价格。基础工程表的材料列是辅料，
// 随铺贴/油漆人工计入工辅，主材表中可单独识别的采购材料才进入主材列。
import type { RenovationQuota } from './renovation-quota';

interface BudgetInput {
  quotaId?: string;
  rooms: Record<string, number>;
  area: number;
  floorCount: number;
  floors: Array<{ area: number }>;
  villaScope: Record<string, unknown>;
  measurement: { mode: string };
}

interface RoomGeometry {
  wallArea: number;
  ceilingArea: number;
  floorArea: number;
  tvBackgroundArea: number;
  perimeter: number;
  curtainBoxLength: number;
  skirtingLength: number;
  cabinetLength: number;
  count: number;
  pipeEquivalent: number;
}

interface GeometryMetrics {
  byType: Record<string, RoomGeometry>;
  wholeHouse: Record<string, number>;
  firstFloorLiving: {
    floorArea: number; grossWallArea: number; wallArea: number; tvBackgroundArea: number; count: number;
  };
}

interface Item {
  id: string;
  name: string;
  unit: string;
  quantity: (input: BudgetInput, metrics: GeometryMetrics) => number;
  materialUnitPrice: number;
  laborAuxUnitPrice: number;
  available?: boolean;
  quoted?: boolean;
}

interface Group { id: string; name: string; items: Item[] }
interface Space { id: string; name: string; count: (input: BudgetInput) => number; groups: Group[] }

export function buildBaseSpaces(quota: RenovationQuota): Space[] {
  type Rule = RenovationQuota['baseSpaces'][number]['groups'][number]['items'][number]['rule'];
  function quantity(rule: Rule): Item['quantity'] {
    switch (rule.source) {
      case 'area': return input => input.area * rule.factor;
      case 'room': return input => input.rooms[rule.room];
      case 'whole': return (_input, metrics) => metrics.wholeHouse[rule.field];
      case 'metric': return (_input, metrics) => metrics.byType[rule.room][rule.field];
    }
  }
  return quota.baseSpaces.map(space => ({
    id: space.id, name: space.name,
    count: input => space.id === 'common' ? 1 : input.rooms[space.id],
    groups: space.groups.map(group => ({
      id: group.id, name: group.name,
      items: group.items.map(row => ({
        id: row.id, name: row.name, unit: row.unit, quantity: quantity(row.rule),
        materialUnitPrice: row.materialUnitPrice, laborAuxUnitPrice: row.laborAuxUnitPrice,
      })),
    })),
  }));
}

function byId<T extends { id: string }>(items: T[], id: string): T {
  const match = items.find(item => item.id === id);
  if (!match) throw new Error('装修基准清单缺少项目：' + id);
  return match;
}

function measured<T extends number | null>(
  value: unknown, fallback: T, label: string, integer = false, maximum = 1000000,
): number | T {
  if (value == null || (typeof value === 'string' && !value.trim())) return fallback;
  const n = typeof value === 'number' || typeof value === 'string' ? Number(value) : NaN;
  if (!Number.isFinite(n) || n < 0 || n > maximum || (integer && !Number.isInteger(n))) throw new RangeError(label + '无效');
  return n;
}

export function buildItemizedSpaces(base: Space[], input: BudgetInput, metrics: GeometryMetrics, quota: RenovationQuota): Space[] {
  const scope = input.villaScope;
  const rates = quota.itemized;
  const choices: Array<[string, string, string[]]> = [
    ['ceiling', 'shaped', ['shaped', 'flat']], ['water', 'full', ['full', 'labor', 'off', 'pending']],
    ...['stairwall', 'rail', 'plaster', 'slab', 'fill', 'art', 'window', 'baldoor'].map((key): [string, string, string[]] => [key, 'pending', ['yes', 'no', 'pending']]),
  ];
  const revised = scope.calibrationVersion === 2;
  if (input.quotaId !== undefined) choices.push(['entranceDoor', quota.defaults.scope.entranceDoor, ['yes', 'no', 'pending']]);
  if (revised) choices.push(['firstFloorWallTile', 'pending', ['yes', 'no', 'pending']]);
  for (const [key, fallback, options] of choices) {
    const value = scope[key] ?? fallback;
    if (typeof value !== 'string' || !options.includes(value)) throw new RangeError('施工范围无效：' + key);
  }
  const spaces = base.map(space => ({ ...space, groups: space.groups.map(group => ({
    ...group, items: group.items.map(row => ({ ...row })),
  })) }));
  const section = (spaceId: string, groupId: string) => byId(byId(spaces, spaceId).groups, groupId);
  function group(spaceId: string, id: string, name: string): Group {
    const entry: Group = { id, name, items: [] };
    byId(spaces, spaceId).groups.push(entry);
    return entry;
  }
  function add(
    group: Group, id: string, name: string, unit: string, quantity: number,
    materialUnitPrice: number, laborAuxUnitPrice: number, available = true, quoted = false,
  ) {
    group.items.push({ id, name, unit, quantity: () => quantity, materialUnitPrice, laborAuxUnitPrice, available, quoted });
  }

  const area = input.area;
  const shaped = scope.ceiling !== 'flat';
  const wallTotal = metrics.byType.bedroom.wallArea + metrics.byType.living.wallArea;
  const artArea = scope.art === 'yes' ? measured(scope.artArea, wallTotal, '艺术漆面积') : 0;
  for (const id of ['bedroom', 'living'] as const) {
    const ceiling = section(id, 'ceiling');
    const wall = section(id, 'wall');
    const geometry = metrics.byType[id];
    const samples = rates.dryFinishes[id];
    // 展开只作用于腻子、面漆。墙固保留原工程量，原明细中的窗帘盒也保留。
    for (const suffix of ['putty', 'latex']) {
      const row = byId(ceiling.items, id + '.ceiling.' + suffix);
      row.quantity = () => geometry.ceilingArea * (shaped ? samples.paint / samples.floor : 1);
      row.laborAuxUnitPrice = suffix === 'putty' ? samples.puttyCost / samples.paint : rates.latex;
    }
    add(ceiling, id + '.ceiling.suspended', '局部平吊（龙骨及石膏板）', '㎡',
      geometry.ceilingArea * samples.suspended / samples.floor, 0, samples.suspendedCost / samples.suspended, shaped);
    if (revised) {
      // 四单750×1500主材共1861片，供货面积每片1.125㎡。干区铺贴工辅另计。
      const floorTile = byId(section(id, 'floor').items, id + '.floor.tile');
      floorTile.materialUnitPrice = rates.dryFloorTile.material;
      floorTile.laborAuxUnitPrice = rates.dryFloorTile.laborAux;
    }
    if (id === 'living') {
      // 首层公共区木作灯槽四单 39+50+39+30 米，分项不含石膏线或窗帘盒。
      add(ceiling, 'living.ceiling.light_trough', '木作灯槽', 'm', geometry.floorArea * rates.lightTroughLength / samples.floor, 0, rates.lightTroughRate, shaped);
      byId(wall.items, 'living.wall.latex').laborAuxUnitPrice = rates.latex;
    } else {
      add(wall, 'bedroom.wall.latex', '墙面乳胶漆', '㎡', geometry.wallArea, 0, rates.latex);
    }
    // 面积覆盖是全屋选中的升级面积；按各部位可涂墙面分摊，只收 103−25 的差价。
    add(wall, id + '.wall.art_upgrade', '墙面艺术漆升级差价', '㎡', wallTotal ? artArea * geometry.wallArea / wallTotal : 0,
      0, rates.artUpgrade, scope.art === 'yes');
  }

  const water = scope.water ?? 'full';
  const utilities = section('common', 'utilities');
  if (revised) {
    add(section('living', 'wall'), WALL_TILE, '首层客餐厅墙砖铺贴（工辅）', '㎡', 0, 0, rates.firstFloorTile.laborAux,
      scope.firstFloorWallTile === 'yes' && metrics.firstFloorLiving.count > 0);
    // 两份包工料合同分别计399、438㎡；另两份仅计工费，均为强弱电60、给水30。
    const full = water === 'full';
    const included = full || water === 'labor';
    const waterRate = full ? rates.water.full : rates.water.labor;
    utilities.items = [];
    add(utilities, 'common.utilities.circuits', '综合强弱电路', '㎡', area,
      waterRate.circuitMaterial, waterRate.circuitLabor, included);
    add(utilities, 'common.utilities.supply', '综合水管', '㎡', area,
      waterRate.supplyMaterial, waterRate.supplyLabor, included);
    add(utilities, 'common.utilities.electric_box', '电箱', '个', quota.geometry.boxesPerFloor * input.floorCount,
      waterRate.boxMaterial, waterRate.boxLabor, included);
    // 四份原单均将线管线槽及零星修补独列公共项目，水电分项中未再计此工序。
    add(section('common', 'demolition'), 'common.protection.channel_repair', '线管线槽及零星修补', '㎡', area, 0, rates.water.channelRepair);
  } else {
    for (const row of utilities.items) {
      row.available = water === 'full' || water === 'labor';
      if (water === 'labor') row.materialUnitPrice = 0; // 原合并人辅价没有可核的拆分比例。
    }
  }

  const stair = group('common', 'stair', '楼梯工程');
  const spans = measured(scope.spans, input.floorCount - 1, '楼梯跨数', true);
  const stairRate = rates.stair;
  const steps = spans * stairRate.steps / stairRate.spans;
  add(stair, 'common.stair.tread', '楼梯踏步铺贴（工辅）', '步', steps, 0, stairRate.treadWork, spans > 0);
  add(stair, 'common.stair.tread_tile', '瓷砖踏步板及平台主材', '步', steps, stairRate.treadMaterial, 0, spans > 0);
  add(stair, 'common.stair.soffit_putty', '踏步底及楼梯顶面腻子', '㎡', spans * stairRate.soffit / stairRate.spans, 0, stairRate.soffitPutty, spans > 0);
  add(stair, 'common.stair.soffit_latex', '踏步底及楼梯顶面乳胶漆', '㎡', spans * stairRate.soffit / stairRate.spans, 0, rates.latex, spans > 0);
  // 墙砖供货按 600×1200、65元/片；贴砖另收115元/㎡工辅。栏杆长度含走道。
  add(stair, 'common.stair.wall_tile', '楼梯间墙砖供货及铺贴', '㎡', spans * stairRate.wall / stairRate.wallSpans, stairRate.tileMaterial, stairRate.tileWork, spans > 0 && scope.stairwall === 'yes');
  add(stair, 'common.stair.railing', '楼梯玻璃栏杆及扶手', 'm', spans * stairRate.rail / stairRate.railSpans, stairRate.railMaterial, stairRate.railWork, spans > 0 && scope.rail === 'yes');
  add(stair, 'common.stair.rail_base', '栏杆石材基座', 'm', spans * stairRate.baseLength / stairRate.railSpans, stairRate.baseMaterial, stairRate.baseWork, spans > 0 && scope.rail === 'yes');

  const baseWork = group('common', 'base', '基层工程');
  const footprint = input.floors[0].area;
  for (const [key, name, referenceArea] of [
    ['plaster', '墙顶砂浆批荡', area],
    ['slab', '首层混凝土垫层', footprint],
    ['fill', '首层土方回填', footprint],
  ] as const) {
    const included = scope[key] === 'yes';
    const { treated, reference, rate } = rates.base[key];
    const fallback = referenceArea * treated / reference;
    add(baseWork, 'common.base.' + key, name, '㎡', included ? measured(scope[key + 'Area'], fallback, name + '面积') : 0, 0, rate, included);
  }
  const openings = group('common', 'openings', '外窗工程');
  const openingRate = rates.openings;
  if (revised) {
    const doorIncluded = input.quotaId === undefined || scope.entranceDoor === 'yes';
    add(openings, 'common.openings.entrance_door', '入户门', '樘', openingRate.entranceDoorCount, openingRate.entranceDoor, 0, doorIncluded);
  }
  const windowIncluded = scope.window === 'yes';
  const windowQuote = windowIncluded ? measured(scope.windowQuote, null, '供应商外窗整包价', false, 10000000) : null;
  const measureWindow = windowIncluded && windowQuote === null;
  const windowArea = measureWindow ? measured(scope.windowArea, area * openingRate.windowArea / openingRate.windowReference, '窗面积') : 0;
  const sashes = measureWindow ? measured(scope.sashes, windowArea * openingRate.sashes / openingRate.windowArea, '开启扇数', true) : 0;
  add(openings, 'common.openings.window_area', '铝合金外窗', '㎡', windowArea, openingRate.windowMaterial, 0, measureWindow);
  add(openings, 'common.openings.window_sash', '平开窗扇', '扇', sashes, openingRate.sashMaterial, 0, measureWindow);
  add(openings, 'common.openings.window_quote', '供应商外窗整包价（含开启扇）', '项', 1, windowQuote ?? 0, 0, windowIncluded && !measureWindow, true);
  const balconyDoor = group('balcony', 'door', '门窗');
  const doorIncluded = scope.baldoor === 'yes';
  add(balconyDoor, 'balcony.door.sliding', '阳台推拉门', '㎡',
    doorIncluded ? measured(scope.baldoorArea, area * openingRate.balconyDoorArea / openingRate.balconyDoorReference, '推拉门面积') : 0, openingRate.balconyDoorMaterial, 0, doorIncluded);
  return spaces;
}

const WALL_TILE = 'living.wall.first_floor_tile';
const TV = 'living.wall.tv_background';

interface Selections {
  excludedItems: Set<string>;
  quantities: Record<string, number>;
}

// 有空间尺寸时，施工与涂装共用扣洞口的净墙面积。估算模式可单独录入合同工程量。
export function firstFloorFinishQuantities(
  input: BudgetInput, metrics: GeometryMetrics, selections: Selections, quota: RenovationQuota,
): Record<string, number> {
  if (input.villaScope?.calibrationVersion !== 2 || !metrics.firstFloorLiving.count) return {};
  const first = metrics.firstFloorLiving;
  const living = metrics.byType.living;
  const { quantities, excludedItems } = selections;
  // 结果页修改的是全屋电视墙面积，按原有各层背景分布保留首层份额。
  const tvTotal = quantities[TV] ?? living.tvBackgroundArea;
  const tvFraction = living.tvBackgroundArea > 0 ? first.tvBackgroundArea / living.tvBackgroundArea : 1;
  const firstTv = excludedItems.has(TV) ? 0 : Math.min(first.wallArea, tvTotal * tvFraction);
  const gross = Math.max(0, first.grossWallArea - firstTv);
  const net = Math.max(0, first.wallArea - firstTv);
  const measuredRooms = input.measurement.mode === 'measured';
  // 四单实报挂贴749㎡、对应厅地面342㎡。无空间尺寸时用同批合同按铺装占比分摊的首层600.01㎡。
  const sample = quota.itemized.firstFloorTile;
  const auto = measuredRooms ? first.floorArea * sample.sampleWall / sample.sampleLivingFloor
    : input.floors[0].area * sample.sampleWall / sample.sampleFootprint;
  const tileEnabled = input.villaScope.firstFloorWallTile === 'yes';
  const entered = tileEnabled
    ? quantities[WALL_TILE] ?? measured(input.villaScope.firstFloorWallTileArea, null, '首层客餐厅墙砖面积')
    : null;
  if (tileEnabled && !excludedItems.has(WALL_TILE) && measuredRooms && entered !== null && entered > net + 0.000001) {
    throw new RangeError('首层客餐厅墙砖最多' + (Math.floor(net * 100) / 100) + '㎡，请核实面积或调整空间尺寸');
  }
  const tile = tileEnabled ? (entered ?? (measuredRooms ? Math.min(auto, net) : auto)) : 0;
  // 无分墙洞口定位，按整间厅的净毛比例还原涂装扣除量。估算模式独立手填的挑空/过道量
  // 可高于矩形房间模型，仍只扣完首层厅的净墙，不挪用楼上或卧室。
  const netFraction = gross > 0 ? net / gross : 0;
  const tiledNet = excludedItems.has(WALL_TILE) ? 0 : Math.min(net, measuredRooms ? tile : tile * netFraction);
  const remaining = Math.max(0, living.wallArea - firstTv - tiledNet);
  const values: Record<string, number> = { [WALL_TILE]: tile };
  for (const id of ['living.wall.primer', 'living.wall.putty', 'living.wall.latex']) {
    values[id] = Math.min(quantities[id] ?? remaining, remaining);
  }
  const art = 'living.wall.art_upgrade';
  if (input.villaScope.art === 'yes') {
    const walls = living.wallArea + metrics.byType.bedroom.wallArea;
    const artArea = measured(input.villaScope.artArea, null, '艺术漆面积');
    // 手填的是升级净量，维持原部位份额直到余墙用尽；未填时覆盖所有可涂墙面。
    const selectedArt = artArea === null ? remaining : (walls > 0 ? artArea * living.wallArea / walls : 0);
    values[art] = Math.min(quantities[art] ?? selectedArt, remaining);
  }
  return values;
}
