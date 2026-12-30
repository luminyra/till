// Keep the alphabet and length in sync with domain.ValidKey.
export function checkIdempotencyKey(key: string): void {
  if (typeof key !== 'string' || !/^[A-Za-z0-9._:@/+=-]{1,128}$/.test(key)) {
    throw new TypeError('Idempotency key must be 1–128 ASCII letters, digits or ._:@/+=-')
  }
}
