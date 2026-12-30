import { TillClient, type HttpOptions } from '@luminyra/till'

declare const options: HttpOptions
new TillClient(options).getBalance({ customerId: 'u', currency: 'USD' })
// @ts-expect-error Credit grants are a backend-only operation.
new TillClient(options).grantCredit({})
// @ts-expect-error A user's payment cannot be made for another customer.
new TillClient(options).createPayment({ customerId: 'other', idempotencyKey: 'same' })
// @ts-expect-error Only a backend can override the subscription trial.
new TillClient(options).createSubscription({ idempotencyKey: 'same', trialDays: 1 })
// @ts-expect-error Only the gateway can supply a user's payment IP.
new TillClient(options).createPayment({ idempotencyKey: 'same', clientIp: '127.0.0.1' })
// @ts-expect-error Plan changes require an idempotency key.
new TillClient(options).changeSubscription({ id: 'sub', planId: 'new' })
// @ts-expect-error Payments require an idempotency key.
new TillClient(options).createPayment({ pack: 'credits' })

import { waitForPayment, paymentAction } from '@luminyra/till'
const payment = await waitForPayment(new TillClient(options), 'pay_example')
const status: 'PAYMENT_STATUS_SUCCEEDED' | 'PAYMENT_STATUS_CANCELED' = payment.status
const action = paymentAction(payment)
if (action.kind === 'wechatMiniProgram') {
  const signature: string = action.params.paySign
  // @ts-expect-error wx.requestPayment excludes appId.
  action.params.appId
}
