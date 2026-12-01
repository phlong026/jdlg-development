// 四份别墅装修报价的实物工程量与同项价格。基础工程表的材料列是辅料，
// 随铺贴/油漆人工计入工辅，主材表中可单独识别的采购材料才进入主材列。
interface BudgetInput {
  area: number;
  floorCount: number;
  floors: Array<{ area: number }>;
  villaScope: Record<string, unknown>;
}

interface RoomGeometry {
  wallArea: number;
  ceilingArea: number;
  floorArea: number;
}

interface GeometryMetrics {
  byType: Record<'bedroom' | 'living', RoomGeometry>;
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

function byId<T extends { id: string }>(items: T[], id: string): T {
  const match = items.find(item => item.id === id);
  if (!match) throw new Error('装修基准清单缺少项目：' + id);
  return match;
}

const dryFinishes = {
  bedroom: { floor: 762.85, paint: 1112.1, puttyCost: 54090.8, suspended: 286.3, suspendedCost: 41261.5 },
  living: { floor: 883.7, paint: 1299, puttyCost: 62352, suspended: 627, suspendedCost: 90105 },
};

function measured<T extends number | null>(
  value: unknown, fallback: T, label: string, integer = false, maximum = 1000000,
): number | T {
  if (value == null || (typeof value === 'string' && !value.trim())) return fallback;
  const n = typeof value === 'number' || typeof value === 'string' ? Number(value) : NaN;
  if (!Number.isFinite(n) || n < 0 || n > maximum || (integer && !Number.isInteger(n))) throw new RangeError(label + '无效');
  return n;
}

export function buildItemizedSpaces(base: Space[], input: BudgetInput, metrics: GeometryMetrics): Space[] {
  const scope = input.villaScope;
  const choices: Array<[string, string, string[]]> = [
    ['ceiling', 'shaped', ['shaped', 'flat']], ['water', 'full', ['full', 'labor', 'off', 'pending']],
    ...['stairwall', 'rail', 'plaster', 'slab', 'fill', 'art', 'window', 'baldoor'].map((key): [string, string, string[]] => [key, 'pending', ['yes', 'no', 'pending']]),
  ];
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
    const samples = dryFinishes[id];
    // 展开只作用于腻子、面漆。墙固保留原工程量，原明细中的窗帘盒也保留。
    for (const suffix of ['putty', 'latex']) {
      const row = byId(ceiling.items, id + '.ceiling.' + suffix);
      row.quantity = () => geometry.ceilingArea * (shaped ? samples.paint / samples.floor : 1);
      row.laborAuxUnitPrice = suffix === 'putty' ? samples.puttyCost / samples.paint : 25;
    }
    add(ceiling, id + '.ceiling.suspended', '局部平吊（龙骨及石膏板）', '㎡',
      geometry.ceilingArea * samples.suspended / samples.floor, 0, samples.suspendedCost / samples.suspended, shaped);
    if (id === 'living') {
      // 首层公共区木作灯槽四单 39+50+39+30 米，分项不含石膏线或窗帘盒。
      add(ceiling, 'living.ceiling.light_trough', '木作灯槽', 'm', geometry.floorArea * 158 / samples.floor, 0, 100, shaped);
      byId(wall.items, 'living.wall.latex').laborAuxUnitPrice = 25;
    } else {
      add(wall, 'bedroom.wall.latex', '墙面乳胶漆', '㎡', geometry.wallArea, 0, 25);
    }
    // 面积覆盖是全屋选中的升级面积；按各部位可涂墙面分摊，只收 103−25 的差价。
    add(wall, id + '.wall.art_upgrade', '墙面艺术漆升级差价', '㎡', wallTotal ? artArea * geometry.wallArea / wallTotal : 0,
      0, 78, scope.art === 'yes');
  }

  const water = scope.water ?? 'full';
  for (const row of section('common', 'utilities').items) {
    row.available = water === 'full' || water === 'labor';
    if (water === 'labor') row.materialUnitPrice = 0; // 原合并人辅价没有可核的拆分比例。
  }

  const stair = group('common', 'stair', '楼梯工程');
  const spans = measured(scope.spans, input.floorCount - 1, '楼梯跨数', true);
  const steps = spans * 316 / 14;
  add(stair, 'common.stair.tread', '楼梯踏步铺贴（工辅）', '步', steps, 0, 51950 / 316, spans > 0);
  add(stair, 'common.stair.tread_tile', '瓷砖踏步板及平台主材', '步', steps, 180, 0, spans > 0);
  add(stair, 'common.stair.soffit_putty', '踏步底及楼梯顶面腻子', '㎡', spans * 645 / 14, 0, 26440 / 645, spans > 0);
  add(stair, 'common.stair.soffit_latex', '踏步底及楼梯顶面乳胶漆', '㎡', spans * 645 / 14, 0, 25, spans > 0);
  // 墙砖供货按 600×1200、65元/片；贴砖另收115元/㎡工辅。栏杆长度含走道。
  add(stair, 'common.stair.wall_tile', '楼梯间墙砖供货及铺贴', '㎡', spans * 648 / 11, 65 / 0.72, 115, spans > 0 && scope.stairwall === 'yes');
  add(stair, 'common.stair.railing', '楼梯玻璃栏杆及扶手', 'm', spans * 64 / 6, 31250 / 64, 9550 / 64, spans > 0 && scope.rail === 'yes');
  add(stair, 'common.stair.rail_base', '栏杆石材基座', 'm', spans * 20 / 6, 350, 180, spans > 0 && scope.rail === 'yes');

  const baseWork = group('common', 'base', '基层工程');
  const footprint = input.floors[0].area;
  for (const [key, name, fallback, price] of [
    ['plaster', '墙顶砂浆批荡', area * 3741 / 1367, 179518 / 3741],
    ['slab', '首层混凝土垫层', footprint * 368 / 375, 27445 / 368],
    ['fill', '首层土方回填', footprint * 115 / 109.5, 35],
  ] as const) {
    const included = scope[key] === 'yes';
    add(baseWork, 'common.base.' + key, name, '㎡', included ? measured(scope[key + 'Area'], fallback, name + '面积') : 0, 0, price, included);
  }
  const openings = group('common', 'openings', '外窗工程');
  const windowIncluded = scope.window === 'yes';
  const windowQuote = windowIncluded ? measured(scope.windowQuote, null, '供应商外窗整包价', false, 10000000) : null;
  const measureWindow = windowIncluded && windowQuote === null;
  const windowArea = measureWindow ? measured(scope.windowArea, area * 150 / 850, '窗面积') : 0;
  const sashes = measureWindow ? measured(scope.sashes, windowArea * 43 / 150, '开启扇数', true) : 0;
  add(openings, 'common.openings.window_area', '铝合金外窗', '㎡', windowArea, 700, 0, measureWindow);
  add(openings, 'common.openings.window_sash', '平开窗扇', '扇', sashes, 750, 0, measureWindow);
  add(openings, 'common.openings.window_quote', '供应商外窗整包价（含开启扇）', '项', 1, windowQuote ?? 0, 0, windowIncluded && !measureWindow, true);
  const balconyDoor = group('balcony', 'door', '门窗');
  const doorIncluded = scope.baldoor === 'yes';
  add(balconyDoor, 'balcony.door.sliding', '阳台推拉门', '㎡',
    doorIncluded ? measured(scope.baldoorArea, area * 60 / 1380, '推拉门面积') : 0, 850, 0, doorIncluded);
  return spaces;
}
