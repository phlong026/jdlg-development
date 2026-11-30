"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
exports.FINAL_RENOVATION_PRICING = void 0;
exports.renovationPriceForDisplay = renovationPriceForDisplay;
exports.renovationHeadlineAmounts = renovationHeadlineAmounts;
exports.FINAL_RENOVATION_PRICING = 'renovation-final-v3';
const FINAL_PRICE_CENTS_PER_YUAN = 95;
function renovationPriceForDisplay(pricingVersion, amount, roundToCents = true) {
    if (pricingVersion !== exports.FINAL_RENOVATION_PRICING)
        return amount;
    const cents = amount * FINAL_PRICE_CENTS_PER_YUAN;
    return (roundToCents ? Math.round(cents) : cents) / 100;
}
function renovationHeadlineAmounts(total, area) {
    return {
        estimatedTotalCost: `${(total / 10000).toFixed(2)}万元`,
        estimatedUnitCost: `${(total / area).toFixed(2)}元/㎡`,
    };
}
