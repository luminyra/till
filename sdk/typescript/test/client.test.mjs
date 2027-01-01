import assert from 'node:assert/strict'
import test from 'node:test'
import { TillClient, HttpError } from '@luminyra/till'

const baseUrl = 'https://gateway.test/api/'
function recording(...responses) {
  const calls = []
  const fetch = async (url, init) => {
    calls.push({ url, ...init })
    return responses.shift() ?? Response.json({})
  }
  return { options: { baseUrl, fetch, accessToken: 'current' }, calls }
}

test('only the reviewed user methods are exposed', () => {
  assert.equal(Object.getOwnPropertyNames(TillClient.prototype).length - 1, 19)
})

test('binds the HTTP path, body, credentials and abort signal', async () => {
  const { options, calls } = recording()
  const controller = new AbortController()
  const { signal } = controller
  const client = new TillClient(options)
  await client.getBalance({ customerId: 'u', currency: 'USD' }, signal)
  assert.equal(calls[0].method, 'GET')
  assert.equal(calls[0].url, baseUrl + 'v1/customers/u/balances/USD')
  assert.deepEqual(calls[0].body && JSON.parse(calls[0].body), undefined)
  assert.equal(calls[0].headers.get('Authorization'), 'Bearer current')
  assert.equal(calls[0].credentials, 'omit')
  assert.equal(calls[0].redirect, 'error')

  let sent
  const stuck = new TillClient({ ...options, fetch: (_, init) => new Promise((_, reject) => {
    sent = init.signal
    sent.addEventListener('abort', () => reject(sent.reason))
    controller.abort()
  }) })
  await assert.rejects(stuck.getBalance({ customerId: 'u', currency: 'USD' }, signal), { name: 'AbortError' })
  assert.ok(sent.aborted)
})

test('validates the idempotency key on all three writes before sending', async () => {
  const { options, calls } = recording()
  const client = new TillClient(options)
  const writes = [
    idempotencyKey => client.createPayment({ idempotencyKey }),
    idempotencyKey => client.createSubscription({ idempotencyKey }),
    idempotencyKey => client.changeSubscription({ id: 'sub', planId: 'new', idempotencyKey }),
  ]
  for (const write of writes) {
    for (const key of [undefined, null, 42, '', ' ', 'a b', 'a\n', '#', '界', 'a'.repeat(129)]) {
      assert.throws(() => write(key), TypeError)
    }
  }
  assert.equal(calls.length, 0)
  for (const write of writes) {
    for (const key of ['a', 'aZ0._:@/+=-', 'a'.repeat(128)]) {
      await write(key)
      assert.equal(JSON.parse(calls.at(-1).body).idempotencyKey, key)
    }
  }
})

test('rejects backend-only fields in JavaScript callers', async () => {
  const { options, calls } = recording()
  const client = new TillClient(options)
  const idempotencyKey = 'same'
  assert.throws(() => client.createPayment({ idempotencyKey, purpose: 'PURPOSE_ORDER' }), TypeError)
  await assert.rejects(client.createPayment({ idempotencyKey, customer_id: 'other' }), TypeError)
  await assert.rejects(client.createPayment({ idempotencyKey, clientIp: 'other' }), TypeError)
  await assert.rejects(client.createSubscription({ idempotencyKey, trialDays: 1 }), TypeError)
  assert.equal(calls.length, 0)
  const input = { idempotencyKey, purpose: 'PURPOSE_TOP_UP', amount: '500', currency: 'usd' }
  await client.createPayment(input)
  assert.deepEqual(JSON.parse(calls[0].body), input)
})

test('rejects service keys and reports HTTP errors', async () => {
  const options = { baseUrl: 'https://gateway.test',
    fetch: async () => Response.json({ code: 'DENIED' }, { status: 403 }) }
  for (const accessToken of ['sk_example', 'ward_sk_example', 'till_sk_example', 'parley_sk_example', 'berth_enroll_example', 'my-app_enroll_example']) {
    await assert.rejects(new TillClient({ ...options, accessToken }).getBalance({ customerId: 'u', currency: 'USD' }), TypeError)
  }
  await assert.rejects(new TillClient({ ...options, accessToken: 'user' }).getBalance({ customerId: 'u', currency: 'USD' }),
    error => error instanceof HttpError && error.status === 403 && error.code === 'DENIED')
})
