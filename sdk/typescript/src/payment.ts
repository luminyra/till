import type { Till, TillClient } from './till.js'
import { HttpError } from './http.js'

type Terminal = 'PAYMENT_STATUS_SUCCEEDED' | 'PAYMENT_STATUS_CANCELED'
export type SettledPayment = Till.Payment & { id: string, status: Terminal }

export type PaymentAction =
  | { kind: 'settled', status: Terminal }
  | { kind: 'wait' }
  | { kind: 'stripe', clientSecret: string }
  | { kind: 'redirect', url: string }
  | { kind: 'qr', codeUrl: string }
  | { kind: 'wechatJSAPI', params: Required<Till.WeChatJSAPIParams> }
  | { kind: 'wechatMiniProgram', params: Required<Omit<Till.WeChatJSAPIParams, 'appId'>> }
  | { kind: 'wechatApp', params: Required<Till.WeChatAppParams> }
  | { kind: 'alipayApp', orderString: string }
  | { kind: 'storeKit' }

function required(value: string | undefined): string {
  if (!value?.trim()) throw new TypeError('Missing payment action parameter')
  return value
}

function paymentUrl(value: string | undefined, ...protocols: string[]): string {
  const raw = required(value)
  const url = new URL(raw)
  if (!protocols.includes(url.protocol) || !raw.startsWith(url.protocol + '//') || !url.hostname ||
      url.username || url.password || /[\s\\\x00-\x1f\x7f]/.test(raw)) {
    throw new TypeError('Invalid payment URL')
  }
  return raw // Keep the provider's signed query intact.
}

/** Interpret only actionable states. No navigation, provider invocation or logging. */
export function paymentAction(payment: Till.Payment): PaymentAction {
  switch (payment.status) {
    case 'PAYMENT_STATUS_SUCCEEDED':
    case 'PAYMENT_STATUS_CANCELED': return { kind: 'settled', status: payment.status }
    case 'PAYMENT_STATUS_PENDING':
    case 'PAYMENT_STATUS_PROCESSING': return { kind: 'wait' }
    case 'PAYMENT_STATUS_REQUIRES_ACTION':
    case 'PAYMENT_STATUS_REQUIRES_PAYMENT': break
    default: throw new TypeError('Unknown payment status')
  }
  switch (payment.flow) {
    case undefined:
    case 'FLOW_UNSPECIFIED':
    case 'FLOW_PAYMENT_INTENT': return { kind: 'stripe', clientSecret: required(payment.clientSecret) }
    case 'FLOW_CHECKOUT': return { kind: 'redirect', url: paymentUrl(payment.checkoutUrl, 'https:') }
    case 'FLOW_ALIPAY_PAGE':
    case 'FLOW_ALIPAY_WAP':
    case 'FLOW_WECHAT_H5': return { kind: 'redirect', url: paymentUrl(payment.redirectUrl, 'https:') }
    // A simulated payment's code is the address of till's own cashier.
    case 'FLOW_WECHAT_NATIVE': return { kind: 'qr', codeUrl: paymentUrl(payment.codeUrl, 'weixin:', 'https:') }
    case 'FLOW_WECHAT_JSAPI':
    case 'FLOW_WECHAT_MINI_PROGRAM': {
      const obj = payment.jsapi
      const params = {
        timeStamp: required(obj?.timeStamp), nonceStr: required(obj?.nonceStr),
        package: required(obj?.package), signType: required(obj?.signType), paySign: required(obj?.paySign),
      }
      if (payment.flow === 'FLOW_WECHAT_MINI_PROGRAM') return { kind: 'wechatMiniProgram', params }
      return { kind: 'wechatJSAPI', params: { ...params, appId: required(obj?.appId) } }
    }
    case 'FLOW_WECHAT_APP': {
      const obj = payment.wechatApp
      return { kind: 'wechatApp', params: {
        appId: required(obj?.appId), partnerId: required(obj?.partnerId), prepayId: required(obj?.prepayId),
        package: required(obj?.package), nonceStr: required(obj?.nonceStr), timeStamp: required(obj?.timeStamp),
        sign: required(obj?.sign),
      } }
    }
    case 'FLOW_ALIPAY_APP': return { kind: 'alipayApp', orderString: required(payment.orderString) }
    case 'FLOW_APP_STORE': return { kind: 'storeKit' }
    default: throw new TypeError('Unknown payment flow')
  }
}

export interface WaitForPaymentOptions {
  timeoutMs?: number
  intervalMs?: number
  signal?: AbortSignal
  onUpdate?: (payment: Till.Payment) => void
}

function delay(ms: number, signal: AbortSignal): Promise<void> {
  signal.throwIfAborted()
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      signal.removeEventListener('abort', stop)
      resolve()
    }, Math.min(ms, 2147483647))
    function stop() {
      clearTimeout(timer)
      reject(signal.reason)
    }
    signal.addEventListener('abort', stop, { once: true })
  })
}

function retryDelay(error: unknown, interval: number): number {
  if (!(error instanceof HttpError) || ![429, 502, 503, 504].includes(error.status)) throw error
  const retry = error.retryAfter
  if (!retry) return interval
  const millis = /^\d+$/.test(retry) ? Number(retry) * 1000 : Date.parse(retry) - Date.now()
  return Math.max(interval, millis || 0)
}

/** Poll GetPayment only. The deadline covers in-flight requests as well as sleeps. */
export async function waitForPayment(
  client: Pick<TillClient, 'getPayment'>, id: string, options: WaitForPaymentOptions = {},
): Promise<SettledPayment> {
  const { signal, intervalMs = 2000, timeoutMs = 120000, onUpdate } = options
  required(id)
  signal?.throwIfAborted()
  if (![intervalMs, timeoutMs].every(n => Number.isInteger(n) && n > 0 && n <= 2147483647)) {
    throw new RangeError('Expected positive timer intervals in milliseconds')
  }
  const controller = new AbortController()
  const stop = () => controller.abort(signal?.reason)
  signal?.addEventListener('abort', stop, { once: true })
  const deadline = setTimeout(() => controller.abort(new DOMException('Payment wait timed out', 'TimeoutError')), timeoutMs)
  const interrupted = new Promise<never>((_, reject) => {
    controller.signal.addEventListener('abort', () => reject(controller.signal.reason), { once: true })
  })
  try {
    for (;;) {
      controller.signal.throwIfAborted()
      let payment: Till.Payment
      try {
        payment = await Promise.race([client.getPayment({ id }, controller.signal), interrupted])
      } catch (error) {
        controller.signal.throwIfAborted()
        await delay(retryDelay(error, intervalMs), controller.signal)
        continue
      }
      if (payment.id !== id) throw new Error('Unexpected payment ID')
      const status = payment.status
      onUpdate?.(payment)
      controller.signal.throwIfAborted()
      if (status === 'PAYMENT_STATUS_SUCCEEDED' || status === 'PAYMENT_STATUS_CANCELED') {
        return { ...payment, id, status }
      }
      await delay(intervalMs, controller.signal)
    }
  } finally {
    clearTimeout(deadline)
    signal?.removeEventListener('abort', stop)
  }
}
