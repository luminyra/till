package dev.luminyra.till

import kotlinx.coroutines.delay
import kotlinx.coroutines.withTimeout
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull

/** Pass these values to the corresponding native payment SDK. Never log or persist them. */
sealed class PaymentAction {
    class PaymentIntent(val clientSecret: String) : PaymentAction()
    class Redirect(val url: String) : PaymentAction()
    class QRCode(val codeUrl: String) : PaymentAction()
    class WeChatJS(val params: WeChatJSAPIParams) : PaymentAction()
    class WeChatApp(val params: WeChatAppParams) : PaymentAction()
    class AlipayApp(val order: String) : PaymentAction()
    final override fun toString() = "PaymentAction([redacted])"
}

val Payment.isTerminal: Boolean
    get() = status == PaymentStatus.PAYMENT_STATUS_SUCCEEDED ||
        status == PaymentStatus.PAYMENT_STATUS_CANCELED

fun Payment.nextAction(): PaymentAction? {
    if (status != PaymentStatus.PAYMENT_STATUS_REQUIRES_PAYMENT &&
        status != PaymentStatus.PAYMENT_STATUS_REQUIRES_ACTION) return null
    return when (flow) {
        Flow.FLOW_PAYMENT_INTENT -> clientSecret?.takeIf { it.isNotBlank() }?.let(PaymentAction::PaymentIntent)
        Flow.FLOW_CHECKOUT -> redirect(checkoutUrl)
        Flow.FLOW_ALIPAY_PAGE, Flow.FLOW_ALIPAY_WAP, Flow.FLOW_WECHAT_H5 -> redirect(redirectUrl)
        Flow.FLOW_WECHAT_NATIVE -> codeUrl?.takeIf { it.isNotBlank() }?.let(PaymentAction::QRCode)
        Flow.FLOW_WECHAT_JSAPI, Flow.FLOW_WECHAT_MINI_PROGRAM -> jsapi?.let(PaymentAction::WeChatJS)
        Flow.FLOW_WECHAT_APP -> wechatApp?.let(PaymentAction::WeChatApp)
        Flow.FLOW_ALIPAY_APP -> orderString?.takeIf { it.isNotBlank() }?.let(PaymentAction::AlipayApp)
        else -> null
    }
}

private fun redirect(url: String?): PaymentAction.Redirect? {
    val parsed = url?.toHttpUrlOrNull() ?: return null
    if (!parsed.isHttps || parsed.username.isNotEmpty() || parsed.password.isNotEmpty()) return null
    return PaymentAction.Redirect(parsed.toString())
}

/** Only polls GET. Timeout and cancellation never imply payment failure. */
suspend fun TillClient.awaitPayment(
    id: String,
    timeoutMs: Long = 120_000,
    intervalMs: Long = 2_000,
    onUpdate: suspend (Payment) -> Unit = {},
): Payment {
    require(id.isNotBlank() && timeoutMs > 0 && intervalMs > 0)
    return withTimeout(timeoutMs) {
        var payment: Payment
        while (true) {
            try {
                payment = getPayment(GetPaymentRequest(id))
            } catch (e: HttpError) {
                if (e.status != 429 && e.status !in 500..599) throw e
                val seconds = e.retryAfter?.toLongOrNull()?.coerceIn(0, Long.MAX_VALUE / 1000) ?: 0
                delay(maxOf(intervalMs, seconds * 1000))
                continue
            }
            onUpdate(payment)
            if (payment.isTerminal) break
            delay(intervalMs)
        }
        payment
    }
}
