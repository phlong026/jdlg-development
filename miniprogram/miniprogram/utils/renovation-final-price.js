"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
exports.FINAL_RENOVATION_PRICING = void 0;
exports.renovationPriceForDisplay = renovationPriceForDisplay;
exports.FINAL_RENOVATION_PRICING = 'renovation-final-v3';
function renovationPriceForDisplay(pricingVersion, amount) {
    if (pricingVersion !== exports.FINAL_RENOVATION_PRICING)
        return amount;
    return Math.round(amount * 95) / 100;
}
