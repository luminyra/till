package dev.luminyra.till

import kotlin.test.*
import kotlinx.coroutines.*

class ClientTest {
    private val base = "https://api.test/gateway"

    @Test fun rejectServiceCredentialsBeforeTransport() = runBlocking {
        val client = mock { error("Unexpected transport call") }
        for (token in listOf("sk_test", "ward_sk_test", "till_sk_test", "parley_sk_test", "berth_enroll_x", "my-app_enroll_x", "mk_bad", "a b")) {
            val http = ServiceHttp(base, { token }, client)
            assertFailsWith<IllegalArgumentException> { http.request<Unit>("GET", "/test") }
        }
    }

    @Test fun readErrorDetailsAndBackoff() = runBlocking {
        val client = mock {
            Reply("""{"message":"slow","details":[{"reason":"LIMIT"}]}""", 429, "Retry-After" to "10")
        }
        val http = ServiceHttp(base, { "user" }, client)
        val error = assertFailsWith<HttpError> { http.request<Unit>("GET", "/test") }
        assertEquals(429, error.status)
        assertEquals("LIMIT", error.code)
        assertEquals("10", error.retryAfter)
    }

    @Test fun balanceAndIdempotentPayment() = runBlocking {
        val requests = mutableListOf<Sent>()
        val client = TillClient(base, { "user" }, mock { requests += it; Reply() })
        client.getBalance(GetBalanceRequest("a/b", "CNY"))
        assertEquals("/gateway/v1/customers/a%2Fb/balances/CNY", requests.first().url.encodedPath)
        assertEquals("", requests.first().url.encodedQuery)
        client.createPayment(CreatePaymentRequest(idempotencyKey = "key", amount = "9007199254740993"))
        val body = requests.last().body
        assertTrue(body.contains(""""idempotencyKey":"key""""))
        assertTrue(body.contains(""""amount":"9007199254740993""""))
    }

    @Test fun paymentAndSubscriptionKeysUseServerRules() {
        for (key in listOf(" ", "a b", "a".repeat(129), "b%")) {
            assertFailsWith<IllegalArgumentException> { ChangeSubscriptionRequest("id", idempotencyKey = key) }
        }
        ChangeSubscriptionRequest("id", idempotencyKey = "a".repeat(128))
        assertFailsWith<IllegalArgumentException> { CreateSubscriptionRequest(idempotencyKey = "") }
        assertFailsWith<IllegalArgumentException> { CreatePaymentRequest(idempotencyKey = " ") }
    }

    @Test fun providerActionsAndTerminalStates() {
        val payment = Payment(
            status = PaymentStatus.PAYMENT_STATUS_REQUIRES_PAYMENT,
            flow = Flow.FLOW_PAYMENT_INTENT, clientSecret = "private",
        )
        val action = assertIs<PaymentAction.PaymentIntent>(payment.nextAction())
        assertEquals("private", action.clientSecret)
        assertFalse(action.toString().contains("private"))
        assertNull(payment.copy(flow = Flow.FLOW_CHECKOUT, checkoutUrl = "javascript:1").nextAction())
        assertIs<PaymentAction.Redirect>(payment.copy(flow = Flow.FLOW_WECHAT_H5, redirectUrl = "https://pay.example/").nextAction())
        val signed = "https://pay.example/a?sign=a%2Fb+c%3D&flag&z=1&sign=2"
        assertEquals(signed, assertIs<PaymentAction.Redirect>(payment.copy(flow = Flow.FLOW_ALIPAY_PAGE, redirectUrl = signed).nextAction()).url)
        for (url in listOf("http://pay.example/", "https://u:p@pay.example/", "https:pay", "//pay.example/")) {
            assertNull(payment.copy(flow = Flow.FLOW_WECHAT_H5, redirectUrl = url).nextAction(), url)
        }
        assertIs<PaymentAction.QRCode>(payment.copy(flow = Flow.FLOW_WECHAT_NATIVE, codeUrl = "weixin://qr").nextAction())
        assertIs<PaymentAction.AlipayApp>(payment.copy(flow = Flow.FLOW_ALIPAY_APP, orderString = "order").nextAction())
        assertIs<PaymentAction.WeChatApp>(payment.copy(flow = Flow.FLOW_WECHAT_APP, wechatApp = WeChatAppParams()).nextAction())
        assertIs<PaymentAction.WeChatJS>(payment.copy(flow = Flow.FLOW_WECHAT_JSAPI, jsapi = WeChatJSAPIParams()).nextAction())
        assertNull(payment.copy(status = PaymentStatus.PAYMENT_STATUS_PROCESSING).nextAction())
        assertTrue(payment.copy(status = PaymentStatus.PAYMENT_STATUS_CANCELED).isTerminal)
        assertFalse(payment.copy(failureCode = "DECLINED").isTerminal)
    }

    @Test fun waitOnlyPollsThroughRetryableStates() = runBlocking {
        val requests = mutableListOf<Sent>()
        val client = TillClient(base, { "user" }, mock { req ->
            requests += req
            when (requests.size) {
                1 -> Reply("{}", 429)
                2 -> Reply("""{"status":"PAYMENT_STATUS_REQUIRES_PAYMENT","failureCode":"retry"}""")
                3 -> Reply("""{"status":"PAYMENT_STATUS_PROCESSING"}""")
                else -> Reply("""{"status":"PAYMENT_STATUS_SUCCEEDED"}""")
            }
        })
        val updates = mutableListOf<Payment>()
        val result = client.awaitPayment("pay", intervalMs = 1) { updates += it }
        assertTrue(result.isTerminal)
        assertEquals(3, updates.size)
        assertTrue(requests.all { it.method == "GET" && it.url.encodedPath.endsWith("/payments/pay") })
    }

    @Test fun waitTimeoutAndPermanentFailure() = runBlocking {
        val client = TillClient(base, { "user" }, mock { Reply() })
        assertFailsWith<TimeoutCancellationException> { client.awaitPayment("pay", timeoutMs = 25) }
        val denied = TillClient(base, { "user" }, mock { Reply("{}", 403) })
        assertEquals(403, assertFailsWith<HttpError> { denied.awaitPayment("pay") }.status)
    }

    @Test fun newerServerValuesNeitherFailNorGetLost() = runBlocking {
        val client = TillClient(base, { "user" }, mock {
            Reply("""{"id":"1","provider":"PROVIDER_NEW","status":"PAYMENT_STATUS_NEW","amount":"5","added":{"x":1}}""")
        })
        val payment = client.getPayment(GetPaymentRequest("1"))
        assertEquals("PROVIDER_NEW", payment.provider?.name)
        assertEquals("5", payment.amount)
        assertFalse(payment.isTerminal)
        assertNull(payment.nextAction())
        assertTrue(json(payment).toString().contains(""""provider":"PROVIDER_NEW""""))
        assertEquals(Provider.PROVIDER_STRIPE, codec.decodeFromString<Payment>("""{"provider":"PROVIDER_STRIPE"}""").provider)
    }
}
