// @ts-nocheck
const { FINAL_RENOVATION_PRICING, renovationPriceForDisplay } = require('../../utils/renovation-final-price');
function money(value, showCents) {
  const number = Number(value || 0);
  return `¥${(showCents ? number : Math.round(number)).toLocaleString('zh-CN', { maximumFractionDigits: 2 })}`;
}
function wan(value) { return `${(Number(value || 0) / 10000).toFixed(2)}`; }
function breakdown(items, name) { const found = (items || []).find((item) => item.name === name); return Number(found && (found.amount === undefined ? found.value : found.amount) || 0); }
function price(value) { const number = Number(value || 0); return Number(number.toFixed(6)); }

Component({
  properties: {
    report: { type: Object, value: null, observer() { this.refresh(); } },
    readonly: { type: Boolean, value: false },
    detailsExpanded: { type: Boolean, value: false, observer() { this.refresh(); } },
  },
  data: { activeSpace: 0, viewSpaces: [], basicInfo: [], basisText: '', totalWan: '0.00', totalAmountText: '¥0', unitText: '--', engineeringText: '¥0', materialText: '¥0', auxiliaryText: '¥0', laborText: '¥0', ringStyle: '', feeRows: [] },
  lifetimes: { attached() { this.refresh(); } },
  methods: {
    showPendingScopes() {
      const scopes = this.data.pendingScopes || [];
      if (scopes.length) wx.showModal({ title: '待确认项目', content: scopes.join('、'), showCancel: false });
    },
    refresh() {
      const report = this.data.report || {}; const renovation = report.renovation || {}; const breakdowns = report.costBreakdown || [];
      const showCents = renovation.pricingVersion === FINAL_RENOVATION_PRICING;
      const visible = value => renovationPriceForDisplay(renovation.pricingVersion, Number(value || 0));
      const detailMoney = value => money(visible(value), showCents);
      const displayQuantity = quantity => renovation.pricingVersion === 'renovation-itemized-v3' ? Number(quantity.toFixed(3)) : quantity;
      const spaces = (renovation.spaces || []).map((space, spaceIndex) => ({
        ...space, amountText: detailMoney(space.amount),
        groups: (space.groups || []).map((group, groupIndex) => ({
          ...group, amountText: detailMoney(group.amount), expanded: this.data.detailsExpanded && spaceIndex === this.data.activeSpace && groupIndex === 0,
          items: (group.items || []).map((item) => {
            // Preserve unit-price precision before multiplying by large quantities.
            const unitRate = value => price(renovationPriceForDisplay(renovation.pricingVersion, Number(value || 0), false));
            const materialUnitPrice = unitRate(item.materialUnitPrice);
            const laborAuxUnitPrice = unitRate(item.laborAuxUnitPrice);
            return { ...item, materialUnitPrice, laborAuxUnitPrice, quantityText: `${displayQuantity(item.quantity)}${item.unit}`,
              unitPriceText: price(materialUnitPrice + laborAuxUnitPrice), amountText: detailMoney(item.amount) };
          }),
        })),
      }));
      const fees = ['管理费', '设计费', '税费'].map((name) => {
        const amount = breakdown(breakdowns, name);
        return { name, amount: visible(amount), amountText: amount ? detailMoney(amount) : '未计入' };
      });
      const materialAmount = breakdown(breakdowns, '主材费'); const auxiliaryAmount = breakdown(breakdowns, '辅材费'); const laborAmount = breakdown(breakdowns, '人工费');
      const engineeringAmount = materialAmount + auxiliaryAmount + laborAmount;
      const materialEnd = engineeringAmount ? (materialAmount / engineeringAmount * 100).toFixed(2) : '0';
      const auxiliaryEnd = engineeringAmount ? ((materialAmount + auxiliaryAmount) / engineeringAmount * 100).toFixed(2) : '0';
      const totalAmount = Number.isFinite(renovation.totalAmount) ? renovation.totalAmount : 0;
      const basisText = { estimated: '按房屋参数估算', measured: '按空间尺寸计算', mixed: '按空间尺寸计算 · 含估算项' }[renovation.quantityBasis]
        || (renovation.pricingVersion === 'renovation-reference-v1' ? '历史参考工程量' : '');
      const notes = report.dynamicNotes || [];
      const pending = notes.filter(note => note.startsWith('待确认：')).map(note => note.slice(4));
      const quotaText = notes.find(note => note.startsWith('定额：'))?.slice(3);
      const waterText = notes.includes('水电仅计工辅（不含可辨认主材）') ? '水电仅计工辅' : '';
      this.setData({
        basisText: [basisText, quotaText, waterText].filter(Boolean).join(' · '), pendingScopes: pending,
        viewSpaces: spaces, basicInfo: Array.isArray(report.basicInfo) ? report.basicInfo : [], activeSpace: Math.min(this.data.activeSpace, Math.max(0, spaces.length - 1)),
        totalWan: wan(totalAmount), totalAmountText: money(totalAmount, showCents),
        unitText: report.estimatedUnitCost || `${renovation.unitAmount || '--'} 元/㎡`, engineeringText: detailMoney(renovation.engineeringAmount || engineeringAmount),
        materialText: detailMoney(renovation.materialAmount || breakdown(breakdowns, '主材费')),
        auxiliaryText: detailMoney(renovation.auxiliaryAmount || breakdown(breakdowns, '辅材费')),
        laborText: detailMoney(renovation.laborAmount || breakdown(breakdowns, '人工费')), ringStyle: `background:conic-gradient(#d7a849 0 ${materialEnd}%,#9ab786 ${materialEnd}% ${auxiliaryEnd}%,#76aee0 ${auxiliaryEnd}% 100%)`, feeRows: fees,
      });
    },
    selectSpace(e) { this.setData({ activeSpace: Number(e.currentTarget.dataset.index) }); },
    toggleGroup(e) {
      const viewSpaces = this.data.viewSpaces.slice(); const space = viewSpaces[this.data.activeSpace]; const groupIndex = Number(e.currentTarget.dataset.index);
      space.groups[groupIndex] = { ...space.groups[groupIndex], expanded: !space.groups[groupIndex].expanded }; this.setData({ viewSpaces });
    },
    onItemTap(e) { if (this.data.readonly) return; this.triggerEvent('itemedit', { item: e.currentTarget.dataset.item }); },
    onFeesTap() { if (this.data.readonly) return; this.triggerEvent('feesedit'); },
    onParametersTap() { if (this.data.readonly) return; this.triggerEvent('parametersedit'); },
  },
});
