// @ts-nocheck
const { isCostEstimateShareResult, sanitizeCostEstimateShareResult, renovationScopeNotes } = require('./costEstimateShare');
const { FINAL_RENOVATION_PRICING, renovationPriceForDisplay, renovationHeadlineAmounts } = require('./renovation-final-price');
const { quotaReferenceCaption } = require('./renovation-v3');

function clone(value) { return JSON.parse(JSON.stringify(value)); }

function getBudgetAccountId() {
  const token = String(wx.getStorageSync('token') || '');
  const profile = wx.getStorageSync('userInfo') || {};
  const id = Number(profile.id || 0);
  const profileToken = String(profile.token || '');
  return token && (!profileToken || profileToken === token) && Number.isInteger(id) && id > 0 ? id : 0;
}

function requestBudgetLogin() {
  wx.showModal({
    title: '提示', content: '登录后可保存本次测算结果', confirmText: '去登录',
    success(answer) { if (answer.confirm) wx.navigateTo({ url: '/pages/login/login?from=ai-action' }); },
  });
}

function formatAmount(value) {
  if (!Number.isFinite(value)) return '--';
  return value.toLocaleString('zh-CN', { maximumFractionDigits: 2 });
}

function reportHeight(input) {
  const explicit = (value, inherited) => value === null || value === undefined || value === '' ? inherited : value;
  const measurement = input.measurement;
  if (!measurement || !Array.isArray(measurement.floors)) return `${input.height}m`;
  const heights = new Set();
  measurement.floors.forEach((floor, index) => {
    const recordedFloor = (input.floors || [])[index] || {};
    const floorHeight = explicit(floor.height, explicit(recordedFloor.height, input.height));
    if (measurement.mode === 'measured') (floor.spaces || []).forEach(space => heights.add(explicit(space.height, floorHeight)));
    else heights.add(floorHeight);
  });
  return heights.size > 1 ? '分层/空间设置' : `${heights.size ? Array.from(heights)[0] : input.height}m`;
}

function estimateToSnapshot(estimate) {
  const input = estimate.input;
  const pricingVersion = estimate.pricingVersion === 'renovation-itemized-v3' ? estimate.pricingVersion : FINAL_RENOVATION_PRICING;
  const finalTotal = renovationPriceForDisplay(pricingVersion, estimate.totalAmount);
  const rooms = input.rooms;
  const basicInfo = [
    { label: '所在地区', value: `${input.province} / ${input.city}`, fullWidth: true },
    { label: '装修面积', value: `${input.area}㎡` },
    { label: '房屋状态', value: input.houseType === 'old' ? '旧房改造' : '新房' },
    { label: '楼层数', value: `${input.floorCount}层` },
    { label: '层高', value: reportHeight(input) },
    { label: '面宽', value: input.width == null ? '未填写' : `${input.width}m` },
    { label: '进深', value: input.depth == null ? '未填写' : `${input.depth}m` },
    { label: '户型', value: `${rooms.bedroom}室${rooms.living}厅${rooms.kitchen}厨${rooms.bathroom}卫${rooms.balcony}阳台` },
    { label: '室内风格', value: input.style.trim() || '未填写' },
    { label: '装修标准', value: { economy: '经济型', standard: '标准型', quality: '品质型' }[input.standard] },
  ];
  const amounts = [estimate.materialAmount, estimate.auxiliaryAmount, estimate.laborAmount];
  ['management', 'design', 'tax'].forEach(id => {
    const fee = estimate.fees.find(item => item.id === id);
    amounts.push(fee ? fee.amount : 0);
  });
  const names = ['主材费', '辅材费', '人工费', '管理费', '设计费', '税费'];
  const geometry = estimate.geometrySummary;
  const quantityBasis = geometry && geometry.mode === 'measured'
    ? (geometry.estimatedFields && geometry.estimatedFields.length ? 'mixed' : 'measured') : 'estimated';
  // Keep the calculation inputs for share validation. Only final prices are presented.
  const costBreakdown = names.map((name, index) => ({
    name, amount: amounts[index],
    amountText: index > 2 && !amounts[index] ? '未计入' : `${formatAmount(renovationPriceForDisplay(pricingVersion, amounts[index]))}元`,
    percent: estimate.totalAmount ? Number((amounts[index] / estimate.totalAmount * 100).toFixed(2)) : 0,
    note: index < 3 ? '工程费' : '附加费', estimable: true,
  }));
  const dynamicNotes = estimate.pricingVersion === 'renovation-itemized-v3' ? renovationScopeNotes(input.villaScope) : [];
  if (input.quotaId) dynamicNotes.push('定额：' + quotaReferenceCaption(input.province, input.city, input.quotaId));
  return sanitizeCostEstimateShareResult({
    version: 5, quoteType: 'renovation', totalLabel: '装修参考总价', unitLabel: '参考单价',
    ...renovationHeadlineAmounts(finalTotal, input.area),
    basicInfo, costBreakdown, dynamicNotes,
    renovation: { pricingVersion, quantityBasis, totalAmount: finalTotal, spaces: clone(estimate.spaces) },
  });
}

function writeRenovationReport(estimate, selections) {
  const userID = getBudgetAccountId();
  if (!userID) throw new Error('请先登录后再保存报价');
  const record = {
    version: estimate.pricingVersion === 'renovation-itemized-v3' ? 3 : estimate.pricingVersion === 'renovation-dynamic-v2' ? 2 : 1,
    userID, input: clone(estimate.input), selections: clone(selections || {}),
    report: estimateToSnapshot(estimate),
    ...(estimate.geometrySummary ? { quantityBasis: clone(estimate.geometrySummary) } : {}),
  };
  try {
    wx.setStorageSync(`renovationBudgetResult:${userID}`, record);
  } catch (error) {
    console.error('保存装修报价失败:', error);
    throw new Error('报价保存失败，请重试');
  }
  return clone(record);
}

function readRenovationReport() {
  const userID = getBudgetAccountId();
  if (!userID) throw new Error('请登录后重新测算');
  const record = wx.getStorageSync(`renovationBudgetResult:${userID}`);
  if (!record || ![1, 2, 3].includes(record.version) || record.userID !== userID || !record.input || !record.selections
    || !isCostEstimateShareResult(record.report) || record.report.version !== 5
    || (record.version === 3) !== (record.report.renovation.pricingVersion === 'renovation-itemized-v3')
    || (record.version === 3 && !record.input.villaScope)) {
    throw new Error('报价已过期，请重新测算');
  }
  return clone(record);
}

module.exports = {
  getBudgetAccountId, requestBudgetLogin, formatAmount, estimateToSnapshot,
  writeRenovationReport, readRenovationReport,
};
