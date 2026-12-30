type CostBreakdownItem = {
  name: string;
  amount: number;
  amountText?: string;
  percent?: number;
  estimable: boolean;
  note: string;
};

export function formatWan(amount: number): string {
  return `${(amount / 10000).toFixed(2)}万元`;
}

// 已有成本单价直接使用；新表未覆盖的形式只借用旧规则的相对比例。
const foundationPrices: Record<string, number> = {
  '独立基础': 650, '条形基础': 900, '筏板基础': 1200,
};
const basementPrices: Record<string, number> = { '无地下室': 0, '半地下室': 850, '全地下室': 1700 };
const structurePrices: Record<string, number> = {
  '砖混结构': 685, '框架结构': 735, '钢结构': 830,
};
const roofPrices: Record<string, number> = {
  '平屋顶': 105, '组合屋顶': 145, '坡屋顶': 185, '燕尾脊': 185 * (1.15 / 1.05),
};
const facadePrices: Record<string, number> = {
  '涂料外墙': 430, '真石漆': 430, '陶瓷砖外墙': 450,
  '石材外墙': 750, '铝板/金属外立面': 750,
};
const windowPrices: Record<string, number> = { '经济型': 530, '标准型': 680, '品质型': 1000 };

export type EstimateInput = {
  floorCount?: number;
  province?: string;
  city?: string;
  footprintArea: number;
  buildingArea: number;
  foundationType: string;
  basementType: string;
  structureType: string;
  roofType: string;
  facadeStyle: string;
  windowStandard: string;
};

export function validEstimateOptions(input: EstimateInput): boolean {
  const has = (prices: Record<string, number>, key: string) => Object.prototype.hasOwnProperty.call(prices, key);
  return (input.foundationType === '桩基础' || has(foundationPrices, input.foundationType))
    && has(structurePrices, input.structureType) && has(roofPrices, input.roofType)
    && has(facadePrices, input.facadeStyle) && has(windowPrices, input.windowStandard)
    && has(basementPrices, input.basementType);
}

export function estimateTotalCost(input: EstimateInput, rates: Record<string, number> = {}) {
  const price = (defaults: Record<string, number>, key: string) => {
    const custom = rates[key];
    return defaults[key] > 0 && Number.isFinite(custom) && custom > 0 ? custom : defaults[key];
  };
  const { footprintArea, buildingArea, foundationType, structureType, roofType, facadeStyle, windowStandard, basementType } = input;
  const estimable = foundationType !== '桩基础';
  const breakdown: CostBreakdownItem[] = [
    { name: '地基工程', amount: estimable ? Math.round(footprintArea * foundationPrices[foundationType]) : 0,
      note: '土方、垫层、钢筋砼基础、地梁、地下挡墙', estimable },
    { name: '主体工程', amount: Math.round(buildingArea * structurePrices[structureType]),
      note: '梁板柱、砌体、楼梯、钢筋模板（含脚手架等施工措施）', estimable: true },
    { name: '屋顶工程', amount: Math.round(buildingArea * price(roofPrices, roofType)),
      note: '防水、保温、找平、瓦/砖面层', estimable: true },
    { name: '门窗工程', amount: Math.round(buildingArea * 0.25 * price(windowPrices, windowStandard)),
      note: '门窗面积按总建筑面积的25%估算，具体做法以设计方案为准', estimable: true },
    { name: '外墙装饰', amount: Math.round(buildingArea * price(facadePrices, facadeStyle)),
      note: '粉刷、真石漆/瓷砖/石材饰面、线条', estimable: true },
    { name: '水电及其它费用', amount: Math.round(buildingArea * 100),
      note: '水电管线预埋、控制箱、雨水管', estimable: true },
  ];
  if (price(basementPrices, basementType) > 0) {
    breakdown.push({ name: '地下室工程', amount: Math.round(footprintArea * price(basementPrices, basementType)),
      note: '不同地下室因方案不同，价格不同。', estimable: true });
  }
  // 在现行九折建房报价上统一上调 5%，按分项舍入后再汇总。
  const adjustedBreakdown = breakdown.map(item => ({ ...item, amount: Math.round(item.amount * 94.5) / 100 }));
  const totalCost = Math.round(adjustedBreakdown.reduce((sum, item) => sum + item.amount, 0) * 100) / 100;
  return {
    totalCost,
    unitCost: (totalCost / buildingArea).toFixed(2),
    totalLabel: estimable ? '参考总造价' : '已测算部分合计',
    unitLabel: estimable ? '参考单价' : '已测算部分单价',
    breakdown: adjustedBreakdown.map(item => ({ ...item,
      amountText: item.estimable ? formatWan(item.amount) : '按图纸核算',
      percent: totalCost > 0 ? Math.round(item.amount / totalCost * 100) : 0,
    })),
    dynamicNotes: ['不同地基因方案不同，价格不同。', '不同屋顶因做法不同，价格不同。'],
  };
}

export function formatYuan(amount: number): string {
  return amount.toLocaleString('zh-CN', { maximumFractionDigits: 2 }) + ' 元';
}

export function estimateComparison(input: EstimateInput, reference: EstimateInput, rates: Record<string, number>) {
  const amount = estimateTotalCost(input, rates).totalCost;
  const original = estimateTotalCost(reference, rates).totalCost;
  const delta = Math.round((amount - original) * 100) / 100;
  return {
    amount: formatYuan(amount),
    original: formatYuan(original),
    change: delta === 0 ? '与参考持平' : (delta > 0 ? '+' : '−') + formatYuan(Math.abs(delta)),
  };
}
