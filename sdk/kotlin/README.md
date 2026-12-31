# Till for Kotlin, Android and iOS

Create and inspect user payments, subscriptions, balances, invoices and App Store transactions.

## Local integration

This Kotlin Multiplatform library runs on the JVM, Android 8 (API 26) or newer, and iOS on arm64 devices and simulators. It is built with JDK 17, Kotlin 2.5.0, Ktor 3.6.3 and Android Gradle Plugin 9.5.3, so the build needs the Android SDK, also for a JVM app. Add the build in `settings.gradle.kts`, adjusting the path to your checkout.

```kotlin
includeBuild("../till/sdk/kotlin") { name = "luminyra-till" }
```

Keep the name, which tells the SDKs of different services apart. In the module's `build.gradle.kts`, use the local dependency with Google's Maven repository and Maven Central enabled. In a multiplatform module it belongs to `commonMain`.

```kotlin
dependencies {
    implementation("dev.luminyra:luminyra-till:local")
}
```

An Android app needs compile SDK 37 or newer. If its root project already selects Kotlin 2.5.0, keep that setting. Otherwise, the `apply false` declaration updates the Kotlin compiler used by Android Gradle Plugin 9.5.3 so it can read the SDK's metadata.

```kotlin
plugins {
    id("com.android.application") version "9.5.3"
    kotlin("jvm") version "2.5.0" apply false
}

android {
    compileSdk { version = release(37) { minorApiLevel = 1 } }
    defaultConfig { minSdk = 26 }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
}
```

Android apps need `android.permission.INTERNET`. Use the HTTPS endpoint for your deployment. Cleartext is allowed only on loopback. The suspending token provider supplies the current user access token without a Bearer prefix. Never embed service keys in an app.

```kotlin
import dev.luminyra.till.*

suspend fun example(endpoint: String, token: suspend () -> String?, customer: String): Balance {
    val client = TillClient(endpoint, token)
    return client.getBalance(GetBalanceRequest(customer, "CNY"))
}
```

`CreatePaymentRequest`, `CreateSubscriptionRequest` and `ChangeSubscriptionRequest` require a stable `idempotencyKey`. Generate a fresh key for each action and reuse it for retries of that same action. The server accepts 1–128 ASCII letters, digits and `._:@/+=-`. Use integer minor units for amounts. Refunds and grants require a trusted backend.

Coroutine cancellation cancels the underlying HTTP call. Catch `HttpError` for service failures and inspect `status`, `code` and `retryAfter`. Other network failures throw `kotlinx.io.IOException`, which is `java.io.IOException` on the JVM and Android. Avoid logging tokens, response details or request bodies. The SDK disables redirects and automatic connection retries. A request takes at most 30 seconds, plus the wait of a long poll. Requests go through OkHttp on the JVM and Android and through URLSession on iOS. You can pass a Ktor `HttpClient` of your own, without the `HttpCookies` and `HttpRedirect` plugins. If it has `HttpTimeout`, its limits apply instead.

## Contract

The generated [TillClient and models](src/commonMain/kotlin/dev/luminyra/till/TillClient.kt) follow ProtoJSON. Pass 64-bit integers as decimal strings. An enumeration keeps a value that this version does not know, so give every `when` an `else` branch. Review user permissions before changing the [RPC list](../../sdk/contract/rpc.json). After editing that list or the [service definitions](../../api/proto/), regenerate from the repository root. One [generator](../typescript/tool/generate.mjs) writes all three clients.

```sh
cd sdk/typescript
npm ci
npm run generate
```

Gradle uses the checked-in sources directly and does not require Node.js.

## Payment actions and completion

Use `payment.nextAction()` after creating or reading a payment. It returns a `PaymentAction` for a PaymentIntent client secret, HTTPS redirect, QR code, WeChat JS or app parameters, or Alipay app order. The host app opens the approved checkout or invokes the provider SDK. A null action means no supported action is currently available. Keep payment parameters out of logs and persistent storage.

```kotlin
suspend fun checkout(client: TillClient, payment: Payment,
                     present: suspend (PaymentAction) -> Unit): Payment {
    if (payment.isTerminal) return payment
    payment.nextAction()?.let { present(it) }
    return client.awaitPayment(requireNotNull(payment.id))
}
```

`awaitPayment` only polls GET, every two seconds by default. Use `onUpdate` for progress. It retries HTTP 429 and 5xx within the timeout, respecting numeric Retry-After seconds. Only succeeded and canceled payments are terminal. A timeout (default two minutes) or coroutine cancellation leaves the payment outcome unknown. Resume with the same ID and let the trusted backend confirm fulfillment.

## Tests

From the Luminyra workspace root run `tug dev run -C till/sdk/kotlin -- gradle test`. Tests use a simulated transport and require no credentials. On a Mac, `gradle iosSimulatorArm64Test` runs them on an iOS simulator, and `-Pios.simulator=<name>` on one that has already started.
