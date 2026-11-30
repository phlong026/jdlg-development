"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
exports.formatOrderStones = formatOrderStones;
function formatOrderStones(value) {
    const amount = Number(value);
    if (!Number.isFinite(amount))
        return '0';
    const [integer, fraction] = amount.toFixed(2).split('.');
    const whole = integer.replace(/\B(?=(\d{3})+(?!\d))/g, ',');
    const decimals = fraction?.replace(/0+$/, '');
    return decimals ? `${whole}.${decimals}` : whole;
}
