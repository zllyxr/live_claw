export const transactionPasswordMax = 16;

export function validTransactionPassword(value: string): boolean {
  const length = Array.from(value).length;
  return length >= 6 && length <= transactionPasswordMax && !/[\r\n]/.test(value);
}
