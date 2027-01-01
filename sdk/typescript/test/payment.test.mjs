import test from 'node:test'
import assert from 'node:assert/strict'
import { setImmediate } from 'node:timers/promises'
import { paymentAction, waitForPayment, TillClient } from '@luminyra/till'

const id = 'pay_example'
const pending = { id, status: 'PAYMENT_STATUS_PENDING' }
const succeeded = { id, status: 'PAYMENT_STATUS_SUCCEEDED' }
const canceled = { id, status: 'PAYMENT_STATUS_CANCELED' }
const action = (flow, input) => paymentAction({ flow, status: 'PAYMENT_STATUS_REQUIRES_PAYMENT', ...input })

test('maps actionable flows without changing signed provider parameters', () => {
  const url = 'https://cashier.test/pay?key=%2f+x'
  const codeUrl = 'weixin://wxpay/bizpayurl?pr=key'
  assert.deepEqual(action('FLOW_PAYMENT_INTENT', { clientSecret: 'secret' }), { kind: 'stripe', clientSecret: 'secret' })
  assert.deepEqual(action('FLOW_CHECKOUT', { checkoutUrl: url }), { kind: 'redirect', url })
  for (const flow of ['FLOW_ALIPAY_WAP', 'FLOW_ALIPAY_PAGE', 'FLOW_WECHAT_H5']) {
    assert.deepEqual(action(flow, { redirectUrl: url }), { kind: 'redirect', url })
  }
  assert.deepEqual(action('FLOW_WECHAT_NATIVE', { codeUrl }), { kind: 'qr', codeUrl })
  assert.deepEqual(action('FLOW_WECHAT_NATIVE', { codeUrl: url }), { kind: 'qr', codeUrl: url })
  const params = { timeStamp: '123', nonceStr: 'nonce', package: 'prepay_id=x', signType: 'RSA', paySign: 'signed' }
  const jsapi = { ...params, appId: 'app' }
  assert.deepEqual(action('FLOW_WECHAT_JSAPI', { jsapi }), { kind: 'wechatJSAPI', params: jsapi })
  assert.deepEqual(action('FLOW_WECHAT_MINI_PROGRAM', { jsapi }), { kind: 'wechatMiniProgram', params })
  const wechatApp = { timeStamp: '123', nonceStr: 'nonce', package: 'Sign=WXPay', appId: 'a',
    sign: 'signed', partnerId: 'partner', prepayId: 'prepayment' }
  assert.deepEqual(action('FLOW_WECHAT_APP', { wechatApp }), { kind: 'wechatApp', params: wechatApp })
  assert.deepEqual(action('FLOW_ALIPAY_APP', { orderString: 'x=y' }), { kind: 'alipayApp', orderString: 'x=y' })
  assert.deepEqual(action('FLOW_APP_STORE'), { kind: 'storeKit' })
})

test('blocks unsafe or incomplete actions and ignores stale fields outside actionable states', () => {
  for (const checkoutUrl of ['javascript:alert(1)', 'http://unsafe.test', 'https://user@unsafe.test', 'https:invalid']) {
    assert.throws(() => action('FLOW_CHECKOUT', { checkoutUrl }), TypeError)
  }
  assert.throws(() => action('FLOW_WECHAT_JSAPI', { jsapi: {} }), TypeError)
  assert.throws(() => action('FLOW_WECHAT_NATIVE', { codeUrl: 'http://wrong.test' }), TypeError)
  assert.throws(() => paymentAction({}), TypeError)
  assert.deepEqual(paymentAction({ ...pending, clientSecret: 'secret' }), { kind: 'wait' })
  assert.deepEqual(paymentAction({ ...succeeded, clientSecret: 'secret' }), { kind: 'settled', status: succeeded.status })
})

test('polls only GetPayment, respects Retry-After and resolves both terminal states', async t => {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'], now: 100000 })
  const updates = [], methods = []
  const responses = [new Response(null, { status: 429, headers: { 'Retry-After': '3' } }),
    Response.json(pending), Response.json(succeeded), Response.json(canceled)]
  const client = new TillClient({ baseUrl: 'https://till.test', accessToken: 'user', fetch: async (_, init) => {
    methods.push(init.method)
    return responses.shift()
  } })
  const wait = waitForPayment(client, id, { intervalMs: 1000, onUpdate: p => updates.push(p) })
  await setImmediate()
  t.mock.timers.tick(2999)
  await setImmediate()
  assert.equal(methods.length, 1)
  t.mock.timers.tick(1)
  await setImmediate()
  assert.deepEqual(updates, [pending])
  t.mock.timers.tick(1000)
  assert.deepEqual(await wait, succeeded)
  assert.deepEqual(updates, [pending, succeeded])
  assert.deepEqual(await waitForPayment(client, id), canceled)
  assert.deepEqual(methods, ['GET', 'GET', 'GET', 'GET'])
})

test('cancellation and timeout cover even an in-flight transport that never resolves', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  let request
  const client = { getPayment(_, signal) { request = signal; return new Promise(() => {}) } }
  const controller = new AbortController()
  const wait = waitForPayment(client, id, { signal: controller.signal })
  controller.abort()
  await assert.rejects(wait, { name: 'AbortError' })
  assert.equal(request.aborted, true)
  const timeout = waitForPayment(client, id, { timeoutMs: 1000 })
  t.mock.timers.tick(1000)
  await assert.rejects(timeout, { name: 'TimeoutError' })
  assert.equal(request.aborted, true)
})

test('never resolves another payment or retries a permanent error', async () => {
  await assert.rejects(waitForPayment({ getPayment: async () => ({ ...succeeded, id: 'other' }) }, id), /Unexpected/)
  const client = new TillClient({ baseUrl: 'https://till.test', accessToken: 'user',
    fetch: async () => new Response(null, { status: 403 }) })
  await assert.rejects(waitForPayment(client, id), { status: 403 })
})
