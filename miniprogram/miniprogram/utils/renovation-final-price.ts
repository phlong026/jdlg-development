export const FINAL_RENOVATION_PRICING = 'renovation-final-v3';
const FINAL_PRICE_CENTS_PER_YUAN = 95;

export function renovationPriceForDisplay(pricingVersion: string | undefined, amount: number, roundToCents = true): number {
  if (pricingVersion !== FINAL_RENOVATION_PRICING) return amount;
  const cents = amount * FINAL_PRICE_CENTS_PER_YUAN;
  return (roundToCents ? Math.round(cents) : cents) / 100;
}

export function renovationHeadlineAmounts(total: number, area: number) {
  return {
    estimatedTotalCost: `${(total / 10000).toFixed(2)}万元`,
    estimatedUnitCost: `${(total / area).toFixed(2)}元/㎡`,
  };
}
