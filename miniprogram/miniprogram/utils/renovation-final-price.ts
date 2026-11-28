export const FINAL_RENOVATION_PRICING = 'renovation-final-v3';

export function renovationPriceForDisplay(pricingVersion: string | undefined, amount: number): number {
  if (pricingVersion !== FINAL_RENOVATION_PRICING) return amount;
  return Math.round(amount * 95) / 100;
}
